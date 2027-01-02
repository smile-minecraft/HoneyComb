// Package daemonlink connects the Studio window to a local honeycombd: it
// reads the read models over the unix socket JSON-RPC endpoint, follows the
// gateway event stream, and streams pseudo-terminals over /pty/{id}.
//
// The desktop module talks to the daemon only through this wire contract; it
// never imports the daemon, the HiveWork engine or a database driver. The
// types below mirror the JSON the daemon answers with.
package daemonlink

import (
	"encoding/json"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC methods of the Studio read models.
const (
	MethodHealth            = "system.health"
	MethodCapabilities      = "system.capabilities"
	MethodBadgeState        = "notifications.badge_state"
	MethodMarkRead          = "notifications.mark_read"
	MethodNotificationsList = "notifications.list"
	MethodNotificationsPush = "notifications.push"
	MethodWorkList          = "work.list"
	MethodWorkCreate        = "work.create"
	MethodWorkUpdate        = "work.update"
	MethodProjectList       = "project.list"
	MethodProjectRegister   = "project.register"
	MethodProjectRemove     = "project.remove"
	MethodSessionList       = "session.list"
	MethodSessionCreate     = "session.create"
	MethodSessionMessages   = "session.messages"
	MethodSessionWorkGroups = "session.workgroups"
	// MethodSessionAttachment returns the bytes of one image of a session
	// message. The daemon serves it on the local socket alone.
	MethodSessionAttachment   = "session.attachment"
	MethodSessionSend         = "session.send"
	MethodBotList             = "bot.list"
	MethodUsageGet            = "usage.get"
	MethodUsageReport         = "usage.report"
	MethodPluginList          = "plugin.list"
	MethodPluginContributions = "plugin.contributions"
	MethodPluginRender        = "plugin.render"
	MethodPluginCommand       = "plugin.command"
	MethodThemeGet            = "theme.get"
	MethodThemeSet            = "theme.set"
	MethodPTYStart            = "pty.start"
	MethodPTYClose            = "pty.close"
	MethodListEvents          = "gateway.listEvents"
	MethodSystemShutdown      = "system.shutdown"
)

// Session kinds of Session.Kind, as the daemon reports them.
const (
	// SessionKindProject is a conversation of a project.
	SessionKindProject = "project"
	// SessionKindBot is the session a native bot runs.
	SessionKindBot = "bot"
)

// JSON-RPC error codes the link reacts to.
const (
	CodeMethodNotFound = -32601
	CodeNotFound       = -32004
)

// Health is the answer of system.health.
type Health struct {
	Status          string     `json:"status"`
	OK              bool       `json:"ok"`
	ProtocolVersion string     `json:"protocolVersion"`
	Version         string     `json:"version"`
	UptimeSeconds   float64    `json:"uptimeSeconds"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	ListenAddr      string     `json:"listenAddr,omitempty"`
	// Managed tells that a desktop shell started the daemon and ends it.
	Managed bool `json:"managed,omitempty"`
}

// Project is one registered project of project.list.
type Project struct {
	ID        string    `json:"id"`
	DomainID  string    `json:"domainId"`
	RootPath  string    `json:"rootPath"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ProjectRemoveResult acknowledges project.remove.
type ProjectRemoveResult struct {
	OK       bool   `json:"ok"`
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	RootPath string `json:"rootPath,omitempty"`
}

// WorkCreateInput is the payload of work.create when supplying optional
// description (objective) and priority fields.
type WorkCreateInput struct {
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Objective string `json:"objective,omitempty"`
	Priority  string `json:"priority,omitempty"`
}

// WorkUpdateInput is the payload of work.update for editing a work item's
// title, description (objective), priority, or status.
type WorkUpdateInput struct {
	WorkID          string  `json:"workId"`
	ExpectedVersion int     `json:"expectedVersion"`
	Title           *string `json:"title,omitempty"`
	Objective       *string `json:"objective,omitempty"`
	Priority        *string `json:"priority,omitempty"`
	Status          *string `json:"status,omitempty"`
}

// Work is one HiveWork item of work.list.
type Work struct {
	WorkID          string    `json:"workId"`
	ProjectID       string    `json:"projectId"`
	Kind            string    `json:"kind"`
	WorkType        string    `json:"workType"`
	Title           string    `json:"title"`
	Status          string    `json:"status"`
	Owner           string    `json:"owner,omitempty"`
	WorkerSessionID string    `json:"workerSessionId,omitempty"`
	Priority        string    `json:"priority"`
	ParentID        string    `json:"parentId,omitempty"`
	Objective       string    `json:"objective,omitempty"`
	Acceptance      []string  `json:"acceptance"`
	ScopePaths      []string  `json:"scopePaths"`
	Risk            string    `json:"risk,omitempty"`
	WorktreePath    string    `json:"worktreePath,omitempty"`
	BranchName      string    `json:"branchName,omitempty"`
	DependsOn       []string  `json:"dependsOn"`
	Version         int       `json:"version"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// Session is one agent session of session.list.
type Session struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Tier      string `json:"tier"`
	Running   bool   `json:"running"`
	// Kind is SessionKindProject for a conversation of a project and
	// SessionKindBot for the session a native bot runs. Empty is the kind of an
	// earlier daemon, which only knew project sessions.
	Kind string `json:"kind,omitempty"`
	// BotID is the bot whose session this is, when Kind is SessionKindBot.
	BotID string `json:"botId,omitempty"`
	Agent string `json:"agent,omitempty"`
	// Account is the added account the session runs in. Empty is the default
	// account of its agent: the sign-in this computer already has.
	Account string `json:"account,omitempty"`
	// Options are the values the user picked for the options of the agent,
	// as session.configure and session.create set them.
	Options map[string]string `json:"options,omitempty"`
	// Worktree is the working copy this session owns, when it has one.
	Worktree *SessionWorktree `json:"worktree,omitempty"`
	// SharedWorktree is the working copy of another session this one works in
	// without owning it.
	SharedWorktree *SessionWorktree `json:"sharedWorktree,omitempty"`
	// ParentID is the session whose agent dispatched this one, empty for a
	// session a person started.
	ParentID     string    `json:"parentId,omitempty"`
	MessageCount int       `json:"messageCount"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	// Waiting is whether the agent waits for an answer of the user. session.list
	// does not say, so Load asks each running session.
	Waiting bool `json:"-"`
}

// SessionAttachment is one file stored for a session message. The transcript
// holds only this reference: the bytes come from session.attachment. An older
// daemon may omit Name, and an older client sends an image with none.
type SessionAttachment struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mimeType"`
	Bytes    int    `json:"bytes"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// SessionAttachmentData is the answer of session.attachment: one stored file
// with the base64 of its bytes.
type SessionAttachmentData struct {
	SessionID  string            `json:"sessionId"`
	Attachment SessionAttachment `json:"attachment"`
	Data       string            `json:"data"`
}

// SessionAttachmentDraft is one file a caller sends with session.send. The
// daemon reads the bytes before anything else, so Name and MIMEType are only
// labels; an image sent without them, as older clients do, still arrives as
// the picture its bytes hold.
type SessionAttachmentDraft struct {
	// Data is the base64 of the file.
	Data string `json:"data"`
	// Name is the file name the person attached, without a path.
	Name string `json:"name,omitempty"`
	// MIMEType is the type the window read from the file, when it knows one.
	MIMEType string `json:"mimeType,omitempty"`
}

// SessionMessage is one transcript entry of session.messages. A message may
// carry images and files, and a message of attachments alone has no text.
type SessionMessage struct {
	ID          string              `json:"id"`
	SessionID   string              `json:"sessionId"`
	Role        string              `json:"role"`
	Author      string              `json:"author"`
	Text        string              `json:"text"`
	Attachments []SessionAttachment `json:"attachments,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
}

// Notification is one entry of notifications.list.
type Notification struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Level     string    `json:"level"`
	ProjectID string    `json:"projectId,omitempty"`
	ChannelID string    `json:"channelId,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	Domain    string    `json:"domain,omitempty"`
	Alert     bool      `json:"alert,omitempty"`
	Read      bool      `json:"read,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Plugin is one plugin of plugin.contributions.
type Plugin struct {
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	Version     string                     `json:"version"`
	Runtime     string                     `json:"runtime"`
	State       string                     `json:"state"`
	Trusted     bool                       `json:"trusted"`
	Reason      string                     `json:"reason,omitempty"`
	Contributes protocol.PluginContributes `json:"contributes"`
}

// Enabled reports whether the plugin runtime is serving its contributions.
func (p Plugin) Enabled() bool { return p.State == "enabled" }

// ThemeState is the answer of theme.get.
type ThemeState struct {
	ID        string   `json:"id"`
	Available []string `json:"available,omitempty"`
}

// PTYSession is the answer of pty.start.
type PTYSession struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// PTYStart is the payload of pty.start.
type PTYStart struct {
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	// SessionID asks for the shell in the working copy of that session. It is
	// mutually exclusive with Dir.
	SessionID string            `json:"sessionId,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Cols      uint16            `json:"cols,omitempty"`
	Rows      uint16            `json:"rows,omitempty"`
	// AccountID asks for the sign-in of an added account instead of a command:
	// the command, the folder and the environment then come from the daemon,
	// and SessionID, Dir and Command may not be given with it.
	AccountID string `json:"accountId,omitempty"`
}

// Event is one entry of the gateway event stream.
type Event struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
	// BootID identifies the daemon boot that emitted the event. Sequence
	// numbers restart on every boot, so a changed BootID means the cursor has
	// to be rewound. Older daemons omit the field, which decodes to "", and a
	// missing BootID is never read as evidence of a restart.
	BootID string `json:"bootId,omitempty"`
}

// EventCursorReset reports that the stream detected a daemon boot change. The
// link has already rewound its cursor to zero when it reports the reset, so the
// host answers it by pulling a fresh genui.snapshot instead of trusting its
// previous sequence numbers.
type EventCursorReset struct {
	PreviousBootID string
	BootID         string
}

// StreamOptions configures SubscribeStream.
type StreamOptions struct {
	// AfterSeq is the sequence number to resume after; zero starts at the
	// beginning of the host's retained events.
	AfterSeq int64
	// OnCursorReset is called whenever protocol ShouldResetEventCursor
	// reports a daemon restart, either from the genui.snapshot probe before a
	// socket is opened or from the bootId an event carries. It runs
	// synchronously on the stream goroutine: the stream stops delivering
	// events until it returns, so the host hands the reset off to its own
	// loop (which pulls a fresh genui.snapshot) instead of blocking in it.
	OnCursorReset func(EventCursorReset)
	// OnConnected is called when the stream reaches the daemon and when it
	// loses it or finds none, once for every change. Like OnCursorReset it runs
	// on the stream goroutine.
	OnConnected func(connected bool)
}
