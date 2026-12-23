package main

// Accounts of the coding agents. One agent, one program, many sign-ins: an
// account is a name for a settings folder of the agent, and the agent is pointed
// at that folder with the variable its own documentation names. HoneyComb keeps
// the folders and nothing else: it never reads, stores or logs a credential, and
// a person signs an account in by running the agent's own sign-in in a terminal.
//
// Only an agent whose own documentation or source names such a variable offers
// accounts. A custom agent never does: its command is the user's own, so nothing
// is known about the folders it keeps.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Folders, files and limits of the accounts.
const (
	// accountsDirName holds one settings folder per added account.
	accountsDirName = "accounts"
	// accountsFileName holds the added accounts themselves.
	accountsFileName = "accounts.json"
	// accountDirMode keeps a settings folder to its owner: everything the agent
	// stores in it belongs to one person on this computer.
	accountDirMode = 0o700
	// maxAccountNameBytes bounds the name a person gives an account.
	maxAccountNameBytes = 64
	// accountIDPrefix marks an identifier this daemon minted.
	accountIDPrefix = "acc-"
)

// eventAccountChanged is published when an account is added, renamed or removed.
const eventAccountChanged = "account.changed"

// defaultAccountName is what a shell shows for the implicit account of an agent:
// the sign-in this computer already has.
const defaultAccountName = "Default sign-in"

// errAccountNotFound reports an account id the store does not hold.
var errAccountNotFound = errors.New("honeycombd: account not found")

// agentAccountIsolation is how one coding agent keeps two of its sign-ins apart:
// the variable that points it at its settings folder, and the command that signs
// an account in. Both belong to the agent, and both are verified against its
// documentation or its source.
type agentAccountIsolation struct {
	// ConfigEnv is the documented variable that moves the settings folder of the
	// agent, including everything that folder holds.
	ConfigEnv string
	// LoginCommand and LoginArgs start the sign-in of one account.
	LoginCommand string
	LoginArgs    []string
	// LoginHint tells the person what to do inside the program.
	LoginHint string
	// Source is where the variable and the command are documented.
	Source string
}

// verifiedAccountIsolations are the agents HoneyComb can run twice, and the
// reason each of them can: the agent itself reads the variable, and the sign-in
// it starts with lives inside the folder that variable names. accountRefusal
// says why the other agents offer no accounts.
var verifiedAccountIsolations = map[string]agentAccountIsolation{
	// Claude Code documents CLAUDE_CONFIG_DIR for this exact use: "useful for
	// running multiple accounts side by side", with the settings, the session
	// history and the plugins under it. Its credential page says the macOS
	// Keychain entry is keyed to that directory too, so two folders are two
	// sign-ins on every platform. The ACP connector HoneyComb starts
	// (claude-agent-acp) reads the same variable for its own settings.
	"claude": {
		ConfigEnv:    "CLAUDE_CONFIG_DIR",
		LoginCommand: "claude",
		LoginHint:    "Run /login, sign in to this account, and close the terminal.",
		Source:       "https://code.claude.com/docs/en/env-vars",
	},
	// Codex documents CODEX_HOME as its whole home: auth.json, the installation
	// id and the configuration live in it, and the folder has to exist. The ACP
	// connector HoneyComb starts (codex-acp) runs codex with the environment it
	// inherited, so the variable reaches the agent itself.
	"codex": {
		ConfigEnv:    "CODEX_HOME",
		LoginCommand: "codex",
		LoginArgs:    []string{"login"},
		LoginHint:    "Sign in to this account in the browser codex opens, then close the terminal.",
		Source:       "https://github.com/openai/codex/blob/main/codex-rs/utils/home-dir/src/lib.rs",
	},
	// Pi reads PI_CODING_AGENT_DIR as its agent folder and keeps auth.json in it,
	// so two folders are two sign-ins. The ACP connector HoneyComb starts
	// (pi-acp) runs the pi command with the environment it inherited.
	"pi": {
		ConfigEnv:    "PI_CODING_AGENT_DIR",
		LoginCommand: "pi",
		LoginHint:    "Run /login, sign in to this account, and close the terminal.",
		Source:       "https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/config.ts",
	},
}

// accountRefusals say why an agent that was checked against its own sources
// offers no accounts.
var accountRefusals = map[string]string{
	"opencode": "OpenCode keeps its sign-in under the XDG data folder, and OPENCODE_CONFIG_DIR only moves its configuration: pointing XDG_DATA_HOME at one account would also move the data and the cache of every other program the agent runs, so OpenCode offers no accounts.",
}

// accountRefusal says why an agent offers no accounts.
func accountRefusal(agent, name string) string {
	if reason, ok := accountRefusals[agent]; ok {
		return reason
	}
	return fmt.Sprintf("%s has no documented setting that keeps two of its sign-ins apart, so it keeps the one sign-in this computer already has.", name)
}

// accountFile is the on-disk shape of accounts.json.
type accountFile struct {
	Accounts []client.Account `json:"accounts"`
}

// agentAccounts owns the added accounts and the settings folder of each. It is
// the only thing that mints an id and the only thing that names a folder, so a
// client can never point an agent at a path it chose.
type agentAccounts struct {
	mu    sync.Mutex
	path  string
	dir   string
	now   func() time.Time
	state accountFile
	// isolations is how each agent keeps two of its sign-ins apart. It starts as
	// the verified table; a test adds the agent of the test binary to it.
	isolations map[string]agentAccountIsolation
}

// openAgentAccounts reads accounts.json and makes the folder that holds the
// settings folders, so a missing folder is reported at boot and not on a send.
func openAgentAccounts(dataDir string, now func() time.Time) (*agentAccounts, error) {
	if now == nil {
		now = time.Now
	}
	dir := filepath.Join(dataDir, accountsDirName)
	if err := os.MkdirAll(dir, accountDirMode); err != nil {
		return nil, fmt.Errorf("honeycombd: create the accounts folder: %w", err)
	}
	// An existing folder keeps the mode it was made with, so ask for the intended
	// one instead of trusting it. A file system without permissions is no reason
	// not to start.
	_ = os.Chmod(dir, accountDirMode)
	store := &agentAccounts{
		path:       filepath.Join(dataDir, accountsFileName),
		dir:        dir,
		now:        now,
		isolations: make(map[string]agentAccountIsolation, len(verifiedAccountIsolations)),
	}
	for agent, isolation := range verifiedAccountIsolations {
		store.isolations[agent] = isolation
	}
	raw, err := os.ReadFile(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read accounts: %w", err)
	}
	if len(raw) == 0 {
		return store, nil
	}
	if err := json.Unmarshal(raw, &store.state); err != nil {
		return nil, fmt.Errorf("honeycombd: decode accounts %s: %w", store.path, err)
	}
	// An id this daemon did not mint could name a folder it did not make, so a
	// stored one is reported instead of used.
	for _, account := range store.state.Accounts {
		if !validAccountID(account.ID) {
			return nil, fmt.Errorf("honeycombd: accounts %s holds the account %q, which is not an id this daemon minted", store.path, account.ID)
		}
	}
	return store, nil
}

// validAccountID reports whether id is one this daemon minted: a prefix and hex
// only, so it can never name a folder of its own choosing.
func validAccountID(id string) bool {
	rest, ok := strings.CutPrefix(id, accountIDPrefix)
	if !ok || rest == "" || len(rest) > 64 {
		return false
	}
	for _, char := range rest {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// newAccountID mints a random identifier. It carries no user input.
func newAccountID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("honeycombd: mint an account id: %w", err)
	}
	return accountIDPrefix + hex.EncodeToString(raw), nil
}

// folder returns the settings folder of one account.
func (a *agentAccounts) folder(id string) string {
	return filepath.Join(a.dir, id)
}

// ensureFolder makes the settings folder of one account when it is missing. It
// is the only place that creates one, so an account whose folder was deleted
// gets it back when it is signed in again.
func (a *agentAccounts) ensureFolder(id string) (string, error) {
	if !validAccountID(id) {
		return "", fmt.Errorf("honeycombd: %q is not an account id", id)
	}
	folder := a.folder(id)
	if err := os.MkdirAll(folder, accountDirMode); err != nil {
		return "", fmt.Errorf("honeycombd: create the settings folder of an account: %w", err)
	}
	_ = os.Chmod(folder, accountDirMode)
	return folder, nil
}

// list returns the added accounts, oldest first.
func (a *agentAccounts) list() []client.Account {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]client.Account, len(a.state.Accounts))
	copy(out, a.state.Accounts)
	return out
}

// find returns one added account.
func (a *agentAccounts) find(id string) (client.Account, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.indexLocked(id)
	if index < 0 {
		return client.Account{}, false
	}
	return a.state.Accounts[index], true
}

// isolation returns how an agent keeps two of its sign-ins apart.
func (a *agentAccounts) isolation(agent string) (agentAccountIsolation, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	found, ok := a.isolations[agent]
	return found, ok
}

// setIsolation teaches the store about one more agent, which is how the agent of
// the test binary becomes an agent that can hold accounts.
func (a *agentAccounts) setIsolation(agent string, isolation agentAccountIsolation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.isolations == nil {
		a.isolations = map[string]agentAccountIsolation{}
	}
	a.isolations[agent] = isolation
}

// add stores one account after it made the settings folder of that account.
func (a *agentAccounts) add(agent, name string) (client.Account, error) {
	id, err := newAccountID()
	if err != nil {
		return client.Account{}, err
	}
	if _, err := a.ensureFolder(id); err != nil {
		return client.Account{}, err
	}
	account := client.Account{ID: id, Agent: agent, Name: name, CreatedAt: a.now().UTC()}
	a.mu.Lock()
	defer a.mu.Unlock()
	previous := a.state.Accounts
	a.state.Accounts = append(append([]client.Account{}, previous...), account)
	if err := a.persistLocked(); err != nil {
		a.state.Accounts = previous
		_ = os.RemoveAll(a.folder(id))
		return client.Account{}, err
	}
	return account, nil
}

// rename changes the name of one account.
func (a *agentAccounts) rename(id, name string) (client.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.indexLocked(id)
	if index < 0 {
		return client.Account{}, fmt.Errorf("%w: %s", errAccountNotFound, id)
	}
	previous := a.state.Accounts[index]
	a.state.Accounts[index].Name = name
	if err := a.persistLocked(); err != nil {
		a.state.Accounts[index] = previous
		return client.Account{}, err
	}
	return a.state.Accounts[index], nil
}

// remove drops one account. Its settings folder is left for the caller.
func (a *agentAccounts) remove(id string) (client.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.indexLocked(id)
	if index < 0 {
		return client.Account{}, fmt.Errorf("%w: %s", errAccountNotFound, id)
	}
	previous := a.state.Accounts
	next := make([]client.Account, 0, len(previous)-1)
	next = append(next, previous[:index]...)
	next = append(next, previous[index+1:]...)
	removed := previous[index]
	a.state.Accounts = next
	if err := a.persistLocked(); err != nil {
		a.state.Accounts = previous
		return client.Account{}, err
	}
	return removed, nil
}

// indexLocked finds an account; the caller holds the lock.
func (a *agentAccounts) indexLocked(id string) int {
	for i := range a.state.Accounts {
		if a.state.Accounts[i].ID == id {
			return i
		}
	}
	return -1
}

// persistLocked writes accounts.json atomically; the caller holds the lock.
func (a *agentAccounts) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(a.path), 0o750); err != nil {
		return fmt.Errorf("honeycombd: create the accounts directory: %w", err)
	}
	raw, err := json.MarshalIndent(a.state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode accounts: %w", err)
	}
	tmp := a.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("honeycombd: write accounts: %w", err)
	}
	if err := os.Rename(tmp, a.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: replace accounts: %w", err)
	}
	return nil
}

// protectedEnvKeys say what runs, where the home of the person is or where
// temporary files go. An account never sets one of them, and a caller never
// hands one to a sign-in terminal.
var protectedEnvKeys = []string{
	"PATH", "PATHEXT", "HOME", "USERPROFILE", "SHELL", "COMSPEC", "SYSTEMROOT", "TMPDIR", "TEMP", "TMP",
}

// isProtectedEnvKey reports whether name is one of them, in any case: Windows
// does not tell a variable from the same name written differently.
func isProtectedEnvKey(name string) bool {
	for _, protected := range protectedEnvKeys {
		if strings.EqualFold(strings.TrimSpace(name), protected) {
			return true
		}
	}
	return false
}

// hasEnvKey reports whether env holds name, in any case.
func hasEnvKey(env map[string]string, name string) bool {
	for key := range env {
		if strings.EqualFold(key, strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// registerAccountMethods installs the accounts of the coding agents on the
// trusted local gateway only. The folder of an account is nobody else's
// business, so a paired device can neither read nor change one.
func (d *Daemon) registerAccountMethods() error {
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodAccountList:   d.handleAccountList,
		client.MethodAccountAdd:    d.handleAccountAdd,
		client.MethodAccountRename: d.handleAccountRename,
		client.MethodAccountRemove: d.handleAccountRemove,
		client.MethodAccountLogin:  d.handleAccountLogin,
	}
	for name, handler := range methods {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// accountsOrErr reports a daemon that keeps no accounts.
func (d *Daemon) accountsOrErr() (*agentAccounts, error) {
	if d.accounts == nil {
		return nil, refused(errors.New("this daemon keeps no accounts"))
	}
	return d.accounts, nil
}

// agentGroup is one entry of account.list: an agent, whether it keeps two of its
// sign-ins apart, its implicit default account and the accounts added for it.
func (a *agentAccounts) agentGroup(agent, displayName string, accounts []client.Account) client.AccountAgent {
	isolation, supported := a.isolation(agent)
	group := client.AccountAgent{
		ID: agent, DisplayName: displayName, Supported: supported,
		DefaultAccount: client.Account{Agent: agent, Name: defaultAccountName},
		Accounts:       accounts,
	}
	if group.Accounts == nil {
		group.Accounts = []client.Account{}
	}
	if supported {
		group.ConfigEnv, group.LoginHint, group.Docs = isolation.ConfigEnv, isolation.LoginHint, isolation.Source
	} else {
		group.Reason = accountRefusal(agent, displayName)
	}
	return group
}

// agentDisplayName names an agent the way a shell shows it.
func (d *Daemon) agentDisplayName(agent string) string {
	if entry, err := d.acp.registry.Lookup(agent); err == nil && strings.TrimSpace(entry.DisplayName) != "" {
		return entry.DisplayName
	}
	return agent
}

// handleAccountList answers account.list: every coding agent of the catalog, with
// whether it can keep two sign-ins apart and the accounts added for it.
func (d *Daemon) handleAccountList(_ context.Context, _ json.RawMessage) (any, error) {
	store, err := d.accountsOrErr()
	if err != nil {
		return nil, err
	}
	added := store.list()
	byAgent := make(map[string][]client.Account, len(added))
	for _, account := range added {
		byAgent[account.Agent] = append(byAgent[account.Agent], account)
	}
	entries := d.acp.registry.Entries()
	agents := make([]client.AccountAgent, 0, len(entries))
	listed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		listed[entry.ID] = true
		agents = append(agents, store.agentGroup(entry.ID, entry.DisplayName, byAgent[entry.ID]))
	}
	// An account of an agent the catalog no longer knows stays listed, so the user
	// can still see it and remove it.
	for _, account := range added {
		if listed[account.Agent] {
			continue
		}
		listed[account.Agent] = true
		agents = append(agents, store.agentGroup(account.Agent, d.agentDisplayName(account.Agent), byAgent[account.Agent]))
	}
	return client.AccountList{Agents: agents}, nil
}

// handleAccountAdd answers account.add.
func (d *Daemon) handleAccountAdd(_ context.Context, params json.RawMessage) (any, error) {
	var p client.AccountAdd
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	agent := strings.TrimSpace(p.Agent)
	name := strings.TrimSpace(p.Name)
	if agent == "" || name == "" {
		return nil, invalidParams("agent and name are required")
	}
	if len(name) > maxAccountNameBytes || !utf8.ValidString(name) {
		return nil, invalidParams("name must be valid UTF-8 of at most %d bytes", maxAccountNameBytes)
	}
	store, err := d.accountsOrErr()
	if err != nil {
		return nil, err
	}
	if _, err := d.acp.matrix.Lookup(agent); err != nil {
		return nil, invalidParams("the coding agent %q is not known", agent)
	}
	if _, supported := store.isolation(agent); !supported {
		return nil, invalidParams("%s", accountRefusal(agent, d.agentDisplayName(agent)))
	}
	if err := d.checkSessionAgent(agent); err != nil {
		return nil, err
	}
	account, err := store.add(agent, name)
	if err != nil {
		return nil, internalError(err)
	}
	d.publish(eventAccountChanged, map[string]string{"action": "added", "id": account.ID, "agent": account.Agent})
	return account, nil
}

// handleAccountRename answers account.rename.
func (d *Daemon) handleAccountRename(_ context.Context, params json.RawMessage) (any, error) {
	var p client.AccountRename
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	name := strings.TrimSpace(p.Name)
	if id == "" || name == "" {
		return nil, invalidParams("id and name are required")
	}
	if len(name) > maxAccountNameBytes || !utf8.ValidString(name) {
		return nil, invalidParams("name must be valid UTF-8 of at most %d bytes", maxAccountNameBytes)
	}
	store, err := d.accountsOrErr()
	if err != nil {
		return nil, err
	}
	account, err := store.rename(id, name)
	if err != nil {
		if errors.Is(err, errAccountNotFound) {
			return nil, notFound("the account %q is not found", id)
		}
		return nil, internalError(err)
	}
	d.publish(eventAccountChanged, map[string]string{"action": "renamed", "id": account.ID, "agent": account.Agent})
	return account, nil
}

// handleAccountRemove answers account.remove. A first call reports the
// conversations that still name the account and removes nothing; a call with
// Confirm removes it, stops what ran in it, and deletes its settings folder only
// when the caller asked for that.
func (d *Daemon) handleAccountRemove(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.AccountRemove
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, invalidParams("id is required")
	}
	store, err := d.accountsOrErr()
	if err != nil {
		return nil, err
	}
	account, ok := store.find(id)
	if !ok {
		return nil, notFound("the account %q is not found", id)
	}
	folder := store.folder(account.ID)
	inUse := d.accountSessions(account.ID)
	if len(inUse) > 0 && !p.Confirm {
		return client.AccountRemoveResult{Removed: false, ID: account.ID, Sessions: inUse, Folder: folder}, nil
	}
	// What runs in the account stops first, so nothing keeps writing into a
	// conversation whose account is about to be gone. The conversation stays, and
	// its next message says which account it lost.
	for _, session := range inUse {
		if d.agents == nil {
			continue
		}
		if err := d.agents.CloseSession(ctx, session.ID); err != nil {
			return nil, internalError(err)
		}
		d.agents.ForgetSession(session.ID)
	}
	folderRemoved := false
	if p.DeleteFolder {
		removed, err := d.deleteAccountFolder(account)
		if err != nil {
			return nil, err
		}
		folderRemoved = removed
	}
	if _, err := store.remove(account.ID); err != nil {
		if errors.Is(err, errAccountNotFound) {
			return nil, notFound("the account %q is not found", id)
		}
		return nil, internalError(err)
	}
	d.publish(eventAccountChanged, map[string]string{"action": "removed", "id": account.ID, "agent": account.Agent})
	return client.AccountRemoveResult{Removed: true, ID: account.ID, Folder: folder, FolderRemoved: folderRemoved}, nil
}

// handleAccountLogin answers account.login: how that account signs in.
func (d *Daemon) handleAccountLogin(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		AccountID string `json:"accountId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.AccountID)
	if id == "" {
		return nil, invalidParams("accountId is required")
	}
	return d.accountLogin(id)
}

// accountLogin says how one account signs in: the command of the agent, the
// folder the daemon points it at, and what the person does there. A folder that
// was deleted comes back here, which is how an account gets its sign-in back.
func (d *Daemon) accountLogin(accountID string) (client.AccountLogin, error) {
	store, err := d.accountsOrErr()
	if err != nil {
		return client.AccountLogin{}, err
	}
	account, ok := store.find(accountID)
	if !ok {
		return client.AccountLogin{}, notFound("the account %q is not found", accountID)
	}
	isolation, supported := store.isolation(account.Agent)
	if !supported || strings.TrimSpace(isolation.LoginCommand) == "" {
		return client.AccountLogin{}, invalidParams("%s", accountRefusal(account.Agent, d.agentDisplayName(account.Agent)))
	}
	if !d.commandInstalled(isolation.LoginCommand) {
		return client.AccountLogin{}, &gateway.RPCError{
			Code:    codeRefused,
			Message: fmt.Sprintf("%s is not installed: the command %s was not found", d.agentDisplayName(account.Agent), isolation.LoginCommand),
		}
	}
	folder, err := store.ensureFolder(account.ID)
	if err != nil {
		return client.AccountLogin{}, internalError(err)
	}
	return client.AccountLogin{
		AccountID: account.ID, AccountName: account.Name, Agent: account.Agent,
		Command: isolation.LoginCommand, Args: append([]string(nil), isolation.LoginArgs...),
		Folder: folder, Hint: isolation.LoginHint,
	}, nil
}

// accountSessions lists the conversations that still name one account.
func (d *Daemon) accountSessions(id string) []client.AccountSession {
	out := []client.AccountSession{}
	for _, session := range d.sessions.List("") {
		if session.Account != id {
			continue
		}
		out = append(out, client.AccountSession{ID: session.ID, Title: session.Title, Running: session.Running})
	}
	return out
}

// deleteAccountFolder removes the settings folder of one account and reports
// whether it was there. Only the exact folder this daemon made is deleted, and a
// link is refused, so a remove never reaches outside the data directory.
func (d *Daemon) deleteAccountFolder(account client.Account) (bool, error) {
	if !validAccountID(account.ID) {
		return false, internalError(fmt.Errorf("the folder of the account %q is not one this daemon made", account.Name))
	}
	folder := d.accounts.folder(account.ID)
	want := filepath.Join(d.cfg.DataDir, accountsDirName, account.ID)
	if filepath.Clean(folder) != filepath.Clean(want) {
		return false, internalError(fmt.Errorf("the folder of the account %q is not one this daemon made", account.Name))
	}
	info, err := os.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, internalError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, invalidParams("the settings folder of the account %q is a link; remove it by hand", account.Name)
	}
	if !info.IsDir() {
		return false, invalidParams("the settings folder of the account %q is not a directory; remove it by hand", account.Name)
	}
	if err := os.RemoveAll(folder); err != nil {
		return false, internalError(err)
	}
	return true, nil
}

// checkSessionAccount refuses an account that is not one of the agent of a
// session. An empty account is the implicit default one and always fits.
func (d *Daemon) checkSessionAccount(agentID, accountID string) error {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil
	}
	store, err := d.accountsOrErr()
	if err != nil {
		return err
	}
	if agentID == "" {
		// A session that leaves the agent to the default still runs on the agent
		// that default names, so the account has to belong to that one.
		caps, err := d.agentFor("")
		if err != nil {
			return invalidParams("%v", err)
		}
		agentID = caps.ID
	}
	account, ok := store.find(accountID)
	if !ok {
		return invalidParams("the account %q is not found", accountID)
	}
	if account.Agent != agentID {
		return invalidParams("the account %q belongs to another coding agent", account.Name)
	}
	if _, supported := store.isolation(agentID); !supported {
		return invalidParams("%s", accountRefusal(agentID, d.agentDisplayName(agentID)))
	}
	return nil
}

// checkAccountOfSession refuses the next message of a conversation whose account
// is gone, before the message is stored: nothing is ever sent to another
// settings folder, and nothing lands in a transcript that points at one.
func (d *Daemon) checkAccountOfSession(sessionID string) error {
	if sessionID == "" || d.accounts == nil {
		return nil
	}
	record, ok := d.sessions.Find(sessionID)
	if !ok || strings.TrimSpace(record.Session.Account) == "" {
		return nil
	}
	agent := strings.TrimSpace(record.Session.Agent)
	if agent == "" {
		// The conversation has not run yet, so the default agent is the one that
		// will run it; a daemon without one reports that on the turn instead.
		caps, err := d.agentFor("")
		if err != nil {
			return nil
		}
		agent = caps.ID
	}
	if _, err := d.accountEnv(agent, record.Session.Account); err != nil {
		return refused(err)
	}
	return nil
}

// accountOf returns one account and refuses one that belongs to another agent.
func (d *Daemon) accountOf(agent, accountID string) (client.Account, error) {
	if d.accounts == nil {
		return client.Account{}, errors.New("this daemon keeps no accounts")
	}
	account, ok := d.accounts.find(accountID)
	if !ok {
		return client.Account{}, fmt.Errorf("the account %s of this conversation is gone; open a new conversation with another account", accountID)
	}
	if account.Agent != agent {
		return client.Account{}, fmt.Errorf("the account %q belongs to another coding agent", account.Name)
	}
	return account, nil
}

// accountEnv returns the variables that point an agent at the settings folder of
// one account. They belong to the launch of that process: nothing here writes the
// environment of the daemon, so two accounts run at the same time without seeing
// each other.
func (d *Daemon) accountEnv(agent, accountID string) (map[string]string, error) {
	account, err := d.accountOf(agent, accountID)
	if err != nil {
		return nil, err
	}
	isolation, supported := d.accounts.isolation(agent)
	if !supported {
		return nil, fmt.Errorf("the coding agent %q does not offer accounts", agent)
	}
	if isProtectedEnvKey(isolation.ConfigEnv) {
		return nil, fmt.Errorf("the settings variable %s of the account %q is one this daemon refuses to set", isolation.ConfigEnv, account.Name)
	}
	folder := d.accounts.folder(account.ID)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		// The path stays out of the message: a paired device reads this state too.
		return nil, fmt.Errorf("the settings folder of the account %q is gone; sign the account in again or open a new conversation with another account", account.Name)
	}
	return map[string]string{isolation.ConfigEnv: folder}, nil
}

// applyAccountEnv adds the account of a session to what its agent is started
// with. A conversation without an account adds nothing at all: it keeps the
// sign-in this computer already has.
func (d *Daemon) applyAccountEnv(launch *agentsession.Launch, stored agentsession.Session) error {
	if strings.TrimSpace(stored.Account) == "" {
		return nil
	}
	env, err := d.accountEnv(stored.Agent, stored.Account)
	if err != nil {
		return err
	}
	if launch.Env == nil {
		launch.Env = make(map[string]string, len(env))
	}
	// The account of the conversation owns the variable that points the agent at
	// its settings folder, so a custom agent can not take it over.
	for key, value := range env {
		launch.Env[key] = value
	}
	return nil
}

// accountPTYStart replaces what a caller asked a terminal to run with the sign-in
// of one account. The daemon decides the command, the folder and the
// environment, so a shell never hands an agent a folder of its own choosing.
func (d *Daemon) accountPTYStart(p *client.PTYStart) error {
	accountID := strings.TrimSpace(p.AccountID)
	if accountID == "" {
		return nil
	}
	login, err := d.accountLogin(accountID)
	if err != nil {
		return err
	}
	env, err := d.accountEnv(login.Agent, login.AccountID)
	if err != nil {
		return err
	}
	for key := range p.Env {
		if isProtectedEnvKey(key) || hasEnvKey(env, key) {
			return invalidParams("%q is set by the daemon for the sign-in of an account", key)
		}
	}
	merged := make(map[string]string, len(p.Env)+len(env))
	for key, value := range p.Env {
		merged[key] = value
	}
	for key, value := range env {
		merged[key] = value
	}
	p.Command = login.Command
	p.Args = append([]string(nil), login.Args...)
	p.Dir = login.Folder
	p.Env = merged
	return nil
}
