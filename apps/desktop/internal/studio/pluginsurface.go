package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// pluginSurface holds the live validated pluginui.View for one
// plugin-contributed deck tab plus the GenUI component state container that
// keeps form drafts, tab selection and approval decisions alive across
// re-renders.
type pluginSurface struct {
	surfaceID string
	view      *pluginui.View
	loading   bool
	loaded    bool
	err       string
	lastEvent string
	gen       uint64
	themeGen  uint64
	genui     *GenUIStateStore
	demoNotes []pluginui.TableRow
	demoCount int
}

func (m *Model) getPluginSurface(surfaceID string) *pluginSurface {
	if m.pluginSurfaces == nil {
		m.pluginSurfaces = map[string]*pluginSurface{}
	}
	sf, ok := m.pluginSurfaces[surfaceID]
	if !ok {
		sf = &pluginSurface{
			surfaceID: surfaceID,
			genui:     NewGenUIStateStore(),
		}
		m.pluginSurfaces[surfaceID] = sf
	}
	return sf
}

// invalidatePluginSurfaces marks cached plugin surfaces stale so they re-render
// from the daemon on next view or immediately if a plugin tab is open.
func (m *Model) invalidatePluginSurfaces() {
	for id, sf := range m.pluginSurfaces {
		sf.loaded = false
		if m.shell.Deck().Active() == deck.TabID("plugin:"+id) {
			m.loadPluginSurface(id, nil)
		}
	}
}

// loadPluginSurface fetches (in live mode) or builds (in demo mode) the
// declarative UI tree for surfaceID and validates it through pluginui.
func (m *Model) loadPluginSurface(surfaceID string, payload any) {
	sf := m.getPluginSurface(surfaceID)
	if m.mode != ModeLive || m.live.link == nil {
		tree := sf.demoTree(surfaceID)
		m.applyPluginTree(sf, tree)
		return
	}
	if sf.loading {
		return
	}
	sf.loading = true
	sf.err = ""
	sf.gen++
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		tree, err := link.RenderSurface(ctx, surfaceID, payload)
		return func() {
			sf.loading = false
			sf.loaded = true
			if err != nil {
				sf.err = err.Error()
				sf.gen++
				m.refresh()
				return
			}
			m.applyPluginTree(sf, tree)
			m.refresh()
		}
	})
}

func (m *Model) applyPluginTree(sf *pluginSurface, tree protocol.DeclarativeUINode) {
	renderer := pluginui.NewRenderer(pluginui.NewPaletteResolver(m.shell.ActivePalette()))
	view, err := pluginui.NewView(renderer, tree)
	if err != nil {
		sf.err = err.Error()
		sf.gen++
		return
	}
	sf.view = view
	sf.loaded = true
	sf.err = ""
	sf.themeGen = m.shell.ThemeGeneration()
	sf.gen++
	if sf.genui != nil {
		// A new revision can replace a node with a different id: drop the
		// component state of the nodes it no longer contains so no stale draft,
		// tab selection or approval decision survives the replace.
		sf.genui.Prune(sf.surfaceID, genuiTreeIDs(view.Root()))
	}
}

func (m *Model) ensurePluginSurfaceTheme(sf *pluginSurface) {
	if sf.view == nil {
		return
	}
	gen := m.shell.ThemeGeneration()
	if sf.themeGen == gen {
		return
	}
	renderer := pluginui.NewRenderer(pluginui.NewPaletteResolver(m.shell.ActivePalette()))
	view, err := pluginui.NewView(renderer, sf.view.Tree())
	if err == nil {
		sf.view = view
		sf.themeGen = gen
	}
}

func (sf *pluginSurface) demoTree(surfaceID string) protocol.DeclarativeUINode {
	if len(sf.demoNotes) == 0 {
		sf.demoNotes = []pluginui.TableRow{
			{Cells: map[string]string{"item": "Theme hot switch", "status": "Approved", "note": "All four columns follow palette"}},
			{Cells: map[string]string{"item": "PTY terminal", "status": "Ready", "note": "Supports resize and IME input"}},
		}
	}
	tableProps, _ := json.Marshal(map[string]any{
		"columns": []pluginui.Column{
			{Key: "item", Title: "Check", Align: "start"},
			{Key: "status", Title: "State", Align: "center"},
			{Key: "note", Title: "Notes", Align: "start"},
		},
		"rows": sf.demoNotes,
	})
	formProps, _ := json.Marshal(map[string]any{
		"submitLabel": "Add note",
		"fields": []pluginui.Field{
			{Name: "item", Label: "Item", Kind: pluginui.FieldText, Placeholder: "Surface or task name", Required: true},
			{Name: "status", Label: "Status", Kind: pluginui.FieldSelect, Options: []pluginui.FieldOption{
				{Value: "Open", Label: "Open"},
				{Value: "Approved", Label: "Approved"},
				{Value: "Needs work", Label: "Needs work"},
			}, Value: "Open"},
			{Name: "note", Label: "Note", Kind: pluginui.FieldText, Placeholder: "Short review observation"},
		},
	})
	badgeProps, _ := json.Marshal(map[string]any{"tone": "accent"})
	btnProps, _ := json.Marshal(map[string]any{"variant": "primary", "enabled": true})
	stackProps, _ := json.Marshal(map[string]any{"direction": "vertical", "gap": 10})

	return protocol.DeclarativeUINode{
		ID:    "root",
		Type:  protocol.UINodeStack,
		Props: stackProps,
		Children: []protocol.DeclarativeUINode{
			{
				ID:    "status-badge",
				Type:  protocol.UINodeBadge,
				Text:  fmt.Sprintf("%s  (%d checks)", surfaceID, len(sf.demoNotes)),
				Props: badgeProps,
			},
			{
				ID:    "notes-table",
				Type:  protocol.UINodeTable,
				Props: tableProps,
			},
			{
				ID:       "note-form",
				Type:     protocol.UINodeForm,
				Text:     "Record Review Note",
				ActionID: "scorecard.addNote",
				Props:    formProps,
			},
			{
				ID:       "refresh-btn",
				Type:     protocol.UINodeButton,
				Text:     fmt.Sprintf("Refresh (%d)", sf.demoCount),
				ActionID: "scorecard.open",
				Props:    btnProps,
			},
		},
	}
}

// pluginUIEventResult reports how one plugin surface event round trip ended,
// naming the stage that failed because the two failures leave different things
// behind: a command the host refused never applied, while a re-render that
// failed after the host accepted the command leaves the action applied and only
// the surface stale.
type pluginUIEventResult struct {
	// err is the failure of the round trip, nil when it succeeded.
	err error
	// commandApplied is true once the host accepted the action's command, so
	// an error reported with it set came from the re-render alone.
	commandApplied bool
}

// handlePluginUIEvent runs one plugin surface event and reports its outcome
// through done: a result without err once the host answered successfully, and
// otherwise the failure together with the stage it came from. The caller
// releases the optimistic lock there, so the lock covers the whole round trip
// instead of only the call that started it.
func (m *Model) handlePluginUIEvent(surfaceID string, sf *pluginSurface, ev pluginui.Event, done func(pluginUIEventResult)) {
	finish := func(result pluginUIEventResult) {
		if done != nil {
			done(result)
		}
	}
	sf.lastEvent = fmt.Sprintf("%s %s (%s)", ev.Kind, ev.NodeID, ev.ActionID)
	if m.mode != ModeLive || m.live.link == nil {
		if ev.Kind == pluginui.EventSubmit && len(ev.Values) > 0 {
			status := ev.Values["status"]
			if status == "" {
				status = "Open"
			}
			sf.demoNotes = append(sf.demoNotes, pluginui.TableRow{
				Cells: map[string]string{
					"item":   ev.Values["item"],
					"status": status,
					"note":   ev.Values["note"],
				},
			})
		} else {
			sf.demoCount++
		}
		m.applyPluginTree(sf, sf.demoTree(surfaceID))
		finish(pluginUIEventResult{})
		m.refresh()
		return
	}
	link := m.live.link
	sf.loading = true
	sf.gen++
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		commandApplied := false
		if ev.ActionID != "" {
			payload := map[string]any{
				"surfaceId": surfaceID,
				"nodeId":    ev.NodeID,
				"kind":      ev.Kind,
				"values":    ev.Values,
			}
			if err := link.RunCommand(ctx, ev.ActionID, payload); err != nil {
				return func() {
					sf.loading = false
					sf.err = err.Error()
					sf.gen++
					finish(pluginUIEventResult{err: err})
					m.refresh()
				}
			}
			commandApplied = true
		}
		tree, err := link.RenderSurface(ctx, surfaceID, ev.Values)
		return func() {
			sf.loading = false
			sf.loaded = true
			if err != nil {
				// The command, when there was one, already reached the host: this
				// failure is the re-render alone.
				sf.err = err.Error()
				sf.gen++
				finish(pluginUIEventResult{err: err, commandApplied: commandApplied})
				m.refresh()
				return
			}
			m.applyPluginTree(sf, tree)
			finish(pluginUIEventResult{})
			m.refresh()
		}
	})
}

// runPluginCommand invokes a plugin command from the command palette or usage
// drawer.
func (m *Model) runPluginCommand(commandID string) error {
	if m.mode != ModeLive || m.live.link == nil {
		m.status.Set("")
		return nil
	}
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.RunCommand(ctx, commandID, nil)
		return func() {
			if err != nil {
				m.status.Set(m.tf("Plugin command failed: %s", err.Error()))
			} else {
				m.invalidatePluginSurfaces()
			}
			m.refresh()
		}
	})
	return nil
}

// openPluginChannelSurface opens the first deck surface contributed by the
// plugin that owns channelID, when one exists.
func (m *Model) openPluginChannelSurface(channelID string) {
	manifests := append(m.shell.Settings().EnabledPlugins(), m.shell.LivePlugins()...)
	for _, manifest := range manifests {
		ownsChannel := false
		for _, ch := range manifest.Contributes.Channels {
			if ch.ID == channelID {
				ownsChannel = true
				break
			}
		}
		if ownsChannel && len(manifest.Contributes.Surfaces) > 0 {
			// The deck shows the surface the channel stands for: the task
			// board otherwise keeps the whole stage and the press answered
			// with nothing on screen.
			_ = m.shell.RevealSurface(manifest.Contributes.Surfaces[0].ID)
			m.refresh()
			return
		}
	}
}

// envStudioDebug names the environment variable that turns on the window's
// diagnostics.
const envStudioDebug = "HONEYCOMB_STUDIO_DEBUG"

// pluginSurfaceDebug reports whether a plugin surface shows the last event it
// handled. That line names the node and action ids the plugin is wired with,
// which say nothing to the person using the window, so it shows only when the
// window is started with the diagnostics on.
func pluginSurfaceDebug() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envStudioDebug))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// pluginSurfacePane renders a plugin-contributed declarative UI surface inside
// the right-hand deck.
func (m *Model) pluginSurfacePane(tab deck.Tab) {
	sf := m.getPluginSurface(tab.SurfaceID)
	if !sf.loaded && !sf.loading {
		m.loadPluginSurface(tab.SurfaceID, nil)
	}
	m.ensurePluginSurfaceTheme(sf)

	ui.Row().Style(
		s.Height(40), s.NoShrink(true), s.Padding(0, 12), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text(tab.Title).Style(m.uiText(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		if m.mode == ModeDemo {
			ui.Text(m.tDyn("DEMO")).Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
		}
		m.textButton("Reload", func() bool { return false }, func() {
			m.loadPluginSurface(tab.SurfaceID, nil)
			m.refresh()
		}).Label("Reload plugin surface")
	})

	ui.ScrollView().Label("Plugin surface").Style(s.Grow(1), s.MinHeight(0), s.Padding(12)).Children(func() {
		ui.Dynamic(func() {
			m.read()
			m.pal.Get()
			m.ensurePluginSurfaceTheme(sf)
			if sf.loading && sf.view == nil {
				ui.Text(m.tDyn("Loading plugin surface...")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				return
			}
			if sf.err != "" {
				ui.Column().Style(
					s.Padding(10), s.Radius(cornerControl), s.Gap(4),
					s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
				).Children(func() {
					ui.Text(m.tDyn("Plugin UI error")).Style(m.uiText(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
					ui.Text(sf.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
				})
			}
			if sf.view != nil {
				render := m.newGenUIRender(tab.SurfaceID, genuiDensitySurface, sf.genui.Artifact(tab.SurfaceID), m.pluginSurfaceDispatch(tab.SurfaceID, sf))
				render.node(sf.view.Root())
			}
			if sf.lastEvent != "" && pluginSurfaceDebug() {
				ui.Text(m.tf("Last event: %s", sf.lastEvent)).Style(m.metaText(), s.Padding(8, 0, 0, 0), s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

// pluginSurfaceDispatch routes the actions the shared GenUI renderer raised to
// the plugin surface: a button click replays the node's action id and a form
// submit sends the values read from the artifact's component state.
//
// The optimistic lock of the component state keeps a second click out while
// the first one is still in flight. It is held across the host round trip and
// released by settle inside the async apply, never by a defer here: the
// dispatch only hands work to the link, so releasing on return would let a
// second click through while the first RPC is still unanswered.
func (m *Model) pluginSurfaceDispatch(surfaceID string, sf *pluginSurface) func(genuiAction) {
	return func(action genuiAction) {
		view := sf.view
		if view == nil {
			return
		}
		state := sf.genui.Artifact(surfaceID)
		scope := genuiActionScope(action)
		if !state.Begin(scope) {
			return
		}
		// settle releases the lock and rolls the optimistic state back only
		// when the host refused the command, so an approval it refused can be
		// decided again instead of staying frozen on the local decision.
		settle := func(result pluginUIEventResult) {
			switch {
			case result.err != nil && !result.commandApplied:
				// Nothing the action asked for was applied: drop the local
				// decision so the card reads from the host's status again and
				// accepts a retry.
				if approvalID := strings.TrimSpace(action.ApprovalID); approvalID != "" {
					state.ClearDecision(approvalID)
				}
			case result.err != nil:
				// The host accepted the command and only the re-render failed.
				// The decision is real, so it stays recorded and the card never
				// offers the same approval twice; one reload picks up the
				// revision the failed render never showed.
				m.loadPluginSurface(surfaceID, nil)
			}
			state.End(scope)
			if result.err == nil && action.Kind == genuiActionSubmit {
				// The host took what the form carried, so the form gives it up:
				// a form that keeps the values it just sent reads as a submit
				// that did nothing.
				state.ResetForm(action.NodeID)
				m.refresh()
			}
		}
		var (
			event pluginui.Event
			err   error
		)
		switch action.Kind {
		case genuiActionSubmit:
			event, err = view.Submit(action.NodeID, action.Values)
		default:
			event = pluginui.Event{
				Kind:     pluginui.EventClick,
				NodeID:   action.NodeID,
				ActionID: action.ActionID,
				Values:   action.Values,
			}
		}
		if err != nil {
			// The event never became a command, so nothing reached the host.
			settle(pluginUIEventResult{err: err})
			sf.err = err.Error()
			m.refresh()
			return
		}
		m.handlePluginUIEvent(surfaceID, sf, event, settle)
	}
}

// genuiActionScope names the optimistic lock scope of one action: an approval
// decision locks per approval id, a form submit per form node, and a plain
// click per node.
//
// The approval id is the one the renderer read from the approval node's props,
// never one taken from action.Values: those carry what the user typed, so a
// form field named approvalId must not take the approval lock.
func genuiActionScope(action genuiAction) string {
	if action.Kind == genuiActionClick {
		if approvalID := strings.TrimSpace(action.ApprovalID); approvalID != "" {
			return genuiApprovalScope(approvalID)
		}
	}
	if action.Kind == genuiActionSubmit {
		return genuiFormScope(action.NodeID)
	}
	return genuiClickScope(action.NodeID)
}
