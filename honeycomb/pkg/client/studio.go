package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Studio read models and the few write methods a desktop shell needs. They
// extend the control plane without changing any earlier method.
const (
	// MethodSystemCapabilities names the optional method groups of the daemon.
	MethodSystemCapabilities = "system.capabilities"
	// MethodProjectList returns every registered project.
	MethodProjectList = "project.list"
	// MethodProjectRegister registers a project root.
	MethodProjectRegister = "project.register"
	// MethodProjectRemove unregisters a project from the database without
	// deleting any files on disk. It is served on the local socket only.
	MethodProjectRemove = "project.remove"
	// MethodWorkGet returns one work item with its edges and evidence.
	MethodWorkGet = "work.get"
	// MethodWorkCreate creates a work item.
	MethodWorkCreate = "work.create"
	// MethodWorkUpdate updates a work item.
	MethodWorkUpdate = "work.update"
	// MethodSessionList returns the agent sessions.
	MethodSessionList = "session.list"
	// MethodSessionCreate opens an agent session.
	MethodSessionCreate = "session.create"
	// MethodSessionMessages returns the transcript of one session.
	MethodSessionMessages = "session.messages"
	// MethodSessionWorkGroups returns the persisted turn work groups of one session.
	MethodSessionWorkGroups = "session.workgroups"
	// MethodSessionSend posts a message to one session.
	MethodSessionSend = "session.send"
	// MethodSessionAttachment returns the bytes of one image of a session
	// message. It is served on the local socket only.
	MethodSessionAttachment = "session.attachment"
	// MethodSessionRename changes the title of one session.
	MethodSessionRename = "session.rename"
	// MethodSessionConfigure picks options of the agent for one session.
	MethodSessionConfigure = "session.configure"
	// MethodAgentOptions returns what an agent lets its user pick.
	MethodAgentOptions = "agent.options"
	// MethodSessionDelete removes one session after stopping its agent.
	MethodSessionDelete = "session.delete"
	// MethodSessionWorktreeCheck says whether a project can give a session a
	// working copy of its own, or what deleting a session would do to the copy
	// it already owns.
	MethodSessionWorktreeCheck = "session.worktree.check"
	// MethodSessionState returns what the agent of a session is doing.
	MethodSessionState = "session.state"
	// MethodSessionCancel stops the running turn of a session.
	MethodSessionCancel = "session.cancel"
	// MethodAgentDispatchGet tells whether agents may hand work to each other.
	MethodAgentDispatchGet = "agent.dispatch.get"
	// MethodAgentDispatchSet turns that on or off.
	MethodAgentDispatchSet = "agent.dispatch.set"
	// MethodSessionPermissionRespond answers a question of the agent.
	MethodSessionPermissionRespond = "session.permission.respond"
	// MethodNotificationsList returns the notification feed, newest first.
	MethodNotificationsList = "notifications.list"
	// MethodNotificationsPush adds a notification to the feed.
	MethodNotificationsPush = "notifications.push"
	// MethodUsageGet returns the reported usage snapshot of a session.
	MethodUsageGet = "usage.get"
	// MethodUsageReport records the usage snapshot of a session.
	MethodUsageReport = "usage.report"
	// MethodPluginContributions returns every plugin with its contributions.
	MethodPluginContributions = "plugin.contributions"
	// MethodPluginRender renders one plugin surface.
	MethodPluginRender = "plugin.render"
	// MethodPluginCommand runs one plugin command.
	MethodPluginCommand = "plugin.command"
	// MethodPTYStart starts a pseudo-terminal streamed over /pty/{id}.
	MethodPTYStart = "pty.start"
	// MethodPTYClose closes a pseudo-terminal.
	MethodPTYClose = "pty.close"
	// MethodProjectFiles lists the files and folders of a registered project,
	// or of one session of it.
	MethodProjectFiles = "project.files"
	// MethodProjectFileRead returns the text of one file of a registered
	// project, or of one session of it.
	MethodProjectFileRead = "project.file.read"
	// MethodAccountList returns the coding agents with the accounts added to
	// them.
	MethodAccountList = "account.list"
	// MethodAccountAdd adds an account: a name for a settings folder of an agent.
	MethodAccountAdd = "account.add"
	// MethodAccountRename renames one added account.
	MethodAccountRename = "account.rename"
	// MethodAccountRemove removes one added account, or reports the
	// conversations that still use it.
	MethodAccountRemove = "account.remove"
	// MethodAccountLogin returns the sign-in command of one account.
	MethodAccountLogin = "account.login"
	// MethodACPList returns every ACP agent the daemon can drive.
	MethodACPList = "acp.list"
	// MethodACPRegistrySearch searches the ACP agent registry.
	MethodACPRegistrySearch = "acp.registry.search"
	// MethodACPRegister registers one custom ACP agent.
	MethodACPRegister = "acp.register"
	// MethodACPInstall installs the connector of an agent the user has.
	MethodACPInstall = "acp.install"
	// MethodACPRemove removes one custom ACP agent.
	MethodACPRemove = "acp.remove"
	// MethodSubscriptionsList returns every stored subscription plan with its
	// credential masked.
	MethodSubscriptionsList = "subscriptions.list"
	// MethodSubscriptionsUpsert stores or updates one subscription plan.
	MethodSubscriptionsUpsert = "subscriptions.upsert"
	// MethodSubscriptionsImport imports subscription plans from raw JSON.
	MethodSubscriptionsImport = "subscriptions.import"
	// MethodSubscriptionsDelete removes one subscription plan.
	MethodSubscriptionsDelete = "subscriptions.delete"
	// MethodSubscriptionsDiscover refreshes the model list of one plan.
	MethodSubscriptionsDiscover = "subscriptions.discover"
	// MethodSubscriptionsModels returns every model of the enabled plans.
	MethodSubscriptionsModels = "subscriptions.models"
	// MethodWorkBeeModelGet returns the selected WorkBee model.
	MethodWorkBeeModelGet = "workbee.model.get"
	// MethodWorkBeeModelSet selects the WorkBee model.
	MethodWorkBeeModelSet = "workbee.model.set"
	// MethodCredentialsStatus reports where the daemon keeps plan credentials
	// and whether they need to be entered again.
	MethodCredentialsStatus = "credentials.status"
)

// Session roles of a SessionMessage.
const (
	// SessionRoleUser is a message the person typed.
	SessionRoleUser = "user"
	// SessionRoleAgent is a message an agent wrote.
	SessionRoleAgent = "agent"
	// SessionRoleBot is a message a domain bot relayed.
	SessionRoleBot = "bot"
	// SessionRoleSystem is a message the daemon itself wrote.
	SessionRoleSystem = "system"
)

// ProjectRemoveParams is the payload of project.remove.
type ProjectRemoveParams struct {
	ProjectID string `json:"projectId,omitempty"`
	ID        string `json:"id,omitempty"`
}

// ProjectRemoveResult acknowledges project.remove.
type ProjectRemoveResult struct {
	OK       bool   `json:"ok"`
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	RootPath string `json:"rootPath,omitempty"`
}

// Session is one agent session of the Studio sidebar.
type Session struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Tier      string `json:"tier"`
	Running   bool   `json:"running"`
	// Kind is one of the SessionKind values: "project" for a conversation of a
	// project and "bot" for the session a native bot runs. An empty kind is
	// read by EffectiveKind as a project session, so a daemon that predates
	// bots answers what it always did.
	Kind string `json:"kind,omitempty"`
	// BotID names the native bot the session belongs to. It is empty for a
	// session of a project.
	BotID string `json:"botId,omitempty"`
	// Agent is the coding agent of the session, empty until its first turn.
	Agent string `json:"agent,omitempty"`
	// Account is the added account the session runs in. Empty is the default
	// account: the sign-in this computer already has.
	Account string `json:"account,omitempty"`
	// Options are the values the user picked for the options of the agent, by
	// option id.
	Options      map[string]string `json:"options,omitempty"`
	MessageCount int               `json:"messageCount"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
	// Worktree is the working copy the session owns, when it was opened with
	// one. Such a session works on a branch of its own, so two conversations of
	// one project never edit the same files.
	Worktree *SessionWorktree `json:"worktree,omitempty"`
	// SharedWorktree is the working copy of another session this one works in
	// without owning it: deleting this session leaves that copy alone. It stays
	// when the owner is deleted, so its folder may be gone. A session has at
	// most one of the two.
	SharedWorktree *SessionWorktree `json:"sharedWorktree,omitempty"`
	// ParentID is the session whose agent handed this one its work. It is empty
	// for a session the user opened, and becomes empty when that session is
	// deleted: this one is an ordinary conversation from then on.
	ParentID string `json:"parentId,omitempty"`
}

// SessionWorktree is the working copy of one session: a worktree of its project
// on a branch of its own.
type SessionWorktree struct {
	// Path is the folder the agent works in.
	Path string `json:"path,omitempty"`
	// Root is the root of the repository the copy is.
	Root string `json:"root,omitempty"`
	// Branch is the branch checked out in the copy.
	Branch string `json:"branch,omitempty"`
	// BaseCommit is the commit the copy started from.
	BaseCommit string `json:"baseCommit,omitempty"`
	// Notice is one sentence about how the copy was made, such as uncommitted
	// changes of the project folder that stayed there.
	Notice string `json:"notice,omitempty"`
}

// WithoutPaths is the working copy without the folders it lives in: an answer
// or an event that reaches a paired device names no folder of this computer,
// while it still says that the session has a copy, on which branch and from
// which commit. A client on the local socket learns the folders from
// session.list.
func (w *SessionWorktree) WithoutPaths() *SessionWorktree {
	if w == nil {
		return nil
	}
	short := *w
	short.Path, short.Root = "", ""
	return &short
}

// WithoutWorktreePaths is the session as an answer or an event that reaches a
// paired device shows it: the copy it owns or shares is still named, its
// folders are not.
func (s Session) WithoutWorktreePaths() Session {
	s.Worktree = s.Worktree.WithoutPaths()
	s.SharedWorktree = s.SharedWorktree.WithoutPaths()
	return s
}

// SessionCreate is the payload of session.create.
type SessionCreate struct {
	ID        string `json:"id,omitempty"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Tier      string `json:"tier,omitempty"`
	Running   bool   `json:"running,omitempty"`
	// Agent is the coding agent the session uses. Empty selects the default.
	Agent string `json:"agent,omitempty"`
	// Account is the added account of that agent the session runs in. Empty
	// selects the default account. The account is fixed once the session exists.
	Account string `json:"account,omitempty"`
	// Options are values for the options agent.options lists, by option id.
	Options map[string]string `json:"options,omitempty"`
	// Worktree asks for a working copy of the project for this session, so the
	// conversation never edits the files of the project folder itself.
	Worktree bool `json:"worktree,omitempty"`
	// BaseRef is the branch, tag or commit the working copy starts from. Empty
	// starts from HEAD.
	BaseRef string `json:"baseRef,omitempty"`
	// ParentID is set by the daemon alone, for a session an agent asked for. It
	// is not part of the payload, so no caller can claim a parent.
	ParentID string `json:"-"`
}

// AgentDispatch is the answer of agent.dispatch.get and the payload of
// agent.dispatch.set: whether an agent may hand work to another agent.
type AgentDispatch struct {
	Enabled bool `json:"enabled"`
}

// SessionConfigure is the payload of session.configure. An option it leaves out
// keeps its value. The agent takes the picks over with the next message.
type SessionConfigure struct {
	SessionID string            `json:"sessionId"`
	Options   map[string]string `json:"options"`
}

// Categories of an AgentOption a shell gives a place of its own.
const (
	AgentOptionModel        = "model"
	AgentOptionThoughtLevel = "thought_level"
	AgentOptionMode         = "mode"
)

// AgentOptionChoice is one value of an AgentOption.
type AgentOptionChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Group is the heading the agent lists the choice below.
	Group string `json:"group,omitempty"`
}

// AgentOption is one setting of a conversation its agent lets the user pick,
// such as the model or the reasoning effort.
type AgentOption struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Category string              `json:"category,omitempty"`
	Current  string              `json:"current"`
	Choices  []AgentOptionChoice `json:"choices"`
}

// AgentOptionsParams is the payload of agent.options. What an agent offers can
// depend on the project it runs in and on the values picked before, so both are
// part of the question.
type AgentOptionsParams struct {
	Agent     string            `json:"agent"`
	ProjectID string            `json:"projectId"`
	Options   map[string]string `json:"options,omitempty"`
	// Account is the added account of the agent to ask through. Empty asks about
	// the default account. Two accounts of one agent may offer different models.
	Account string `json:"account,omitempty"`
	// Fresh asks the agent again instead of answering from memory.
	Fresh bool `json:"fresh,omitempty"`
}

// SessionMessage is one entry of a session transcript. A message may carry
// images, and a message of images alone has no text.
type SessionMessage struct {
	ID          string              `json:"id"`
	SessionID   string              `json:"sessionId"`
	Role        string              `json:"role"`
	Author      string              `json:"author"`
	Text        string              `json:"text"`
	Attachments []SessionAttachment `json:"attachments,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
}

// SessionAttachment is one file stored for a session message. The transcript
// holds only this reference: the bytes live in the attachment folder of the
// data directory and are read through session.attachment.
type SessionAttachment struct {
	// ID names the stored file and is derived from its content.
	ID string `json:"id"`
	// Name is the file name the caller sent, kept only as a label. Empty when
	// an older client sent an image as bytes alone.
	Name string `json:"name,omitempty"`
	// MIMEType is the type the daemon detected in the bytes.
	MIMEType string `json:"mimeType"`
	// Bytes is the size of the stored file.
	Bytes int `json:"bytes"`
	// Width and Height are the pixel size of an image. They are zero for a
	// file that is not a raster image.
	Width  int `json:"width"`
	Height int `json:"height"`
}

// SessionAttachmentDraft is one file a caller sends with session.send. The
// daemon detects the format from the bytes and never opens a path the caller
// names. Name and MIMEType are optional: an older client that sends only Data
// still delivers an image.
type SessionAttachmentDraft struct {
	// Data is the base64 of the file.
	Data string `json:"data"`
	// Name is an optional file name. A path is refused; it is never opened.
	Name string `json:"name,omitempty"`
	// MIMEType is an optional hint. It chooses among text types only when the
	// bytes and the file name do not already settle the type.
	MIMEType string `json:"mimeType,omitempty"`
}

// SessionAttachmentData is the answer of session.attachment: one stored image
// with its bytes.
type SessionAttachmentData struct {
	SessionID  string            `json:"sessionId"`
	Attachment SessionAttachment `json:"attachment"`
	// Data is the base64 of the stored image.
	Data string `json:"data"`
}

// SessionSend is the payload of session.send. A message may be images alone,
// which is why the text may be empty beside them.
type SessionSend struct {
	SessionID   string                   `json:"sessionId"`
	Text        string                   `json:"text"`
	Author      string                   `json:"author,omitempty"`
	Role        string                   `json:"role,omitempty"`
	Attachments []SessionAttachmentDraft `json:"attachments,omitempty"`
}

// SessionRename is the payload of session.rename.
type SessionRename struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
}

// What happens to the working copy of a session that is deleted.
const (
	// SessionWorktreeKeep deletes the session and keeps its working copy, with
	// the folder and the branch of the copy still there.
	SessionWorktreeKeep = "keep"
	// SessionWorktreeDiscard deletes the working copy together with the
	// session, even when the copy holds work no commit and no remote branch
	// holds.
	SessionWorktreeDiscard = "discard"
	// SessionWorktreeConfirmNeeded is the confirmation a SessionDeleteResult
	// asks for: the copy of the session holds work that deleting it would lose,
	// so neither the session nor the copy was deleted.
	SessionWorktreeConfirmNeeded = "worktree"
)

// What a SessionDeleteResult did to the working copy of a session.
const (
	// SessionWorktreeRemoved means the copy and its branch are gone.
	SessionWorktreeRemoved = "removed"
	// SessionWorktreeKept means the copy is still there, folder and branch.
	SessionWorktreeKept = "kept"
	// SessionWorktreeGone means the folder of the copy was already missing.
	SessionWorktreeGone = "gone"
)

// SessionDeleteRequest is the payload of session.delete.
type SessionDeleteRequest struct {
	SessionID string `json:"sessionId"`
	// Worktree answers what happens to the working copy when it holds work that
	// deleting it would lose: SessionWorktreeKeep keeps the copy and deletes the
	// session, SessionWorktreeDiscard deletes both. Empty asks first instead of
	// losing work.
	Worktree string `json:"worktree,omitempty"`
}

// SessionWorktreeOutcome says what happened to the working copy of a session.
type SessionWorktreeOutcome struct {
	// Action is SessionWorktreeRemoved, SessionWorktreeKept or
	// SessionWorktreeGone.
	Action string `json:"action"`
	// Path is the folder the copy lives in.
	Path string `json:"path,omitempty"`
	// Branch is the branch of the copy.
	Branch string `json:"branch,omitempty"`
	// Reason is one sentence why the copy was deleted or kept.
	Reason string `json:"reason,omitempty"`
	// Notice is one sentence about what the deletion left in the project
	// folder, such as a branch the copy left behind.
	Notice string `json:"notice,omitempty"`
}

// SessionDeleteResult acknowledges session.delete.
type SessionDeleteResult struct {
	OK bool   `json:"ok"`
	ID string `json:"id"`
	// Worktree says what happened to the working copy of the session. Absent
	// when the session never owned one.
	Worktree *SessionWorktreeOutcome `json:"worktree,omitempty"`
	// Confirmation names what the caller has to confirm: when it is
	// SessionWorktreeConfirmNeeded, neither the session nor its working copy was
	// deleted, and the call has to be repeated with SessionWorktreeKeep or
	// SessionWorktreeDiscard.
	Confirmation string `json:"confirmation,omitempty"`
	// Notice is one sentence about the result, for the user.
	Notice string `json:"notice,omitempty"`
}

// SessionWorktreeCheck is the payload of session.worktree.check. ProjectID asks
// whether a project can give a new session a working copy; SessionID asks what
// deleting a session would do to the copy it owns. One call may ask both.
type SessionWorktreeCheck struct {
	ProjectID string `json:"projectId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

// SessionWorktreeReport answers session.worktree.check.
type SessionWorktreeReport struct {
	Project *SessionWorktreeCheckProject `json:"project,omitempty"`
	Session *SessionWorktreeCheckSession `json:"session,omitempty"`
}

// SessionWorktreeCheckProject says whether a project can give a session a
// working copy of its own.
type SessionWorktreeCheckProject struct {
	// CanCreate reports that session.create with worktree would succeed.
	CanCreate bool `json:"canCreate"`
	// Reason is one sentence why not, when CanCreate is false: git missing, no
	// repository, a bare repository or no commit yet.
	Reason string `json:"reason,omitempty"`
	// Root is the root of the repository the project folder belongs to.
	Root string `json:"root,omitempty"`
	// Relative is the project folder inside Root, so the copy of a project in a
	// subdirectory starts in the matching subdirectory.
	Relative string `json:"relative,omitempty"`
}

// SessionWorktreeCheckSession says what deleting a session would do to the
// working copy it owns.
type SessionWorktreeCheckSession struct {
	SessionID string `json:"sessionId"`
	// Exists reports that the copy is still on disk.
	Exists     bool   `json:"exists"`
	Path       string `json:"path,omitempty"`
	Root       string `json:"root,omitempty"`
	Branch     string `json:"branch,omitempty"`
	BaseCommit string `json:"baseCommit,omitempty"`
	// Uncommitted, Untracked and Unpushed report work of the copy that no commit
	// of the repository and no remote branch holds.
	Uncommitted bool `json:"uncommitted,omitempty"`
	Untracked   bool `json:"untracked,omitempty"`
	Unpushed    bool `json:"unpushed,omitempty"`
	// Ignored reports ignored files of the copy - a .env, for one - that
	// deleting it would take with it. Ignored folders such as node_modules are
	// not counted here: they are named in the Reason only.
	Ignored bool `json:"ignored,omitempty"`
	// Removable reports that the copy holds nothing that deleting it would lose,
	// so session.delete removes it without asking.
	Removable bool `json:"removable"`
	// NeedsConfirmation reports that session.delete keeps the copy and the
	// session until it is called with SessionWorktreeKeep or
	// SessionWorktreeDiscard.
	NeedsConfirmation bool `json:"needsConfirmation"`
	// Reason is one sentence about the copy, for the user.
	Reason string `json:"reason,omitempty"`
}

// Notification levels of a NotificationItem.
const (
	NotificationInfo    = "info"
	NotificationSuccess = "success"
	NotificationWarning = "warning"
	NotificationError   = "error"
)

// NotificationItem is one entry of the notification feed.
type NotificationItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body,omitempty"`
	Level     string `json:"level"`
	ProjectID string `json:"projectId,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Domain    string `json:"domain,omitempty"`
	// SessionID names the session the notification is about.
	SessionID string `json:"sessionId,omitempty"`
	Alert     bool   `json:"alert,omitempty"`
	// Read reports whether the user has seen it.
	Read      bool      `json:"read,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// NotificationPush is the payload of notifications.push.
type NotificationPush struct {
	Title     string `json:"title"`
	Body      string `json:"body,omitempty"`
	Level     string `json:"level,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Domain    string `json:"domain,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Alert     bool   `json:"alert,omitempty"`
}

// PluginContributions is one plugin of plugin.contributions: its status plus
// the contributions its enabled runtime registered.
type PluginContributions struct {
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	Version     string                     `json:"version"`
	Runtime     string                     `json:"runtime"`
	State       string                     `json:"state"`
	Trusted     bool                       `json:"trusted"`
	Reason      string                     `json:"reason,omitempty"`
	Contributes protocol.PluginContributes `json:"contributes"`
}

// PTYStart is the payload of pty.start.
type PTYStart struct {
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	// SessionID opens the terminal in the working copy the session owns, or in
	// the project folder of a session without one. It and Dir are exclusive.
	SessionID string `json:"sessionId,omitempty"`
	// ProjectID opens the terminal in the folder of a project registered on
	// this computer. It and Dir, SessionID are exclusive.
	ProjectID string            `json:"projectId,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Cols      uint16            `json:"cols,omitempty"`
	Rows      uint16            `json:"rows,omitempty"`
	// AccountID asks for the sign-in of an added account instead of a command:
	// the command, the folder and the environment then come from the daemon, and
	// Env may not name a variable of that account.
	AccountID string `json:"accountId,omitempty"`
}

// PTYSession is the answer of pty.start.
type PTYSession struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// ProjectFilesParams is the payload of project.files. Exactly one of ProjectID
// and SessionID names the folder the listing starts in: the daemon resolves it
// itself and never takes a path from the caller.
type ProjectFilesParams struct {
	ProjectID  string `json:"projectId,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	MaxEntries int    `json:"maxEntries,omitempty"`
	MaxDepth   int    `json:"maxDepth,omitempty"`
}

// ProjectFileEntry is one folder or file of a project listing. Path is relative
// to the folder the daemon resolved, with forward slashes: an answer never
// carries a folder of the computer the daemon runs on.
type ProjectFileEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// ProjectFilesResult is the answer of project.files.
type ProjectFilesResult struct {
	ProjectID string             `json:"projectId,omitempty"`
	SessionID string             `json:"sessionId,omitempty"`
	Entries   []ProjectFileEntry `json:"entries"`
	// Truncated reports that the entry cap stopped the listing early.
	Truncated bool `json:"truncated,omitempty"`
}

// ProjectFileReadParams is the payload of project.file.read. Path is relative
// to the folder the daemon resolved for ProjectID or SessionID.
type ProjectFileReadParams struct {
	ProjectID string `json:"projectId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Path      string `json:"path"`
	MaxBytes  int    `json:"maxBytes,omitempty"`
}

// ProjectFileContent is the answer of project.file.read. A file that is not
// text comes back with Binary set and no Content at all: a garbled transcript
// is worth less than none.
type ProjectFileContent struct {
	ProjectID string `json:"projectId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	// Size is the size of the file on disk, which is larger than the content
	// when the read was cut at the byte limit.
	Size      int64 `json:"size"`
	Truncated bool  `json:"truncated,omitempty"`
	Binary    bool  `json:"binary,omitempty"`
}

// Account is one added account of a coding agent: a name for a settings folder
// of that agent. HoneyComb keeps the folder, the agent keeps everything inside
// it; no credential of an account ever passes through HoneyComb.
type Account struct {
	// ID is a random identifier the daemon minted. It is never user input and it
	// names the settings folder of the account.
	ID string `json:"id"`
	// Agent is the provider id of the coding agent the account belongs to.
	Agent string `json:"agent"`
	// Name is what the user calls the account.
	Name string `json:"name"`
	// CreatedAt is when the account was added.
	CreatedAt time.Time `json:"createdAt"`
}

// AccountAgent is one coding agent of account.list: whether it keeps two
// sign-ins apart, and the accounts that were added for it.
type AccountAgent struct {
	// ID is the provider id of the agent.
	ID string `json:"id"`
	// DisplayName is the human readable name of the agent.
	DisplayName string `json:"displayName"`
	// Supported reports that the agent documents a variable pointing it at its
	// settings folder, which is what keeps two accounts apart.
	Supported bool `json:"supported"`
	// ConfigEnv is that variable. Empty when the agent offers no accounts.
	ConfigEnv string `json:"configEnv,omitempty"`
	// LoginHint says what the person does inside the sign-in terminal.
	LoginHint string `json:"loginHint,omitempty"`
	// Docs is where the agent documents that variable, so a shell can show where
	// the promise comes from.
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

// AccountAdd is the payload of account.add.
type AccountAdd struct {
	// Agent is the provider id the account belongs to.
	Agent string `json:"agent"`
	// Name is what the user calls the account.
	Name string `json:"name"`
}

// AccountRename is the payload of account.rename.
type AccountRename struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AccountRemove is the payload of account.remove. A call without Confirm removes
// nothing and deletes nothing: it only reports the conversations that still use
// the account and where its settings folder is. A call with Confirm removes the
// account, stops what runs in it, and DeleteFolder also removes its settings
// folder.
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
	// FolderError says why the folder is still at Folder. The account is removed
	// either way.
	FolderError string `json:"folderError,omitempty"`
}

// AccountLogin is the answer of account.login: the sign-in of one account, as
// the daemon starts it. A shell shows Command, Args and Hint and then asks
// pty.start for a terminal with AccountID, so the environment of the sign-in
// stays with the daemon.
type AccountLogin struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Agent       string `json:"agent"`
	// Command is the executable of the agent that signs in.
	Command string `json:"command"`
	// Args are its arguments.
	Args []string `json:"args,omitempty"`
	// Folder is the settings folder the daemon points the agent at.
	Folder string `json:"folder"`
	// Hint tells the person what to do inside the program.
	Hint string `json:"hint"`
}

// ACP agent sources reported by ACPAgentInfo.Source.
const (
	// ACPSourceBuiltin marks an agent from the bundled catalog.
	ACPSourceBuiltin = "builtin"
	// ACPSourceRemote marks an agent merged from a remote registry.
	ACPSourceRemote = "remote"
	// ACPSourceCustom marks an agent the user registered.
	ACPSourceCustom = "custom"
)

// ACPAgentInfo is one ACP agent of acp.list and acp.registry.search.
type ACPAgentInfo struct {
	// ID is the stable provider identifier.
	ID string `json:"id"`
	// DisplayName is the human readable agent name.
	DisplayName string `json:"displayName"`
	// Description is a short human readable summary.
	Description string `json:"description,omitempty"`
	// Command is the executable that speaks ACP on stdio.
	Command string `json:"command"`
	// Args are the arguments that start the agent in ACP mode.
	Args []string `json:"args,omitempty"`
	// InstallHint describes how to install the agent CLI.
	InstallHint string `json:"installHint,omitempty"`
	// NeedsConnector reports that Command is a separate program which speaks ACP
	// for the agent. Installed is about that program.
	NeedsConnector bool `json:"needsConnector,omitempty"`
	// AgentFound reports whether the agent behind the connector is installed.
	AgentFound bool `json:"agentFound,omitempty"`
	// AgentHint is the command that installs the agent behind the connector.
	AgentHint string `json:"agentHint,omitempty"`
	// Installing reports that acp.install is at work on the connector.
	Installing bool `json:"installing,omitempty"`
	// InstallError says why the last acp.install failed.
	InstallError string `json:"installError,omitempty"`
	// Homepage is the project URL.
	Homepage string `json:"homepage,omitempty"`
	// Icon is the provider logo URL the official ACP Registry publishes.
	Icon string `json:"icon,omitempty"`
	// Tags are the keywords the agent matches in a registry search.
	Tags []string `json:"tags,omitempty"`
	// Category groups the agent, for example "core" or "custom".
	Category string `json:"category,omitempty"`
	// Featured marks catalog entries the host surfaces first.
	Featured bool `json:"featured,omitempty"`
	// Installed reports whether Command was found on the daemon host.
	Installed bool `json:"installed"`
	// Source records where the agent came from: builtin, remote or custom.
	Source string `json:"source,omitempty"`
	// Custom reports whether the agent was registered by the user.
	Custom bool `json:"custom"`
	// Standard reports whether the agent is one of the built-in providers the
	// daemon declares out of the box.
	Standard bool `json:"standard"`
	// SupportsSessionLoad reports whether the agent accepts session/load.
	SupportsSessionLoad bool `json:"supportsSessionLoad"`
	// SupportsDynamicMCP reports whether mcpServers can be sent in session/new.
	SupportsDynamicMCP bool `json:"supportsDynamicMCP"`
	// SupportsModelSelection reports whether a model can be selected.
	SupportsModelSelection bool `json:"supportsModelSelection"`
	// SupportsThoughtLevel reports whether a reasoning effort can be selected.
	SupportsThoughtLevel bool `json:"supportsThoughtLevel"`
	// Protocol is the ACP protocol version range the agent declares. It is
	// empty for an agent that declares none, which negotiates the host default.
	Protocol protocol.ACPProtocolSpec `json:"protocol,omitzero"`
	// EnvOverrides is the environment the agent process may start with. Every
	// L2 and L3 value arrives masked: a read model shows which variable is set
	// and which secret reference backs it, never the credential itself.
	EnvOverrides protocol.EnvOverrides `json:"envOverrides,omitempty"`
}

// ACPCustomAgent is the payload of acp.register: an ACP executable the daemon
// adds to its provider matrix and to its agent catalog.
type ACPCustomAgent struct {
	ID                     string            `json:"id"`
	DisplayName            string            `json:"displayName,omitempty"`
	Description            string            `json:"description,omitempty"`
	Command                string            `json:"command"`
	Args                   []string          `json:"args,omitempty"`
	Env                    map[string]string `json:"env,omitempty"`
	SupportsSessionLoad    bool              `json:"supportsSessionLoad,omitempty"`
	SupportsDynamicMCP     bool              `json:"supportsDynamicMCP,omitempty"`
	SupportsModelSelection bool              `json:"supportsModelSelection,omitempty"`
	SupportsThoughtLevel   bool              `json:"supportsThoughtLevel,omitempty"`
}

// ACPRegistrySearchParams is the payload of acp.registry.search.
type ACPRegistrySearchParams struct {
	// Query matches the id, name, description, command, category and tags.
	Query string `json:"query,omitempty"`
	// Tags requires every listed tag.
	Tags []string `json:"tags,omitempty"`
	// Category limits the answer to one category.
	Category string `json:"category,omitempty"`
	// InstalledOnly limits the answer to agents found on the daemon host.
	InstalledOnly bool `json:"installedOnly,omitempty"`
	// Limit caps the number of results. Zero returns every match.
	Limit int `json:"limit,omitempty"`
}

// ACPRemoveResult acknowledges acp.remove with the id it removed.
type ACPRemoveResult struct {
	OK bool   `json:"ok"`
	ID string `json:"id"`
}

// Subscription plan kinds honeycombd understands.
const (
	SubscriptionKindMagpie      = "magpie"
	SubscriptionKindOpenAI      = "openai"
	SubscriptionKindAnthropic   = "anthropic"
	SubscriptionKindGemini      = "gemini"
	SubscriptionKindOpenRouter  = "openrouter"
	SubscriptionKindDeepSeek    = "deepseek"
	SubscriptionKindCopilot     = "copilot"
	SubscriptionKindOpenCodeGo  = "opencodego"
	SubscriptionKindCommandCode = "commandcode"
	SubscriptionKindOpenKodo    = "openkodo"
	SubscriptionKindCustom      = "custom"
)

// Subscription auth types. A plan is either a scheme subscription credential
// (for example OpenCode Go, Command Code, OpenKodo or GitHub Copilot) or a
// direct vendor or gateway API key (for example OpenAI or a Magpie gateway).
// Plans stored before this classification existed carry no authType and the
// daemon infers it from the kind and credential shape.
const (
	SubscriptionAuthTypeSubscription = "subscription"
	SubscriptionAuthTypeAPIKey       = "api_key"
)

// ModelInfo is one selectable model of a subscription plan.
type ModelInfo struct {
	// ID is the model identifier sent to the provider.
	ID string `json:"id"`
	// DisplayName is the human readable model name.
	DisplayName string `json:"displayName"`
	// PlanID and PlanName name the subscription that offers the model.
	PlanID   string `json:"planId,omitempty"`
	PlanName string `json:"planName,omitempty"`
	// Kind and WireProtocol are the vendor and protocol of the plan.
	Kind         string `json:"kind,omitempty"`
	WireProtocol string `json:"wireProtocol,omitempty"`
	// AuthType separates a subscription or gateway credential from a direct
	// vendor API key: SubscriptionAuthTypeSubscription or
	// SubscriptionAuthTypeAPIKey.
	AuthType string `json:"authType,omitempty"`
	// ContextWindow is the advertised context size in tokens. Zero means the
	// provider advertised none.
	ContextWindow int `json:"contextWindow,omitempty"`
	// SupportsThinking reports whether the model accepts reasoning requests.
	SupportsThinking bool `json:"supportsThinking,omitempty"`
	// IsGroup marks a Magpie group/* model that fans out to several upstream
	// models.
	IsGroup bool `json:"isGroup"`
}

// UnmarshalJSON accepts either a plain model id string or a model object, so a
// hand written plan document can list models as ["gpt-4o"].
func (m *ModelInfo) UnmarshalJSON(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(raw, &id); err != nil {
			return err
		}
		*m = ModelInfo{ID: strings.TrimSpace(id)}
		return nil
	}
	type modelInfoAlias ModelInfo
	var decoded modelInfoAlias
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*m = ModelInfo(decoded)
	return nil
}

// SubscriptionPlanInfo is one stored subscription plan. A read never carries
// the raw credential: HasCredential reports that one is stored and
// CredentialPreview shows a masked hint such as "sk-...abcd".
type SubscriptionPlanInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	WireProtocol string `json:"wireProtocol"`
	// AuthType separates a subscription or gateway credential from a direct
	// vendor API key: SubscriptionAuthTypeSubscription or
	// SubscriptionAuthTypeAPIKey.
	AuthType string `json:"authType,omitempty"`
	// AuthPolicy is the credential path the vendor allows: direct_key,
	// oauth_direct_and_acp or acp_only. A daemon that predates it sends none,
	// which reads as direct_key.
	AuthPolicy string `json:"authPolicy,omitempty"`
	// ZDR reports whether the plan asks its endpoint for zero data retention.
	ZDR bool `json:"zdr,omitempty"`
	// Protocol is the wire protocol the plan sends, an alias of WireProtocol so
	// a multi-protocol vendor such as OpenKodo can switch it.
	Protocol      string      `json:"protocol,omitempty"`
	BaseURL       string      `json:"baseUrl"`
	Models        []ModelInfo `json:"models"`
	Enabled       bool        `json:"enabled"`
	DefaultModel  string      `json:"defaultModel,omitempty"`
	HasCredential bool        `json:"hasCredential"`
	// CredentialPreview is a masked hint of the stored credential, for example
	// "sk-...abcd", never the credential itself.
	CredentialPreview string `json:"credentialPreview,omitempty"`
	// CredentialState tells the desktop whether the plan credential is usable,
	// needs to be entered again because the master key is unavailable, or is
	// absent (for example a plan that authenticates through its own ACP login).
	CredentialState string `json:"credentialState,omitempty"`
}

// Credential states a subscription plan read model reports.
const (
	CredentialStateNone         = "none"
	CredentialStateStored       = "stored"
	CredentialStateNeedsReentry = "needs_reentry"
)

// CredentialStoreStatus is the response of credentials.status. It tells the
// desktop whether the master key lives in the OS keychain or fell back to the
// local key file, and whether stored credentials need to be entered again.
type CredentialStoreStatus struct {
	// Backend is "keychain" or "key_file".
	Backend string `json:"backend"`
	// Fallback is true when the OS keychain was unavailable and the daemon uses
	// the local 0600 key file instead.
	Fallback bool `json:"fallback"`
	// State is "ready", "key_missing" or "corrupt".
	State string `json:"state"`
	// Ready reports whether the encrypted credential file can be read.
	Ready bool `json:"ready"`
	// NeedsReentry reports that stored credentials cannot be decrypted until
	// the master key is restored or the user enters them again.
	NeedsReentry bool `json:"needsReentry"`
	// Message is a diagnostic hint, empty when the store is ready.
	Message string `json:"message,omitempty"`
}

// SubscriptionUpsertParams is the payload of subscriptions.upsert. Fields left
// empty keep the value already stored for the plan; a new plan needs Kind and
// either a credential or the custom kind.
type SubscriptionUpsertParams struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Kind         string `json:"kind,omitempty"`
	WireProtocol string `json:"wireProtocol,omitempty"`
	// AuthType separates a subscription or gateway credential from a direct
	// vendor API key. Left empty it keeps the stored classification, and a new
	// plan without one is classified by kind.
	AuthType string `json:"authType,omitempty"`
	// AuthPolicy overrides the inferred credential policy of the kind.
	AuthPolicy string `json:"authPolicy,omitempty"`
	// ZDR asks a zero data retention endpoint (Command Code) to keep no data.
	ZDR bool `json:"zdr,omitempty"`
	// Protocol is an alias of WireProtocol for multi-protocol vendors such as
	// OpenKodo (openai-responses, openai, anthropic).
	Protocol     string            `json:"protocol,omitempty"`
	BaseURL      string            `json:"baseUrl,omitempty"`
	APIKey       string            `json:"apiKey,omitempty"`
	AccessToken  string            `json:"accessToken,omitempty"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`
	Models       []ModelInfo       `json:"models,omitempty"`
	// Enabled defaults to true for a new plan and keeps the stored value for an
	// existing one.
	Enabled      *bool  `json:"enabled,omitempty"`
	DefaultModel string `json:"defaultModel,omitempty"`
}

// SubscriptionDeleteResult acknowledges subscriptions.delete and reports the
// WorkBee model selection that remains afterwards.
type SubscriptionDeleteResult struct {
	OK           bool   `json:"ok"`
	ID           string `json:"id"`
	WorkBeeModel string `json:"workbeeModel"`
}

// WorkBeeModelState is the WorkBee model selection of workbee.model.get and
// workbee.model.set. An empty Model means the daemon uses no subscription
// model.
type WorkBeeModelState struct {
	Model  string `json:"model"`
	PlanID string `json:"planId"`
}

// ACPAgents returns every ACP agent the daemon can drive, with the agents
// found on its host marked installed.
func (b *rpcBase) ACPAgents(ctx context.Context) ([]ACPAgentInfo, error) {
	var out []ACPAgentInfo
	return out, b.callInto(ctx, MethodACPList, nil, &out)
}

// ACPRegistrySearch searches the ACP agent catalog.
func (b *rpcBase) ACPRegistrySearch(ctx context.Context, params ACPRegistrySearchParams) ([]ACPAgentInfo, error) {
	var out []ACPAgentInfo
	return out, b.callInto(ctx, MethodACPRegistrySearch, params, &out)
}

// ACPRegister registers one custom ACP agent and returns its catalog entry.
func (b *rpcBase) ACPRegister(ctx context.Context, spec ACPCustomAgent) (ACPAgentInfo, error) {
	var out ACPAgentInfo
	return out, b.callInto(ctx, MethodACPRegister, spec, &out)
}

// ACPRemove removes one custom ACP agent.
func (b *rpcBase) ACPRemove(ctx context.Context, id string) (ACPRemoveResult, error) {
	if strings.TrimSpace(id) == "" {
		return ACPRemoveResult{}, fmt.Errorf("%w: agent id is required", ErrInvalidConfig)
	}
	var out ACPRemoveResult
	return out, b.callInto(ctx, MethodACPRemove, map[string]string{"id": id}, &out)
}

// Subscriptions returns every stored subscription plan with its credential
// masked.
func (b *rpcBase) Subscriptions(ctx context.Context) ([]SubscriptionPlanInfo, error) {
	var out []SubscriptionPlanInfo
	return out, b.callInto(ctx, MethodSubscriptionsList, nil, &out)
}

// UpsertSubscription stores or updates one subscription plan.
func (b *rpcBase) UpsertSubscription(ctx context.Context, params SubscriptionUpsertParams) (SubscriptionPlanInfo, error) {
	var out SubscriptionPlanInfo
	return out, b.callInto(ctx, MethodSubscriptionsUpsert, params, &out)
}

// ImportSubscriptions imports one or more subscription plans from raw JSON and
// returns every stored plan with its credential masked.
func (b *rpcBase) ImportSubscriptions(ctx context.Context, rawJSON string) ([]SubscriptionPlanInfo, error) {
	var out []SubscriptionPlanInfo
	return out, b.callInto(ctx, MethodSubscriptionsImport, map[string]string{"rawJson": rawJSON}, &out)
}

// DeleteSubscription removes one subscription plan.
func (b *rpcBase) DeleteSubscription(ctx context.Context, id string) (SubscriptionDeleteResult, error) {
	if strings.TrimSpace(id) == "" {
		return SubscriptionDeleteResult{}, fmt.Errorf("%w: subscription id is required", ErrInvalidConfig)
	}
	var out SubscriptionDeleteResult
	return out, b.callInto(ctx, MethodSubscriptionsDelete, map[string]string{"id": id}, &out)
}

// DiscoverSubscriptionModels refreshes the model list of one plan from its
// provider and returns every model afterwards.
func (b *rpcBase) DiscoverSubscriptionModels(ctx context.Context, planID string) ([]ModelInfo, error) {
	if strings.TrimSpace(planID) == "" {
		return nil, fmt.Errorf("%w: subscription id is required", ErrInvalidConfig)
	}
	var out []ModelInfo
	return out, b.callInto(ctx, MethodSubscriptionsDiscover, map[string]string{"planId": planID}, &out)
}

// SubscriptionModels returns every model of the enabled subscription plans.
func (b *rpcBase) SubscriptionModels(ctx context.Context) ([]ModelInfo, error) {
	var out []ModelInfo
	return out, b.callInto(ctx, MethodSubscriptionsModels, nil, &out)
}

// WorkBeeModel returns the selected WorkBee model.
func (b *rpcBase) WorkBeeModel(ctx context.Context) (WorkBeeModelState, error) {
	var out WorkBeeModelState
	return out, b.callInto(ctx, MethodWorkBeeModelGet, nil, &out)
}

// SetWorkBeeModel selects the WorkBee model. An empty model resets the
// selection.
func (b *rpcBase) SetWorkBeeModel(ctx context.Context, model string) (WorkBeeModelState, error) {
	var out WorkBeeModelState
	return out, b.callInto(ctx, MethodWorkBeeModelSet, map[string]string{"model": model}, &out)
}

// CredentialsStatus reports where plan credentials are stored and whether the
// encrypted file needs the credentials to be entered again.
func (b *rpcBase) CredentialsStatus(ctx context.Context) (CredentialStoreStatus, error) {
	var out CredentialStoreStatus
	return out, b.callInto(ctx, MethodCredentialsStatus, nil, &out)
}

// Projects returns every registered project.
func (b *rpcBase) Projects(ctx context.Context) ([]Project, error) {
	var out []Project
	return out, b.callInto(ctx, MethodProjectList, nil, &out)
}

// Sessions returns the agent sessions of a project, or of every project when
// projectID is empty. It lists the sessions of projects alone, as it always
// did: SessionListWith lists the sessions a native bot runs as well.
func (b *rpcBase) Sessions(ctx context.Context, projectID string) ([]Session, error) {
	return b.SessionListWith(ctx, SessionListParams{ProjectID: projectID})
}

// SessionWorkGroupsParams is the payload of session.workgroups.
type SessionWorkGroupsParams struct {
	SessionID string `json:"sessionId"`
	Limit     int    `json:"limit,omitempty"`
}

// SessionMessages returns the transcript of one session.
func (b *rpcBase) SessionMessages(ctx context.Context, sessionID string) ([]SessionMessage, error) {
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	var out []SessionMessage
	return out, b.callInto(ctx, MethodSessionMessages, map[string]string{"sessionId": sessionID}, &out)
}

// SessionWorkGroups returns the persisted turn work groups of one session,
// oldest first. A limit of 0 or less returns all persisted groups.
func (b *rpcBase) SessionWorkGroups(ctx context.Context, sessionID string, limit int) ([]protocol.TurnWorkGroup, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	var out []protocol.TurnWorkGroup
	return out, b.callInto(ctx, MethodSessionWorkGroups, SessionWorkGroupsParams{SessionID: sessionID, Limit: limit}, &out)
}

// SendMessage posts a message to one session.
func (b *rpcBase) SendMessage(ctx context.Context, send SessionSend) (SessionMessage, error) {
	var out SessionMessage
	return out, b.callInto(ctx, MethodSessionSend, send, &out)
}

// SessionAttachment returns one image stored for a session message.
func (b *rpcBase) SessionAttachment(ctx context.Context, sessionID, attachmentID string) (SessionAttachmentData, error) {
	params := map[string]string{"sessionId": sessionID, "attachmentId": attachmentID}
	var out SessionAttachmentData
	return out, b.callInto(ctx, MethodSessionAttachment, params, &out)
}

// RenameSession changes the title of one session and returns the session.
func (b *rpcBase) RenameSession(ctx context.Context, rename SessionRename) (Session, error) {
	if strings.TrimSpace(rename.SessionID) == "" {
		return Session{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(rename.Title) == "" {
		return Session{}, fmt.Errorf("%w: title is required", ErrInvalidConfig)
	}
	var out Session
	return out, b.callInto(ctx, MethodSessionRename, rename, &out)
}

// ConfigureSession picks options of the agent for one session.
func (b *rpcBase) ConfigureSession(ctx context.Context, configure SessionConfigure) (Session, error) {
	if strings.TrimSpace(configure.SessionID) == "" {
		return Session{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	var out Session
	return out, b.callInto(ctx, MethodSessionConfigure, configure, &out)
}

// AgentOptions returns what an agent lets its user pick. The first question
// starts the agent, which takes a few seconds.
func (b *rpcBase) AgentOptions(ctx context.Context, params AgentOptionsParams) ([]AgentOption, error) {
	if strings.TrimSpace(params.Agent) == "" {
		return nil, fmt.Errorf("%w: agent id is required", ErrInvalidConfig)
	}
	var out []AgentOption
	return out, b.callInto(ctx, MethodAgentOptions, params, &out)
}

// DeleteSession removes one session after stopping its agent. A session that
// owns a working copy holding unsaved work is kept, and the answer asks for the
// decision DeleteSessionWith carries.
func (b *rpcBase) DeleteSession(ctx context.Context, sessionID string) (SessionDeleteResult, error) {
	return b.DeleteSessionWith(ctx, SessionDeleteRequest{SessionID: sessionID})
}

// DeleteSessionWith removes one session and says what happens to the working
// copy it owns.
func (b *rpcBase) DeleteSessionWith(ctx context.Context, request SessionDeleteRequest) (SessionDeleteResult, error) {
	if strings.TrimSpace(request.SessionID) == "" {
		return SessionDeleteResult{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	switch request.Worktree {
	case "", SessionWorktreeKeep, SessionWorktreeDiscard:
	default:
		return SessionDeleteResult{}, fmt.Errorf("%w: worktree %q is unknown", ErrInvalidConfig, request.Worktree)
	}
	var out SessionDeleteResult
	return out, b.callInto(ctx, MethodSessionDelete, request, &out)
}

// CheckSessionWorktree says whether a project can give a new session a working
// copy, or what deleting a session would do to the copy it owns.
func (b *rpcBase) CheckSessionWorktree(ctx context.Context, params SessionWorktreeCheck) (SessionWorktreeReport, error) {
	if strings.TrimSpace(params.ProjectID) == "" && strings.TrimSpace(params.SessionID) == "" {
		return SessionWorktreeReport{}, fmt.Errorf("%w: project id or session id is required", ErrInvalidConfig)
	}
	var out SessionWorktreeReport
	return out, b.callInto(ctx, MethodSessionWorktreeCheck, params, &out)
}

// AgentDispatch tells whether agents may hand work to each other.
func (b *rpcBase) AgentDispatch(ctx context.Context) (AgentDispatch, error) {
	var out AgentDispatch
	return out, b.callInto(ctx, MethodAgentDispatchGet, nil, &out)
}

// SetAgentDispatch turns handing work to other agents on or off.
func (b *rpcBase) SetAgentDispatch(ctx context.Context, enabled bool) (AgentDispatch, error) {
	var out AgentDispatch
	return out, b.callInto(ctx, MethodAgentDispatchSet, AgentDispatch{Enabled: enabled}, &out)
}

// Bots returns every bot this computer knows. It is the unfiltered form of
// BotList, kept for the callers that predate the native bots.
func (b *rpcBase) Bots(ctx context.Context) ([]BotInfo, error) {
	return b.BotList(ctx, BotListParams{})
}

// Notifications returns the notification feed, newest first.
func (b *rpcBase) Notifications(ctx context.Context, limit int) ([]NotificationItem, error) {
	var out []NotificationItem
	return out, b.callInto(ctx, MethodNotificationsList, map[string]int{"limit": limit}, &out)
}

// PluginContributionList returns every plugin with its contributions.
func (b *rpcBase) PluginContributionList(ctx context.Context) ([]PluginContributions, error) {
	var out []PluginContributions
	return out, b.callInto(ctx, MethodPluginContributions, nil, &out)
}

// StartPTY starts a pseudo-terminal.
func (b *rpcBase) StartPTY(ctx context.Context, start PTYStart) (PTYSession, error) {
	var out PTYSession
	return out, b.callInto(ctx, MethodPTYStart, start, &out)
}

// ClosePTY closes a pseudo-terminal.
func (b *rpcBase) ClosePTY(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: a terminal id is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodPTYClose, map[string]string{"id": id})
	return err
}

// ProjectFiles lists the files and folders of one registered project, or of one
// session of it. Every path in the answer is relative: a caller of this package
// never learns where the project sits on the daemon machine.
func (b *rpcBase) ProjectFiles(ctx context.Context, params ProjectFilesParams) (ProjectFilesResult, error) {
	var out ProjectFilesResult
	return out, b.callInto(ctx, MethodProjectFiles, params, &out)
}

// ProjectFileRead returns the text of one file of a registered project, or of
// one session of it.
func (b *rpcBase) ProjectFileRead(ctx context.Context, params ProjectFileReadParams) (ProjectFileContent, error) {
	var out ProjectFileContent
	return out, b.callInto(ctx, MethodProjectFileRead, params, &out)
}

// Accounts returns the coding agents with the accounts added to them, and
// whether an agent can keep two of its sign-ins apart at all.
func (b *rpcBase) Accounts(ctx context.Context) (AccountList, error) {
	var out AccountList
	return out, b.callInto(ctx, MethodAccountList, nil, &out)
}

// AddAccount adds one account for a coding agent.
func (b *rpcBase) AddAccount(ctx context.Context, add AccountAdd) (Account, error) {
	if strings.TrimSpace(add.Agent) == "" {
		return Account{}, fmt.Errorf("%w: agent id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(add.Name) == "" {
		return Account{}, fmt.Errorf("%w: account name is required", ErrInvalidConfig)
	}
	var out Account
	return out, b.callInto(ctx, MethodAccountAdd, add, &out)
}

// RenameAccount renames one added account.
func (b *rpcBase) RenameAccount(ctx context.Context, rename AccountRename) (Account, error) {
	if strings.TrimSpace(rename.ID) == "" {
		return Account{}, fmt.Errorf("%w: account id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(rename.Name) == "" {
		return Account{}, fmt.Errorf("%w: account name is required", ErrInvalidConfig)
	}
	var out Account
	return out, b.callInto(ctx, MethodAccountRename, rename, &out)
}

// RemoveAccount removes one added account. A call without Confirm only answers
// the conversations that still use it and where its settings folder is; a call
// with Confirm removes the account, stops what runs in it, and DeleteFolder also
// removes its settings folder.
func (b *rpcBase) RemoveAccount(ctx context.Context, remove AccountRemove) (AccountRemoveResult, error) {
	if strings.TrimSpace(remove.ID) == "" {
		return AccountRemoveResult{}, fmt.Errorf("%w: account id is required", ErrInvalidConfig)
	}
	var out AccountRemoveResult
	return out, b.callInto(ctx, MethodAccountRemove, remove, &out)
}

// AccountLogin returns the sign-in command of one account.
func (b *rpcBase) AccountLogin(ctx context.Context, accountID string) (AccountLogin, error) {
	if strings.TrimSpace(accountID) == "" {
		return AccountLogin{}, fmt.Errorf("%w: account id is required", ErrInvalidConfig)
	}
	var out AccountLogin
	return out, b.callInto(ctx, MethodAccountLogin, map[string]string{"accountId": accountID}, &out)
}

// callInto sends one call and decodes its result into out.
func (b *rpcBase) callInto(ctx context.Context, method string, params any, out any) error {
	raw, err := b.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("%w: empty result", ErrRPC)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode result: %v", ErrRPC, err)
	}
	return nil
}
