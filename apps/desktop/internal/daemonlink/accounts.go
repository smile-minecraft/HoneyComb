package daemonlink

import (
	"context"
	"time"
)

// JSON-RPC methods that let a window manage the accounts of a coding agent.
const (
	// MethodAccountList lists every coding agent and the accounts kept for it.
	MethodAccountList = "account.list"
	// MethodAccountAdd adds an account of one coding agent.
	MethodAccountAdd = "account.add"
	// MethodAccountRename gives one added account another name.
	MethodAccountRename = "account.rename"
	// MethodAccountRemove reports, and with Confirm removes, one added account.
	MethodAccountRemove = "account.remove"
	// MethodAccountLogin names the sign-in of one added account.
	MethodAccountLogin = "account.login"
)

// EventAccountChanged is the event honeycombd publishes when the accounts of
// an agent changed, so a window reads account.list again.
const EventAccountChanged = "account.changed"

// Account is one added account of a coding agent: a name for a settings folder
// of that agent. HoneyComb keeps the folder, the agent keeps everything inside
// it; no credential of an account ever passes through HoneyComb.
type Account struct {
	// ID is a random identifier the daemon minted. Its id is empty for the
	// default account of an agent, the sign-in the computer already has.
	ID    string `json:"id"`
	Agent string `json:"agent"`
	Name  string `json:"name"`
	// CreatedAt is when the account was added.
	CreatedAt time.Time `json:"createdAt"`
}

// AccountAgent is one coding agent of account.list: whether it keeps two
// sign-ins apart, and the accounts that were added for it.
type AccountAgent struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	// Supported reports that the agent documents a variable pointing it at its
	// settings folder, which is what keeps two accounts apart.
	Supported bool `json:"supported"`
	// ConfigEnv is that variable. Empty when the agent offers no accounts.
	ConfigEnv string `json:"configEnv,omitempty"`
	// LoginHint says what the person does inside the sign-in terminal.
	LoginHint string `json:"loginHint,omitempty"`
	// Docs is where the agent documents that variable.
	Docs string `json:"docs,omitempty"`
	// Reason says why an agent offers no accounts.
	Reason string `json:"reason,omitempty"`
	// DefaultAccount is the sign-in this computer already has. Its id is empty,
	// it adds no variable at all, and it can not be renamed or removed.
	DefaultAccount Account `json:"defaultAccount"`
	// Accounts are the accounts the user added for this agent.
	Accounts []Account `json:"accounts"`
}

// AccountList is the answer of account.list: one entry per coding agent.
type AccountList struct {
	Agents []AccountAgent `json:"agents"`
}

// AccountAdd adds an account of one coding agent under a name.
type AccountAdd struct {
	Agent string `json:"agent"`
	Name  string `json:"name"`
}

// AccountRename gives one added account another name.
type AccountRename struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AccountRemove asks about or removes one added account. A call without
// Confirm removes nothing and deletes nothing: it only reports the
// conversations that still use the account and where its settings folder is.
// A call with Confirm removes the account, stops what runs in it, and
// DeleteFolder also removes its settings folder.
type AccountRemove struct {
	ID           string `json:"id"`
	Confirm      bool   `json:"confirm,omitempty"`
	DeleteFolder bool   `json:"deleteFolder,omitempty"`
}

// AccountSession is one conversation that still names an account.
type AccountSession struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Running bool   `json:"running,omitempty"`
}

// AccountRemoveResult is the answer of account.remove.
type AccountRemoveResult struct {
	// Removed reports that the account is gone. A call without Confirm removes
	// nothing at all, whether conversations use the account or not.
	Removed bool   `json:"removed"`
	ID      string `json:"id"`
	// Sessions are the conversations that still name the account.
	Sessions []AccountSession `json:"sessions,omitempty"`
	// Folder is the settings folder of the account. It stays on disk unless the
	// caller asked for DeleteFolder, and it is where a folder that could not be
	// deleted still is.
	Folder string `json:"folder"`
	// FolderRemoved reports that the folder was deleted with the account.
	FolderRemoved bool `json:"folderRemoved,omitempty"`
	// FolderError says why the folder is still at Folder. The account is
	// removed either way.
	FolderError string `json:"folderError,omitempty"`
}

// AccountLogin is the answer of account.login: the sign-in of one account, as
// the daemon starts it. A shell shows Hint with the name of the account and
// then asks pty.start for a terminal with AccountID, so the environment of the
// sign-in stays with the daemon.
type AccountLogin struct {
	AccountID   string   `json:"accountId"`
	AccountName string   `json:"accountName"`
	Agent       string   `json:"agent"`
	Command     string   `json:"command"`
	Args        []string `json:"args,omitempty"`
	Folder      string   `json:"folder"`
	Hint        string   `json:"hint"`
}

// Accounts reads every coding agent and the accounts kept for it.
func (l *Link) Accounts(ctx context.Context) (AccountList, error) {
	var out AccountList
	if err := l.Call(ctx, MethodAccountList, nil, &out); err != nil {
		return AccountList{}, err
	}
	return out, nil
}

// AddAccount adds one account of the agent under a name.
func (l *Link) AddAccount(ctx context.Context, add AccountAdd) (Account, error) {
	var out Account
	if err := l.Call(ctx, MethodAccountAdd, add, &out); err != nil {
		return Account{}, err
	}
	return out, nil
}

// RenameAccount gives one added account another name.
func (l *Link) RenameAccount(ctx context.Context, rename AccountRename) (Account, error) {
	var out Account
	if err := l.Call(ctx, MethodAccountRename, rename, &out); err != nil {
		return Account{}, err
	}
	return out, nil
}

// RemoveAccount asks about or removes one added account. Without Confirm it
// only reports the conversations that still use it and its settings folder.
func (l *Link) RemoveAccount(ctx context.Context, remove AccountRemove) (AccountRemoveResult, error) {
	var out AccountRemoveResult
	if err := l.Call(ctx, MethodAccountRemove, remove, &out); err != nil {
		return AccountRemoveResult{}, err
	}
	return out, nil
}

// AccountLogin names the sign-in of one added account: what the agent runs
// and what the person does in its terminal.
func (l *Link) AccountLogin(ctx context.Context, accountID string) (AccountLogin, error) {
	var out AccountLogin
	if err := l.Call(ctx, MethodAccountLogin, map[string]string{"accountId": accountID}, &out); err != nil {
		return AccountLogin{}, err
	}
	return out, nil
}
