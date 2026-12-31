package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// testAccountConfigEnv is the variable the test agent takes as its settings
// folder. A session says "env NAME" and gets the value its own process was
// started with, which is how a test sees which folder reached which account.
const testAccountConfigEnv = "HONEYCOMB_TEST_AGENT_ACCOUNT_DIR"

// testAccountCredentialEnv is the variable the test agent takes as the key of
// its provider. It stands in for ANTHROPIC_API_KEY and its like: a test sets it
// to a made up value, never to a real one.
const testAccountCredentialEnv = "HONEYCOMB_TEST_AGENT_API_KEY"

// useTestAgentAccounts teaches a daemon that the test agent keeps two of its
// sign-ins apart the way a real agent does: one settings folder per account,
// named by a variable the agent itself reads.
func useTestAgentAccounts(t *testing.T, d *Daemon) {
	t.Helper()
	caps, err := agenttest.Capabilities("tester")
	if err != nil {
		t.Fatal(err)
	}
	d.accounts.setIsolation("tester", agentAccountIsolation{
		ConfigEnv:      testAccountConfigEnv,
		CredentialEnvs: []string{testAccountCredentialEnv},
		LoginCommand:   caps.Command,
		LoginHint:      "Run /login in the terminal.",
		Source:         "the test agent",
	})
}

// declareTestAgentAs adds one more name for the test binary, so a test has two
// agents that both run.
func declareTestAgentAs(t *testing.T, d *Daemon, id string) {
	t.Helper()
	caps, err := agenttest.Capabilities(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.acp.matrix.Register(caps); err != nil {
		t.Fatal(err)
	}
	d.accounts.setIsolation(id, agentAccountIsolation{
		ConfigEnv:    testAccountConfigEnv,
		LoginCommand: caps.Command,
		LoginHint:    "Run /login in the terminal.",
		Source:       "the test agent",
	})
}

// addAccount adds one account and returns it.
func (d *agentDaemon) addAccount(agent, name string) client.Account {
	d.t.Helper()
	var account client.Account
	d.call(client.MethodAccountAdd, map[string]string{"agent": agent, "name": name}, &account)
	return account
}

// accountSession opens a session with an agent and an account, either of which
// may stay empty for the default.
func (d *agentDaemon) accountSession(title, agent, account string) client.Session {
	d.t.Helper()
	params := map[string]string{"projectId": d.project.ID, "title": title}
	if agent != "" {
		params["agent"] = agent
	}
	if account != "" {
		params["account"] = account
	}
	var session client.Session
	d.call(client.MethodSessionCreate, params, &session)
	return session
}

// accountFolder is where the daemon keeps the settings folder of one account.
func (d *agentDaemon) accountFolder(id string) string {
	return filepath.Join(d.dir, accountsDirName, id)
}

// transcript returns everything a conversation holds.
func (d *agentDaemon) transcript(sessionID string) []client.SessionMessage {
	d.t.Helper()
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": sessionID}, &messages)
	return messages
}

// lastAnswer returns the newest answer of the agent in a transcript.
func (d *agentDaemon) lastAnswer(sessionID string) string {
	d.t.Helper()
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": sessionID}, &messages)
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == client.SessionRoleAgent {
			return messages[i].Text
		}
	}
	return ""
}

// accountSignIn asks the daemon what a terminal must run to sign one account in,
// and releases the hold the daemon keeps on the account until the terminal is
// known to it.
func (d *agentDaemon) accountSignIn(t *testing.T, start *client.PTYStart) ([]string, error) {
	t.Helper()
	unset, release, err := d.daemon.accountPTYStart(start)
	if release != nil {
		release()
	}
	return unset, err
}

// waitBusy waits until one conversation is in the middle of a turn.
func (d *agentDaemon) waitBusy(id string) {
	d.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": id}, &state)
		if state.Status.Busy() {
			return
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the conversation %s never started a turn", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// restartAgentDaemon closes a daemon and starts a new one on the same data
// directory, so a test proves what survives a restart.
func restartAgentDaemon(t *testing.T, old *agentDaemon) *agentDaemon {
	t.Helper()
	return restartAgentDaemonAs(t, old, "")
}

// restartAgentDaemonAs closes a daemon and starts a new one on the same data
// directory, with another default agent when one is named.
func restartAgentDaemonAs(t *testing.T, old *agentDaemon, defaultAgent string) *agentDaemon {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := old.daemon.Close(ctx); err != nil {
		t.Fatalf("Close() of the first daemon error = %v", err)
	}
	if err := old.client.Close(); err != nil {
		t.Fatalf("closing the first client: %v", err)
	}
	cfg := Config{DataDir: old.dir, SocketPath: filepath.Join(shortSocketDir(t), testSocketName), Version: "test"}
	useTestAgent(t)(&cfg)
	if defaultAgent != "" {
		cfg.DefaultAgent = defaultAgent
	}
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := daemon.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })
	next := &agentDaemon{
		t:          t,
		testDaemon: &testDaemon{daemon: daemon, socket: daemon.SocketPath(), dir: old.dir, client: local},
		project:    old.project,
		root:       old.root,
	}
	declareTestAgent(t, next.daemon)
	useTestAgentAccounts(t, next.daemon)
	return next
}

// TestTwoAccountsOfOneAgentRunAtTheSameTime is the point of the feature: one
// agent, two sign-ins, two conversations, both working at once, each in the
// settings folder of its own account.
func TestTwoAccountsOfOneAgentRunAtTheSameTime(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	work := d.addAccount("tester", "Work")
	home := d.addAccount("tester", "Home")
	if work.ID == home.ID || !validAccountID(work.ID) || !validAccountID(home.ID) {
		t.Fatalf("account ids = %q and %q", work.ID, home.ID)
	}
	first := d.accountSession("Roses", "", work.ID)
	second := d.accountSession("Tulips", "", home.ID)
	if first.Account != work.ID || second.Account != home.ID {
		t.Fatalf("sessions = %+v and %+v", first, second)
	}

	// Both turns are in flight at the same time: the second send does not wait
	// for the first conversation to rest.
	d.send(first.ID, "env "+testAccountConfigEnv)
	d.send(second.ID, "env "+testAccountConfigEnv)
	d.rest(first.ID)
	d.rest(second.ID)

	if got, want := d.lastAnswer(first.ID), testAccountConfigEnv+"="+d.accountFolder(work.ID); got != want {
		t.Errorf("first account = %q, want %q", got, want)
	}
	if got, want := d.lastAnswer(second.ID), testAccountConfigEnv+"="+d.accountFolder(home.ID); got != want {
		t.Errorf("second account = %q, want %q", got, want)
	}
	// The folders of the accounts are their own, and neither turn leaked into the
	// environment of the daemon.
	if os.Getenv(testAccountConfigEnv) != "" {
		t.Errorf("the daemon process took %s = %q", testAccountConfigEnv, os.Getenv(testAccountConfigEnv))
	}
	if info, err := os.Stat(d.accountFolder(work.ID)); err != nil || !info.IsDir() {
		t.Fatalf("the settings folder of the account = %v, %v", info, err)
	}
	if goruntime.GOOS != "windows" {
		// What an agent stores in a settings folder belongs to one person.
		for _, folder := range []string{d.accountFolder(work.ID), filepath.Join(d.dir, accountsDirName)} {
			info, err := os.Stat(folder)
			if err != nil {
				t.Fatalf("stat %s: %v", folder, err)
			}
			if mode := info.Mode().Perm(); mode != accountDirMode {
				t.Errorf("%s mode = %o, want %o", folder, mode, accountDirMode)
			}
		}
	}
}

// TestTheDefaultAccountAddsNoVariable pins the implicit account: it is the
// sign-in this computer already has, so nothing is added to the process at all.
func TestTheDefaultAccountAddsNoVariable(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	if d.addAccount("tester", "Work").ID == "" {
		t.Fatal("adding an account returned no id")
	}
	session := d.accountSession("Roses", "tester", "")
	if session.Account != "" {
		t.Fatalf("session account = %q, want the default one", session.Account)
	}
	if got, want := d.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="; got != want {
		t.Errorf("default account = %q, want %q", got, want)
	}
}

// TestAnAccountSurvivesARestart keeps the account of a conversation over a new
// daemon of the same data directory, and the next turn still runs in it.
func TestAnAccountSurvivesARestart(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	if got, want := d.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+d.accountFolder(account.ID); got != want {
		t.Fatalf("before the restart = %q, want %q", got, want)
	}

	next := restartAgentDaemon(t, d)
	var sessions []client.Session
	next.call(client.MethodSessionList, map[string]string{"projectId": next.project.ID}, &sessions)
	found := false
	for _, stored := range sessions {
		if stored.ID != session.ID {
			continue
		}
		found = true
		if stored.Account != account.ID {
			t.Fatalf("account after the restart = %q, want %q", stored.Account, account.ID)
		}
	}
	if !found {
		t.Fatalf("the conversation is gone after the restart: %+v", sessions)
	}
	if got, want := next.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+next.accountFolder(account.ID); got != want {
		t.Errorf("after the restart = %q, want %q", got, want)
	}
	var stored []client.Account
	var listed client.AccountList
	next.call(client.MethodAccountList, nil, &listed)
	for _, group := range listed.Agents {
		if group.ID == "tester" {
			stored = group.Accounts
		}
	}
	if len(stored) != 1 || stored[0].ID != account.ID || stored[0].Name != "Work" {
		t.Errorf("accounts after the restart = %+v", stored)
	}
}

// TestARemovedAccountStopsTheNextMessage proves the daemon never falls back to
// the default account: the next message is refused, and it says which account the
// conversation lost.
func TestARemovedAccountStopsTheNextMessage(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)
	before := d.transcript(session.ID)
	var removed client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true}, &removed)
	if !removed.Removed || removed.FolderRemoved {
		t.Fatalf("remove = %+v, want the account removed and the folder kept", removed)
	}

	err := d.try(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "env " + testAccountConfigEnv}, nil)
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != codeRefused {
		t.Fatalf("sending to a conversation of a removed account error = %v, want refused", err)
	}
	if !strings.Contains(rpcErr.Message, account.ID) {
		t.Errorf("error = %q, want the account %s named", rpcErr.Message, account.ID)
	}
	// The refused message is not stored; the one line that was added is the
	// notice that says the conversation lost its account.
	after := d.transcript(session.ID)
	if len(after) != len(before)+1 {
		t.Fatalf("the message was stored anyway: %+v", after)
	}
	if notice := after[len(after)-1]; notice.Role != client.SessionRoleSystem || !strings.Contains(notice.Text, "Work") ||
		!strings.Contains(notice.Text, "removed") {
		t.Errorf("the last line of the conversation = %+v, want a notice that names the account", notice)
	}
	// The conversation keeps the account it was opened with; it did not slide to
	// the default one.
	var sessions []client.Session
	d.call(client.MethodSessionList, map[string]string{"projectId": d.project.ID}, &sessions)
	for _, stored := range sessions {
		if stored.ID == session.ID && stored.Account != account.ID {
			t.Errorf("session account = %q, want %q", stored.Account, account.ID)
		}
	}
}

// TestAChatWhoseFolderIsGoneFails names the other way an account can be lost: the
// settings folder itself disappears, and the message is refused before it is
// stored.
func TestAChatWhoseFolderIsGoneFails(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)
	if err := os.RemoveAll(d.accountFolder(account.ID)); err != nil {
		t.Fatal(err)
	}
	err := d.try(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "env " + testAccountConfigEnv}, nil)
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != codeRefused {
		t.Fatalf("sending to a conversation whose folder is gone error = %v, want refused", err)
	}
	if !strings.Contains(rpcErr.Message, "Work") {
		t.Errorf("error = %q, want the account named", rpcErr.Message)
	}
	// The folder of a settings directory never reaches a reader of this answer.
	if strings.Contains(rpcErr.Message, d.accountFolder(account.ID)) {
		t.Errorf("error = %q, want no folder path", rpcErr.Message)
	}
}

// TestTheLaunchOfAnAccountNamesItsFolder pins what an account adds to the
// process of its agent, and that a folder which went away is refused there too.
func TestTheLaunchOfAnAccountNamesItsFolder(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	launch, err := d.daemon.launchFor(context.Background(), agentsession.Session{
		ID: session.ID, Agent: "tester", Account: account.ID, ProjectRoot: d.root,
	})
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	if launch.WorkingDir != d.root {
		t.Errorf("working directory = %q, want %q", launch.WorkingDir, d.root)
	}
	if got := launch.Env[testAccountConfigEnv]; got != d.accountFolder(account.ID) {
		t.Errorf("%s = %q, want %q", testAccountConfigEnv, got, d.accountFolder(account.ID))
	}
	plain, err := d.daemon.launchFor(context.Background(), agentsession.Session{
		ID: session.ID, Agent: "tester", ProjectRoot: d.root,
	})
	if err != nil {
		t.Fatalf("launchFor() without an account error = %v", err)
	}
	if len(plain.Env) != 0 {
		t.Errorf("the default account added %+v", plain.Env)
	}

	// A folder that went away is refused at the launch, which is how a conversation
	// of a shell restarted later still reports the account it lost.
	if err := os.RemoveAll(d.accountFolder(account.ID)); err != nil {
		t.Fatal(err)
	}
	err = d.try(client.MethodAgentOptions, map[string]any{
		"agent": "tester", "projectId": d.project.ID, "account": account.ID,
	}, nil)
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("agent.options through a folder that is gone error = %v", err)
	}
	if !strings.Contains(rpcErr.Message, "Work") || strings.Contains(rpcErr.Message, d.accountFolder(account.ID)) {
		t.Errorf("error = %q, want the account named and no folder path", rpcErr.Message)
	}
}

// TestAnAccountOfAnotherAgentIsRefused keeps a conversation on the agent its
// account belongs to, and refuses one that does not.
func TestAnAccountOfAnotherAgentIsRefused(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	declareTestAgentAs(t, d.daemon, "tester-two")
	other := d.addAccount("tester-two", "Other")
	err := d.try(client.MethodSessionCreate, map[string]string{
		"projectId": d.project.ID, "title": "Roses", "agent": "tester", "account": other.ID,
	}, nil)
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != codeInvalidParams {
		t.Fatalf("session with a foreign account error = %v, want invalid params", err)
	}
	if err := d.try(client.MethodSessionCreate, map[string]string{
		"projectId": d.project.ID, "title": "Roses", "agent": "tester", "account": "acc-nothere",
	}, nil); err == nil {
		t.Fatal("a session took an account that does not exist")
	}
	// The account of another agent works with its own agent.
	session := d.accountSession("Roses", "tester-two", other.ID)
	if got, want := d.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+d.accountFolder(other.ID); got != want {
		t.Errorf("second agent = %q, want %q", got, want)
	}
}

// TestTheOptionsOfOneAccountAreNotThoseOfAnother pins the memory of the options:
// two sign-ins of one agent reach different models, so an answer is good for one
// account only.
func TestTheOptionsOfOneAccountAreNotThoseOfAnother(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	work := d.addAccount("tester", "Work")
	home := d.addAccount("tester", "Home")
	ask := map[string]any{"agent": "tester", "projectId": d.project.ID}
	var options []client.AgentOption
	ask["account"] = work.ID
	d.call(client.MethodAgentOptions, ask, &options)
	ask["account"] = home.ID
	d.call(client.MethodAgentOptions, ask, &options)

	stored := agentsession.Session{Agent: "tester", ProjectRoot: d.root, Account: work.ID}
	if agentOptionsKey(stored) == agentOptionsKey(agentsession.Session{Agent: "tester", ProjectRoot: d.root, Account: home.ID}) {
		t.Error("two accounts share one memory of the options")
	}
	if agentOptionsKey(stored) == agentOptionsKey(agentsession.Session{Agent: "tester", ProjectRoot: d.root}) {
		t.Error("an account shares the memory of the default account")
	}
	if err := d.try(client.MethodAgentOptions, map[string]any{
		"agent": "tester", "projectId": d.project.ID, "account": "acc-nothere",
	}, nil); err == nil {
		t.Error("agent.options asked through an account that does not exist")
	}
}

// TestRemovingAnAccountAsksFirstAndKeepsTheFolder is the protection of a remove:
// a conversation that still uses the account is reported, nothing is removed
// before the confirmation, and the settings folder stays unless it is asked for.
func TestRemovingAnAccountAsksFirstAndKeepsTheFolder(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)

	var asked client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID}, &asked)
	if asked.Removed {
		t.Fatalf("remove without a confirmation = %+v", asked)
	}
	if len(asked.Sessions) != 1 || asked.Sessions[0].ID != session.ID {
		t.Fatalf("sessions in use = %+v", asked.Sessions)
	}
	if asked.Folder != d.accountFolder(account.ID) {
		t.Errorf("folder = %q, want %q", asked.Folder, d.accountFolder(account.ID))
	}
	if _, err := os.Stat(d.accountFolder(account.ID)); err != nil {
		t.Fatalf("the folder went with an unconfirmed remove: %v", err)
	}

	var kept client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true}, &kept)
	if !kept.Removed || kept.FolderRemoved {
		t.Fatalf("confirmed remove = %+v, want the folder kept", kept)
	}
	if _, err := os.Stat(d.accountFolder(account.ID)); err != nil {
		t.Fatalf("the folder went without being asked for: %v", err)
	}

	// The folder goes only when the caller asks for it.
	second := d.addAccount("tester", "Home")
	var gone client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": second.ID, "confirm": true, "deleteFolder": true}, &gone)
	if !gone.Removed || !gone.FolderRemoved {
		t.Fatalf("remove with the folder = %+v", gone)
	}
	if _, err := os.Stat(d.accountFolder(second.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// TestRemovingAnAccountNeverFollowsALink refuses a settings folder that was
// replaced by a link, so a remove can not delete what the link points at.
func TestRemovingAnAccountNeverFollowsALink(t *testing.T) {
	if goruntime.GOOS == "windows" {
		// A link needs a privilege Windows runners do not grant.
		return
	}
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	precious := filepath.Join(t.TempDir(), "precious")
	if err := os.MkdirAll(precious, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(d.accountFolder(account.ID)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(precious, d.accountFolder(account.ID)); err != nil {
		t.Fatal(err)
	}
	err := d.try(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true, "deleteFolder": true}, nil)
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != codeInvalidParams {
		t.Fatalf("remove of a linked folder error = %v, want invalid params", err)
	}
	if info, err := os.Stat(precious); err != nil || !info.IsDir() {
		t.Fatalf("what the link pointed at = %v, %v", info, err)
	}
	// The account is still there, because the remove did not finish.
	var listed client.AccountList
	d.call(client.MethodAccountList, nil, &listed)
	for _, group := range listed.Agents {
		for _, kept := range group.Accounts {
			if kept.ID == account.ID {
				return
			}
		}
	}
	t.Error("the account was removed although its folder was refused")
}

// TestTheAccountIdCarriesNoUserInput pins that the daemon mints the identifier:
// a name that looks like a path never becomes one.
func TestTheAccountIdCarriesNoUserInput(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "../../escape")
	if !validAccountID(account.ID) {
		t.Fatalf("account id = %q", account.ID)
	}
	if got := d.accountFolder(account.ID); filepath.Dir(got) != filepath.Join(d.dir, accountsDirName) {
		t.Fatalf("folder = %q", got)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a name became a folder: %v", err)
	}
	if err := d.try(client.MethodAccountAdd, map[string]string{"agent": "tester"}, nil); err == nil {
		t.Error("an account was added without a name")
	}
}

// TestAccountListSaysWhichAgentsKeepSignInsApart pins the verified table and the
// agents that were checked and refused.
func TestAccountListSaysWhichAgentsKeepSignInsApart(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	// An agent the catalog does not carry is listed as soon as it holds an account,
	// so the user can still see and remove one.
	work := d.addAccount("tester", "Work")
	var listed client.AccountList
	d.call(client.MethodAccountList, nil, &listed)
	supported := map[string]string{}
	refused := map[string]string{}
	for _, group := range listed.Agents {
		if group.Supported {
			supported[group.ID] = group.ConfigEnv
			if group.DefaultAccount.ID != "" || group.DefaultAccount.Agent != group.ID {
				t.Errorf("%s default account = %+v", group.ID, group.DefaultAccount)
			}
			if group.LoginHint == "" {
				t.Errorf("%s says nothing about its sign-in", group.ID)
			}
			continue
		}
		refused[group.ID] = group.Reason
		if group.Accounts == nil {
			t.Errorf("%s lists nil accounts", group.ID)
		}
	}
	for agent, variable := range map[string]string{
		"claude": "CLAUDE_CONFIG_DIR",
		"codex":  "CODEX_HOME",
		"pi":     "PI_CODING_AGENT_DIR",
		"tester": testAccountConfigEnv,
	} {
		if supported[agent] != variable {
			t.Errorf("%s takes %q, want %q", agent, supported[agent], variable)
		}
	}
	if reason := refused["opencode"]; !strings.Contains(reason, "XDG") {
		t.Errorf("OpenCode reason = %q", reason)
	}
	for _, group := range listed.Agents {
		if group.ID == "tester" && (len(group.Accounts) != 1 || group.Accounts[0].ID != work.ID) {
			t.Errorf("the test agent lists %+v", group.Accounts)
		}
	}
	if err := d.try(client.MethodAccountAdd, map[string]string{"agent": "opencode", "name": "Work"}, nil); err == nil {
		t.Error("an account was added for an agent that keeps no second sign-in")
	}
}

// TestTheSignInOfAnAccountIsTheAgentOfThatAccount pins the login path: the daemon
// decides the command, the folder and the environment, and a caller hands in none
// of them.
func TestTheSignInOfAnAccountIsTheAgentOfThatAccount(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	caps, err := agenttest.Capabilities("tester")
	if err != nil {
		t.Fatal(err)
	}
	account := d.addAccount("tester", "Work")
	var login client.AccountLogin
	d.call(client.MethodAccountLogin, map[string]string{"accountId": account.ID}, &login)
	if login.Command != caps.Command || login.Folder != d.accountFolder(account.ID) || login.Hint == "" ||
		login.AccountName != "Work" || login.Agent != "tester" {
		t.Fatalf("login = %+v", login)
	}

	start := client.PTYStart{AccountID: account.ID, Env: map[string]string{"TERM_PROGRAM": "shell"}}
	if _, err := d.accountSignIn(t, &start); err != nil {
		t.Fatalf("accountPTYStart() error = %v", err)
	}
	if start.Command != caps.Command || start.Dir != d.accountFolder(account.ID) {
		t.Fatalf("terminal = %+v", start)
	}
	if got := start.Env[testAccountConfigEnv]; got != d.accountFolder(account.ID) {
		t.Errorf("%s = %q, want %q", testAccountConfigEnv, got, d.accountFolder(account.ID))
	}
	if start.Env["TERM_PROGRAM"] != "shell" {
		t.Errorf("the caller's own variable was dropped: %+v", start.Env)
	}

	// The variable of the account and the ones that say what runs belong to the
	// daemon, so a caller can not hand them in.
	for _, key := range []string{testAccountConfigEnv, strings.ToLower(testAccountConfigEnv), "PATH", "path", "HOME"} {
		refused := client.PTYStart{AccountID: account.ID, Env: map[string]string{key: "/tmp/elsewhere"}}
		if _, err := d.accountSignIn(t, &refused); err == nil {
			t.Errorf("a sign-in took %q from the caller", key)
		}
	}
	if _, err := d.accountSignIn(t, &client.PTYStart{AccountID: account.ID, SessionID: "session-1"}); err == nil {
		t.Error("a sign-in took the place of the terminal of a conversation")
	}
	if _, err := d.accountSignIn(t, &client.PTYStart{AccountID: "acc-nothere"}); err == nil {
		t.Error("a sign-in started for an account that does not exist")
	}
	if _, err := d.accountSignIn(t, &client.PTYStart{Command: "sh"}); err != nil {
		t.Errorf("a plain terminal was changed: %v", err)
	}
}

// TestAnAccountNeverKeepsAProtectedVariable checks the guard in the launch: no
// account may point an agent at a variable that says what runs or where the home
// of the person is.
func TestAnAccountNeverKeepsAProtectedVariable(t *testing.T) {
	for _, key := range protectedEnvKeys {
		if !isProtectedEnvKey(strings.ToLower(key)) {
			t.Errorf("%q is not protected in any case", key)
		}
	}
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	d.daemon.accounts.setIsolation("tester", agentAccountIsolation{ConfigEnv: "PATH", LoginCommand: "sh"})
	launch, err := d.daemon.launchFor(context.Background(), agentsession.Session{
		ID: "session-1", Agent: "tester", Account: account.ID, ProjectRoot: d.root,
	})
	if err == nil {
		t.Fatalf("the launch took a protected variable: %+v", launch)
	}
	if !strings.Contains(err.Error(), "PATH") {
		t.Errorf("error = %q, want the variable named", err)
	}
}

// TestRemovingAnAccountStopsItsRunningConversationAndSaysSo removes an account in
// the middle of a turn: the turn stops, the conversation stays, and its last line
// says what happened to it.
func TestRemovingAnAccountStopsItsRunningConversationAndSaysSo(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.send(session.ID, "hang")
	d.waitBusy(session.ID)

	var removed client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true}, &removed)
	if !removed.Removed {
		t.Fatalf("remove = %+v, want the account gone", removed)
	}
	if len(removed.Sessions) != 1 || removed.Sessions[0].ID != session.ID {
		t.Errorf("conversations in use = %+v, want the running one", removed.Sessions)
	}
	if removed.FolderRemoved {
		t.Error("the folder went without the caller asking for it")
	}
	if info, err := os.Stat(d.accountFolder(account.ID)); err != nil || !info.IsDir() {
		t.Errorf("the folder of an account removed without DeleteFolder = %v, %v", info, err)
	}
	messages := d.transcript(session.ID)
	last := messages[len(messages)-1]
	if last.Role != client.SessionRoleSystem || !strings.Contains(last.Text, "Work") ||
		!strings.Contains(last.Text, "removed") || !strings.Contains(last.Text, "new conversation") {
		t.Errorf("the last line of the conversation = %+v, want a notice about its removed account", last)
	}
}

// TestRemovingAnAccountWithoutConfirmChangesNothing keeps the confirmation rule
// absolute: a call without Confirm removes nothing and deletes nothing, even
// when nobody uses the account and the caller asked for its folder.
func TestRemovingAnAccountWithoutConfirmChangesNothing(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")

	var asked client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID, "deleteFolder": true}, &asked)
	if asked.Removed || asked.FolderRemoved {
		t.Fatalf("remove without a confirmation = %+v", asked)
	}
	if len(asked.Sessions) != 0 {
		t.Errorf("conversations in use = %+v, want none", asked.Sessions)
	}
	if asked.Folder != d.accountFolder(account.ID) {
		t.Errorf("folder = %q, want %q", asked.Folder, d.accountFolder(account.ID))
	}
	if info, err := os.Stat(d.accountFolder(account.ID)); err != nil || !info.IsDir() {
		t.Fatalf("the folder went without a confirmation: %v, %v", info, err)
	}
	if _, ok := d.daemon.accounts.find(account.ID); !ok {
		t.Error("the account left the list without a confirmation")
	}
	// The account still signs in and still runs its own conversation.
	session := d.accountSession("Roses", "", account.ID)
	if got, want := d.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+d.accountFolder(account.ID); got != want {
		t.Errorf("after an unconfirmed remove = %q, want %q", got, want)
	}
}

// TestARemoveThatCanNotBeWrittenChangesNothing blocks the list of accounts so
// the remove fails to write it: the account stays, its conversation has no
// notice added to it, and its settings folder is untouched.
func TestARemoveThatCanNotBeWrittenChangesNothing(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)
	before := d.transcript(session.ID)

	store := d.daemon.accounts
	store.mu.Lock()
	list := store.path
	blocked := filepath.Join(filepath.Dir(list), "blocked", accountsFileName)
	store.mu.Unlock()
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatalf("blocking the list of accounts: %v", err)
	}
	store.mu.Lock()
	store.path = blocked
	store.mu.Unlock()
	err := d.try(client.MethodAccountRemove, map[string]any{
		"id": account.ID, "confirm": true, "deleteFolder": true,
	}, nil)
	store.mu.Lock()
	store.path = list
	store.mu.Unlock()
	if err == nil {
		t.Fatal("the remove answered as if it worked although its list could not be written")
	}

	if _, ok := store.find(account.ID); !ok {
		t.Error("the account left the list of an unwritable list")
	}
	if after := d.transcript(session.ID); len(after) != len(before) {
		t.Errorf("the conversation changed after a remove that did not happen: %+v", after)
	}
	if info, err := os.Stat(d.accountFolder(account.ID)); err != nil || !info.IsDir() {
		t.Errorf("the settings folder went with a remove that did not happen: %v, %v", info, err)
	}
}

// TestRemovingAnAccountRefusesWorkWhileItGoes holds the remove in the middle of
// its work, where the account already left the list and the folder is still
// there, and proves that every way into the folder is refused there and that
// nothing makes the folder again afterwards.
func TestRemovingAnAccountRefusesWorkWhileItGoes(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)

	// A use held from outside, as a running probe or a sign-in terminal holds
	// one, stops the remove between the list and the folder.
	_, held, err := d.daemon.accounts.beginUse(account.ID, nil)
	if err != nil {
		t.Fatalf("beginUse() error = %v", err)
	}
	removed := make(chan client.AccountRemoveResult, 1)
	failed := make(chan error, 1)
	go func() {
		var result client.AccountRemoveResult
		raw, err := d.client.Call(testContext(t), client.MethodAccountRemove,
			map[string]any{"id": account.ID, "confirm": true, "deleteFolder": true})
		if err != nil {
			failed <- err
			return
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			failed <- err
			return
		}
		removed <- result
	}()
	deadline := time.Now().Add(testTimeout)
	for {
		if _, ok := d.daemon.accounts.find(account.ID); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the account never left the list")
		}
		time.Sleep(time.Millisecond)
	}

	// Every way into the folder is refused while the remove is on its way.
	var rpcErr *client.RPCError
	if err := d.try(client.MethodSessionSend, map[string]string{
		"sessionId": session.ID, "text": "env " + testAccountConfigEnv,
	}, nil); !errors.As(err, &rpcErr) || rpcErr.Code != codeRefused {
		t.Errorf("a message while the account was being removed error = %v, want refused", err)
	}
	if err := d.try(client.MethodAgentOptions, map[string]any{
		"agent": "tester", "projectId": d.project.ID, "account": account.ID,
	}, nil); !errors.As(err, &rpcErr) || (rpcErr.Code != codeRefused && rpcErr.Code != codeInvalidParams) {
		t.Errorf("a probe while the account was being removed error = %v, want refused", err)
	}
	if err := d.try(client.MethodAccountLogin, map[string]string{"accountId": account.ID}, nil); err == nil {
		t.Error("a sign-in was prepared while the account was being removed")
	}
	signIn := client.PTYStart{AccountID: account.ID}
	if _, err := d.accountSignIn(t, &signIn); err == nil {
		t.Error("a sign-in terminal started while the account was being removed")
	}
	// The folder is still there while the remove waits for what runs in it, and
	// nothing put anything in it.
	if _, err := os.Stat(d.accountFolder(account.ID)); err != nil {
		t.Errorf("the folder went before what ran in it stopped: %v", err)
	}

	d.daemon.accounts.endUse(held)
	select {
	case err := <-failed:
		t.Fatalf("remove error = %v", err)
	case result := <-removed:
		if !result.Removed || !result.FolderRemoved {
			t.Fatalf("remove = %+v, want the account and its folder gone", result)
		}
	case <-time.After(testTimeout):
		t.Fatal("the remove never finished")
	}
	if _, err := os.Stat(d.accountFolder(account.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the settings folder is there again: %v", err)
	}
	// Not even signing the account in again brings the folder back.
	if _, err := d.daemon.accounts.ensureFolder(account.ID); !errors.Is(err, errAccountNotFound) {
		t.Errorf("ensureFolder() error = %v, want the account gone", err)
	}
	if _, err := os.Stat(d.accountFolder(account.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the settings folder was made again: %v", err)
	}
}

// TestAnAccountConversationKeepsItsAgentWhenTheDefaultChanges pins the agent of
// a conversation that was opened through an account: the account decides it at
// creation, so another default agent after a restart leaves the conversation
// working.
func TestAnAccountConversationKeepsItsAgentWhenTheDefaultChanges(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	declareTestAgentAs(t, d.daemon, "tester-two")
	account := d.addAccount("tester", "Work")

	session := d.accountSession("Roses", "", account.ID)
	if session.Agent != "tester" {
		t.Fatalf("session agent = %q, want the agent of its account", session.Agent)
	}
	if got, want := d.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+d.accountFolder(account.ID); got != want {
		t.Fatalf("before the restart = %q, want %q", got, want)
	}
	// The options of the agent come from the agent of the account too, without
	// naming one.
	var options []client.AgentOption
	d.call(client.MethodAgentOptions, map[string]any{"projectId": d.project.ID, "account": account.ID}, &options)

	next := restartAgentDaemonAs(t, d, "tester-two")
	declareTestAgentAs(t, next.daemon, "tester-two")
	if got, want := next.reply(session.ID, "env "+testAccountConfigEnv), testAccountConfigEnv+"="+next.accountFolder(account.ID); got != want {
		t.Errorf("after the default agent changed = %q, want %q", got, want)
	}
	var after []client.AgentOption
	next.call(client.MethodAgentOptions, map[string]any{"projectId": next.project.ID, "account": account.ID}, &after)
}

// TestTheCredentialsOfTheHostNeverStandInForAnAccount keeps a key of the host
// out of a conversation of an account, in the process of the agent and in the
// terminal that signs the account in, while a conversation without an account
// keeps the environment it always had.
func TestTheCredentialsOfTheHostNeverStandInForAnAccount(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	t.Setenv(testAccountCredentialEnv, "a-made-up-value-not-a-real-key")
	account := d.addAccount("tester", "Work")

	session := d.accountSession("Roses", "", account.ID)
	if got, want := d.reply(session.ID, "env "+testAccountCredentialEnv), testAccountCredentialEnv+"="; got != want {
		t.Errorf("an account launch = %q, want %q", got, want)
	}
	plain := d.accountSession("Tulips", "", "")
	if got, want := d.reply(plain.ID, "env "+testAccountCredentialEnv), testAccountCredentialEnv+"=a-made-up-value-not-a-real-key"; got != want {
		t.Errorf("the default account = %q, want %q", got, want)
	}

	start := client.PTYStart{AccountID: account.ID}
	unset, err := d.accountSignIn(t, &start)
	if err != nil {
		t.Fatalf("accountPTYStart() error = %v", err)
	}
	if len(unset) != 1 || unset[0] != testAccountCredentialEnv {
		t.Fatalf("the sign-in terminal keeps %v, want %q removed", unset, testAccountCredentialEnv)
	}
	kept := dropEnvKeys([]string{testAccountCredentialEnv + "=a-made-up-value", "KEEP=1"}, unset)
	if len(kept) != 1 || kept[0] != "KEEP=1" {
		t.Errorf("the environment of the sign-in terminal = %v, want only KEEP", kept)
	}
	// Windows does not tell a variable from the same name written in another
	// case, so it drops that one too.
	other := dropEnvKeys([]string{strings.ToLower(testAccountCredentialEnv) + "=a-made-up-value"}, unset)
	if goruntime.GOOS == "windows" && len(other) != 0 {
		t.Errorf("a terminal on windows kept %v", other)
	}
	if goruntime.GOOS != "windows" && len(other) != 1 {
		t.Errorf("a terminal on unix dropped another name: %v", other)
	}
}

// TestTheVariablesOfAnAccountLeaveTheCredentialsOfTheHostOut pins the table of
// the real agents: the variable that moves the settings folder, the folder that
// keeps Console profiles beside it, and the variables that would stand in for
// the sign-in kept in that folder.
func TestTheVariablesOfAnAccountLeaveTheCredentialsOfTheHostOut(t *testing.T) {
	store, err := openAgentAccounts(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("openAgentAccounts() error = %v", err)
	}
	d := &Daemon{accounts: store}

	claude, err := store.add("claude", "Work")
	if err != nil {
		t.Fatalf("adding a claude account: %v", err)
	}
	env, err := d.accountEnv("claude", claude.ID)
	if err != nil {
		t.Fatalf("accountEnv() error = %v", err)
	}
	folder := store.folder(claude.ID)
	if env["CLAUDE_CONFIG_DIR"] != folder {
		t.Errorf("CLAUDE_CONFIG_DIR = %q, want %q", env["CLAUDE_CONFIG_DIR"], folder)
	}
	profiles := filepath.Join(folder, "anthropic-config")
	if env["ANTHROPIC_CONFIG_DIR"] != profiles {
		t.Errorf("ANTHROPIC_CONFIG_DIR = %q, want %q", env["ANTHROPIC_CONFIG_DIR"], profiles)
	}
	if info, err := os.Stat(profiles); err != nil || !info.IsDir() {
		t.Errorf("the folder of the Console profiles = %v, %v", info, err)
	}
	removed := d.accountUnsetEnv("claude", env)
	for _, key := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		"ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID",
	} {
		if !slices.Contains(removed, key) {
			t.Errorf("a claude account launch keeps %s", key)
		}
	}
	if slices.Contains(removed, "CLAUDE_CONFIG_DIR") || slices.Contains(removed, "ANTHROPIC_CONFIG_DIR") {
		t.Errorf("the launch removed the variable of the account itself: %v", removed)
	}

	codex, err := store.add("codex", "Work")
	if err != nil {
		t.Fatalf("adding a codex account: %v", err)
	}
	codexEnv, err := d.accountEnv("codex", codex.ID)
	if err != nil {
		t.Fatalf("accountEnv() of codex error = %v", err)
	}
	if codexEnv["CODEX_HOME"] != store.folder(codex.ID) {
		t.Errorf("CODEX_HOME = %q, want %q", codexEnv["CODEX_HOME"], store.folder(codex.ID))
	}
	for _, key := range []string{
		"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN",
		"OPENAI_FEDERATION_RULE_ID", "OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_WORKLOAD_IDENTITY_CONTEXT",
	} {
		if !slices.Contains(d.accountUnsetEnv("codex", codexEnv), key) {
			t.Errorf("a codex account launch keeps %s", key)
		}
	}

	// Pi asks the environment for every provider its folder holds no credential
	// for, so the keys of the host go, and the credentials other programs share
	// stay.
	pi, err := store.add("pi", "Work")
	if err != nil {
		t.Fatalf("adding a pi account: %v", err)
	}
	piEnv, err := d.accountEnv("pi", pi.ID)
	if err != nil {
		t.Fatalf("accountEnv() of pi error = %v", err)
	}
	if piEnv["PI_CODING_AGENT_DIR"] != store.folder(pi.ID) {
		t.Errorf("PI_CODING_AGENT_DIR = %q, want %q", piEnv["PI_CODING_AGENT_DIR"], store.folder(pi.ID))
	}
	removed = d.accountUnsetEnv("pi", piEnv)
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"} {
		if !slices.Contains(removed, key) {
			t.Errorf("a pi account launch keeps %s", key)
		}
	}
	for _, key := range []string{"AWS_PROFILE", "GOOGLE_APPLICATION_CREDENTIALS", "PI_CODING_AGENT_DIR"} {
		if slices.Contains(removed, key) {
			t.Errorf("a pi account launch removes %s", key)
		}
	}

	// A launch that names no account removes nothing at all.
	if removed := d.accountUnsetEnv("claude", map[string]string{"CLAUDE_CONFIG_DIR": folder}); len(removed) == 0 {
		// An account launch is the one that names the folder of an account; a
		// launch without the variable of the agent is the default one.
		t.Error("an account launch removed nothing")
	}
	if removed := d.accountUnsetEnv("claude", map[string]string{"OTHER": "1"}); len(removed) != 0 {
		t.Errorf("the default account removed %v", removed)
	}
}

// TestAPairedDeviceNeverReadsTheFolderOfAnAccount quotes the settings path of
// an account in an error of an agent, the way an agent that can not read its
// own settings does, and proves that the operator reads it while a paired phone
// reads it masked.
func TestAPairedDeviceNeverReadsTheFolderOfAnAccount(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.send(session.ID, "leak "+testAccountConfigEnv)
	state := d.rest(session.ID)
	folder := d.accountFolder(account.ID)
	if !strings.Contains(state.Error, folder) {
		t.Fatalf("the error of the agent = %q, want the folder %q quoted", state.Error, folder)
	}

	params, err := json.Marshal(map[string]string{"sessionId": session.ID})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := d.daemon.handleSessionState(
		gateway.WithIdentity(testContext(t), gateway.DeviceIdentity("device-1", "Phone")), params)
	if err != nil {
		t.Fatalf("handleSessionState() error = %v", err)
	}
	device, ok := answer.(agentsession.State)
	if !ok {
		t.Fatalf("handleSessionState() = %T", answer)
	}
	if strings.Contains(device.Error, folder) || strings.Contains(device.Error, d.dir) {
		t.Errorf("a paired device read the settings path: %q", device.Error)
	}
	if !strings.Contains(device.Error, "[accounts]") {
		t.Errorf("the masked error = %q, want the accounts folder named", device.Error)
	}
	// The event log is read by the phone too, over the listener it is paired
	// with, and a failed turn leaves a record there.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		logged, err := d.daemon.events.ListAfter(testContext(t), 0)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(logged, func(event gateway.GatewayEvent) bool {
			return strings.Contains(string(event.Payload), "agent_reply_error")
		}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the failed turn left no record")
		}
	}
	phone := pairRemoteGenUIDevice(t, d.daemon, "Phone")
	server := remoteGenUIServer(t, d.daemon)
	request, err := http.NewRequestWithContext(testContext(t), http.MethodGet, server.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+phone.token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(raw), "agent_reply_error") {
		t.Fatalf("GET /events = %d %s, want the record of the failed turn", response.StatusCode, raw)
	}
	resolved, err := filepath.EvalSymlinks(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{d.dir, resolved} {
		quoted, err := json.Marshal(dir)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), strings.Trim(string(quoted), `"`)) {
			t.Errorf("a paired device read the settings path in the event log: %s", raw)
		}
	}
	// What has no account folder in it is left as it is.
	if got := d.daemon.maskAccountPath("the model provider refused the key"); got != "the model provider refused the key" {
		t.Errorf("maskAccountPath() = %q, want the text unchanged", got)
	}
}

func TestARemovalIsFinishedWhenTheCallerHangsUp(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Second")
	gone, hangUp := context.WithCancel(t.Context())
	hangUp()
	answer, err := d.daemon.handleAccountRemove(gone, []byte(`{"id":"`+account.ID+`","confirm":true,"deleteFolder":true}`))
	if err != nil {
		t.Fatalf("remove = %v, want the removal finished", err)
	}
	if result := answer.(client.AccountRemoveResult); !result.Removed || !result.FolderRemoved || result.FolderError != "" {
		t.Fatalf("result = %+v, want the account and its folder gone", result)
	}
}

// TestALinkInThePlaceOfAnAccountFolderIsNotUsed covers a folder that was swapped
// for a link: neither a sign-in nor a conversation follows it, and the folder it
// points at keeps its mode.
func TestALinkInThePlaceOfAnAccountFolderIsNotUsed(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	store := d.daemon.accounts
	account, err := store.add("tester", "Work")
	if err != nil {
		t.Fatal(err)
	}
	folder := store.folder(account.ID)
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.Chmod(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, folder); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if _, err := store.ensureFolder(account.ID); err == nil {
		t.Error("a sign-in follows a link")
	}
	if _, err := d.daemon.accountEnv("tester", account.ID); err == nil {
		t.Error("a conversation follows a link")
	}
	after, err := os.Stat(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode() != before.Mode() {
		t.Errorf("the mode of the folder behind the link = %v, want %v", after.Mode(), before.Mode())
	}
}

// TestALinkInThePlaceOfAFolderBelowAnAccountIsNotUsed is the same for a second
// folder an agent keeps below its settings folder.
func TestALinkInThePlaceOfAFolderBelowAnAccountIsNotUsed(t *testing.T) {
	d := startAgentDaemon(t)
	d.daemon.accounts.setIsolation("tester", agentAccountIsolation{
		ConfigEnv: testAccountConfigEnv,
		ExtraDirs: []accountDirEnv{{Env: "HONEYCOMB_TEST_AGENT_EXTRA_DIR", Folder: "extra"}},
	})
	account, err := d.daemon.accounts.add("tester", "Work")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.Chmod(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(d.daemon.accounts.folder(account.ID), "extra")); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if _, err := d.daemon.accountEnv("tester", account.ID); err == nil {
		t.Error("a conversation follows a link")
	}
	if after, err := os.Stat(elsewhere); err != nil || after.Mode() != before.Mode() {
		t.Errorf("the folder behind the link = %v, %v, want the mode %v", after, err, before.Mode())
	}
}

// TestALinkedAccountsFolderIsRefused covers the folder above the accounts being
// a link: what it points at keeps its mode and its files.
func TestALinkedAccountsFolderIsRefused(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	root := d.daemon.accounts.dir
	elsewhere := t.TempDir()
	if err := os.Chmod(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	precious := filepath.Join(elsewhere, account.ID, "precious.txt")
	if err := os.MkdirAll(filepath.Dir(precious), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(precious, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, root); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if err := d.try(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true, "deleteFolder": true}, nil); err == nil {
		t.Error("an account below a link was removed with its folder")
	}
	if _, err := d.daemon.accountEnv("tester", account.ID); err == nil {
		t.Error("a conversation runs in an account below a link")
	}
	if _, err := openAgentAccounts(filepath.Dir(root), nil); err == nil {
		t.Error("the daemon starts with a linked accounts folder")
	}
	if _, err := os.Stat(precious); err != nil {
		t.Errorf("a file behind the link = %v", err)
	}
	if after, err := os.Stat(elsewhere); err != nil || after.Mode() != before.Mode() {
		t.Errorf("the folder behind the link = %v, %v, want the mode %v", after, err, before.Mode())
	}
}

// TestTheRealPathOfALinkedDataDirectoryIsMasked covers a data directory that is
// a link to another disk, which an agent names by its real path.
func TestTheRealPathOfALinkedDataDirectoryIsMasked(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{cfg: Config{DataDir: link}}
	for _, root := range []string{link, resolved} {
		got := d.maskAccountPath("open " + filepath.Join(root, accountsDirName, "acc-1", "auth.json") + ": denied")
		if strings.Contains(got, root) || !strings.HasPrefix(got, "open [accounts]") {
			t.Errorf("the masked text = %q", got)
		}
	}
}

func TestAnEmptyAccountListIsReportedNotReplaced(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, accountsFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openAgentAccounts(dir, nil); err == nil {
		t.Error("an emptied account list was taken for a first start")
	}
}

// TestASendAndARemovalTakeTurnsOnTheAccountOfAConversation proves a message
// takes a use of the account of its conversation before it looks at the
// settings folder: a removal waits for that use before the folder goes, and the
// message is refused once the account has left the list.
func TestASendAndARemovalTakeTurnsOnTheAccountOfAConversation(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "tester", account.ID)

	entered := make(chan string, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	previous := beforeAccountSendCheck
	beforeAccountSendCheck = func(accountID string) {
		entered <- accountID
		<-release
	}
	t.Cleanup(func() {
		unblock()
		beforeAccountSendCheck = previous
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		_, err := d.client.Call(ctx, client.MethodSessionSend, map[string]string{
			"sessionId": session.ID, "text": "hello",
		})
		sent <- err
	}()
	select {
	case id := <-entered:
		if id != account.ID {
			t.Fatalf("the send held the account %q, want %q", id, account.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a send never took a use of the account of its conversation")
	}

	removed := make(chan client.AccountRemoveResult, 1)
	removeErr := make(chan error, 1)
	go func() {
		raw, err := d.client.Call(ctx, client.MethodAccountRemove, map[string]any{
			"id": account.ID, "confirm": true, "deleteFolder": true,
		})
		if err != nil {
			removeErr <- err
			return
		}
		var result client.AccountRemoveResult
		if err := json.Unmarshal(raw, &result); err != nil {
			removeErr <- err
			return
		}
		removed <- result
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok := d.daemon.accounts.find(account.ID); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the account never left the list")
		}
		time.Sleep(time.Millisecond)
	}
	// The removal holds at the use the send took: the folder stays while the
	// send is still looking at it.
	select {
	case result := <-removed:
		t.Fatalf("the removal finished while a send still used the account: %+v", result)
	case err := <-removeErr:
		t.Fatalf("the removal failed while a send still used the account: %v", err)
	default:
	}
	if info, err := os.Stat(d.accountFolder(account.ID)); err != nil || !info.IsDir() {
		t.Fatalf("the settings folder went while a send still used it: %v, %v", info, err)
	}
	unblock()

	select {
	case err := <-sent:
		var rpcErr *client.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != codeRefused {
			t.Errorf("the send of an account being removed error = %v, want refused", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the send never finished")
	}
	select {
	case err := <-removeErr:
		t.Fatalf("the removal error = %v", err)
	case result := <-removed:
		if !result.Removed || !result.FolderRemoved {
			t.Fatalf("the removal = %+v, want the account and its folder gone", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the removal never finished")
	}
	if _, err := os.Stat(d.accountFolder(account.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the settings folder is still there: %v", err)
	}
}
