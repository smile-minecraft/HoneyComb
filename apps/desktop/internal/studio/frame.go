package studio

import (
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	drawer "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/usage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Geometry of the window frame.
const (
	// Round corners belong to what stands on its own. A row, a tab or a bar
	// that runs the width of its column is flat: a rounded box stretched that
	// far reads as a long pill.

	// cornerControl rounds a button, a field and a small block of content.
	cornerControl = 8
	// cornerPanel rounds what floats above the window.
	cornerPanel = 12
	// tabHeight is the hit area of one tab of a row of tabs.
	tabHeight = 32
	// iconButtonSize is the hit area of a header button.
	iconButtonSize = 32
	// stageTitleMinWidth is the stage width below which the header keeps only
	// the icon of a view that has tabs, so the tabs fit beside the buttons.
	stageTitleMinWidth = 560
	// dividerHitWidth is the pointer hit area centred on each resizable pane
	// edge; the resting divider stays a 1 px hairline with zero layout shift.
	dividerHitWidth = 8
)

func never() bool { return false }

// bellButton opens the notification center. It carries the unread count, or
// the quiet dot of a finding the daemon addressed at the notifications.
func (m *Model) bellButton() {
	ui.Dynamic(func() {
		shell := m.read()
		button := m.iconButton("bell", m.t("Notifications"), func() bool { return m.read().Notifications().IsOpen() }, func() {
			m.clickRail(rail.KindNotificationBell, "")
		})
		button.Style(s.Height(iconButtonSize))
		button.Children(func() {
			for _, slot := range shell.Rail().Slots(0) {
				if slot.Kind == rail.KindNotificationBell && slot.Badge.Visible {
					m.railBadgeView(slot.Badge.Label, slot.Badge.IsDot(), slot.Badge.Background, slot.Badge.Foreground).
						Style(s.Position(s.Absolute), s.Right(-3), s.Top(-1), s.MinWidth(15), s.MinHeight(15), s.Height(15), s.Padding(0, 3))
				}
			}
			if m.notificationsHintDot() {
				m.hintDot("Notifications hint").Style(s.Position(s.Absolute), s.Left(4), s.Top(4))
			}
		})
	})
}

// clickRail runs a click on one of the rail entries, wherever it is drawn.
func (m *Model) clickRail(kind rail.Kind, id string) {
	m.act(func() error {
		actions, err := m.shell.ClickRail(kind, id)
		if err != nil {
			return err
		}
		m.runRailActions(actions)
		return nil
	})
}

// searchButton opens the command palette, which also finds sessions.
func (m *Model) searchButton() {
	shortcut := "Ctrl K"
	if m.shell.Platform() == app.PlatformMacOS {
		shortcut = "Cmd K"
	}
	button := asButton(ui.Row()).Label(func() string { return m.tf("Command palette  %s", shortcut) }).Tooltip(m.tDyn("Search or jump to")).Style(
		s.Grow(1), s.MinWidth(0), s.Height(34), s.Margin(0, 8), s.Padding(0, 11), s.Radius(cornerPill),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
		jellyRowMotion(),
	).OnClick(m.openPalette)
	m.hoverFill(button, cornerPill)
	button.Children(func() {
		m.iconView("search", 16, "textMuted")
		ui.Text(m.tDyn("Search")).Style(m.uiText(13, s.FontWeight(s.Medium), s.SingleLine(true), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textSecondary")))
		ui.Text(shortcut).Style(
			m.codeText(10.5, s.SingleLine(true)), s.NoShrink(true),
			s.Padding(2, 6), s.Radius(5),
			s.Background(m.tok("bgActive")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
			s.TextColor(m.tok("textMuted")),
		)
	})
}

// stageHeaderView names what the stage shows and holds the buttons that belong
// to it.
func (m *Model) stageHeaderView() {
	tb := ui.Current().TitleBar()
	ui.Row().Label("Stage header").DragWindow().Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Height(stage.HeaderHeight),
		s.Gap(8), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			shell := m.read()
			inset := tb.Get()
			left := float32(16)
			if !shell.SidebarVisible() && inset.Left > app.RailWidth {
				left += inset.Left - app.RailWidth
			}
			right := float32(10)
			if shell.DeckHidden() && inset.Right > 0 {
				right += inset.Right
			}
			return s.Padding(0, right, 0, left)
		}),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Show(func() bool { return !m.read().SidebarVisible() }, func() {
			m.iconButton("panel-left", "Show sidebar", never, func() {
				m.act(func() error {
					_, err := m.shell.ToggleSidebar()
					return err
				})
			}).Style(s.Margin(0, 0, 0, -8))
		})
		ui.Dynamic(func() {
			icon, title := m.stageTitle()
			shell := m.read()
			if shell.Stage().View() == stage.ViewConversation {
				if agentID := m.activeSessionAgent(); agentID != "" && m.agentLogo(agentID).valid() {
					ui.Row().Label("Stage agent logo "+agentID).Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
						m.agentLogoView(agentID, 20, protocol.ProviderColorToken(agentID))
					})
				} else {
					m.iconView(icon, 18, "textMuted")
				}
			} else {
				m.iconView(icon, 18, "textMuted")
			}
			m.dispatchedFromView()
			hexMap := shell.Stage().View() == stage.ViewHexMap
			showTitle := !hexMap || shell.Layout().StageWidth >= stageTitleMinWidth
			if showTitle {
				captioned("Stage title", func() {
					ui.Text(title).Style(m.titleText(), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))).TooltipTruncated()
				}).Style(s.MinWidth(0), s.Shrink(1))
			}
			if shell.Stage().View() == stage.ViewKanban {
				m.blockedShortcut(shell.Stage())
			}

		})
		ui.Dynamic(func() {
			m.read()
			if m.mode == ModeDemo && m.ModeDetail() != "" {
				reason := m.t("Demo mode") + ": " + m.ModeDetail()
				ui.Text(m.t("Demo")).Label(reason).Tooltip(reason).Style(m.metaText(), s.TextColor(m.tok("accentHoney")))
			}
			if !m.shell.SidebarVisible() {
				if session, ok := m.selectedSession(); ok && session.WorktreeBranch != "" {
					ui.Text(session.WorktreeBranch).Tooltip(session.WorktreePath).Style(m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
				}
			}
		})
		m.intellectStageHintView()
		m.botHeaderView()
		m.newTaskButton()
		m.stageInspectPill()
		m.stageBranchDiffPill()
		m.stageTerminalButton()
		m.deckButton()
	})
}

// stageBranchDiffPill renders a clickable branch / changed-files capsule in
// the conversation topbar. Clicking it expands the right-hand Deck and opens
// the Diff tab.
func (m *Model) stageBranchDiffPill() {
	ui.Dynamic(func() {
		shell := m.read()
		if shell.Stage().View() != stage.ViewConversation || shell.DeckBanned() || m.newConversationOpen() {
			return
		}
		branch := m.currentUsageBranch()
		changed := len(m.ChangedFiles())
		label := branch
		if label == "" {
			label = m.t("Diff")
		}
		active := !shell.DeckHidden() && shell.Deck().Active() == deck.TabEditor && shell.Deck().Editor().Mode() == deck.EditorModeDiff
		tip := m.t("Open Diff")
		if branch != "" && changed > 0 {
			tip = branch + " (" + strconv.Itoa(changed) + ")"
		} else if branch != "" {
			tip = branch
		}
		button := asButton(ui.Row()).Label("Branch diff").Tooltip(tip).Style(
			s.Height(28), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
			s.Radius(cornerPill), s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if active {
					return m.pal.Get().Honey.Alpha(0.14)
				}
				return m.pal.Get().Text.Alpha(0.05)
			}),
			s.BorderWidth(1), s.BorderColor(func() s.Color {
				if active {
					return m.pal.Get().Honey.Alpha(0.45)
				}
				return m.pal.Get().Border
			}),
			jellyButtonMotion(),
		).OnClick(func() {
			m.openDeckSurface(deck.SurfaceIDDiff, false)
		})
		m.hoverFill(button, cornerPill)
		button.Children(func() {
			iconTok := "textMuted"
			if active {
				iconTok = "accentHoney"
			}
			m.iconView("branch", 13, iconTok)
			ui.Text(label).Style(
				m.metaText(), s.SingleLine(true), s.MaxWidth(120), s.MinWidth(0),
				s.TextColor(m.tok("textPrimary")),
			)
			if changed > 0 {
				ui.Text(strconv.Itoa(changed)).Style(
					m.metaText(), s.SingleLine(true),
					s.TextColor(m.tok("accentHoney")),
				)
			}
		})
	})
}

// stageTerminalButton renders a one-click built-in terminal toggle icon in the
// conversation topbar. Clicking it expands the Deck to the Terminal tab, or
// collapses the Deck when Terminal is already open.
func (m *Model) stageTerminalButton() {
	ui.Show(func() bool {
		shell := m.read()
		return shell.Stage().View() == stage.ViewConversation && !shell.DeckBanned() && !m.newConversationOpen()
	}, func() {
		button := m.iconButton("terminal", "Toggle terminal", func() bool {
			shell := m.read()
			return !shell.DeckBanned() && !shell.DeckHidden() && shell.Deck().Active() == deck.TabTerminal
		}, func() {
			m.openDeckSurface(deck.SurfaceIDTerminal, true)
		}).Style(s.Background(s.Transparent))
		button.Tooltip(m.tDyn("Terminal"))
	})
}

// openDeckSurface expands the right-hand Deck and switches to surfaceID. When
// toggleWhenActive is true and the Deck is already visible on that surface's
// tab, it collapses the Deck instead.
func (m *Model) openDeckSurface(surfaceID string, toggleWhenActive bool) {
	m.act(func() error {
		if m.shell.DeckBanned() {
			return nil
		}
		targetTab := deck.TabEditor
		if surfaceID == deck.SurfaceIDTerminal {
			targetTab = deck.TabTerminal
		}
		if toggleWhenActive && !m.shell.DeckHidden() && m.shell.Deck().Active() == targetTab {
			_, err := m.shell.ToggleDeck()
			return err
		}
		if m.shell.DeckHidden() {
			if _, err := m.shell.ToggleDeck(); err != nil {
				return err
			}
		}
		return m.shell.RevealSurface(surfaceID)
	})
}

// deckDisabledReasonKey is the i18n key of the sentence the Deck button gives
// for staying shut on a view that fills the stage.
const deckDisabledReasonKey = "The task board takes the whole stage, so the workspace deck stays closed."

// deckButton opens and closes the right-hand workspace deck. A view that fills
// the stage bans the deck; the button is shut then and its tooltip says why, so
// a disabled control never leaves the user guessing.
func (m *Model) deckButton() {
	button := m.iconButton("panel-right", "Deck", func() bool {
		shell := m.read()
		return !shell.DeckBanned() && !shell.DeckHidden()
	}, func() {
		m.act(func() error {
			_, err := m.shell.ToggleDeck()
			return err
		})
	}).Disabled(func() bool { return m.read().DeckBanned() }).Style(s.Background(s.Transparent))
	button.Tooltip(func() string {
		if m.read().DeckBanned() {
			return drawer.Tooltip(m.t("Deck"), m.t(deckDisabledReasonKey))
		}
		return m.t("Deck")
	})
}

// boardNavigation keeps off-screen statuses reachable without a horizontal swipe.
func (m *Model) boardNavigation() {
	shell := m.read()
	if shell.Stage().View() != stage.ViewKanban {
		return
	}
	board := shell.Stage().Kanban()
	height := float32(board.NavigationHeight())
	if height == 0 {
		return
	}
	bounds := shell.Stage().Bounds()
	cols := board.Columns()
	activeStatus := protocol.WorkStatusOpen
	for _, col := range cols {
		if col.Rect.X+col.Rect.Width > bounds.X+24 {
			activeStatus = col.Status
			break
		}
	}
	ui.Row().Label("Board columns").Style(
		s.Position(s.Absolute), s.Top(stage.HeaderHeight), s.Left(0), s.Right(0), s.Height(height),
		s.Padding(0, 10), s.Gap(4), s.Align(s.Center),
		s.Background(m.tok("bgRail")), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		for _, column := range cols {
			status := column.Status
			active := status == activeStatus
			displayTitle := column.Title
			if displayTitle == "In Progress" {
				displayTitle = "In progress"
			}
			name := m.t(displayTitle)
			caption := name + " " + strconv.Itoa(column.Count)
			btn := asButton(ui.Row()).Label("Jump to "+column.Title).Tooltip(caption).Style(
				s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.Align(s.Center), s.Height(height-10),
				s.Padding(0, 8), s.Radius(cornerPill), s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if active {
						return m.pal.Get().Surface
					}
					return s.Transparent
				}),
			).OnClick(func() {
				if board.ColumnCollapsed(status) {
					board.ToggleColumn(status)
				}
				for _, col := range board.Columns() {
					if col.Status == status {
						board.ScrollHorizontal(col.Rect.X - shell.Stage().Bounds().X - 12)
						break
					}
				}
				m.refresh()
			})
			m.hoverFill(btn, cornerPill)
			btn.Children(func() {
				weight := s.Regular
				ink := "textSecondary"
				if active {
					weight = s.Semibold
					ink = "textPrimary"
				}
				ui.Text(caption).Style(m.uiText(12.5, s.FontWeight(weight)), s.FontFeatures("tnum"), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok(ink)))
			})
		}
	})
}

// blockedShortcut keeps filtered blockers reachable when their column is off screen.
func (m *Model) blockedShortcut(controller *stage.Controller) {
	board := controller.Kanban()
	for _, column := range board.Columns() {
		if column.Status != protocol.WorkStatusBlocked || column.Count == 0 {
			continue
		}
		caption := m.t("Blocked") + "  " + strconv.Itoa(column.Count)
		filtered := onlyBlocked(board.StatusFilter())
		el := asButton(ui.Row()).Label("Show blocked tasks").Tooltip(caption).Style(
			s.MinHeight(28), s.Padding(4, 10), s.Gap(5), s.Align(s.Center), s.Radius(cornerPill), s.NoShrink(true),
			s.Background(func() s.Color { return m.pal.Get().Danger.Alpha(.14) }), s.Cursor(s.CursorPointer),
			jellyButtonMotion(),
		).OnClick(func() {
			// The press answers with a change the person can see whether or not
			// the column is already in sight: the board narrows to the blocked
			// tasks, and a second press gives the whole board back.
			if filtered {
				board.ClearStatusFilter()
			} else {
				board.ClearStatusFilter()
				board.ToggleStatusFilter(protocol.WorkStatusBlocked)
			}
			if board.ColumnCollapsed(protocol.WorkStatusBlocked) {
				board.ToggleColumn(protocol.WorkStatusBlocked)
			}
			for _, col := range board.Columns() {
				if col.Status == protocol.WorkStatusBlocked {
					board.ScrollHorizontal(col.Rect.X - controller.Bounds().X - 12)
					board.ScrollColumn(col.Status, -col.ScrollY)
					break
				}
			}
			m.refresh()
		})
		el.Children(func() {
			m.iconView("warning", 14, "signalRed")
			ui.Text(strconv.Itoa(column.Count)).Style(m.uiText(12, s.FontWeight(s.Semibold), s.FontFeatures("tnum")), s.TextColor(m.tok("signalRed")))
		})
		return
	}
}

// onlyBlocked reports whether a board filter leaves nothing but the blocked
// tasks, which is the state the Show blocked tasks control toggles.
func onlyBlocked(filter []protocol.WorkStatus) bool {
	return len(filter) == 1 && filter[0] == protocol.WorkStatusBlocked
}

// stageTitle is the icon and the name of what the stage shows.
func (m *Model) stageTitle() (icon, title string) {
	shell := m.read()
	switch shell.Stage().View() {
	case stage.ViewHexMap:
		return sidebar.IconHexMap, m.t("Hex Map")
	case stage.ViewKanban:
		return sidebar.IconKanban, m.t("Task Board")
	}
	if m.noBotOpen() {
		if m.noBots() {
			// A window that holds no bot at all has no list to pick from: the
			// title says what the empty conversation is waiting for.
			return sidebar.IconBot, m.t("No bots yet")
		}
		return sidebar.IconBot, m.t("Direct Messages")
	}
	selected := shell.Sidebar().SelectedID()
	for _, session := range shell.Sessions() {
		if session.ID == selected {
			return sidebar.IconSession, session.Title
		}
	}
	for _, bot := range shell.Bots() {
		if bot.ID == selected {
			return sidebar.IconBot, bot.Title
		}
	}
	return sidebar.IconSession, m.t("New session")
}

// statusCardView is the bar at the bottom of the sidebar: what the agents
// have used and the branch they work on. It grows upwards into the usage drawer
// and hides with the sidebar.
func (m *Model) statusCardView() {
	ui.Column().Label("Usage drawer").Hidden(func() bool { return !m.read().SidebarVisible() }).Style(
		s.Position(s.Absolute), s.Left(app.RailWidth), s.Bottom(0),
		s.Width(func() s.Length {
			return s.Px(float32(m.read().Layout().SidebarWidth))
		}),
		s.Height(func() s.Length {
			if m.usageOpen() {
				return s.Px(app.UsageDrawerHeight)
			}
			return s.Px(app.UsageHandleHeight)
		}),
		s.Padding(6, 8),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
			s.Radius(cornerCard), s.Background(func() s.Color {
				pal := m.pal.Get()
				if pal.Dark {
					return pal.Elevated
				}
				return pal.Canvas
			}),
			s.BorderWidth(1), s.BorderColor(func() s.Color {
				return m.pal.Get().Text.Alpha(0.16)
			}),
			m.statusCardShadow(),
		).Children(func() {
			ui.ScrollView().Hidden(func() bool { return !m.usageOpen() }).Style(s.Grow(1), s.MinHeight(0), s.Padding(8, 0)).Children(func() {
				ui.Dynamic(func() {
					if !m.usageOpen() {
						return
					}
					// Sections without a single row stay out of the drawer, so no
					// title ever hangs over empty space.
					for _, section := range drawer.DrawableSections(m.read().Usage().Sections()) {
						m.usageSection(section)
					}
					ui.Row().Style(s.Width(s.Fill), s.Padding(4, 12, 4, 12)).Children(func() {
						m.usagePageAction()
					})
				})
			})
			ui.Box().Hidden(func() bool { return !m.usageOpen() }).Style(
				s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(m.tok("borderHairline")))
			ui.Column().Hidden(func() bool { return !m.usageOpen() }).Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
				m.intellectSwitchesView()
			})
			ui.Box().Hidden(func() bool { return !m.usageOpen() }).Style(
				s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(m.tok("borderHairline")))
			ui.Row().Style(
				s.Height(app.UsageHandleHeight-13), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
			).Children(func() {
				m.usageBar()
			})
			// The usage hint is an ambient tier 0 marker over the handle, so the
			// card keeps its height while a finding is visible.
			m.intellectUsageHintView()
		})
	})
}

// currentUsageBranch returns the branch name shown in the usage bar.
func (m *Model) currentUsageBranch() string {
	m.read()
	if session, ok := m.selectedSession(); ok && session.WorktreePath != "" && session.WorktreeBranch != "" {
		return session.WorktreeBranch
	}
	if branch := m.read().Usage().Bar().Branch; branch != "" {
		return branch
	}
	if branch := m.ws.tree.Branch; branch != "" {
		return branch
	}
	return ""
}

// usageOpen reports whether the drawer shows its rows. Without the sidebar
// there is no room for them.
func (m *Model) usageOpen() bool {
	shell := m.read()
	return shell.Usage().Expanded() && shell.SidebarVisible()
}

// usagePageAction is the drawer's way out to the Usage page. It reads as the
// action it is: a framed row with an icon and a trailing chevron, so a quiet
// control is never taken for a shut one.
func (m *Model) usagePageAction() {
	button := asButton(ui.Row()).Label("Open Usage page from drawer").Tooltip(m.tDyn("Open Usage")).Style(
		s.Width(s.Fill), s.MinHeight(30), s.Padding(4, 10), s.Gap(6), s.Radius(cornerControl),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.045) }),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		jellyButtonMotion(),
	).OnClick(func() { m.openUsagePage() })
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		m.iconView("usage", 14, "textSecondary")
		ui.Text(m.tDyn("Open Usage")).Style(
			m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0)),
			s.TextColor(m.tok("textPrimary")),
		)
		m.iconView("chevron-right", 12, "textMuted")
	})
}

// usageBar is the part of the card that opens the drawer: the branch, how full
// the context is, and the arrow that says the card is a drawer.
func (m *Model) usageBar() {
	bar := asButton(ui.Column()).Expanded(m.usageOpen).Label("Toggle usage drawer").Tooltip(func() string {
		b := m.read().Usage().Bar()
		reading := ""
		if b.HasContext {
			reading = b.PercentLabel + " " + m.t("context")
		}
		return drawer.Tooltip(m.t("Toggle Usage Drawer"), reading)
	}).Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(8),
		s.Justify(s.Center), s.Cursor(s.CursorPointer), s.Radius(cornerCard),
		jellyRowMotion(),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.ToggleUsage()
			return err
		})
	})
	m.hoverFill(bar, cornerCard)
	bar.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			m.iconView("branch", 14, "textMuted")
			ui.Text(func() string {
				if branch := m.currentUsageBranch(); branch != "" {
					return branch
				}
				return m.t("No branch")
			}).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0), s.Grow(1)), s.TextColor(m.tok("textPrimary"))).TooltipTruncated()
			// The arrow is what tells a branch label apart from a control: it
			// follows the drawer the card opens.
			ui.Dynamic(func() { m.iconView(drawer.HandleChevron(m.usageOpen()), 12, "textMuted") })
		})
		// Without a report there is nothing to measure, and an empty bar would
		// read as an empty context.
		ui.Show(func() bool { return m.read().Usage().Bar().HasContext }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				m.meterTrack(func() usage.Meter {
					b := m.read().Usage().Bar()
					return usage.Meter{Percent: b.Percent, TrackToken: b.TrackToken, FillToken: b.FillToken}
				}, 64)
				ui.Text(func() string { return m.read().Usage().Bar().PercentLabel }).Style(m.codeText(11, s.SingleLine(true), s.FontFeatures("tnum")), s.NoShrink(true), s.FontWeight(s.Semibold), s.TextColor(m.tok("textSecondary")))
				ui.Text(m.tDyn("context")).Style(m.metaText(), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
			})
		})

	})
}

// intellectSwitchesView draws the two Intellect switches inside the secondary
// usage drawer: whether the window follows what the agents do, and whether it
// shows hints. Each one is a switch for assistive technology, spells its state
// out in the active language beside the dot, and carries that same state as
// its value, so the dot is never the only thing telling on from off.
func (m *Model) intellectSwitchesView() {
	ui.Dynamic(func() {
		if !m.usageOpen() {
			return
		}
		shell := m.read()
		c := shell.Intellect()
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 10, 4, 10), s.Gap(4), s.Align(s.Center)).Children(func() {
			sw := func(icon, name, key string, on bool, click func()) {
				button := asButton(ui.Row()).Label(name).Role(ui.RoleSwitch).Checked(on).
					Value(func() string { return m.t(drawer.StateKey(on)) }).
					Tooltip(func() string { return drawer.Tooltip(m.t(key), m.t(drawer.StateKey(on))) }).
					Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center), s.Gap(5), s.Cursor(s.CursorPointer)).
					OnClick(click)
				m.hoverFill(button, cornerControl)
				button.Children(func() {
					m.statusDot(map[bool]string{true: "statusSuccess", false: "textMuted"}[on])
					m.iconView(icon, 13, "textSecondary")
					ui.Text(m.tDyn(drawer.StateKey(on))).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
				})
			}
			sw("follow", "Auto-follow toggle", "Toggle Intellect Auto-follow", c.AutoFollow(), m.toggleIntellectAutoFollow)
			if c.Muted() {
				sw("hints-off", "Unmute Intellect", "Toggle Intellect Mute", false, m.toggleIntellectMute)
			} else {
				sw("hints", "Mute Intellect", "Toggle Intellect Mute", true, m.toggleIntellectMute)
			}
		})
	})
}

// paneResizeSpec configures one vertical resize handle overlaid on a pane edge.
type paneResizeSpec struct {
	label        string
	hidden       func() bool
	edgeAttr     func() s.Attr
	currentWidth func() float64
	dragSign     float64
	applyLive    func(target int) int
	applyCommit  func(target int) error
	resetWidth   func() error
}

// dividerKeyStep is the pixel delta applied when nudging a resize divider with
// the left or right arrow keys.
const dividerKeyStep = 16

// sidebarDividerView overlays the draggable resize handle along the right edge
// of the sidebar.
func (m *Model) sidebarDividerView() {
	clampForStage := func(target int) int {
		layout := m.shell.Layout()
		maxAvail := int(math.Floor(layout.WindowWidth - app.RailWidth - layout.DeckWidth - app.StageMinWidth))
		if maxAvail >= app.SidebarMinWidth && target > maxAvail {
			return maxAvail
		}
		return target
	}
	m.paneResizeDivider(paneResizeSpec{
		label:  "Resize sidebar",
		hidden: func() bool { return !m.read().SidebarVisible() },
		edgeAttr: func() s.Attr {
			return s.Left(float32(m.read().Layout().SidebarWidth) - dividerHitWidth/2)
		},
		currentWidth: func() float64 { return m.shell.Layout().SidebarWidth },
		dragSign:     1,
		applyLive: func(target int) int {
			return m.shell.SetSidebarWidthLive(clampForStage(target))
		},
		applyCommit: func(target int) error {
			_, err := m.shell.SetSidebarWidth(clampForStage(target))
			return err
		},
		resetWidth: func() error {
			_, err := m.shell.SetSidebarWidth(app.SidebarDefaultWidth)
			return err
		},
	})
}

// deckDividerView overlays the draggable resize handle along the left edge of
// the workspace deck.
func (m *Model) deckDividerView() {
	clampForStage := func(target int) int {
		layout := m.shell.Layout()
		maxAvail := int(math.Floor(layout.WindowWidth - app.RailWidth - layout.SidebarWidth - app.StageMinWidth))
		if maxAvail >= app.DeckMinWidth && target > maxAvail {
			return maxAvail
		}
		return target
	}
	m.paneResizeDivider(paneResizeSpec{
		label:  "Resize workspace deck",
		hidden: func() bool { return m.read().DeckHidden() || m.newConversationOpen() },
		edgeAttr: func() s.Attr {
			return s.Right(float32(m.read().Layout().DeckWidth) - dividerHitWidth/2)
		},
		currentWidth: func() float64 { return m.shell.Layout().DeckWidth },
		dragSign:     -1,
		applyLive: func(target int) int {
			return m.shell.SetDeckWidthLive(clampForStage(target))
		},
		applyCommit: func(target int) error {
			_, err := m.shell.SetDeckWidth(clampForStage(target))
			return err
		},
		resetWidth: func() error {
			_, err := m.shell.SetDeckWidth(app.DeckDefaultWidth)
			return err
		},
	})
}

// paneResizeDivider draws a zero-layout-shift resize handle centred on a pane
// boundary. At rest it is transparent over the pane's 1 px hairline border; on
// hover or during a drag it highlights with a subtle themed line and column
// resize cursor. Double-clicking (or pressing Enter) resets the pane to its
// default width, and Left/Right arrow keys nudge the divider by dividerKeyStep.
func (m *Model) paneResizeDivider(spec paneResizeSpec) {
	var el ui.Element
	var active, changed bool
	var startX float32
	var startWidth float64
	var appliedWidth int
	el = ui.Box().Ref(&el).Focusable().Role(ui.RoleSeparator).Label(spec.label).Hidden(spec.hidden).Style(
		s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Width(dividerHitWidth),
		s.Dynamic(spec.edgeAttr),
		s.Cursor(s.CursorResizeColumn),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		if !active && !p.Hovered() {
			return
		}
		pal := m.pal.Peek()
		col := pal.Border
		if active {
			col = pal.Honey
		}
		p.Fill(ui.Rect{X: r.X + (r.W-2)/2, Y: r.Y, W: 2, H: r.H}, col, 0)
	}).OnKey(func(e ui.KeyEvent) bool {
		switch e.Key {
		case ui.KeyLeft:
			target := int(math.Round(spec.currentWidth() - dividerKeyStep*spec.dragSign))
			m.act(func() error { return spec.applyCommit(target) })
			return true
		case ui.KeyRight:
			target := int(math.Round(spec.currentWidth() + dividerKeyStep*spec.dragSign))
			m.act(func() error { return spec.applyCommit(target) })
			return true
		case ui.KeyEnter, ui.KeySpace:
			m.act(spec.resetWidth)
			return true
		}
		return false
	}).OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			if e.Button != 0 {
				return
			}
			if e.Clicks == 2 {
				active = false
				changed = false
				el.Repaint()
				m.act(spec.resetWidth)
				return
			}
			active = true
			changed = false
			startX = e.Window.X
			startWidth = spec.currentWidth()
			appliedWidth = int(math.Round(startWidth))
			el.Repaint()
		case ui.PointerMove:
			if !active {
				return
			}
			dx := float64(e.Window.X-startX) * spec.dragSign
			target := int(math.Round(startWidth + dx))
			next := spec.applyLive(target)
			if next != appliedWidth {
				appliedWidth = next
				changed = true
				m.refresh()
			}
		case ui.PointerRelease, ui.PointerCancel:
			if !active {
				return
			}
			active = false
			el.Repaint()
			if changed {
				changed = false
				m.act(m.shell.CommitLayout)
			}
		}
	})
	insetRing(el)
}
