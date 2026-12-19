package app

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Workspace is the structural state honeycombd owns: the projects of the
// rail, the sessions and bots of the sidebar, and the plugins whose
// contributions the panes mount. Work items, transcripts, usage and
// notifications stream in separately through the Apply methods.
type Workspace struct {
	Projects []rail.ProjectSlot
	Sessions []sidebar.Session
	Bots     []sidebar.BotDM
	// Plugins are the enabled plugin manifests the daemon reported; their
	// channels, surfaces and usage actions join the locally installed ones.
	Plugins []protocol.PluginManifest
}

// LivePlugins reports the plugin manifests the daemon reported last.
func (s *Shell) LivePlugins() []protocol.PluginManifest {
	return append([]protocol.PluginManifest(nil), s.livePlugins...)
}

// Sessions reports the sidebar sessions of the last workspace.
func (s *Shell) Sessions() []sidebar.Session {
	return append([]sidebar.Session(nil), s.sessions...)
}

// Bots reports the sidebar bots of the last workspace.
func (s *Shell) Bots() []sidebar.BotDM {
	return append([]sidebar.BotDM(nil), s.bots...)
}

// ReplaceWorkspace swaps the projects, sessions, bots and live plugins in
// place. Every selection, the sidebar mode and collapse state, the usage
// drawer and the deck keep their state, so a live update never resets what
// the user is looking at.
func (s *Shell) ReplaceWorkspace(ws Workspace) error {
	if err := s.rail.SetProjects(ws.Projects); err != nil {
		return fmt.Errorf("app: replace projects: %w", err)
	}
	channels, surfaces, actions := s.pluginContributions(ws.Plugins)
	if err := s.sidebar.Reload(sidebar.Config{Sessions: ws.Sessions, Bots: ws.Bots, PluginChannels: channels}); err != nil {
		return fmt.Errorf("app: replace sidebar: %w", err)
	}
	if err := s.reloadUsage(actions); err != nil {
		return err
	}
	for _, surface := range surfaces {
		if _, exists := s.deck.Surfaces().Entry(surface.ID); exists {
			continue
		}
		if err := s.deck.MountPluginSurface(surface); err != nil {
			return fmt.Errorf("app: mount plugin surface %s: %w", surface.ID, err)
		}
	}
	s.sessions = append([]sidebar.Session(nil), ws.Sessions...)
	s.bots = append([]sidebar.BotDM(nil), ws.Bots...)
	s.livePlugins = append([]protocol.PluginManifest(nil), ws.Plugins...)
	return s.syncBadges()
}

// pluginContributions merges the locally enabled plugins with the live ones,
// the local manifest winning when both name the same contribution id.
func (s *Shell) pluginContributions(live []protocol.PluginManifest) (
	[]protocol.PluginChannelContribution, []protocol.PluginSurfaceContribution, []protocol.PluginUsageActionContribution,
) {
	var channels []protocol.PluginChannelContribution
	var surfaces []protocol.PluginSurfaceContribution
	var actions []protocol.PluginUsageActionContribution
	seen := map[string]bool{}
	add := func(manifest protocol.PluginManifest) {
		for _, c := range manifest.Contributes.Channels {
			if !seen["channel:"+c.ID] {
				seen["channel:"+c.ID] = true
				channels = append(channels, c)
			}
		}
		for _, c := range manifest.Contributes.Surfaces {
			if !seen["surface:"+c.ID] {
				seen["surface:"+c.ID] = true
				surfaces = append(surfaces, c)
			}
		}
		for _, c := range manifest.Contributes.UsageActions {
			if !seen["action:"+c.ID] {
				seen["action:"+c.ID] = true
				actions = append(actions, c)
			}
		}
	}
	for _, manifest := range s.settings.EnabledPlugins() {
		add(manifest)
	}
	for _, manifest := range live {
		add(manifest)
	}
	return channels, surfaces, actions
}

// reloadUsage rebuilds the usage drawer with a new set of plugin actions and
// carries its host, editor, scripts, expansion and snapshot over.
func (s *Shell) reloadUsage(actions []protocol.PluginUsageActionContribution) error {
	previous := s.usage
	next, err := usage.NewController(usage.Config{
		Host:          previous.Host(),
		Editor:        previous.Editor(),
		Scripts:       previous.Scripts(),
		PluginActions: actions,
	})
	if err != nil {
		return fmt.Errorf("app: replace usage actions: %w", err)
	}
	next.SetExpanded(previous.Expanded())
	if snap, ok := previous.Snapshot(); ok {
		if err := next.ApplySnapshot(snap); err != nil {
			return fmt.Errorf("app: carry usage snapshot: %w", err)
		}
	}
	s.usage = next
	return nil
}

// SyncNotifications replaces the drawer with the daemon's feed and badge.
func (s *Shell) SyncNotifications(items []Notification, state protocol.NotificationBadgeState) error {
	if err := s.notifications.Sync(items, state); err != nil {
		return err
	}
	return s.syncBadges()
}
