package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// pluginSurface holds the live validated pluginui.View and form input signals
// for one plugin-contributed deck tab.
type pluginSurface struct {
	surfaceID string
	view      *pluginui.View
	loading   bool
	loaded    bool
	err       string
	lastEvent string
	gen       uint64
	themeGen  uint64
	forms     map[string]*pluginFormSignals
	demoNotes []pluginui.TableRow
	demoCount int
}

type pluginFormSignals struct {
	text  map[string]*ui.Signal[string]
	check map[string]*ui.Signal[bool]
}

func (m *Model) getPluginSurface(surfaceID string) *pluginSurface {
	if m.pluginSurfaces == nil {
		m.pluginSurfaces = map[string]*pluginSurface{}
	}
	sf, ok := m.pluginSurfaces[surfaceID]
	if !ok {
		sf = &pluginSurface{
			surfaceID: surfaceID,
			forms:     map[string]*pluginFormSignals{},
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

func (m *Model) handlePluginUIEvent(surfaceID string, sf *pluginSurface, ev pluginui.Event) {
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
					m.refresh()
				}
			}
		}
		tree, err := link.RenderSurface(ctx, surfaceID, ev.Values)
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
				m.status.Set("Plugin command failed: " + err.Error())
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
			_, _ = m.shell.Deck().OpenSurface(manifest.Contributes.Surfaces[0].ID)
			return
		}
	}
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
		ui.Text(tab.Title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		if m.mode == ModeDemo {
			ui.Text("DEMO").Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
		}
		m.pill("Reload", func() bool { return false }, func() {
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
				ui.Text("Loading plugin surface...").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				return
			}
			if sf.err != "" {
				ui.Column().Style(
					s.Padding(10), s.Radius(8), s.Gap(4),
					s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
				).Children(func() {
					ui.Text("Plugin UI error").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
					ui.Text(sf.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
				})
			}
			if sf.view != nil {
				m.renderPluginNode(tab.SurfaceID, sf, sf.view.Root())
			}
			if sf.lastEvent != "" {
				ui.Text("Last event: "+sf.lastEvent).Style(m.metaText(), s.Padding(8, 0, 0, 0), s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

func (m *Model) renderPluginNode(surfaceID string, sf *pluginSurface, node *pluginui.Node) {
	if node == nil {
		return
	}
	switch node.Type {
	case protocol.UINodeStack:
		gap := float32(node.Props.Gap)
		if gap <= 0 {
			gap = 8
		}
		align := pluginAlign(node.Props.Align)
		var container ui.Element
		if node.Props.Direction == "horizontal" {
			container = ui.Row().Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
		} else {
			container = ui.Column().Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
		}
		container.Children(func() {
			if node.Text != "" {
				ui.Text(node.Text).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
			}
			for i := range node.Children {
				m.renderPluginNode(surfaceID, sf, &node.Children[i])
			}
		})

	case protocol.UINodeSplit:
		gap := float32(node.Props.Gap)
		if gap <= 0 {
			gap = 8
		}
		var container ui.Element
		if node.Props.Orientation == "vertical" {
			container = ui.Column().Style(s.Width(s.Fill), s.Gap(gap))
		} else {
			container = ui.Row().Style(s.Width(s.Fill), s.Gap(gap))
		}
		ratio := node.Props.Ratio
		if ratio <= 0 || ratio >= 1 {
			ratio = 0.5
		}
		container.Children(func() {
			for i := range node.Children {
				child := &node.Children[i]
				weight := float32(1)
				if len(node.Children) == 2 {
					if i == 0 {
						weight = float32(ratio * 100)
					} else {
						weight = float32((1 - ratio) * 100)
					}
				}
				ui.Box().Style(s.Grow(weight), s.Basis(0), s.MinWidth(0), s.MinHeight(0)).Children(func() {
					m.renderPluginNode(surfaceID, sf, child)
				})
			}
		})

	case protocol.UINodeList:
		gap := float32(node.Props.Gap)
		if gap <= 0 {
			gap = 6
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
			if node.Text != "" {
				ui.Text(node.Text).Style(m.sectionLabel(), s.TextColor(m.tok("textMuted")))
			}
			for i := range node.Children {
				m.renderPluginNode(surfaceID, sf, &node.Children[i])
			}
		})

	case protocol.UINodeTable:
		ui.Column().Style(
			s.Width(s.Fill), s.Radius(8), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(6, 10), s.Gap(8),
				s.Background(m.tok("bgElevated")), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
			).Children(func() {
				for _, col := range node.Props.Columns {
					ui.Text(col.Title).Style(
						m.metaText(), s.FontWeight(s.Semibold), s.Grow(1), s.Basis(0), s.MinWidth(0),
						s.TextAlign(pluginTextAlign(col.Align)), s.TextColor(m.tok("textPrimary")),
					)
				}
			})
			for _, row := range node.Props.Rows {
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(6, 10), s.Gap(8),
					s.Background(m.tok("bgSurface")), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
				).Children(func() {
					for _, col := range node.Props.Columns {
						ui.Text(row.Cells[col.Key]).Style(
							s.FontSize(12), s.SingleLine(false), s.Grow(1), s.Basis(0), s.MinWidth(0),
							s.TextAlign(pluginTextAlign(col.Align)), s.TextColor(m.tok("textSecondary")),
						)
					}
				})
			}
		})

	case protocol.UINodeCodeView:
		src := strings.Join(node.Props.Lines, "\n")
		buf := editor.NewBuffer(src)
		if node.Props.Language != "" {
			if lang := editor.LanguageNamed(node.Props.Language); lang != nil {
				buf.SetLanguage(lang)
			} else {
				buf.SetLanguage(editor.LanguageFor("file." + node.Props.Language))
			}
		}
		pal := m.pal.Peek()
		theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
		theme.Background = pal.Elevated
		h := float32(len(node.Props.Lines)*18 + 16)
		if h < 60 {
			h = 60
		}
		if h > 240 {
			h = 240
		}
		ui.Box().Style(
			s.Width(s.Fill), s.Height(h), s.Radius(8), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			editor.View(&editor.State{Buffer: buf, ReadOnly: true, Theme: theme, Label: node.ID, Font: m.editorFont()}).Style(s.Width(s.Fill), s.Height(s.Fill))
		})

	case protocol.UINodeBadge:
		token := node.Token
		if token == "" {
			token = pluginui.TokenTextMuted
		}
		ui.Row().Style(
			s.Padding(4, 10), s.Radius(99), s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok(token)),
		).Children(func() {
			ui.Text(node.Text).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok(token)))
		})

	case protocol.UINodeButton:
		nodeID := node.ID
		enabled := node.Props.Enabled
		fg := "textPrimary"
		bg := "bgElevated"
		border := "borderDefault"
		switch node.Props.Variant {
		case "primary":
			fg = "accentHoney"
			border = "accentHoney"
		case "danger":
			fg = "signalRed"
			border = "signalRed"
		case "ghost":
			bg = "bgSurface"
			border = "borderHairline"
		}
		btn := ui.Row().Label(node.Text).Style(
			s.Height(30), s.Padding(0, 12), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
			s.Background(m.tok(bg)), s.BorderWidth(1), s.BorderColor(m.tok(border)),
			s.Cursor(s.CursorPointer),
			s.Opacity(func() float32 {
				if enabled {
					return 1
				}
				return 0.5
			}()),
		).OnClick(func() {
			if !enabled || sf.view == nil {
				return
			}
			ev, err := sf.view.Click(nodeID)
			if err != nil {
				sf.err = err.Error()
				m.refresh()
				return
			}
			m.handlePluginUIEvent(surfaceID, sf, ev)
		})
		if enabled {
			m.hoverFill(btn, 7)
		}
		btn.Children(func() {
			ui.Text(node.Text).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(m.tok(fg)))
		})

	case protocol.UINodeForm:
		m.renderPluginForm(surfaceID, sf, node)

	case protocol.UINodeHexCanvas:
		m.renderPluginHexCanvas(node)
	}
}

func (m *Model) renderPluginForm(surfaceID string, sf *pluginSurface, node *pluginui.Node) {
	formSig, ok := sf.forms[node.ID]
	if !ok {
		formSig = &pluginFormSignals{
			text:  map[string]*ui.Signal[string]{},
			check: map[string]*ui.Signal[bool]{},
		}
		sf.forms[node.ID] = formSig
	}
	for _, field := range node.Props.Fields {
		if field.Kind == pluginui.FieldCheckbox {
			if _, exists := formSig.check[field.Name]; !exists {
				formSig.check[field.Name] = ui.NewSignal(field.Value == "true")
			}
		} else if _, exists := formSig.text[field.Name]; !exists {
			val := field.Value
			if val == "" && field.Kind == pluginui.FieldSelect && len(field.Options) > 0 {
				val = field.Options[0].Value
			}
			formSig.text[field.Name] = ui.NewSignal(val)
		}
	}

	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10), s.Gap(8), s.Radius(8),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		if node.Text != "" {
			ui.Text(node.Text).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
		}
		for _, field := range node.Props.Fields {
			f := field
			label := f.Label
			if label == "" {
				label = f.Name
			}
			if f.Required {
				label += " *"
			}
			switch f.Kind {
			case pluginui.FieldCheckbox:
				ui.Checkbox(formSig.check[f.Name], label)
			case pluginui.FieldSelect:
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					opts := make([]string, len(f.Options))
					for i, opt := range f.Options {
						opts[i] = opt.Value
					}
					ui.Select(formSig.text[f.Name], opts).Label("Field " + f.Name).Style(s.Width(s.Fill))
				})
			default:
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					ui.TextInput(formSig.text[f.Name]).Placeholder(f.Placeholder).Label("Field " + f.Name).Style(s.Width(s.Fill))
				})
			}
		}
		submitLabel := node.Props.SubmitLabel
		if submitLabel == "" {
			submitLabel = "Submit"
		}
		formID := node.ID
		m.pill(submitLabel, func() bool { return true }, func() {
			if sf.view == nil {
				return
			}
			values := make(map[string]string, len(node.Props.Fields))
			for _, field := range node.Props.Fields {
				if field.Kind == pluginui.FieldCheckbox {
					values[field.Name] = strconv.FormatBool(formSig.check[field.Name].Peek())
				} else {
					values[field.Name] = formSig.text[field.Name].Peek()
				}
			}
			ev, err := sf.view.Submit(formID, values)
			if err != nil {
				sf.err = err.Error()
				m.refresh()
				return
			}
			m.handlePluginUIEvent(surfaceID, sf, ev)
		}).Label(submitLabel)
	})
}

func (m *Model) renderPluginHexCanvas(node *pluginui.Node) {
	tiles := node.Props.Tiles
	ui.Box().Label(node.ID).Style(
		s.Width(s.Fill), s.Height(200), s.Radius(8),
		s.Background(m.tok("bgCanvas")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		const hexR = float32(28)
		sqrt3 := float32(math.Sqrt(3))
		for _, tile := range tiles {
			px := cx + hexR*sqrt3*(float32(tile.Q)+float32(tile.R)/2)
			py := cy + hexR*1.5*float32(tile.R)
			var path ui.Path
			for k := 0; k < 6; k++ {
				angle := float64(60*k-30) * math.Pi / 180
				vx := px + hexR*0.92*float32(math.Cos(angle))
				vy := py + hexR*0.92*float32(math.Sin(angle))
				if k == 0 {
					path.MoveTo(vx, vy)
				} else {
					path.LineTo(vx, vy)
				}
			}
			path.Close()
			fill := pal.Token(tile.Token)
			p.FillPath(&path, fill.Alpha(0.28))
			stroke := pal.Border
			if tile.WorkID != "" && tile.WorkID == node.Props.SelectedWorkID {
				stroke = pal.Honey
			}
			p.StrokePath(&path, 1.5, stroke)
			if tile.Label != "" {
				layout := p.ShapeText(tile.Label, m.uiConstText(11, s.SingleLine(true)), hexR*1.6)
				p.Text(layout, px-layout.Width/2, py-layout.Height/2, pal.Text)
			}
		}
	})
}

func pluginAlign(align string) s.Alignment {
	switch align {
	case "start":
		return s.Start
	case "center":
		return s.Center
	case "end":
		return s.End
	default:
		return s.Stretch
	}
}

func pluginTextAlign(align string) s.Alignment {
	switch align {
	case "center":
		return s.Center
	case "end":
		return s.End
	default:
		return s.Start
	}
}
