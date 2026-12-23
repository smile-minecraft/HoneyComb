package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// accountStub answers the account methods of the daemon in front of a real
// honeycombd: projects, sessions and messages stay the daemon's own, while
// the accounts, their sign-ins and the options of their agents are the test's.
type accountStub struct {
	mu          sync.Mutex
	agents      []daemonlink.AccountAgent
	nextID      int
	addCalls    []daemonlink.AccountAdd
	renameCalls []daemonlink.AccountRename
	removeCalls []daemonlink.AccountRemove
	loginCalls  []string
	ptyStarts   []map[string]any
	questions   []daemonlink.AgentOptionsParams
	created     []accountStubSession
	listCalls   int

	offers            func(daemonlink.AgentOptionsParams) []daemonlink.AgentOption
	holdOptions       func(daemonlink.AgentOptionsParams) (<-chan struct{}, bool)
	holdAdd           func(daemonlink.AccountAdd) (<-chan struct{}, bool)
	holdRename        func(daemonlink.AccountRename) (<-chan struct{}, bool)
	refuseAdd         string
	refuseRename      string
	removeFolderError string
}

// accountStubSession is a session the window created, as the stub reports it.
type accountStubSession struct {
	ID      string
	Title   string
	Agent   string
	Account string
	Options map[string]string
}

// accountStubAgents is what the stub reports: one agent that keeps two
// sign-ins apart and one that only has its default sign-in.
func accountStubAgents(accounts ...daemonlink.Account) []daemonlink.AccountAgent {
	if accounts == nil {
		accounts = []daemonlink.Account{}
	}
	return []daemonlink.AccountAgent{
		{
			ID:             "claude",
			DisplayName:    "Claude Code",
			Supported:      true,
			ConfigEnv:      "CLAUDE_CONFIG_DIR",
			LoginHint:      "Sign in through the browser window the agent opens, then close the terminal.",
			Docs:           "https://code.claude.com/docs/en/env-vars",
			DefaultAccount: daemonlink.Account{Agent: "claude", Name: defaultAccountFallback},
			Accounts:       accounts,
		},
		{
			ID:             "codex",
			DisplayName:    "Codex",
			Supported:      false,
			Reason:         "Codex keeps one sign-in on this computer.",
			DefaultAccount: daemonlink.Account{Agent: "codex", Name: defaultAccountFallback},
			Accounts:       []daemonlink.Account{},
		},
	}
}

// addAccountToList makes the stub report one more added account of an agent.
func (s *accountStub) addAccountToList(agent, name string) daemonlink.Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	account := daemonlink.Account{ID: "acc-" + string(rune('0'+s.nextID)), Agent: agent, Name: name, CreatedAt: fixedNow()}
	for i := range s.agents {
		if s.agents[i].ID == agent {
			s.agents[i].Accounts = append(s.agents[i].Accounts, account)
		}
	}
	return account
}

// dropAccountFromList makes the stub report an account as gone without a
// window asking for it, as another window removing it would.
func (s *accountStub) dropAccountFromList(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.agents {
		kept := s.agents[i].Accounts[:0]
		for _, account := range s.agents[i].Accounts {
			if account.ID != id {
				kept = append(kept, account)
			}
		}
		s.agents[i].Accounts = kept
	}
}

type accountStubCalls struct {
	adds      []daemonlink.AccountAdd
	renames   []daemonlink.AccountRename
	removes   []daemonlink.AccountRemove
	logins    []string
	ptys      []map[string]any
	questions []daemonlink.AgentOptionsParams
	listCalls int
}

func (s *accountStub) calls() accountStubCalls {
	s.mu.Lock()
	defer s.mu.Unlock()
	return accountStubCalls{
		adds: slices.Clone(s.addCalls), renames: slices.Clone(s.renameCalls), removes: slices.Clone(s.removeCalls),
		logins: slices.Clone(s.loginCalls), ptys: slices.Clone(s.ptyStarts), questions: slices.Clone(s.questions),
		listCalls: s.listCalls,
	}
}

func (s *accountStub) createdSessions() []accountStubSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.created)
}

func (s *accountStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			proxy.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &request)
		switch request.Method {
		case daemonlink.MethodACPList:
			writeResult(w, []daemonlink.ACPAgent{{ID: "claude", DisplayName: "Claude Code", Installed: true}})
			return
		case daemonlink.MethodAccountList:
			s.mu.Lock()
			s.listCalls++
			agents := slices.Clone(s.agents)
			s.mu.Unlock()
			writeResult(w, daemonlink.AccountList{Agents: agents})
			return
		case daemonlink.MethodAccountAdd:
			var add daemonlink.AccountAdd
			_ = json.Unmarshal(request.Params, &add)
			s.mu.Lock()
			s.addCalls = append(s.addCalls, add)
			hold, refusal := s.holdAdd, s.refuseAdd
			s.mu.Unlock()
			if hold != nil {
				if release, held := hold(add); held {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			if refusal != "" {
				writeRefusal(w, &daemonlink.RPCError{Code: -32602, Message: refusal})
				return
			}
			writeResult(w, s.addAccountToList(add.Agent, strings.TrimSpace(add.Name)))
			return
		case daemonlink.MethodAccountRename:
			var rename daemonlink.AccountRename
			_ = json.Unmarshal(request.Params, &rename)
			s.mu.Lock()
			s.renameCalls = append(s.renameCalls, rename)
			hold, refusal := s.holdRename, s.refuseRename
			s.mu.Unlock()
			if hold != nil {
				if release, held := hold(rename); held {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			if refusal != "" {
				writeRefusal(w, &daemonlink.RPCError{Code: -32602, Message: refusal})
				return
			}
			var updated daemonlink.Account
			s.mu.Lock()
			for i := range s.agents {
				for j := range s.agents[i].Accounts {
					if s.agents[i].Accounts[j].ID == rename.ID {
						s.agents[i].Accounts[j].Name = strings.TrimSpace(rename.Name)
						updated = s.agents[i].Accounts[j]
					}
				}
			}
			s.mu.Unlock()
			writeResult(w, updated)
			return
		case daemonlink.MethodAccountRemove:
			var remove daemonlink.AccountRemove
			_ = json.Unmarshal(request.Params, &remove)
			s.mu.Lock()
			s.removeCalls = append(s.removeCalls, remove)
			folderError := s.removeFolderError
			created := slices.Clone(s.created)
			folder := "/accounts/" + remove.ID
			var sessions []daemonlink.AccountSession
			for _, session := range created {
				if session.Account == remove.ID {
					sessions = append(sessions, daemonlink.AccountSession{ID: session.ID, Title: session.Title, Running: true})
				}
			}
			result := daemonlink.AccountRemoveResult{ID: remove.ID, Folder: folder}
			if !remove.Confirm {
				result.Sessions = sessions
				s.mu.Unlock()
				writeResult(w, result)
				return
			}
			for i := range s.agents {
				kept := s.agents[i].Accounts[:0]
				for _, account := range s.agents[i].Accounts {
					if account.ID != remove.ID {
						kept = append(kept, account)
					}
				}
				s.agents[i].Accounts = kept
			}
			s.mu.Unlock()
			result.Removed = true
			if remove.DeleteFolder {
				if folderError != "" {
					result.FolderError = folderError
				} else {
					result.FolderRemoved = true
				}
			}
			writeResult(w, result)
			return
		case daemonlink.MethodAccountLogin:
			var params struct {
				AccountID string `json:"accountId"`
			}
			_ = json.Unmarshal(request.Params, &params)
			s.mu.Lock()
			s.loginCalls = append(s.loginCalls, params.AccountID)
			var login daemonlink.AccountLogin
			for _, entry := range s.agents {
				for _, account := range entry.Accounts {
					if account.ID == params.AccountID {
						login = daemonlink.AccountLogin{
							AccountID: account.ID, AccountName: account.Name, Agent: entry.ID,
							Command: "claude", Folder: "/accounts/" + account.ID,
							Hint: "Sign in through the browser window that opens, then close the terminal.",
						}
					}
				}
			}
			s.mu.Unlock()
			if login.AccountID == "" {
				writeRefusal(w, &daemonlink.RPCError{Code: -32602, Message: "no such account"})
				return
			}
			writeResult(w, login)
			return
		case daemonlink.MethodPTYStart:
			var params map[string]any
			_ = json.Unmarshal(request.Params, &params)
			s.mu.Lock()
			s.ptyStarts = append(s.ptyStarts, params)
			s.mu.Unlock()
			// A pseudo-terminal starts a process the sandbox may refuse to
			// start: the stub says so after noting what the window asked for.
			writeRefusal(w, &daemonlink.RPCError{Code: -32000, Message: "pty unavailable in the test"})
			return
		case daemonlink.MethodAgentOptions:
			var params daemonlink.AgentOptionsParams
			_ = json.Unmarshal(request.Params, &params)
			s.mu.Lock()
			s.questions = append(s.questions, params)
			hold, offers := s.holdOptions, s.offers
			s.mu.Unlock()
			if hold != nil {
				if release, held := hold(params); held {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			var out []daemonlink.AgentOption
			if offers != nil {
				out = offers(params)
			}
			if out == nil {
				out = []daemonlink.AgentOption{}
			}
			writeResult(w, out)
			return
		case daemonlink.MethodSessionCreate:
			params := map[string]any{}
			_ = json.Unmarshal(request.Params, &params)
			record := accountStubSession{
				Title:   stringField(params, "title"),
				Agent:   stringField(params, "agent"),
				Account: stringField(params, "account"),
				Options: optionsField(params),
			}
			// The daemon runs without agents, so the choice is noted and goes no
			// further than the stub.
			delete(params, "agent")
			delete(params, "account")
			delete(params, "options")
			forward, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": request.Method, "params": params})
			recorder := forwardTo(r, proxy, forward)
			record.ID = sessionIDField(recorder.Body.Bytes())
			s.mu.Lock()
			s.created = append(s.created, record)
			s.mu.Unlock()
			copyResponse(w, recorder)
			return
		case daemonlink.MethodSessionList:
			recorder := forwardTo(r, proxy, body)
			s.reportSessions(recorder)
			copyResponse(w, recorder)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("stub listens on %v", server.Listener.Addr())
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: address.IP.String(), Port: address.Port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// reportSessions adds the agent, account and picks of the sessions the
// window made, as the daemon reports what session.create stored.
func (s *accountStub) reportSessions(recorder *httptest.ResponseRecorder) {
	var answer struct {
		Result []map[string]any `json:"result"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || answer.Result == nil {
		return
	}
	s.mu.Lock()
	created := slices.Clone(s.created)
	s.mu.Unlock()
	for _, session := range answer.Result {
		id := stringField(session, "id")
		for _, record := range created {
			if id == "" || record.ID != id {
				continue
			}
			session["agent"] = record.Agent
			if record.Account != "" {
				session["account"] = record.Account
			}
			if len(record.Options) > 0 {
				session["options"] = maps.Clone(record.Options)
			}
		}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": answer.Result})
	if err != nil {
		return
	}
	recorder.Body.Reset()
	_, _ = recorder.Body.Write(body)
}

// openAccountWindow mounts a live window in front of a seeded daemon with
// the account stub answering for it.
func openAccountWindow(t *testing.T, stub *accountStub) (*Model, *ui.Tester, *daemonlink.Link, daemonlink.Project) {
	t.Helper()
	daemon, _, project, _, _ := startSeededDaemon(t, false)
	link := stub.front(t, daemon.Socket)
	model, tt := openLiveWindow(t, Options{Link: link})
	return model, tt, link, project
}

// openAccountsSettings opens the Agents page of the settings panel, where the
// accounts of the coding agents live.
func openAccountsSettings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the "+settingsPageLabel(t, settingsTabAgents)+" settings page")
}

// pressAccount scrolls the settings page to an element of the accounts
// section and clicks it.
func pressAccount(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	reveal(t, tt, "Settings body", name)
	press(t, tt, name)
}

// typeAccount scrolls to a field of the accounts section and types into it.
func typeAccount(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	reveal(t, tt, "Settings body", field)
	if err := tt.Focus(field); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", field, err, tt.Texts())
	}
	tt.Type(text)
	tt.Frame()
}

// TestAccountsSectionListsEveryAgentAndItsAccounts checks the settings page
// shows the default account and added accounts of a supported agent, the
// reason for one that is not, and no way to add an account for it.
func TestAccountsSectionListsEveryAgentAndItsAccounts(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	_, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)
	reveal(t, tt, "Settings body", "Add an account for Claude Code")

	for _, want := range []string{"Agent accounts", "Claude Code", "Default sign-in", "Work", "Rename", "Sign in", "Remove", "Codex", "Codex keeps one sign-in on this computer."} {
		if !tt.HasText(want) {
			t.Errorf("the accounts section is missing %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Add an account for Codex") {
		t.Error("an unsupported agent offers to add an account")
	}
}

// TestAddingAnAccountChecksTheNameAndKeepsWhatWasTyped checks an empty,
// repeated and too long name are refused with their own message and nothing
// is sent, and that a name the daemon refuses keeps the typed text.
func TestAddingAnAccountChecksTheNameAndKeepsWhatWasTyped(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Add an account for Claude Code")
	reveal(t, tt, "Settings body", "Enter a name for the account.")
	if len(stub.calls().adds) != 0 {
		t.Fatalf("add calls = %+v, want none for an empty name", stub.calls().adds)
	}

	typeAccount(t, tt, "New account name for Claude Code", "work")
	pressAccount(t, tt, "Add an account for Claude Code")
	reveal(t, tt, "Settings body", `This agent already has an account called "work".`)
	if len(stub.calls().adds) != 0 {
		t.Fatalf("add calls = %+v, want none for a repeated name", stub.calls().adds)
	}
	if got := model.addDraft("claude").name.Peek(); got != "work" {
		t.Errorf("typed name = %q, want it kept after the refusal", got)
	}

	long := strings.Repeat("a", maxAccountNameBytes+1)
	typeAccount(t, tt, "New account name for Claude Code", long)
	pressAccount(t, tt, "Add an account for Claude Code")
	reveal(t, tt, "Settings body", "An account name can be at most 64 bytes long.")
	if len(stub.calls().adds) != 0 {
		t.Fatalf("add calls = %+v, want none for a name that is too long", stub.calls().adds)
	}

	model.addDraft("claude").name.Set("Refused")
	stub.mu.Lock()
	stub.refuseAdd = "the daemon refused the name"
	stub.mu.Unlock()
	pressAccount(t, tt, "Add an account for Claude Code")
	reveal(t, tt, "Settings body", "Could not add the account: the daemon refused the name")
	if got := model.addDraft("claude").name.Peek(); got != "Refused" {
		t.Errorf("typed name = %q, want it kept when the daemon refuses", got)
	}
}

// TestAddingAnAccountWaitsForTheDaemonOnceAndLeavesNewText checks a second
// press while the first add is out sends nothing, an answer that lands after
// more was typed leaves the new text alone, and the added account shows.
func TestAddingAnAccountWaitsForTheDaemonOnceAndLeavesNewText(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents()}
	release := make(chan struct{})
	arrived := make(chan struct{}, 4)
	stub.holdAdd = func(daemonlink.AccountAdd) (<-chan struct{}, bool) {
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	typeAccount(t, tt, "New account name for Claude Code", "Work")
	pressAccount(t, tt, "Add an account for Claude Code")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the add never reached the daemon")
	}
	pressAccount(t, tt, "Add an account for Claude Code")
	if got := len(stub.calls().adds); got != 1 {
		t.Fatalf("add calls = %d, want one while the first is out", got)
	}
	// The person starts typing the name of the next account meanwhile.
	typeAccount(t, tt, "New account name for Claude Code", "Later")
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.accounts.list.Agents[0].Accounts) == 1
	}, "the added account is listed")
	if got := model.accounts.list.Agents[0].Accounts[0].Name; got != "Work" {
		t.Errorf("added account = %q, want Work", got)
	}
	if got := model.addDraft("claude").name.Peek(); got != "WorkLater" {
		t.Errorf("name field = %q, want the text typed while the answer was out", got)
	}
}

// TestRenamingOneAccountLeavesAnotherAlone checks a slow rename of one
// account lands on it alone while the name of another account is being
// typed, and a refused rename keeps its text and says why.
func TestRenamingOneAccountLeavesAnotherAlone(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	)}
	release := make(chan struct{})
	arrived := make(chan struct{}, 4)
	stub.holdRename = func(daemonlink.AccountRename) (<-chan struct{}, bool) {
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Rename Work")
	typeAccount(t, tt, "New name for Work", " 2")
	pressAccount(t, tt, "Save the name of Work")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the rename never reached the daemon")
	}
	// Another account's name is opened and typed while the first is out.
	pressAccount(t, tt, "Rename Home")
	typeAccount(t, tt, "New name for Home", " sweet")
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.accountNameByID("acc-1") == "Work 2"
	}, "the renamed account shows its new name")
	if got := model.accountNameByID("acc-2"); got != "Home" {
		t.Errorf("account acc-2 name = %q, want Home while its field is edited", got)
	}
	if got := model.renameDraft("acc-2").name.Peek(); got != "Home sweet" {
		t.Errorf("second field = %q, want the text typed while the first answer was out", got)
	}
	if _, ok := model.accounts.rename["acc-1"]; ok {
		t.Error("the first name field is still open after its rename landed")
	}

	stub.mu.Lock()
	stub.refuseRename = "the daemon refused the name"
	stub.mu.Unlock()
	pressAccount(t, tt, "Save the name of Home")
	waitUntil(t, tt, 5*time.Second, func() bool {
		draft := model.accounts.rename["acc-2"]
		return draft != nil && strings.Contains(draft.err, "the daemon refused the name")
	}, "the refused rename says why")
	if got := model.renameDraft("acc-2").name.Peek(); got != "Home sweet" {
		t.Errorf("name field = %q, want it kept when the daemon refuses", got)
	}
}

// accountNameByID is the name of one account in the list the window read.
func (m *Model) accountNameByID(id string) string {
	for _, entry := range m.accounts.list.Agents {
		for _, account := range entry.Accounts {
			if account.ID == id {
				return account.Name
			}
		}
	}
	return ""
}

// TestRemovingAnAccountIsTwoStepsAndKeepsTheFolderByDefault checks the first
// call only asks about the account, the answer lists its conversations with
// the running one marked and its folder, and the confirmation removes it
// with the folder kept unless the person chose to delete it.
func TestRemovingAnAccountIsTwoStepsAndKeepsTheFolderByDefault(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	)}
	stub.created = []accountStubSession{{ID: "s-1", Title: "Fix the roses", Agent: "claude", Account: "acc-1"}}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Remove Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		calls := stub.calls().removes
		return len(calls) == 1 && calls[0] == daemonlink.AccountRemove{ID: "acc-1"}
	}, "the first remove call asks about the account without confirming")
	reveal(t, tt, "Settings body", "Fix the roses")
	for _, want := range []string{"Fix the roses", "Running", "Its settings folder is /accounts/acc-1", "The settings folder stays where it is."} {
		if !tt.HasText(want) {
			t.Errorf("the removal view is missing %q: %q", want, tt.Texts())
		}
	}
	if len(model.accounts.list.Agents[0].Accounts) != 2 {
		t.Fatal("asking about the account removed it")
	}

	pressAccount(t, tt, "Confirm removing Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		calls := stub.calls().removes
		return len(calls) == 2 && calls[1] == daemonlink.AccountRemove{ID: "acc-1", Confirm: true}
	}, "the confirmation removes the account and keeps its folder")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-1") == "" }, "the account is gone from the window")
	reveal(t, tt, "Settings body", "Removed the account \"Work\". Its settings folder stays at /accounts/acc-1.")

	pressAccount(t, tt, "Remove Home")
	waitUntil(t, tt, 5*time.Second, func() bool {
		calls := stub.calls().removes
		return len(calls) == 3 && calls[2] == daemonlink.AccountRemove{ID: "acc-2"}
	}, "the first remove call asks about Home")
	pressAccount(t, tt, "Delete the settings folder of Home too")
	reveal(t, tt, "Settings body", "The settings folder is deleted with the account.")
	pressAccount(t, tt, "Confirm removing Home")
	waitUntil(t, tt, 5*time.Second, func() bool {
		calls := stub.calls().removes
		return len(calls) == 4 && calls[3] == daemonlink.AccountRemove{ID: "acc-2", Confirm: true, DeleteFolder: true}
	}, "the confirmation deletes the folder when that was chosen")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-2") == "" }, "Home is gone from the window")
	reveal(t, tt, "Settings body", "Removed the account \"Home\" and deleted its settings folder.")
}

// TestRemovingAnAccountShowsAFolderThatCouldNotBeDeleted checks an error
// deleting the folder is shown while the account is removed either way.
func TestRemovingAnAccountShowsAFolderThatCouldNotBeDeleted(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	stub.removeFolderError = "the folder holds files another program opened"
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Remove Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.calls().removes) == 1 }, "the first remove call is out")
	reveal(t, tt, "Settings body", "Delete the settings folder of Work too")
	pressAccount(t, tt, "Delete the settings folder of Work too")
	pressAccount(t, tt, "Confirm removing Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-1") == "" }, "the account is removed")
	reveal(t, tt, "Settings body", `Removed the account "Work". Its settings folder could not be deleted: the folder holds files another program opened`)
}

// TestSigningInOpensATerminalOfItsOwnThatAsksForTheAccount checks the sign-in
// asks account.login first, then opens a terminal in the deck's panel that
// shows the hint and the account name, asks pty.start with the account id
// alone, and leaves the terminal the person uses open.
func TestSigningInOpensATerminalOfItsOwnThatAsksForTheAccount(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	before := model.Terminal()
	pressAccount(t, tt, "Sign in to Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.signIn != nil }, "the sign-in terminal is open")
	if got := stub.calls().logins; !slices.Equal(got, []string{"acc-1"}) {
		t.Fatalf("account.login calls = %v, want the account", got)
	}
	signIn := model.signIn
	if signIn.term == before {
		t.Error("the sign-in reused the terminal the person uses")
	}
	if !strings.Contains(signIn.title(), "Work") {
		t.Errorf("sign-in title = %q, want the account name", signIn.title())
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Sign in through the browser window that opens, then close the terminal.")
	}, "the sign-in hint shows")
	if !tt.HasText("Close sign-in") {
		t.Errorf("the sign-in terminal has no close button: %q", tt.Texts())
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.calls().ptys) == 1 }, "pty.start is asked for the sign-in")
	started := stub.calls().ptys[0]
	if got := stringField(started, "accountId"); got != "acc-1" {
		t.Errorf("pty.start accountId = %v, want acc-1", started["accountId"])
	}
	for _, absent := range []string{"sessionId", "dir", "command", "env"} {
		if _, ok := started[absent]; ok {
			t.Errorf("pty.start carried %q with an accountId: %v", absent, started)
		}
	}
	if got := model.Terminal(); got != before {
		t.Error("the terminal the person uses was replaced")
	}
	if status, _ := before.Status(); status == termUnavailable {
		t.Error("the terminal the person uses was closed")
	}

	click(t, tt, "Close sign-in")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.signIn == nil }, "the sign-in terminal is closed")
	waitUntil(t, tt, 5*time.Second, func() bool { return !tt.HasText("Close sign-in") && tt.HasText("Restart") }, "the panel shows the usual terminal again")
	if got := model.Terminal(); got != before {
		t.Error("the panel lost the terminal the person uses")
	}
}

// TestNewConversationOffersNoAccountChoiceWithoutAddedAccounts checks an
// agent that supports accounts but has none added offers no choice, and the
// session it makes names no account.
func TestNewConversationOffersNoAccountChoiceWithoutAddedAccounts(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents()}
	_, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.calls().questions) > 0 }, "the options of the agent are asked for")
	if tt.HasText("Account: Default sign-in") {
		t.Errorf("the account picker shows for an agent with no added account: %q", tt.Texts())
	}
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	if got := stub.createdSessions()[0]; got.Account != "" || got.Agent != "claude" {
		t.Errorf("created = %+v, want the default account of claude", got)
	}
}

// TestCreatingAConversationInAnAddedAccount checks a new conversation of an
// agent with added accounts offers the account picker with the default
// account first, the session is created with the picked account, shows its
// name, asks the options for that account, and says so once the account is
// removed.
func TestCreatingAConversationInAnAddedAccount(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, link, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Default sign-in") }, "the account picker offers the default account")
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Work") }, "the picked account shows")

	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	created := stub.createdSessions()[0]
	if created.Account != "acc-1" || created.Agent != "claude" {
		t.Errorf("created = %+v, want it created in account acc-1", created)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		session, ok := model.selectedSession()
		if !ok || session.ID != created.ID {
			return false
		}
		for _, record := range model.Snapshot().Sessions {
			if record.ID == created.ID && record.Account == "acc-1" {
				return true
			}
		}
		return false
	}, "the new conversation shows the account it runs in")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Work") }, "the account name shows with the conversation")
	waitUntil(t, tt, 5*time.Second, func() bool {
		for _, ask := range stub.calls().questions {
			if ask.Agent == "claude" && ask.Account == "acc-1" {
				return true
			}
		}
		return false
	}, "agent.options asks with the account of the conversation")

	// The account is removed in another window: the window says so.
	stub.dropAccountFromList("acc-1")
	snap, err := link.Load(context.Background())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventAccountChanged}}, snap)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.sessionAccountRemoved() }, "the conversation says its account was removed")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("The account this conversation runs in was removed")
	}, "the removed account is explained in the composer")
}

// modelOption is the one model option the stub reports for an account.
func modelOption(current, value, name string) []daemonlink.AgentOption {
	return []daemonlink.AgentOption{{
		ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: current,
		Choices: []daemonlink.AgentOptionChoice{{Value: value, Name: name}},
	}}
}

// offersPerAccount gives each account its own model, so a leak between them
// shows.
func offersPerAccount(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
	switch params.Account {
	case "":
		return modelOption("sonnet", "sonnet", "Claude Sonnet 4.5")
	case "acc-1":
		return modelOption("gpt", "gpt", "GPT 5")
	default:
		return modelOption("opus", "opus", "Claude Opus 4.1")
	}
}

// pickNewAccount opens the account picker of a new conversation and picks one.
func pickNewAccount(t *testing.T, tt *ui.Tester, button, name string) {
	t.Helper()
	click(t, tt, button)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText(name) }, "the account "+name+" shows in the picker")
	click(t, tt, name)
}

// TestAgentOptionsAreKeptApartPerAccount checks each account of an agent is
// asked for its own options, and what one account offers never shows while
// another is picked.
func TestAgentOptionsAreKeptApartPerAccount(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	), offers: offersPerAccount}
	_, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Sonnet 4.5") }, "the options of the default account show")
	waitUntil(t, tt, 5*time.Second, func() bool {
		questions := stub.calls().questions
		return len(questions) > 0 && questions[0].Account == ""
	}, "the default account is asked for its options")

	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: GPT 5") }, "the options of Work show")
	if tt.HasText("Claude Sonnet 4.5") {
		t.Errorf("the model of the default account shows while Work is picked: %q", tt.Texts())
	}
	askedWork := false
	for _, ask := range stub.calls().questions {
		if ask.Account == "acc-1" {
			askedWork = true
		}
	}
	if !askedWork {
		t.Error("Work was never asked for its own options")
	}

	pickNewAccount(t, tt, "Account: Work", "Home")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the options of Home show")
	if tt.HasText("GPT 5") {
		t.Errorf("the model of Work shows while Home is picked: %q", tt.Texts())
	}

	pickNewAccount(t, tt, "Account: Home", "Default sign-in")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Sonnet 4.5") }, "the options of the default account show again")
	if tt.HasText("Claude Opus 4.1") {
		t.Errorf("the model of Home shows while the default account is picked: %q", tt.Texts())
	}
}

// TestASlowAnswerOfAnotherAccountDoesNotShow checks the answer to a question
// about the default account that lands after another account was picked does
// not put its model on screen.
func TestASlowAnswerOfAnotherAccountDoesNotShow(t *testing.T) {
	stub := &accountStub{
		agents: accountStubAgents(
			daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		),
		offers: offersPerAccount,
	}
	release := make(chan struct{})
	arrived := make(chan struct{}, 2)
	stub.holdOptions = func(params daemonlink.AgentOptionsParams) (<-chan struct{}, bool) {
		if params.Account != "" {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	_, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the question about the default account never reached the daemon")
	}
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: GPT 5") }, "the options of Work show")
	close(release)
	// Let the held answer land and the window paint it if it were shown.
	time.Sleep(150 * time.Millisecond)
	for i := 0; i < 5; i++ {
		tt.Frame()
		if tt.HasText("Claude Sonnet 4.5") {
			t.Fatalf("the late answer of the default account covered Work's options: %q", tt.Texts())
		}
	}
	if !tt.HasText("Model: GPT 5") {
		t.Errorf("the options of Work are no longer shown: %q", tt.Texts())
	}
}

// TestAccountsAreRereadAfterTheDaemonComesBack checks the accounts show again
// from a fresh snapshot once the window rereads everything after a reconnect,
// and when the daemon publishes account.changed.
func TestAccountsAreRereadAfterTheDaemonComesBack(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents()}
	model, tt, link, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)
	reveal(t, tt, "Settings body", "Add an account for Claude Code")

	stub.addAccountToList("claude", "Work")
	snap, err := link.Load(context.Background())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	model.applyEvents([]daemonlink.Event{{Type: protocol.EventLogTruncatedType}}, snap)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-1") == "Work" }, "the account added while the window reconnected is reread")
	reveal(t, tt, "Settings body", "Rename Work")

	stub.addAccountToList("claude", "Home")
	snap, err = link.Load(context.Background())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventAccountChanged}}, snap)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-2") == "Home" }, "account.changed rereads the accounts")
	reveal(t, tt, "Settings body", "Rename Home")
}
