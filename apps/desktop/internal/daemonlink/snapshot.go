package daemonlink

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Snapshot is everything the Studio window reads from honeycombd at once.
// Missing lists the read models the daemon does not serve, so the window can
// say which panes fall back instead of failing as a whole.
type Snapshot struct {
	Health        Health
	Projects      []Project
	Work          []Work
	Sessions      []Session
	Bots          []NativeBot
	Notifications []Notification
	Badge         protocol.NotificationBadgeState
	Plugins       []Plugin
	Theme         ThemeState
	Agents        []ACPAgent
	Accounts      AccountList
	WorkBeeModel  string
	Missing       []string
}

// allNotifications is as many as the daemon keeps. The window lists all of
// them, so that everything it counts as unread can be read.
const allNotifications = 500

// Load reads every Studio read model. Health and the work list are required;
// any other read model an older daemon does not serve is recorded in Missing.
//
// While a SubscribeStream is connected on the Link, Load re-reads only the
// sections invalidated by gateway events or local mutations since the last
// load, avoiding full paginated work.list reloads on unrelated events.
func (l *Link) Load(ctx context.Context) (Snapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	plan := l.cache.plan(false)
	if plan.sections == 0 {
		return plan.base, nil
	}
	snap, err := l.refreshSections(ctx, plan.base, plan.sections)
	if err != nil {
		return Snapshot{}, err
	}
	l.cache.commit(plan, plan.sections, snap)
	return snap, nil
}

// markWaiting asks the running sessions whether their agent waits for the user.
// A session that does not answer, as one deleted a moment ago, counts as
// working: the window is not held back over it.
func (l *Link) markWaiting(ctx context.Context, sessions []Session) {
	for i := range sessions {
		if !sessions[i].Running {
			continue
		}
		run, err := l.SessionRun(ctx, sessions[i].ID)
		if IsMethodNotFound(err) {
			return
		}
		sessions[i].Waiting = err == nil && run.Status == RunAwaitingPermission
	}
}

// CreateWork creates one HiveWork task in a project and returns the item the
// daemon made, with the id and the version the window needs to read it back.
func (l *Link) CreateWork(ctx context.Context, projectID, title, priority string) (Work, error) {
	params := map[string]any{"projectId": projectID, "title": title}
	if trimmed := strings.TrimSpace(priority); trimmed != "" {
		params["priority"] = trimmed
	}
	var work Work
	err := l.Call(ctx, MethodWorkCreate, params, &work)
	return work, err
}

// UpdateWorkStatus moves one work item to another status. expectedVersion is
// the version the window last read, so an item another writer changed in the
// meantime is refused instead of overwritten.
func (l *Link) UpdateWorkStatus(ctx context.Context, workID string, expectedVersion int, status string) error {
	params := map[string]any{"workId": workID, "expectedVersion": expectedVersion, "status": status}
	return l.Call(ctx, MethodWorkUpdate, params, nil)
}

// Messages reads the transcript of one session.
func (l *Link) Messages(ctx context.Context, sessionID string) ([]SessionMessage, error) {
	var out []SessionMessage
	err := l.Call(ctx, MethodSessionMessages, map[string]string{"sessionId": sessionID}, &out)
	return out, err
}

// Send posts a message the person typed to one session.
func (l *Link) Send(ctx context.Context, sessionID, text string) (SessionMessage, error) {
	return l.SendWithImages(ctx, sessionID, text, nil)
}

// SendWithImages posts a message with the images the person attached, named
// only by their bytes. The images travel inside the send itself, in the same
// call: the local RPC body is the only limit on their total size, and the
// daemon answers a refusal with a sentence about the limit that was reached.
func (l *Link) SendWithImages(ctx context.Context, sessionID, text string, images [][]byte) (SessionMessage, error) {
	if len(images) == 0 {
		return l.SendWithAttachments(ctx, sessionID, text, nil)
	}
	drafts := make([]SessionAttachmentDraft, 0, len(images))
	for _, image := range images {
		drafts = append(drafts, SessionAttachmentDraft{Data: base64.StdEncoding.EncodeToString(image)})
	}
	return l.SendWithAttachments(ctx, sessionID, text, drafts)
}

// SendWithAttachments posts a message with the files the person attached,
// each with its bytes and, when the window knows them, its name and type. A
// message may carry attachments alone: the text is then empty.
func (l *Link) SendWithAttachments(ctx context.Context, sessionID, text string, attachments []SessionAttachmentDraft) (SessionMessage, error) {
	params := map[string]any{"sessionId": sessionID, "text": text}
	if len(attachments) > 0 {
		params["attachments"] = attachments
	}
	var out SessionMessage
	err := l.Call(ctx, MethodSessionSend, params, &out)
	return out, err
}

// Attachment reads the bytes of one image of a session message.
func (l *Link) Attachment(ctx context.Context, sessionID, attachmentID string) ([]byte, SessionAttachment, error) {
	var out SessionAttachmentData
	params := map[string]string{"sessionId": sessionID, "attachmentId": attachmentID}
	if err := l.Call(ctx, MethodSessionAttachment, params, &out); err != nil {
		return nil, SessionAttachment{}, err
	}
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil, SessionAttachment{}, fmt.Errorf("the image of session %s arrived damaged: %w", sessionID, err)
	}
	return data, out.Attachment, nil
}

// Usage reads the reported usage snapshot of one session; ok is false when
// no agent reported one yet.
func (l *Link) Usage(ctx context.Context, sessionID string) (protocol.UsageAndContextSnapshot, bool, error) {
	var snap protocol.UsageAndContextSnapshot
	err := l.Call(ctx, MethodUsageGet, map[string]string{"sessionId": sessionID}, &snap)
	if err != nil {
		if IsNotFound(err) || IsMethodNotFound(err) {
			return snap, false, nil
		}
		return snap, false, err
	}
	return snap, true, nil
}

// RenderSurface asks the owning plugin to render one surface.
func (l *Link) RenderSurface(ctx context.Context, surfaceID string, payload any) (protocol.DeclarativeUINode, error) {
	var node protocol.DeclarativeUINode
	params := map[string]any{"surfaceId": surfaceID}
	if payload != nil {
		params["payload"] = payload
	}
	err := l.Call(ctx, MethodPluginRender, params, &node)
	return node, err
}

// RunCommand runs one plugin command.
func (l *Link) RunCommand(ctx context.Context, commandID string, payload any) error {
	params := map[string]any{"commandId": commandID}
	if payload != nil {
		params["payload"] = payload
	}
	return l.Call(ctx, MethodPluginCommand, params, nil)
}

// SetTheme records the active theme id on the daemon.
func (l *Link) SetTheme(ctx context.Context, id string) error {
	return l.Call(ctx, MethodThemeSet, map[string]string{"id": id}, nil)
}

// MarkRead acknowledges read notifications.
func (l *Link) MarkRead(ctx context.Context, ack any) error {
	return l.Call(ctx, MethodMarkRead, ack, nil)
}
