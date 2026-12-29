package mobileui

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Geometry of the hive stage, in DIPs.
const (
	// hiveStagePadding is the breathing room the centred map keeps from the
	// stage edges, so a room never touches the frame of the canvas.
	hiveStagePadding = 16
	// hiveMaxScale caps how large one room may grow on a wide stage, so a plan
	// of a single tile does not fill the whole canvas with one hexagon.
	hiveMaxScale = 2.6
	// hiveThumbSize is the room thumbnail of the floating info bar.
	hiveThumbSize = 36
	// hivePopoverWidth is the measure of the desktop-aligned detail popover.
	hivePopoverWidth = 272
)

// hiveHintText is the quiet prompt that rides with the floating plan title
// while no room is open, so the guidance never takes the bottom of the stage.
const hiveHintText = "Tap a task for details."

// hiveFit is the transform the last painted hive canvas used to centre the
// projected map, so a tap maps back through the same scale and origin.
type hiveFit struct {
	scale  float32
	origin ui.Point
	rect   ui.Rect
	valid  bool
}

// hiveMapFit returns the scale and the canvas origin that centre the projected
// map inside rect. The canvas paints with this transform and a tap maps back
// through it, so the room under the finger is the room that lights up.
func hiveMapFit(rect ui.Rect, layout app.HiveLayout) (float32, ui.Point) {
	if layout.Width <= 0 || layout.Height <= 0 || rect.W <= 0 || rect.H <= 0 {
		return 1, ui.Point{X: rect.X, Y: rect.Y}
	}
	availW := max(float32(1), rect.W-2*hiveStagePadding)
	availH := max(float32(1), rect.H-2*hiveStagePadding)
	scale := min(min(availW/float32(layout.Width), availH/float32(layout.Height)), hiveMaxScale)
	width, height := float32(layout.Width)*scale, float32(layout.Height)*scale
	return scale, ui.Point{X: rect.X + (rect.W-width)/2, Y: rect.Y + (rect.H-height)/2}
}

func (m *Model) emptyHive() {
	if !m.link.Get().Online {
		label, action := "", func() {}
		if m.opts.Connect != nil {
			label, action = "Pair", m.OpenPairing
		}
		m.emptyJellyState("hex-map", "Hive offline", "Reconnect to load your plan.", label, action)
		return
	}
	m.emptyJellyState("hex-map", "No plan on the map", "Start one in Studio.", "", nil)
}

// hiveView is the phone Hive tab: the 3D map fills the whole stage between the
// header and the tab bar, the plan title floats over its top edge and a tap on
// any room raises the compact info bar from the bottom. There is no task list
// under the map, so the canvas keeps the screen it needs to be touched on.
func (m *Model) hiveView() {
	ui.Dynamic(func() {
		m.rev.Get()
		hive := m.ctl.Hive()
		layout := hive.Layout()
		if len(layout.Tiles) == 0 {
			m.emptyHive()
			return
		}
		m.hiveCanvas(layout)
		m.hivePlanTitle(hive, layout)
		m.hiveInfoBar(layout)
	})
}

// hiveTabletStage is the desktop Studio hex map stage: the 48 DIP stage header
// with the four lens switcher and the deck control, the full-bleed 3D map with
// its floating detail popover, and the collapsible task deck at the right edge.
func (m *Model) hiveTabletStage() {
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				m.stageHeader(app.TabHive, "Hex Map", func() { m.hexLensTabs(false) }, m.deckToggle)
			})
			ui.Dynamic(func() {
				m.rev.Get()
				layout := m.ctl.Hive().Layout()
				if len(layout.Tiles) == 0 {
					m.emptyHive()
					return
				}
				ui.Box().Label("Hive stage").Style(
					s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
				).Children(func() {
					m.hiveCanvas(layout)
					m.hivePopover(layout)
				})
			})
		})
		ui.DynamicOn(func() bool { return m.deckOpen(ui.Current().Size().Get().Width) }, func(open bool) {
			if open {
				m.hiveDeck()
			}
		})
	})
}

// hexLensTabs is the four lens segmented control of the desktop Studio: the
// quiet trough with the solid block of the open lens inside it. The phone uses
// the short lens names so all four fit under the plan title.
func (m *Model) hexLensTabs(compact bool) {
	tabs := ui.Row().Role(ui.RoleTabList).Label("Hex map lens").Style(s.Align(s.Center), s.MinWidth(0), s.Shrink(1))
	if compact {
		tabs.Style(s.Width(s.Fill), s.Height(44), s.Padding(4), s.Gap(4), s.Radius(mobileCornerCard), s.Background(m.mobilePillTrack()))
	} else {
		tabs.Style(s.Height(30), s.Padding(3), s.Gap(3), s.Radius(mobileCornerCard),
			s.Background(m.mobilePillTrack()))
	}
	tabs.Children(func() {
		for _, lens := range hiveLensValues() {
			l := lens
			active := func() bool { return m.hiveLens.Get() == l }
			m.segmentTab("Hex map lens "+l.label(), l.label(), compact, active, func() { m.hiveLens.Set(l) })
		}
	})
}

// Phone lenses share the full row. Tablets keep the compact Studio control.
func (m *Model) segmentTab(name, label string, compact bool, active func() bool, onClick func()) {
	el := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(name).Style(
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip),
	).OnClick(onClick)
	if compact {
		el.Style(s.Height(36), s.Grow(1), s.Basis(0), s.Radius(mobileCornerControl), mobileJellyTap(), s.Background(func() s.Color {
			if !active() {
				return s.Transparent
			}
			pal := m.pal.Get()
			if pal.Dark {
				return pal.Color(app.TokenBgElevated)
			}
			return pal.Color(app.TokenBgCanvas)
		}))
	} else {
		el.Style(s.Height(24), s.Padding(0, 10), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap(), s.Background(func() s.Color {
			if !active() {
				return s.Transparent
			}
			pal := m.pal.Get()
			if pal.Dark {
				return pal.Color(app.TokenBgElevated)
			}
			return pal.Color(app.TokenBgCanvas)
		}))
	}
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(11), s.SingleLine(true), s.MinWidth(0), s.Shrink(1),
			s.FontWeight(func() s.Weight {
				if active() {
					return s.Medium
				}
				return s.Regular
			}),
			s.TextColor(func() s.Color {
				pal := m.pal.Get()
				if active() {
					return pal.Color(app.TokenTextPrimary)
				}
				return pal.Color(app.TokenTextSecondary)
			}),
		)
	})
}

// deckToggle is the quiet 32 DIP control at the right of the stage header that
// opens and closes the deck.
func (m *Model) deckToggle() {
	open := func() bool { return m.deckOpen(ui.Current().Size().Get().Width) }
	btn := ui.Row().Role(ui.RoleButton).Label("Toggle deck").Style(
		s.Width(32), s.Height(32), s.NoShrink(true), s.Radius(16),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyDiscMotion(),
		s.Background(func() s.Color {
			if open() {
				return m.pal.Get().Color(app.TokenBgActive)
			}
			return s.Transparent
		}),
	).OnClick(func() {
		if open() {
			m.deckPref.Set(-1)
			return
		}
		m.deckPref.Set(1)
	})
	btn.Children(func() {
		m.iconInk(panelRightIcon, 18, func() s.Color {
			pal := m.pal.Get()
			if open() {
				return pal.Color(app.TokenTextPrimary)
			}
			return pal.Color(app.TokenTextSecondary)
		})
	})
}

// hiveDeck is the collapsible deck at the right edge of the sheet: the 48 DIP
// tab row of the desktop Studio with its honey underline, and the compact task
// list of the plan under it.
func (m *Model) hiveDeck() {
	ui.Column().Label("Workspace deck").Style(
		s.Width(func() s.Length {
			// Leave room for the map before expanding to Studio's default.
			width := ui.Current().Size().Get().Width
			return s.Px(min(420, max(deckWidth, width-railWidth-sidebarWidth-440)))
		}), s.Height(s.Fill), s.NoShrink(true),
		s.Background(m.tok(app.TokenBgDeck)),
		s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(stageHeaderHeight), s.NoShrink(true), s.Padding(0, 8), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			ui.Row().Role(ui.RoleTabList).Label("Deck tabs").Style(
				s.Height(s.Fill), s.Gap(4), s.Grow(1), s.MinWidth(0), s.Overflow(s.ClipX),
			).Children(func() {
				ui.Dynamic(func() {
					m.rev.Get()
					m.deckTab("Tasks", len(m.ctl.Hive().Layout().Tiles))
				})
			})
		})
		ui.ScrollView().Label("Deck content").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				hive := m.ctl.Hive()
				layout := hive.Layout()
				if len(layout.Tiles) == 0 {
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center),
					).Children(func() {
						ui.Text(hive.PlanTitle()).Style(
							s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true),
							s.Grow(1), s.MinWidth(0),
						)
						ui.Text(countLabel(len(layout.Tiles), "task", "tasks")).Style(
							s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
							s.TextColor(m.tok(app.TokenTextMuted)),
						)
						if blocked := hiveBlockedCount(layout); blocked > 0 {
							ui.Text(fmt.Sprintf("%d blocked", blocked)).Style(
								s.FontSize(11), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true),
								s.TextColor(m.tok(app.TokenSignalRed)),
							)
						}
					})
					for i, tile := range layout.Tiles {
						m.tileRow(tile, i+1)
					}
				})
			})
		})
	})
}

// deckTab is one tab of the deck tab row: the desktop Studio marks the open
// tab with a honey underline along the bottom edge of the row.
func (m *Model) deckTab(title string, count int) {
	el := ui.Row().Role(ui.RoleTab).Checked(true).Label(title).Style(
		s.Height(s.Fill), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Overflow(s.Clip), s.Shrink(1), s.MinWidth(0),
	)
	m.tabMark(el, func() bool { return true })
	el.Children(func() {
		ui.Text(title).Style(
			s.FontSize(12), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
			s.TextColor(m.tok(app.TokenTextPrimary)),
		)
		ui.Text(strconv.Itoa(count)).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

// tabMark paints the honey underline of an open tab along the bottom edge of
// its box, as the desktop Studio deck does.
func (m *Model) tabMark(el ui.Element, active func() bool) {
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		width := r.W - 4
		if width <= 0 {
			return
		}
		line := ui.Rect{X: r.X + 2, Y: r.Y + r.H - 2, W: width, H: 2}
		if active() {
			p.Fill(line, m.pal.Peek().Color(app.TokenAccentHoney), 1)
			return
		}
		if p.Hovered() {
			p.Fill(line, m.pal.Peek().Color(app.TokenBorderDefault), 0)
		}
	})
}

// hiveCanvas paints the full-bleed hex map: the ambient honeycomb of empty
// neighbour rooms around the plan with the 3D rooms centred on it. The
// transform the paint used is kept on the model, so a tap maps back through
// the same scale and origin.
func (m *Model) hiveCanvas(layout app.HiveLayout) {
	selected, hasSelection := m.ctl.Hive().Selected()
	selectedWork := m.hiveSelectedWork.Get()
	lens := m.hiveLens.Get()
	canvas := ui.Box().Label("Hive map").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
	)
	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		scale, origin := hiveMapFit(r, layout)
		m.hiveFit = hiveFit{scale: scale, origin: origin, rect: r, valid: true}
		paintAmbientRing(p, pal, layout, scale, origin)
		var flights hiveFlights
		const pulse = float32(0.65)
		radius := float32(layout.Size)*scale - 2
		for i, tile := range layout.Tiles {
			cx := origin.X + float32(tile.Center.X)*scale
			cy := origin.Y + float32(tile.Center.Y)*scale
			// A room the operator tapped keeps its warm ring whether it holds a
			// running bee or sits idle, so the open card always names a room
			// that reads as chosen.
			isSelected := (hasSelection && tile.Bee != nil && tile.Bee.RunID == selected.RunID) ||
				(selectedWork != "" && tile.WorkID == selectedWork)
			bee := app.BeeCard{}
			if tile.Bee != nil {
				bee = *tile.Bee
				flights.add(cx, cy, bee.IsLead, bee.Role, bee.Status)
			}
			paintRoom(p, pal, tile, bee, cx, cy, radius, isSelected, i+1, pulse, lens)
		}
		if flights.paint(p, p.Now().UnixMilli(), radius, pal.Color(app.TokenAccentHoney), pal.Color(app.TokenStatusReview), pal.Color(app.TokenTextPrimary), pal.Color(app.TokenBgCanvas)) {
			p.AnimationFrameRate(30)
		}
	})
	canvas.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerRelease {
			return
		}
		m.tapHive(ev.X, ev.Y)
	})
	ui.Effect(func() {
		m.pal.Get()
		canvas.Repaint()
	})
}

// tapHive opens the room under a canvas point. A room with a bee selects it
// through the controller; an idle room keeps its own selection so the info bar
// still names the task that was tapped. A tap on the blank canvas clears both,
// and a tap on the floating card never reaches the map under it.
func (m *Model) tapHive(x, y float32) {
	fit := m.hiveFit
	if !fit.valid || fit.scale <= 0 {
		return
	}
	// The pointer event is relative to the canvas element, while the fit and
	// the floating card are both in window coordinates.
	x, y = fit.rect.X+x, fit.rect.Y+y
	if m.hiveCardHolds(x, y) {
		return
	}
	point := app.Point{
		X: float64((x - fit.origin.X) / fit.scale),
		Y: float64((y - fit.origin.Y) / fit.scale),
	}
	tile, ok := m.ctl.Hive().Layout().TileAtPoint(point)
	if !ok {
		m.clearHiveSelection()
		return
	}
	if tile.Bee != nil {
		m.ctl.Hive().Tap(point)
	} else {
		m.ctl.Hive().ClearSelection()
	}
	m.hiveSelectedWork.Set(tile.WorkID)
	m.bump()
}

// hiveCardHolds reports whether a canvas point falls inside the floating card
// of the last frame, so a tap on the card never reaches the map under it.
func (m *Model) hiveCardHolds(x, y float32) bool {
	if m.hiveCard == nil {
		return false
	}
	b := m.hiveCard.Bounds()
	if b.W <= 0 || b.H <= 0 {
		return false
	}
	return x >= b.X && x <= b.X+b.W && y >= b.Y && y <= b.Y+b.H
}

// clearHiveSelection drops both the running bee the controller selected and
// the idle room the info bar was showing.
func (m *Model) clearHiveSelection() {
	m.ctl.Hive().ClearSelection()
	m.hiveSelectedWork.Set("")
	m.bump()
}

// hiveSelection resolves the room the operator opened: the running bee the
// controller selected, or the idle tile the work signal names. It returns the
// number of the room on the map, its tile and the bee of the room, when it has
// one.
func (m *Model) hiveSelection(layout app.HiveLayout) (int, app.HexTileView, app.BeeCard, bool) {
	if bee, ok := m.ctl.Hive().Selected(); ok {
		for i, tile := range layout.Tiles {
			if tile.Bee != nil && tile.Bee.RunID == bee.RunID {
				return i + 1, tile, bee, true
			}
		}
	}
	if workID := m.hiveSelectedWork.Get(); workID != "" {
		for i, tile := range layout.Tiles {
			if tile.WorkID == workID {
				return i + 1, tile, app.BeeCard{}, true
			}
		}
	}
	return 0, app.HexTileView{}, app.BeeCard{}, false
}

// hivePlanTitle floats the plan name, the task tally and the four lens switcher
// over the top edge of the phone stage without a heavy frame, so the map keeps
// the whole canvas and the phone still has every lens of the desktop Studio.
func (m *Model) hivePlanTitle(hive *app.HiveState, layout app.HiveLayout) {
	ui.Column().Style(
		s.Position(s.Absolute), s.Left(16), s.Right(16), s.Top(12), s.Gap(8),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(hive.PlanTitle()).Style(
				s.MaxLines(1), s.FontSize(15), s.FontWeight(s.Semibold),
				s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			)
			ui.Text(hiveTaskSummary(layout)).Style(
				s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(m.tok(app.TokenTextMuted)),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
			m.hexLensTabs(true)
		})
		ui.Text(func() string {
			switch m.hiveLens.Get() {
			case hiveLensRisk:
				return "Red means blocked or at least 80% context used."
			case hiveLensTokenCost:
				return "Context used, or steps when context is unavailable."
			case hiveLensCriticalPath:
				return "Red rooms show blocked tasks."
			default:
				return "Green is done. Red is blocked. Grey is open."
			}
		}).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)), s.AlignSelf(s.Center))
		if _, _, _, open := m.hiveSelection(layout); !open {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
				ui.Text(hiveHintText).Style(
					s.FontSize(11), s.SingleLine(true), s.MaxLines(1),
					s.TextColor(m.tok(app.TokenTextMuted)),
				)
			})
		}
	})
}

// hiveInfoBar floats the compact card of the opened room above the bottom of
// the phone stage: the room thumbnail, its number and title, one quiet summary
// line and the close control. It stays a bar, never a form.
func (m *Model) hiveInfoBar(layout app.HiveLayout) {
	_, tile, bee, ok := m.hiveSelection(layout)
	if !ok {
		// Nothing is open, so the stage stays bare canvas down to its bottom
		// edge: the idle guidance rides with the floating plan title instead.
		m.hiveCard = nil
		return
	}
	var card ui.Element
	ui.Column().Ref(&card).Label("Bee card").Style(
		s.Position(s.Absolute), s.Left(10), s.Right(10), s.Bottom(8),
		s.Padding(8, 12), s.Gap(4),
		s.Radius(mobileCornerPanel),
		s.Background(m.tok(app.TokenBgElevated)),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		m.panelShadow(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			m.hiveRoomThumb(tile, bee)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text(tile.ShortTitle).Style(
					s.MaxLines(1), s.SingleLine(true), s.FontSize(14), s.FontWeight(s.Semibold),
				)
				m.hiveSummaryLine(tile, bee, false)
			})
			ui.Row().Role(ui.RoleButton).Label("Close bee card").Style(touchTarget(), s.Align(s.Center), s.Justify(s.Center)).OnClick(m.clearHiveSelection).Children(func() { m.jellyIconView("close", 16) })
		})
		m.hiveDetailLine(bee)
	})
	m.hiveCard = &card
}

// hivePopover floats the desktop Studio hex detail popover over the bottom
// right of the tablet stage: the room thumbnail, the task title, the close
// control and the rows the broker reported.
func (m *Model) hivePopover(layout app.HiveLayout) {
	number, tile, bee, ok := m.hiveSelection(layout)
	if !ok {
		m.hiveCard = nil
		return
	}
	var card ui.Element
	ui.Column().Ref(&card).Label("Bee card").Style(
		s.Position(s.Absolute), s.Right(20), s.Bottom(20), s.Width(hivePopoverWidth),
		s.Radius(mobileCornerPanel), s.Padding(16), s.Gap(8),
		s.Background(m.tok(app.TokenBgElevated)),
		s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		m.panelShadow(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("%02d   %s", number, tile.ShortTitle)).Style(
				s.MaxLines(2), s.FontSize(14), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0),
			)
			m.textButton("Close", m.clearHiveSelection).Label("Close bee card")
		})
		m.hiveSummaryLine(tile, bee, true)
		if bee.RunID == "" {
			return
		}
		m.field("Agent", bee.Name)
		m.field("Model", bee.Model)
		m.field("Step", bee.CurrentStep)
		m.field("Context", hiveContextLabel(bee))
		m.field("Elapsed", bee.ElapsedText)
		m.field("Branch", bee.BranchName)
		m.field("Pull request", bee.PRURL)
	})
	m.hiveCard = &card
}

// hiveRoomThumb is the thumbnail of a room in the floating card: the character
// illustration of a running bee, or the state dot of an idle room.
func (m *Model) hiveRoomThumb(tile app.HexTileView, bee app.BeeCard) {
	if bee.RunID != "" {
		if glyph := roomGlyph(bee); glyph != nil {
			ui.Image(glyph).Style(s.Width(hiveThumbSize), s.Height(hiveThumbSize), s.NoShrink(true))
			return
		}
	}
	ui.Box().Style(
		s.Width(hiveThumbSize), s.Height(hiveThumbSize), s.NoShrink(true), s.Radius(hiveThumbSize/2),
		s.Align(s.Center), s.Justify(s.Center), s.Background(m.tint(tile.Border, 0.14)),
	).Children(func() {
		ui.Box().Style(s.Width(10), s.Height(10), s.Radius(5), s.Background(m.tok(tile.Border)))
	})
}

// hiveSummaryLine is the quiet second line of the card: on phones it joins the
// bee name, status, context and elapsed time into one clean line; on tablets
// (where the popover rows already list every field) it shows role and status.
func (m *Model) hiveSummaryLine(tile app.HexTileView, bee app.BeeCard, compact bool) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		token := tile.Border
		if bee.RunID != "" {
			token = bee.StatusToken
		}
		ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(m.tok(token)))
		if bee.RunID == "" {
			ui.Text(roomStateLabel(tile.State)).Style(
				s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(11),
				s.TextColor(m.tok(app.TokenTextSecondary)),
			)
			return
		}
		var parts []string
		if compact {
			if bee.Role != "" {
				parts = append(parts, bee.Role)
			}
			if bee.Status != "" {
				parts = append(parts, string(bee.Status))
			}
		} else {
			if bee.Name != "" {
				parts = append(parts, bee.Name)
			}
			parts = append(parts, hiveBeeFacts(bee)...)
		}
		ui.Text(strings.Join(parts, " · ")).Style(
			s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.FontSize(11), s.FontFeatures("tnum"),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
	})
}

// hiveBeeFacts is the compact run summary of a bee: its status, its context
// window and how long it has been working, skipping what the broker did not
// report.
func hiveBeeFacts(bee app.BeeCard) []string {
	facts := make([]string, 0, 3)
	if bee.Status != "" {
		facts = append(facts, string(bee.Status))
	}
	if bee.ContextPercent > 0 {
		facts = append(facts, percentLabel(bee.ContextPercent))
	}
	if bee.ElapsedText != "" {
		facts = append(facts, bee.ElapsedText)
	}
	return facts
}

// hiveContextLabel is the capacity of a bee as the detail popover names it:
// the context window when the broker reported one, otherwise the step budget.
func hiveContextLabel(bee app.BeeCard) string {
	switch {
	case bee.ContextPercent > 0:
		return percentLabel(bee.ContextPercent) + " context"
	case bee.MaxSteps > 0:
		return fmt.Sprintf("%d/%d steps", bee.Steps, bee.MaxSteps)
	}
	return ""
}

// hiveDetailLine is the one extra line of a running room: the step it is on
// and the branch it works on, in the monospace face the desktop uses for code.
func (m *Model) hiveDetailLine(bee app.BeeCard) {
	if bee.RunID == "" || (bee.CurrentStep == "" && bee.BranchName == "") {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		if bee.CurrentStep != "" {
			ui.Text(bee.CurrentStep).Style(
				s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12),
				s.TextColor(m.tok(app.TokenTextSecondary)),
			)
		}
		if bee.BranchName != "" {
			ui.Text(bee.BranchName).Style(
				s.Font("monospace"), s.NoShrink(true), s.SingleLine(true), s.FontSize(11),
				s.TextColor(m.tok(app.TokenTextMuted)),
			)
		}
	})
}

// hiveBlockedCount is how many rooms of the plan are blocked.
func hiveBlockedCount(layout app.HiveLayout) int {
	blocked := 0
	for _, tile := range layout.Tiles {
		if tile.State == protocol.HexTileBlocked {
			blocked++
		}
	}
	return blocked
}

// hiveTaskSummary is the quiet tally of the plan: how many tasks the map holds
// and how many of them are blocked.
func hiveTaskSummary(layout app.HiveLayout) string {
	summary := countLabel(len(layout.Tiles), "task", "tasks")
	if blocked := hiveBlockedCount(layout); blocked > 0 {
		summary += fmt.Sprintf(" · %d blocked", blocked)
	}
	return summary
}

// field shows one label and value pair, when the value is known. The label
// column is 64 DIP wide, as the detail popover of the desktop Studio is.
func (m *Model) field(label, value string) {
	if value == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.Width(64), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Text(value).Style(s.FontSize(12), s.LineHeight(1.4), s.MinWidth(0), s.Basis(0), s.MaxLines(2), s.Grow(1))
	})
}

// textButton is the compact 28 DIP control of the desktop Studio: a quiet
// hairline button that never grows to fill the row it sits in.
func (m *Model) textButton(label string, onClick func()) ui.Element {
	el := ui.Row().Role(ui.RoleButton).Label(label).Style(
		s.MinHeight(28), s.Padding(4, 10), s.Radius(6), s.NoShrink(true),
		s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).OnClick(onClick)
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12), s.SingleLine(true), s.MinWidth(0),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
	})
	return el
}

// tileRow lists one task of the deck on a single compact line; a tap selects
// its room on the map and opens its detail popover.
func (m *Model) tileRow(tile app.HexTileView, number int) {
	workID := tile.WorkID
	el := ui.Row().Role(ui.RoleButton).Label("Task "+tile.ShortTitle).Style(
		s.Width(s.Fill), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Align(s.Center),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.ctl.Hive().SelectWork(workID)
		m.hiveSelectedWork.Set(workID)
		m.bump()
	})
	selected := m.hiveSelectedWork.Get() == workID
	if bee, ok := m.ctl.Hive().Selected(); ok && tile.Bee != nil && tile.Bee.RunID == bee.RunID {
		selected = true
	}
	if selected {
		el.Style(s.Background(m.selectionFill))
	}
	el.Children(func() {
		ui.Text(fmt.Sprintf("%02d", number)).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(m.tok(tile.Border)))
		ui.Text(tile.ShortTitle).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
	})
}
