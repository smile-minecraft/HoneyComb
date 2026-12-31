package studio

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// A bot direct message is one conversation the person keeps with a bot of this
// computer. The bot row of the sidebar names the bot, while the transcript, the
// run and every message belong to the session the bot runs; this file is the
// one place that resolves one from the other, so nothing here reads a bot
// conversation as a project session and nothing creates a project session for
// it.

// botMode reports whether the window shows the bot direct messages.
func (m *Model) botMode() bool {
	return m.shell.Rail().Mode() == rail.ModeBotDM
}

// selectedBot resolves the bot of the bot row the sidebar selected. A window in
// project mode, a row that is a channel or a bot the daemon no longer reports
// has none.
func (m *Model) selectedBot() (app.LocalBot, bool) {
	if !m.botMode() {
		return app.LocalBot{}, false
	}
	id := strings.TrimSpace(m.shell.Sidebar().SelectedID())
	if id == "" {
		return app.LocalBot{}, false
	}
	for _, bot := range m.shell.LocalBots() {
		if bot.ID == id {
			return bot, true
		}
	}
	return app.LocalBot{}, false
}

// botSessionID is the session the selected bot runs, empty while the bot holds
// none of its own: the daemon opens one when the bot first answers.
func (m *Model) botSessionID() string {
	bot, ok := m.selectedBot()
	if !ok {
		return ""
	}
	return strings.TrimSpace(bot.SessionID)
}

// conversationID is the session the conversation on screen reads: the selected
// project session, or the session the selected bot runs. A bot that holds no
// session yet has none, which is a conversation nobody wrote in rather than a
// session of another kind.
func (m *Model) conversationID() string {
	if m.botMode() {
		return m.botSessionID()
	}
	return m.shell.Sidebar().SelectedID()
}

// botName is what the window calls a bot: the name the person gave it, or the
// id the daemon filed it under when no name came with it.
func botName(bot app.LocalBot) string {
	if name := strings.TrimSpace(bot.Name); name != "" {
		return name
	}
	return strings.TrimSpace(bot.ID)
}

// botDisplayName names a bot in what the window says about a call the daemon
// answered, with the row the press came from as the fallback name.
func botDisplayName(bot daemonlink.NativeBot, fallback string) string {
	if name := bot.DisplayName(); name != "" {
		return name
	}
	return strings.TrimSpace(fallback)
}

// noBots reports whether this computer holds no bot at all, which is the empty
// state that asks for the first one.
func (m *Model) noBots() bool {
	shell := m.read()
	return len(shell.Bots()) == 0 && len(shell.LocalBots()) == 0
}

// sendBotMessage delivers what the composer sent to the session the selected
// bot runs. It reports whether the message belonged to a bot conversation, so a
// project conversation keeps the pipeline that creates the session of its first
// message; a bot never goes through it, because a bot runs the session it was
// given instead of one made for the message.
func (m *Model) sendBotMessage(text string, images [][]byte) bool {
	if !m.botMode() {
		return false
	}
	bot, ok := m.selectedBot()
	if !ok {
		m.restoreDraft(text)
		m.restoreImages(images)
		m.reportBotSend(m.t("Pick a bot on the left to write to it."))
		return true
	}
	session := strings.TrimSpace(bot.SessionID)
	if session == "" {
		m.restoreDraft(text)
		m.restoreImages(images)
		m.reportBotSend(m.tf("The bot \"%s\" holds no conversation session yet. The background service opens one when the bot first answers.", botName(bot)))
		return true
	}
	m.postMessage(session, text, images)
	return true
}

// reportBotSend says why the words of a bot conversation stayed in the
// composer. The press that sent them runs inside act, which clears the line
// the window shows once it succeeded, so the sentence goes out after it.
func (m *Model) reportBotSend(message string) {
	m.async(func() func() {
		return func() {
			m.status.Set(message)
			m.refresh()
		}
	})
}

// resetBot calls bot.reset for the bot the window shows. The daemon stops the
// bot's running turn and clears its conversation transcript while keeping the
// bot's durable session and the files in its workspace; the window reads the
// bot list again and reloads the open conversation so stale messages disappear.
func (m *Model) resetBot() {
	if m.mode != ModeLive || m.live.link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		m.refresh()
		return
	}
	bot, ok := m.selectedBot()
	if !ok {
		return
	}
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		after, err := link.ResetBot(ctx, bot.ID)
		var snap daemonlink.Snapshot
		var gen uint64
		if err == nil {
			gen = m.beginAccountsRead()
			snap, err = link.Load(ctx)
		}
		return func() {
			if err != nil {
				m.status.Set(m.tf("Could not reset the bot: %s", reason(err)))
				m.refresh()
				return
			}
			var applied error
			m.act(func() error {
				applied = m.applySnapshotAt(snap, gen)
				if applied != nil {
					return applied
				}
				// bot.reset keeps the bot's durable session ID and clears its
				// transcript on the daemon, so syncSelection sees the same ID.
				// Reload the active conversation when it still shows this bot
				// session so stale messages disappear immediately.
				resetSession := strings.TrimSpace(after.SessionID)
				if resetSession == "" {
					resetSession = strings.TrimSpace(bot.SessionID)
				}
				if resetSession != "" && m.live.session == resetSession {
					m.live.transcript = ""
					m.loadActiveSession()
				}
				return nil
			})
			if applied == nil {
				m.status.Set(m.tf("The conversation session of \"%s\" restarted. The files in the bot workspace are kept.", botDisplayName(after, botName(bot))))
			}
			m.refresh()
		}
	})
}

// startBotCreate asks the window to open the form that creates a bot. A host
// that has the form hands it in through SetBotCreate; a window that was given
// none says where the action lands instead of doing nothing.
func (m *Model) startBotCreate() {
	if open := m.live.botCreate; open != nil {
		open()
		return
	}
	m.status.Set(m.t("Creating a bot opens in the bot editor."))
	m.refresh()
}

// SetBotCreate wires the callback that opens the form creating a bot, which is
// what the empty bot list and the bot list's own button press.
func (m *Model) SetBotCreate(open func()) {
	m.live.botCreate = open
}

// botHeaderView draws what the stage header says about the bot conversation on
// screen: the agent the bot runs, its read-only safety badge, what a Reset
// leaves alone and the one press that calls it. A window that holds no bot at
// all carries the press that creates the first one instead.
func (m *Model) botHeaderView() {
	ui.Dynamic(func() {
		shell := m.read()
		if m.usagePageOpen.Get() || shell.Rail().Mode() != rail.ModeBotDM || shell.Stage().View() != stage.ViewConversation {
			return
		}
		if _, ok := m.selectedBot(); !ok {
			if m.noBots() {
				m.botCreateButton()
			}
			return
		}
		m.botAgentChip()
		m.botSafetyBadge()
		m.botResetHint()
		m.textButton("Reset", never, m.resetBot).
			Label("Reset the bot conversation").
			Tooltip(m.t("Restarts the conversation session only; the files in the bot workspace are kept."))
	})
}

// botCreateButton is the one press of an empty bot list.
func (m *Model) botCreateButton() {
	button := m.primaryButton("+ Create your first bot", m.startBotCreate)
	button.Label("Create your first bot")
}

// botAgentChip names the coding agent the bot runs with. A bot that names none
// paints no chip rather than a placeholder.
func (m *Model) botAgentChip() {
	bot, ok := m.selectedBot()
	if !ok {
		return
	}
	agent := strings.TrimSpace(bot.Agent)
	if agent == "" {
		return
	}
	m.conversationChip(m.t("Agent")+": "+agent, "accentBot")
}

// botSafetyBadge says the bot works read-only: it stays inside the workspace it
// was given and asks a person before anything outside it is written.
func (m *Model) botSafetyBadge() {
	label := m.t("Read-only")
	hint := m.t("The bot works read-only: it asks you before it changes anything outside its own workspace.")
	ui.Row().Label(label).Tooltip(hint).Style(
		s.NoShrink(true), s.Height(24), s.Padding(0, 9), s.Gap(5), s.Align(s.Center), s.Radius(cornerPill),
		s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.05) }),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		m.iconView("shield-check", 13, "statusSuccess")
		ui.Text(label).Style(m.uiText(10, s.FontWeight(s.Semibold), s.SingleLine(true)), s.TextColor(m.tok("textSecondary")))
	})
}

// botResetHint says beside the Reset press what it restarts and what it keeps.
func (m *Model) botResetHint() {
	hint := m.t("Restarts the conversation session only; the files in the bot workspace are kept.")
	ui.Text(hint).Style(m.metaText(), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
}
