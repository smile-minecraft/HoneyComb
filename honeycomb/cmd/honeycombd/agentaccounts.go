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
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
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
	// accountStopTimeout bounds how long a removal waits for what still runs in
	// the account.
	accountStopTimeout = 30 * time.Second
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
// the variable that points it at its settings folder, the command that signs an
// account in, and the variables that would put a credential of the host in the
// place of the sign-in that folder holds. All of it belongs to the agent, and
// all of it is verified against its documentation or its source.
type agentAccountIsolation struct {
	// ConfigEnv is the documented variable that moves the settings folder of the
	// agent, including everything that folder holds.
	ConfigEnv string
	// ExtraDirs are more variables that point the agent at a folder of its own
	// inside the settings folder of the account.
	ExtraDirs []accountDirEnv
	// CredentialEnvs are the variables that supply a credential from outside the
	// settings folder. A process of an account has them removed, so the sign-in
	// of the account answers and no credential of the host reaches it.
	CredentialEnvs []string
	// LoginCommand and LoginArgs start the sign-in of one account.
	LoginCommand string
	LoginArgs    []string
	// LoginHint tells the person what to do inside the program.
	LoginHint string
	// Source is where the variable and the command are documented.
	Source string
	// CredentialSource is where CredentialEnvs are documented.
	CredentialSource string
}

// accountDirEnv is one more variable that points an agent at a folder inside the
// settings folder of an account.
type accountDirEnv struct {
	// Env is the variable the agent reads.
	Env string
	// Folder is the folder below the settings folder of the account that it
	// points at.
	Folder string
}

// verifiedAccountIsolations are the agents HoneyComb can run twice, and the
// reason each of them can: the agent itself reads the variable, and the sign-in
// it starts with lives inside the folder that variable names. accountRefusal
// says why the other agents offer no accounts.
var verifiedAccountIsolations = map[string]agentAccountIsolation{
	// Claude Code documents CLAUDE_CONFIG_DIR for this exact use: "useful for
	// running multiple accounts side by side", with the settings, the session
	// history and the plugins under it. Its authentication page says the macOS
	// Keychain item is stored under a name derived from that directory, so two
	// folders are two entries there. That page also orders the credentials: cloud
	// provider credentials, then ANTHROPIC_AUTH_TOKEN, then ANTHROPIC_API_KEY,
	// then the apiKeyHelper of the settings, then CLAUDE_CODE_OAUTH_TOKEN, then a
	// Console profile, then the /login of the folder. Everything ahead of the
	// last one comes from a variable or from a file outside the folder, so those
	// variables are removed. A Console profile would otherwise be shared, because
	// Claude Code keeps it in an Anthropic configuration directory of its own
	// (ANTHROPIC_CONFIG_DIR) next to CLAUDE_CONFIG_DIR; that variable points
	// inside the folder of the account. A base URL or a cloud provider would also
	// send the credential of the account elsewhere, so both go with them. What a
	// settings file inside the folder sets, apiKeyHelper included, stays: that
	// file belongs to the account. The ACP connector HoneyComb starts
	// (claude-agent-acp) reads CLAUDE_CONFIG_DIR for its own settings and runs
	// the agent with the environment it inherited.
	"claude": {
		ConfigEnv: "CLAUDE_CONFIG_DIR",
		ExtraDirs: []accountDirEnv{{Env: "ANTHROPIC_CONFIG_DIR", Folder: "anthropic-config"}},
		CredentialEnvs: []string{
			"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
			"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN",
			"ANTHROPIC_PROFILE",
			"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID", "ANTHROPIC_WORKSPACE_ID",
			"ANTHROPIC_SERVICE_ACCOUNT_ID", "ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_OIDC_AUDIENCE",
			"ANTHROPIC_BASE_URL",
		},
		LoginCommand:     "claude",
		LoginHint:        "Run /login, sign in to this account, and close the terminal.",
		Source:           "https://code.claude.com/docs/en/env-vars",
		CredentialSource: "https://code.claude.com/docs/en/authentication",
	},
	// Codex documents CODEX_HOME as its whole home: auth.json, the installation
	// id and the configuration live in it, and the folder has to exist. The ACP
	// connector HoneyComb starts (codex-acp) runs codex with the environment it
	// inherited, so the variable reaches the agent itself. Its login manager
	// reads CODEX_API_KEY first ("API key via env var takes precedence over any
	// other auth method"), then CODEX_ACCESS_TOKEN as the identity of a
	// workload, and the default env_key of a model provider is OPENAI_API_KEY. A
	// workload identity comes from the OPENAI_ variables codex itself never hands
	// to its children, and it answers ahead of a stored sign-in too. All of them
	// are removed, so the sign-in in auth.json of the account answers.
	"codex": {
		ConfigEnv: "CODEX_HOME",
		CredentialEnvs: []string{
			"CODEX_API_KEY", "CODEX_ACCESS_TOKEN", "OPENAI_API_KEY",
			"OPENAI_FEDERATION_RULE_ID", "OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_IDENTITY_TOKEN_SOURCE",
			"OPENAI_SPIFFE_AUDIENCE", "OPENAI_SPIFFE_ID", "OPENAI_WORKLOAD_IDENTITY_CONTEXT",
		},
		LoginCommand:     "codex",
		LoginArgs:        []string{"login"},
		LoginHint:        "Sign in to this account in the browser codex opens, then close the terminal.",
		Source:           "https://github.com/openai/codex/blob/main/codex-rs/utils/home-dir/src/lib.rs",
		CredentialSource: "https://github.com/openai/codex/blob/main/codex-rs/login/src/auth/manager.rs",
	},
	// Pi reads PI_CODING_AGENT_DIR as its agent folder and keeps auth.json in it,
	// so two folders are two sign-ins. The ACP connector HoneyComb starts
	// (pi-acp) runs the pi command with the environment it inherited. Pi reads
	// the credential stored in that folder first and consults the environment for
	// every provider nothing is stored for, so a key of the host would answer for
	// an account that was not signed in to that provider: the key variables Pi
	// knows are removed. The cloud profiles of AWS and Google stay, because
	// they belong to the programs an agent runs as much as to Pi.
	"pi": {
		ConfigEnv: "PI_CODING_AGENT_DIR",
		CredentialEnvs: []string{
			"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY",
			"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID", "ANTHROPIC_SERVICE_ACCOUNT_ID",
			"ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_WORKSPACE_ID", "COPILOT_GITHUB_TOKEN",
			"ANT_LING_API_KEY", "QWEN_TOKEN_PLAN_TEAM_API_KEY", "QWEN_TOKEN_PLAN_API_KEY",
			"QWEN_TOKEN_PLAN_TEAM_CN_API_KEY", "QWEN_TOKEN_PLAN_CN_API_KEY", "QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY",
			"QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY", "OPENAI_API_KEY", "AZURE_OPENAI_API_KEY",
			"NVIDIA_API_KEY", "DEEPSEEK_API_KEY", "GEMINI_API_KEY",
			"GOOGLE_CLOUD_API_KEY", "GROQ_API_KEY", "CEREBRAS_API_KEY",
			"XAI_API_KEY", "TYPESAFE_API_KEY", "RADIUS_API_KEY",
			"OPENROUTER_API_KEY", "AI_GATEWAY_API_KEY", "ZAI_API_KEY",
			"ZAI_CODING_CN_API_KEY", "MISTRAL_API_KEY", "MINIMAX_API_KEY",
			"MINIMAX_CN_API_KEY", "MOONSHOT_API_KEY", "HF_TOKEN",
			"FIREWORKS_API_KEY", "TOGETHER_API_KEY", "BASETEN_API_KEY",
			"OPENCODE_API_KEY", "KIMI_API_KEY", "META_API_KEY",
			"CLOUDFLARE_API_KEY", "XIAOMI_API_KEY", "XIAOMI_TOKEN_PLAN_CN_API_KEY",
			"XIAOMI_TOKEN_PLAN_AMS_API_KEY", "XIAOMI_TOKEN_PLAN_SGP_API_KEY", "AWS_BEARER_TOKEN_BEDROCK",
		},
		LoginCommand:     "pi",
		LoginHint:        "Run /login, sign in to this account, and close the terminal.",
		Source:           "https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/config.ts",
		CredentialSource: "https://github.com/earendil-works/pi/blob/main/packages/ai/src/env-api-keys.ts",
	},
	// Qwen Code reads QWEN_HOME as its whole home: settings, credentials and
	// session history live under it, so one folder is one sign-in. The token
	// plan variables and the provider keys of the host would answer ahead of
	// the sign-in stored in the folder, so they are removed.
	"qwen": {
		ConfigEnv: "QWEN_HOME",
		CredentialEnvs: []string{
			"QWEN_TOKEN_PLAN_TEAM_API_KEY", "QWEN_TOKEN_PLAN_API_KEY",
			"QWEN_TOKEN_PLAN_TEAM_CN_API_KEY", "QWEN_TOKEN_PLAN_CN_API_KEY",
			"QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY", "QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY",
			"OPENAI_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
			"GEMINI_API_KEY",
		},
		LoginCommand:     "qwen",
		LoginHint:        "Run /login, sign in to this account, and close the terminal.",
		Source:           "https://github.com/QwenLM/qwen-code",
		CredentialSource: "https://github.com/QwenLM/qwen-code",
	},
	// Kimi Code reads KIMI_CODE_HOME for its configuration and credentials.
	// The key variables of the host would stand in for the sign-in stored in
	// the folder, so they are removed.
	"kimi": {
		ConfigEnv: "KIMI_CODE_HOME",
		CredentialEnvs: []string{
			"KIMI_API_KEY", "MOONSHOT_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY",
			"ANTHROPIC_AUTH_TOKEN",
		},
		LoginCommand:     "kimi",
		LoginHint:        "Run kimi, sign in to this account, and close the terminal.",
		Source:           "https://github.com/MoonshotAI/kimi-code",
		CredentialSource: "https://github.com/MoonshotAI/kimi-code",
	},
	// Cline keeps its settings under CLINE_DIR and its task data under
	// CLINE_DATA_DIR, so both point inside the settings folder of the account.
	// Provider keys of the host would answer ahead of the account sign-in.
	"cline": {
		ConfigEnv: "CLINE_DIR",
		ExtraDirs: []accountDirEnv{{Env: "CLINE_DATA_DIR", Folder: "data"}},
		CredentialEnvs: []string{
			"CLINE_API_KEY", "OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
			"OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GEMINI_API_KEY",
		},
		LoginCommand:     "cline",
		LoginHint:        "Run cline, sign in to this account, and close the terminal.",
		Source:           "https://github.com/cline/cline",
		CredentialSource: "https://github.com/cline/cline",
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
	// uses are the things that run, or are about to run, in the settings folder
	// of an account. A removal refuses a new one and waits for the ones it finds,
	// so nothing writes into a folder that is about to go away.
	uses map[string]map[*accountUse]struct{}
	// terminals are the sign-in terminals of an account, by pseudo terminal id,
	// so a removal closes them before it deletes the folder.
	terminals map[string]map[string]struct{}
	// projectionMu guards projection, the coordinator that projects the managed
	// skills onto the settings folder of every account. It is built on first
	// use, so a daemon that never added an account never builds one.
	projectionMu sync.Mutex
	projection   *accountCapabilitySync
}

// accountUse is one thing that runs, or is about to run, in the settings folder
// of an account: a probe of the agent options or a sign-in terminal. It is
// registered under the same lock that takes an account off the list, which is
// what keeps a removal from slipping into the window between a check and the
// process it starts. The agents of conversations are not registered here: a
// removal closes the conversations of the account one by one.
type accountUse struct {
	account string
	// cancel stops what the use runs, when it can be stopped.
	cancel context.CancelFunc
	// done is closed once the use ended.
	done chan struct{}
	once sync.Once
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
	if err := checkAccountsRoot(dir); err != nil {
		return nil, err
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
	// An empty file is a damaged one: a list this daemon wrote is never empty, and
	// taking it for a first start would drop every account without a word.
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

// checkAccountsRoot refuses an accounts folder that is a link or a file: every
// folder of an account is made, given its mode and deleted below it, and none of
// that may happen outside the data directory. The data directory itself may be
// reached through a link.
func checkAccountsRoot(dir string) error {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("honeycombd: the accounts folder of the data directory is not a folder this daemon made; remove it by hand")
	}
	return nil
}

// folder returns the settings folder of one account.
func (a *agentAccounts) folder(id string) string {
	return filepath.Join(a.dir, id)
}

// makeFolderLocked makes the settings folder of an account that is being added.
// It is the only place that creates one, so an account whose folder was deleted
// gets it back when it is signed in again.
func (a *agentAccounts) makeFolderLocked(id string) (string, error) {
	if !validAccountID(id) {
		return "", fmt.Errorf("honeycombd: %q is not an account id", id)
	}
	if err := checkAccountsRoot(a.dir); err != nil {
		return "", err
	}
	folder := a.folder(id)
	if err := os.MkdirAll(folder, accountDirMode); err != nil {
		return "", fmt.Errorf("honeycombd: create the settings folder of an account: %w", err)
	}
	// A link in the place of the folder would lead the mode below, and the
	// sign-in after it, to a folder this daemon did not make.
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return "", errors.New("honeycombd: the settings folder of the account is not a folder this daemon made; remove it by hand")
	}
	_ = os.Chmod(folder, accountDirMode)
	return folder, nil
}

// ensureFolder makes the settings folder of one account when it is missing, as
// long as the account is still one of the list: the folder of an account that
// was removed is never made again.
func (a *agentAccounts) ensureFolder(id string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.indexLocked(id) < 0 {
		return "", fmt.Errorf("%w: %s", errAccountNotFound, id)
	}
	return a.makeFolderLocked(id)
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

// add stores one account after it made the settings folder of that account. The
// folder and the list are made under one lock, so a removal never sees half an
// account.
func (a *agentAccounts) add(agent, name string) (client.Account, error) {
	id, err := newAccountID()
	if err != nil {
		return client.Account{}, err
	}
	account := client.Account{ID: id, Agent: agent, Name: name, CreatedAt: a.now().UTC()}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.makeFolderLocked(id); err != nil {
		return client.Account{}, err
	}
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

// beginUse registers something that is about to run in the settings folder of an
// account. The check and the registration happen under one lock, which is what
// keeps a removal out of the window between a launch that passed its check and
// the process it starts: an account that left the list takes no new use.
func (a *agentAccounts) beginUse(id string, cancel context.CancelFunc) (client.Account, *accountUse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.indexLocked(id)
	if index < 0 {
		return client.Account{}, nil, fmt.Errorf("%w: %s", errAccountNotFound, id)
	}
	use := &accountUse{account: id, cancel: cancel, done: make(chan struct{})}
	if a.uses == nil {
		a.uses = make(map[string]map[*accountUse]struct{})
	}
	if a.uses[id] == nil {
		a.uses[id] = make(map[*accountUse]struct{})
	}
	a.uses[id][use] = struct{}{}
	return a.state.Accounts[index], use, nil
}

// endUse reports that one use ended. Calling it twice is safe.
func (a *agentAccounts) endUse(use *accountUse) {
	if use == nil {
		return
	}
	a.mu.Lock()
	if live := a.uses[use.account]; live != nil {
		delete(live, use)
		if len(live) == 0 {
			delete(a.uses, use.account)
		}
	}
	a.mu.Unlock()
	use.once.Do(func() { close(use.done) })
}

// stopUses cancels what runs in one account and waits until every use ended or
// ctx does. No use can arrive while it waits: the account has left the list.
func (a *agentAccounts) stopUses(ctx context.Context, id string) error {
	for {
		a.mu.Lock()
		live := make([]*accountUse, 0, len(a.uses[id]))
		for use := range a.uses[id] {
			live = append(live, use)
		}
		a.mu.Unlock()
		if len(live) == 0 {
			return nil
		}
		for _, use := range live {
			if use.cancel != nil {
				use.cancel()
			}
		}
		for _, use := range live {
			select {
			case <-use.done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// addTerminal remembers one sign-in terminal of an account, so a removal closes
// it, and forgets the terminals of that account the manager no longer holds.
func (a *agentAccounts) addTerminal(id, ptyID string, alive func(string) bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.terminals == nil {
		a.terminals = make(map[string]map[string]struct{})
	}
	if a.terminals[id] == nil {
		a.terminals[id] = make(map[string]struct{})
	}
	for known := range a.terminals[id] {
		if alive != nil && !alive(known) {
			delete(a.terminals[id], known)
		}
	}
	a.terminals[id][ptyID] = struct{}{}
}

// takeTerminals hands out the sign-in terminals of one account and forgets them.
func (a *agentAccounts) takeTerminals(id string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.terminals[id]))
	for ptyID := range a.terminals[id] {
		out = append(out, ptyID)
	}
	delete(a.terminals, id)
	return out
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
	// A new account starts with the skills its policy admits, so a conversation
	// opened in it a moment later already reads them. An account whose skills
	// could not be projected is still an account: it says so on its next launch.
	if _, err := d.syncAccountCapabilities(account.ID, false); err != nil {
		d.warnAccount("the skills of a new account were not projected", account, err)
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

// handleAccountRemove answers account.remove. Without Confirm nothing changes at
// all: the answer names the conversations that still use the account and where
// its settings folder is, so a shell can ask the person. With Confirm the account
// leaves the list first, so nothing can start in it any more; then what runs in
// it stops and is waited for; only then does its settings folder go, and only
// when the caller asked for that. A folder that can not be deleted leaves the
// account removed and says where the folder is and why it is still there.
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
	if !p.Confirm {
		return client.AccountRemoveResult{Removed: false, ID: account.ID, Sessions: inUse, Folder: folder}, nil
	}
	// A folder that is not the plain folder this daemon made is refused before
	// anything changed.
	if p.DeleteFolder {
		if err := d.checkAccountFolder(account); err != nil {
			return nil, err
		}
	}
	// The account leaves the list first: from here on a message, a probe of the
	// agent options and a sign-in terminal of it are refused, so nothing new
	// starts in a folder that is about to go away. A write that fails leaves the
	// list as it was and touches nothing else.
	// The list and the conversations of the account are read in one turn with
	// a session being added for it, so a removal sees every conversation that
	// made it into the list before the account left and an addition sees the
	// account gone once the removal has taken it.
	d.accountGate.Lock()
	_, err = store.remove(account.ID)
	if err != nil {
		d.accountGate.Unlock()
		if errors.Is(err, errAccountNotFound) {
			return nil, notFound("the account %q is not found", id)
		}
		return nil, internalError(err)
	}
	// A conversation opened between the first look and the removal counts too.
	inUse = d.accountSessions(account.ID)
	d.accountGate.Unlock()
	// The account is gone now, so the rest is finished even when the caller hangs
	// up, and a step that fails is reported with the result instead of hiding it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountStopTimeout)
	defer cancel()
	var stopping error
	// What runs in the account stops, and the conversations stay with a last line
	// that says what happened to them.
	for _, session := range inUse {
		if d.agents != nil {
			if err := d.agents.CloseSession(ctx, session.ID); err != nil {
				stopping = errors.Join(stopping, err)
			}
			d.agents.ForgetSession(session.ID)
		}
		notice := fmt.Sprintf("The account %q was removed, so this conversation stopped. It can not continue: open a new conversation and pick another account, or the default sign-in.", account.Name)
		if err := (agentStore{d: d}).Notice(session.ID, notice); err != nil {
			d.logger.Warn("could not note the removal of an account in a conversation", daemonlog.ErrorKey, err)
		}
	}
	// The probes of the agent options are cancelled and waited for, and the
	// sign-in terminals are closed, before the folder goes.
	stopping = errors.Join(stopping, store.stopUses(ctx, account.ID), d.closeAccountTerminals(ctx, account.ID))
	if len(inUse) > 0 {
		// The notification center keeps one entry about the stop, so a person
		// who was not looking at the conversation learns why it ended.
		in := client.NotificationPush{
			Title: fmt.Sprintf("The account %q was removed", account.Name),
			Body:  fmt.Sprintf("%d conversation(s) stopped and kept their transcript.", len(inUse)),
			Level: client.NotificationWarning,
		}
		if _, err := d.notify(in); err != nil {
			d.logger.Warn("could not note the removal of an account in the notification center", daemonlog.ErrorKey, err)
		}
	}
	result := client.AccountRemoveResult{Removed: true, ID: account.ID, Sessions: inUse, Folder: folder}
	switch {
	case p.DeleteFolder && stopping != nil:
		// Something may still write into the folder, so it stays.
		result.FolderError = "the folder was kept because the account is still in use: " + stopping.Error()
	case p.DeleteFolder:
		removed, err := d.deleteAccountFolder(account)
		result.FolderRemoved = removed
		if err != nil {
			result.FolderError = err.Error()
		}
	}
	d.publish(eventAccountChanged, map[string]string{"action": "removed", "id": account.ID, "agent": account.Agent})
	return result, nil
}

// closeAccountTerminals closes the sign-in terminals of one account and waits
// for their processes, or gives up with ctx.
func (d *Daemon) closeAccountTerminals(ctx context.Context, id string) error {
	if d.accounts == nil || d.pty == nil {
		return nil
	}
	for _, ptyID := range d.accounts.takeTerminals(id) {
		session, ok := d.pty.Session(ptyID)
		if !ok {
			// Its client closed the terminal already.
			continue
		}
		_ = d.pty.Close(ptyID)
		waited := make(chan struct{})
		go func() {
			_, _ = session.Wait()
			close(waited)
		}()
		select {
		case <-waited:
		case <-ctx.Done():
			return fmt.Errorf("wait for a sign-in terminal of the account to end: %w", ctx.Err())
		}
	}
	return nil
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
		if errors.Is(err, errAccountNotFound) {
			return client.AccountLogin{}, notFound("the account %q is not found", accountID)
		}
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

// accountFolderPath reports the settings folder of one account when its path is
// exactly the one this daemon makes, <DataDir>/accounts/<id>, so a remove can
// never be pointed at a path of the caller's choosing.
func (d *Daemon) accountFolderPath(account client.Account) (string, bool) {
	if d.accounts == nil || !validAccountID(account.ID) {
		return "", false
	}
	folder := d.accounts.folder(account.ID)
	want := filepath.Join(d.cfg.DataDir, accountsDirName, account.ID)
	if filepath.Clean(folder) != filepath.Clean(want) || checkAccountsRoot(d.accounts.dir) != nil {
		return "", false
	}
	return folder, true
}

// folderContentProblem says why the entry named by the path of an account folder
// is not something this daemon may delete, or an empty string when it may.
func folderContentProblem(name string, info os.FileInfo) string {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Sprintf("the settings folder of the account %q is a link; remove it by hand", name)
	case !info.IsDir():
		return fmt.Sprintf("the settings folder of the account %q is not a directory; remove it by hand", name)
	}
	return ""
}

// checkAccountFolder refuses, before a remove changed anything, a settings folder
// that this daemon can not delete: a link, a file or a path it did not make.
func (d *Daemon) checkAccountFolder(account client.Account) error {
	folder, ok := d.accountFolderPath(account)
	if !ok {
		return invalidParams("the settings folder of the account %q is not one this daemon made", account.Name)
	}
	info, err := os.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return invalidParams("the settings folder of the account %q can not be read: %v", account.Name, err)
	}
	if problem := folderContentProblem(account.Name, info); problem != "" {
		return invalidParams("%s", problem)
	}
	return nil
}

// deleteAccountFolder removes the settings folder of one account and reports
// whether it was there. Only the exact folder this daemon made is deleted, and a
// link is refused, so a remove never reaches outside the data directory. The
// error says where the folder still is and why, and leaves the account removed.
func (d *Daemon) deleteAccountFolder(account client.Account) (bool, error) {
	folder, ok := d.accountFolderPath(account)
	if !ok {
		return false, fmt.Errorf("the settings folder of the account %q is not one this daemon made", account.Name)
	}
	info, err := os.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the settings folder of the account %q is still at %s and can not be read: %w", account.Name, folder, err)
	}
	if problem := folderContentProblem(account.Name, info); problem != "" {
		return false, errors.New(problem)
	}
	if err := os.RemoveAll(folder); err != nil {
		return false, fmt.Errorf("the settings folder of the account %q is still at %s and could not be removed: %w", account.Name, folder, err)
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

// beforeAccountSendCheck runs while the account of a conversation is held for
// the check a send takes of it, before the settings folder is looked at. Tests
// replace it to hold a send at that point.
var beforeAccountSendCheck = func(accountID string) {}

// errAccountGoneForSession reports that the account named by a conversation
// left the list while the conversation was being made.
var errAccountGoneForSession = errors.New("the account of this conversation was removed while it was being made")

// addSessionForAccount runs add, which puts a session of the account into the
// list, only while that account is still there, in the same turn as a removal
// reads the list: a removal that goes first is seen here, and a removal that
// comes after sees the new session.
func (d *Daemon) addSessionForAccount(accountID string, add func() error) error {
	accountID = strings.TrimSpace(accountID)
	if d.accounts == nil || accountID == "" {
		return add()
	}
	d.accountGate.Lock()
	defer d.accountGate.Unlock()
	if _, ok := d.accounts.find(accountID); !ok {
		return fmt.Errorf("%w: %s", errAccountGoneForSession, accountID)
	}
	return add()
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
	accountID := strings.TrimSpace(record.Session.Account)
	// The folder of the account is looked at while a use of the account is
	// held, so a removal waits for this look before it deletes the folder. The
	// use ends with the look: the message after it starts its own use if it
	// needs the account again.
	_, release, err := d.useAccount(accountID, context.Background())
	if err != nil {
		return refused(err)
	}
	defer release()
	beforeAccountSendCheck(accountID)
	if _, err := d.accountEnv(agent, accountID); err != nil {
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
	if err := checkAccountsRoot(d.accounts.dir); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		// The path stays out of the message: a paired device reads this state too.
		return nil, fmt.Errorf("the settings folder of the account %q is gone; sign the account in again or open a new conversation with another account", account.Name)
	}
	env := map[string]string{isolation.ConfigEnv: folder}
	for _, extra := range isolation.ExtraDirs {
		if isProtectedEnvKey(extra.Env) || hasEnvKey(env, extra.Env) {
			return nil, fmt.Errorf("the settings variable %s of the account %q is one this daemon refuses to set", extra.Env, account.Name)
		}
		dir := filepath.Join(folder, extra.Folder)
		if err := os.MkdirAll(dir, accountDirMode); err != nil {
			return nil, fmt.Errorf("a settings folder of the account %q can not be used: %w", account.Name, err)
		}
		// A link in the place of the folder would lead the mode, and the agent
		// after it, out of the folder of the account.
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("a settings folder of the account %q is not a folder this daemon made; remove it by hand", account.Name)
		}
		_ = os.Chmod(dir, accountDirMode)
		env[extra.Env] = dir
	}
	return env, nil
}

// accountUnsetEnv lists the variables that would put a credential of the host in
// the place of the sign-in of an account. Only a launch that points an agent at
// the settings folder of an account removes anything: a conversation without an
// account keeps the environment it always had.
func (d *Daemon) accountUnsetEnv(agent string, env map[string]string) []string {
	if d.accounts == nil {
		return nil
	}
	isolation, supported := d.accounts.isolation(agent)
	if !supported || !hasEnvKey(env, isolation.ConfigEnv) || len(isolation.CredentialEnvs) == 0 {
		return nil
	}
	return append([]string(nil), isolation.CredentialEnvs...)
}

// agentProcessEnv adjusts the environment of one agent process: the WorkBee
// settings of the daemon, and the variables that would stand in for the sign-in
// of an account when this launch points the agent at the settings folder of one.
func (d *Daemon) agentProcessEnv(profile acp.AgentProfile) acp.ProcessEnv {
	adjusted := d.workbeeProcessEnv(profile)
	if extra := d.accountUnsetEnv(profile.ProviderID, profile.Env); len(extra) > 0 {
		adjusted.Unset = append(append([]string(nil), adjusted.Unset...), extra...)
	}
	// A session of the host that started this one is no part of an account: an
	// isolated agent is not a child of it and answers on no socket of it.
	if extra := d.accountHostSessionEnv(profile.ProviderID, profile.Env); len(extra) > 0 {
		adjusted.Unset = append(append([]string(nil), adjusted.Unset...), extra...)
	}
	return adjusted
}

// sameEnvKey reports whether two variable names are the same one. Windows does
// not tell a variable from the same name written differently; every other
// system does.
func sameEnvKey(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
	}
	return strings.TrimSpace(left) == strings.TrimSpace(right)
}

// dropEnvKeys removes the named variables from an environment prepared for a
// process, which is how a sign-in terminal of an account does not inherit a
// credential of the host.
func dropEnvKeys(env []string, keys []string) []string {
	if len(keys) == 0 {
		return env
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		drop := false
		for _, key := range keys {
			if sameEnvKey(name, key) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, entry)
		}
	}
	return out
}

// useAccount registers that something is about to run in the settings folder of
// one account, and reports a context that a removal cancels and a release to
// call once the thing is known to the daemon. An empty account is the implicit
// default one and registers nothing.
func (d *Daemon) useAccount(accountID string, parent context.Context) (context.Context, func(), error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" || d.accounts == nil {
		return parent, func() {}, nil
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	_, use, err := d.accounts.beginUse(accountID, cancel)
	if err != nil {
		cancel()
		if errors.Is(err, errAccountNotFound) {
			return nil, nil, fmt.Errorf("the account %s is gone; open a new conversation with another account", accountID)
		}
		return nil, nil, err
	}
	return ctx, func() {
		d.accounts.endUse(use)
		cancel()
	}, nil
}

// sessionAgentFor settles which agent a request about an account runs on. An
// account belongs to one agent, so a request that names no agent takes the agent
// of its account instead of the default one, which can change later; naming a
// different agent is refused. A request without an account is left as it is.
func (d *Daemon) sessionAgentFor(agent, accountID string) (string, error) {
	agent, accountID = strings.TrimSpace(agent), strings.TrimSpace(accountID)
	if accountID == "" {
		return agent, nil
	}
	store, err := d.accountsOrErr()
	if err != nil {
		return "", err
	}
	account, ok := store.find(accountID)
	if !ok {
		return "", invalidParams("the account %q is not found", accountID)
	}
	if agent == "" {
		return account.Agent, nil
	}
	if agent != account.Agent {
		return "", invalidParams("the account %q belongs to another coding agent", account.Name)
	}
	return agent, nil
}

// maskAccountPath hides the data directory and the settings folders of the
// accounts in a text a paired device reads. An agent that quotes its own settings
// path in an error must not tell a phone where the folders of the accounts are.
func (d *Daemon) maskAccountPath(text string) string {
	if text == "" || d.cfg.DataDir == "" {
		return text
	}
	roots := []string{filepath.Join(d.cfg.DataDir, accountsDirName)}
	// An agent and the system name a folder by its real path, which is another
	// one when the data directory is reached through a link.
	if resolved, err := filepath.EvalSymlinks(d.cfg.DataDir); err == nil {
		roots = append(roots, filepath.Join(resolved, accountsDirName))
	}
	// The longer one goes first: a real path may hold the other as its end.
	slices.SortFunc(roots, func(a, b string) int { return len(b) - len(a) })
	for _, root := range roots {
		text = strings.ReplaceAll(text, root, "[accounts]")
		text = strings.ReplaceAll(text, filepath.ToSlash(root), "[accounts]")
	}
	return text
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
// environment, so a shell never hands an agent a folder of its own choosing. It
// also reports the variables the terminal must not inherit from the host, and
// holds the account from the check until the terminal is known to the daemon:
// the caller releases that hold with the function it returns.
func (d *Daemon) accountPTYStart(p *client.PTYStart) ([]string, func(), error) {
	accountID := strings.TrimSpace(p.AccountID)
	if accountID == "" {
		return nil, func() {}, nil
	}
	if strings.TrimSpace(p.SessionID) != "" {
		return nil, nil, invalidParams("accountId and sessionId cannot both say what the terminal is for")
	}
	login, err := d.accountLogin(accountID)
	if err != nil {
		return nil, nil, err
	}
	_, release, err := d.useAccount(login.AccountID, context.Background())
	if err != nil {
		return nil, nil, refused(err)
	}
	env, err := d.accountEnv(login.Agent, login.AccountID)
	if err != nil {
		release()
		return nil, nil, refused(err)
	}
	for key := range p.Env {
		if isProtectedEnvKey(key) || hasEnvKey(env, key) {
			release()
			return nil, nil, invalidParams("%q is set by the daemon for the sign-in of an account", key)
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
	return d.accountUnsetEnv(login.Agent, env), release, nil
}

// noteAccountTerminal remembers one sign-in terminal of an account, so a removal
// of that account closes it before the settings folder goes away.
func (d *Daemon) noteAccountTerminal(accountID, ptyID string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" || ptyID == "" || d.accounts == nil {
		return
	}
	alive := func(id string) bool {
		if d.pty == nil {
			return false
		}
		_, ok := d.pty.Session(id)
		return ok
	}
	d.accounts.addTerminal(accountID, ptyID, alive)
}
