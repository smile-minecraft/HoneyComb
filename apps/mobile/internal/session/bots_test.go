package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The identifiers of the bot the session tests talk to: a bot the person
// created on this computer, which runs a session of its own.
const (
	testBotID         = "bot-native-roses"
	testBotName       = "Roses"
	testBotSessionID  = "session-bot-roses"
	testBotEscalation = "esc-1"
)

// testNativeBot returns the bot honeycombd reports for a bot the person created
// on this computer.
func testNativeBot() client.BotInfo {
	return client.BotInfo{
		ID:          testBotID,
		Kind:        client.BotKindNative,
		Name:        testBotName,
		Description: "Reviews the migration plan.",
		Agent:       "opencode",
		SessionID:   testBotSessionID,
		Enabled:     true,
		Status:      client.BotStatusIdle,
	}
}

// TestRefreshReadsTheConversationOfANativeBot proves the Bots tab holds the
// session of a bot the person created on this computer: its transcript, the
// question its agent waits on and the availability the computer reports.
func TestRefreshReadsTheConversationOfANativeBot(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	gw.setMessages(testBotSessionID, client.SessionMessage{
		ID: "bot-reply-1", SessionID: testBotSessionID, Role: client.SessionRoleBot,
		Author: testBotName, Text: "The migration is green.", CreatedAt: time.Now().UTC(),
	})
	gw.setState(testState(testBotSessionID, client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	bots := controller.Bots().Bots()
	if len(bots) != 1 {
		t.Fatalf("bots = %+v, want the one bot the computer reported", bots)
	}
	bot := bots[0]
	if bot.ID != testBotID || bot.Kind != app.BotKindCustom || bot.Name != testBotName {
		t.Fatalf("bot = %+v, want the bot the person created", bot)
	}
	if bot.SessionID != testBotSessionID || bot.Agent != "opencode" || bot.Description == "" {
		t.Fatalf("bot = %+v, want the session and agent of the bot", bot)
	}
	if !bot.Enabled || bot.Status != app.BotStatusOnline {
		t.Fatalf("bot = %+v, want the enabled bot the computer reports", bot)
	}
	if !controller.Bots().OwnsSession(testBotSessionID) {
		t.Fatal("the Bots tab does not hold the session of the bot it lists")
	}
	messages := controller.Bots().Messages(testBotSessionID)
	if len(messages) != 1 || messages[0].Text != "The migration is green." {
		t.Fatalf("transcript = %+v, want the reply of the bot", messages)
	}
	if got := controller.Bots().Questions(testBotSessionID); len(got) != 1 || got[0].ID != "ask-1" {
		t.Fatalf("questions = %+v, want the question the agent waits on", got)
	}
	// The session of a bot is not one of the sessions of a project, so the
	// Agent tab never lists it or its transcript.
	if got := controller.Agent().Sessions(); len(got) != 0 {
		t.Fatalf("agent sessions = %+v, want none", got)
	}
	if got := controller.Agent().MessagesOf(testBotSessionID); len(got) != 0 {
		t.Fatalf("agent transcript = %+v, want none", got)
	}
}

// TestABotMessageStreamsIntoTheBotsTab proves a reply the computer announces
// reaches the Bots tab without the phone asking for it again.
func TestABotMessageStreamsIntoTheBotsTab(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the bot list", func() bool {
		return len(controller.Bots().Bots()) == 1
	})

	gw.publish(eventSessionMessage, client.SessionMessage{
		ID: "bot-reply-2", SessionID: testBotSessionID, Role: client.SessionRoleBot,
		Author: testBotName, Text: "The plan is ready.", CreatedAt: time.Now().UTC(),
	})
	waitFor(t, "the reply of the bot", func() bool {
		messages := controller.Bots().Messages(testBotSessionID)
		return len(messages) == 1 && messages[0].Text == "The plan is ready."
	})
	if got := controller.Agent().MessagesOf(testBotSessionID); len(got) != 0 {
		t.Fatalf("agent transcript = %+v, want the reply in the Bots tab alone", got)
	}
}

// TestSendToABotSessionPostsTheLineAndShowsItOnce proves the phone can write to
// a bot the person created on this computer, and that the line it shows while
// the computer stores it is replaced by the stored message.
func TestSendToABotSessionPostsTheLineAndShowsItOnce(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if err := sess.SendMessage(context.Background(), app.SendRequest{SessionID: testBotSessionID, Text: "  Check the migration  "}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	sends := gw.recordedSends()
	if len(sends) != 1 || sends[0].SessionID != testBotSessionID || sends[0].Text != "Check the migration" {
		t.Fatalf("sends = %+v, want the trimmed line on the session of the bot", sends)
	}
	if controller.Bots().Sending(testBotSessionID) {
		t.Fatal("the bot session is still sending after the computer stored the message")
	}
	messages := controller.Bots().Messages(testBotSessionID)
	if len(messages) != 1 || messages[0].Text != "Check the migration" {
		t.Fatalf("transcript = %+v, want the line once", messages)
	}
	// A bot that answers nothing takes no message, and the phone says why.
	gw.setBots(func() client.BotInfo {
		bot := testNativeBot()
		bot.Enabled = false
		return bot
	}())
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() after disabling the bot error = %v", err)
	}
	err := sess.SendMessage(context.Background(), app.SendRequest{SessionID: testBotSessionID, Text: "Are you there?"})
	if !errors.Is(err, app.ErrBotSilent) {
		t.Fatalf("SendMessage() to a disabled bot error = %v, want %v", err, app.ErrBotSilent)
	}
	if got := len(gw.recordedSends()); got != 1 {
		t.Fatalf("sends = %d, want the one line of the answering bot", got)
	}
}

// TestAnswerAnEscalationFromThePhone proves the one say a paired device has
// over a bot: it reads the request the bot raised and answers it, and the card
// leaves once the computer reports the decision.
func TestAnswerAnEscalationFromThePhone(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	gw.setEscalations(client.BotEscalation{
		ID: testBotEscalation, BotID: testBotID, SessionID: testBotSessionID,
		Title: "Approve the rollout", Question: "Ship the migration plan?",
		Status: client.BotEscalationPending, CreatedAt: time.Now().UTC(),
	})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	pending := controller.Bots().PendingEscalations()
	if len(pending) != 1 || pending[0].ID != testBotEscalation || pending[0].Title != "Approve the rollout" {
		t.Fatalf("pending escalations = %+v, want the request the bot raised", pending)
	}
	if err := sess.Answer(context.Background(), app.AnswerRequest{
		SessionID: testBotID, PermissionID: testBotEscalation, ChoiceID: app.BotDecisionApprove,
	}); err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	decisions := gw.recordedDecisions()
	if len(decisions) != 1 || decisions[0].EscalationID != testBotEscalation || decisions[0].Decision != client.BotEscalationApprove {
		t.Fatalf("decisions = %+v, want the approval of the card", decisions)
	}
	if got := controller.Bots().PendingEscalations(); len(got) != 0 {
		t.Fatalf("pending escalations = %+v, want none after the decision", got)
	}
	// The permission answer path is not the escalation path: an escalation is
	// answered by bot.escalation.decide alone.
	if got := gw.recordedAnswers(); len(got) != 0 {
		t.Fatalf("permission answers = %+v, want none", got)
	}
}

// TestStopABotSession proves the phone interrupts the turn a bot is inside, and
// that a bot which rests is never asked to stop.
func TestStopABotSession(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	gw.setState(testState(testBotSessionID, client.SessionStatusRunning))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if state, ok := controller.Bots().StateOf(testBotSessionID); !ok || !state.Busy() {
		t.Fatalf("state = %+v (ok=%t), want the running turn of the bot", state, ok)
	}
	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: testBotSessionID}); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if cancels := gw.recordedCancels(); len(cancels) != 1 || cancels[0] != testBotSessionID {
		t.Fatalf("cancels = %+v, want the turn of the bot session", cancels)
	}
	gw.setState(testState(testBotSessionID, client.SessionStatusIdle))
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() after the turn ended error = %v", err)
	}
	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: testBotSessionID}); !errors.Is(err, app.ErrAgentNotRunning) {
		t.Fatalf("Stop() while resting error = %v, want %v", err, app.ErrAgentNotRunning)
	}
}

// TestAnUnservedEscalationMethodLeavesNoCards covers a computer that serves no
// escalation method at all: the phone shows no card and reports no failure the
// operator cannot act on.
func TestAnUnservedEscalationMethodLeavesNoCards(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(testNativeBot())
	gw.failRPC(client.MethodBotEscalationList, client.CodeMethodNotFound)
	rec := &recorder{}
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), rec.hooks())
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if got := len(controller.Bots().Bots()); got != 1 {
		t.Fatalf("bots = %d, want the bot the computer reported", got)
	}
	if got := controller.Bots().PendingEscalations(); len(got) != 0 {
		t.Fatalf("pending escalations = %+v, want none", got)
	}
	if got := rec.applyErrorCount(); got != 0 {
		t.Fatalf("apply errors = %d, want none for a method the computer does not serve", got)
	}
}
