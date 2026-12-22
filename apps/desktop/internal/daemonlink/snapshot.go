package daemonlink

import (
	"context"
	"fmt"
	"sort"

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
	Bots          []Bot
	Notifications []Notification
	Badge         protocol.NotificationBadgeState
	Plugins       []Plugin
	Theme         ThemeState
	Agents        []ACPAgent
	WorkBeeModel  string
	Missing       []string
}

// allNotifications is as many as the daemon keeps. The window lists all of
// them, so that everything it counts as unread can be read.
const allNotifications = 500

// Load reads every Studio read model. Health and the work list are required;
// any other read model an older daemon does not serve is recorded in Missing.
func (l *Link) Load(ctx context.Context) (Snapshot, error) {
	var snap Snapshot
	health, err := l.Health(ctx)
	if err != nil {
		return snap, err
	}
	snap.Health = health
	optional := func(name, method string, params, out any) error {
		err := l.Call(ctx, method, params, out)
		if err != nil && IsMethodNotFound(err) {
			snap.Missing = append(snap.Missing, name)
			return nil
		}
		if err != nil {
			return fmt.Errorf("daemonlink: load %s: %w", name, err)
		}
		return nil
	}
	if err := optional("projects", MethodProjectList, nil, &snap.Projects); err != nil {
		return snap, err
	}
	if err := l.Call(ctx, MethodWorkList, map[string]any{}, &snap.Work); err != nil {
		return snap, fmt.Errorf("daemonlink: load work: %w", err)
	}
	for _, step := range []struct {
		name, method string
		params, out  any
	}{
		{"sessions", MethodSessionList, nil, &snap.Sessions},
		{"bots", MethodBotList, nil, &snap.Bots},
		{"notifications", MethodNotificationsList, map[string]int{"limit": allNotifications}, &snap.Notifications},
		{"badge", MethodBadgeState, nil, &snap.Badge},
		{"plugins", MethodPluginContributions, nil, &snap.Plugins},
		{"theme", MethodThemeGet, nil, &snap.Theme},
	} {
		if err := optional(step.name, step.method, step.params, step.out); err != nil {
			return snap, err
		}
	}
	if snap.Agents, err = l.ACPList(ctx); err != nil {
		if !IsMethodNotFound(err) {
			return snap, fmt.Errorf("daemonlink: load agents: %w", err)
		}
		snap.Missing = append(snap.Missing, "agents")
	}
	model, err := l.WorkBeeModelGet(ctx)
	if err != nil && !IsMethodNotFound(err) {
		return snap, fmt.Errorf("daemonlink: load the WorkBee model: %w", err)
	}
	snap.WorkBeeModel = model.Model
	sort.SliceStable(snap.Projects, func(i, j int) bool { return snap.Projects[i].CreatedAt.Before(snap.Projects[j].CreatedAt) })
	return snap, nil
}

// Messages reads the transcript of one session.
func (l *Link) Messages(ctx context.Context, sessionID string) ([]SessionMessage, error) {
	var out []SessionMessage
	err := l.Call(ctx, MethodSessionMessages, map[string]string{"sessionId": sessionID}, &out)
	return out, err
}

// Send posts a message the person typed to one session.
func (l *Link) Send(ctx context.Context, sessionID, text string) (SessionMessage, error) {
	var out SessionMessage
	err := l.Call(ctx, MethodSessionSend, map[string]string{"sessionId": sessionID, "text": text}, &out)
	return out, err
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
