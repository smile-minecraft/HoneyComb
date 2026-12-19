package client

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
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
	// MethodSessionSend posts a message to one session.
	MethodSessionSend = "session.send"
	// MethodBotList returns the domain bots and whether an adapter serves them.
	MethodBotList = "bot.list"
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

// Session is one agent session of the Studio sidebar.
type Session struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"projectId"`
	Title        string    `json:"title"`
	Tier         string    `json:"tier"`
	Running      bool      `json:"running"`
	MessageCount int       `json:"messageCount"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// SessionCreate is the payload of session.create.
type SessionCreate struct {
	ID        string `json:"id,omitempty"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Tier      string `json:"tier,omitempty"`
	Running   bool   `json:"running,omitempty"`
}

// SessionMessage is one entry of a session transcript.
type SessionMessage struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Role      string    `json:"role"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
}

// SessionSend is the payload of session.send.
type SessionSend struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
	Author    string `json:"author,omitempty"`
	Role      string `json:"role,omitempty"`
}

// BotInfo is one domain bot of bot.list.
type BotInfo struct {
	ID       string   `json:"id"`
	Domain   string   `json:"domain"`
	Title    string   `json:"title"`
	Adapters []string `json:"adapters"`
	Online   bool     `json:"online"`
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
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Level     string    `json:"level"`
	ProjectID string    `json:"projectId,omitempty"`
	ChannelID string    `json:"channelId,omitempty"`
	Domain    string    `json:"domain,omitempty"`
	Alert     bool      `json:"alert,omitempty"`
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
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Cols    uint16            `json:"cols,omitempty"`
	Rows    uint16            `json:"rows,omitempty"`
}

// PTYSession is the answer of pty.start.
type PTYSession struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// Projects returns every registered project.
func (b *rpcBase) Projects(ctx context.Context) ([]engine.Project, error) {
	var out []engine.Project
	return out, b.callInto(ctx, MethodProjectList, nil, &out)
}

// Sessions returns the agent sessions of a project, or of every project when
// projectID is empty.
func (b *rpcBase) Sessions(ctx context.Context, projectID string) ([]Session, error) {
	var out []Session
	return out, b.callInto(ctx, MethodSessionList, map[string]string{"projectId": projectID}, &out)
}

// SessionMessages returns the transcript of one session.
func (b *rpcBase) SessionMessages(ctx context.Context, sessionID string) ([]SessionMessage, error) {
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	var out []SessionMessage
	return out, b.callInto(ctx, MethodSessionMessages, map[string]string{"sessionId": sessionID}, &out)
}

// SendMessage posts a message to one session.
func (b *rpcBase) SendMessage(ctx context.Context, send SessionSend) (SessionMessage, error) {
	var out SessionMessage
	return out, b.callInto(ctx, MethodSessionSend, send, &out)
}

// Bots returns the domain bots.
func (b *rpcBase) Bots(ctx context.Context) ([]BotInfo, error) {
	var out []BotInfo
	return out, b.callInto(ctx, MethodBotList, nil, &out)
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
