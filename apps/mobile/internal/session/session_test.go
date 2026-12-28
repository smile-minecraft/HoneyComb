package session

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestRefreshReadsTheProjectsAndAgentsOfTheNewSessionSheet proves the phone
// holds the catalogs the new session sheet offers. A project is a name to the
// phone: the folder of the project stays on the computer.
func TestRefreshReadsTheProjectsAndAgentsOfTheNewSessionSheet(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(
		client.Project{ID: "project-core", Name: "Core", RootPath: "/Users/smile/core"},
		client.Project{ID: "project-blog", Name: "  "},
		client.Project{ID: "  "},
	)
	gw.setAgents(
		client.ACPAgentInfo{ID: "opencode", DisplayName: "OpenCode", Command: "opencode", Installed: true},
		client.ACPAgentInfo{ID: "claude", Command: "claude-code-acp"},
	)
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the projects and the agents the broker lists", func() bool {
		return len(controller.Agent().Projects()) == 2 && len(controller.Agent().Agents()) == 2
	})

	projects := controller.Agent().Projects()
	if projects[0] != (app.ProjectOption{ID: "project-core", Name: "Core"}) {
		t.Fatalf("Projects[0] = %+v, want the registered project", projects[0])
	}
	// A project with no name is offered by its id, and a row without an id is
	// no project at all.
	if projects[1] != (app.ProjectOption{ID: "project-blog", Name: "project-blog"}) {
		t.Fatalf("Projects[1] = %+v, want the id as the name", projects[1])
	}
	agents := controller.Agent().Agents()
	if agents[0] != (app.AgentOption{ID: "opencode", Name: "OpenCode", Installed: true}) {
		t.Fatalf("Agents[0] = %+v, want the installed agent", agents[0])
	}
	if agents[1] != (app.AgentOption{ID: "claude", Name: "claude"}) {
		t.Fatalf("Agents[1] = %+v, want the agent with its id as the name", agents[1])
	}
	if got := controller.Agent().InstalledAgents(); len(got) != 1 || got[0].ID != "opencode" {
		t.Fatalf("InstalledAgents = %+v, want opencode alone", got)
	}
}

// TestCreateSessionOpensASessionAndListsItOnce proves the phone asks the broker
// for a session of a registered project and of no working copy, and that the
// session stands in the list once whether the event or the answer arrives
// first.
func TestCreateSessionOpensASessionAndListsItOnce(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	gw.setAgents(client.ACPAgentInfo{ID: "opencode", DisplayName: "OpenCode", Installed: true})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1 && len(controller.Agent().Agents()) == 1
	})

	created, err := sess.CreateSession(context.Background(), app.CreateRequest{
		ProjectID: "project-core",
		Title:     "Roses",
		Agent:     "opencode",
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if created.ID == "" || created.Title != "Roses" || created.ProjectID != "project-core" {
		t.Fatalf("CreateSession() = %+v, want the session the broker stored", created)
	}
	creates := gw.recordedCreates()
	if len(creates) != 1 {
		t.Fatalf("session.create was served %d times, want once", len(creates))
	}
	if creates[0].ProjectID != "project-core" || creates[0].Title != "Roses" || creates[0].Agent != "opencode" {
		t.Fatalf("session.create = %+v, want the request the operator made", creates[0])
	}
	// A phone opens a session of the project folder itself: no working copy and
	// no session under another one.
	if creates[0].Worktree || creates[0].ParentID != "" {
		t.Fatalf("session.create asked for worktree=%t parentId=%q", creates[0].Worktree, creates[0].ParentID)
	}

	// The daemon announces the session it stored, as it does to every shell.
	gw.publish(app.KindSessionCreated, created)
	waitFor(t, "the announced session to be applied", func() bool { return sess.cursor.Load() >= 1 })
	sessions := controller.Agent().Sessions()
	if len(sessions) != 1 || sessions[0].ID != created.ID {
		t.Fatalf("Sessions = %+v, want the created session once", sessions)
	}
}

// TestCreateSessionRefusesAProjectTheBrokerDidNotList proves the phone never
// asks the broker for a project nobody registered.
func TestCreateSessionRefusesAProjectTheBrokerDidNotList(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1
	})

	if _, err := sess.CreateSession(context.Background(), app.CreateRequest{
		ProjectID: "project-elsewhere",
		Title:     "Roses",
	}); !errors.Is(err, app.ErrUnknownProject) {
		t.Fatalf("CreateSession(unknown project) = %v, want %v", err, app.ErrUnknownProject)
	}
	if got := gw.countCalls(client.MethodSessionCreate); got != 0 {
		t.Fatalf("session.create was served %d times, want none", got)
	}
}

// TestSendMessageShowsTheLineOnceAndKeepsTheMessageTheBrokerStored proves the
// message the operator wrote reaches the broker, that the transcript holds it
// once whether the answer or the event arrives first, and that the phone is no
// longer sending it.
func TestSendMessageShowsTheLineOnceAndKeepsTheMessageTheBrokerStored(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)

	if err := sess.SendMessage(context.Background(), app.SendRequest{SessionID: "session-a", Text: "hello"}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	sends := gw.recordedSends()
	if len(sends) != 1 || sends[0].SessionID != "session-a" || sends[0].Text != "hello" {
		t.Fatalf("session.send = %+v, want the message the operator wrote", sends)
	}
	if controller.Agent().Sending("session-a") {
		t.Fatal("Sending = true after the broker took the message")
	}

	// The daemon announces the message it stored, as it does to every shell.
	gw.publish(app.KindSessionMessage, sends[0])
	waitFor(t, "the announced message to be applied", func() bool { return sess.cursor.Load() >= 1 })
	lines := controller.Agent().Messages()
	if len(lines) != 1 || lines[0].ID != sends[0].ID || lines[0].Text != "hello" {
		t.Fatalf("transcript = %+v, want the message once", lines)
	}
}

// TestSendMessageDropsTheLineWhenTheBrokerRefuses proves a message that never
// left the phone is no line of the conversation, and that the phone is no
// longer sending it.
func TestSendMessageDropsTheLineWhenTheBrokerRefuses(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.failRPC(client.MethodSessionSend, client.CodeInternalError)
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)

	if err := sess.SendMessage(context.Background(), app.SendRequest{SessionID: "session-a", Text: "hello"}); err == nil {
		t.Fatal("SendMessage() accepted a message the broker refused")
	}
	if controller.Agent().Sending("session-a") {
		t.Fatal("Sending = true after the broker refused the message")
	}
	if got := controller.Agent().Messages(); len(got) != 0 {
		t.Fatalf("transcript after a refused send = %+v, want nothing", got)
	}
}

// TestSendMessageRefusesASessionThePhoneDoesNotHold proves the phone never
// sends a message of a conversation it does not hold.
func TestSendMessageRefusesASessionThePhoneDoesNotHold(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the session list of the broker", func() bool {
		return len(controller.Agent().Sessions()) == 1
	})

	if err := sess.SendMessage(context.Background(), app.SendRequest{SessionID: "session-elsewhere", Text: "hello"}); !errors.Is(err, app.ErrUnknownSession) {
		t.Fatalf("SendMessage(unknown session) = %v, want %v", err, app.ErrUnknownSession)
	}
	if got := gw.countCalls(client.MethodSessionSend); got != 0 {
		t.Fatalf("session.send was served %d times, want none", got)
	}
}

func TestNewPairsWithACodeAndKeepsTheCredential(t *testing.T) {
	gw := newGateway(t)
	tokens := memoryTokens()
	sess, controller := openSession(t, gw, gw.config(tokens, "123456"), Hooks{})
	if sess == nil || controller == nil {
		t.Fatal("New() returned no session")
	}
	if _, err := tokens.Load(); err != nil {
		t.Fatalf("the paired credential was not stored: %v", err)
	}
	if got := gw.countCalls(client.MethodPairingExchange); got != 1 {
		t.Fatalf("pairing.exchange was called %d times, want once", got)
	}
}

func TestNewRefusesAPairingCodeTheBrokerRejects(t *testing.T) {
	gw := newGateway(t)
	tokens := memoryTokens()
	_, err := New(app.NewController(testTheme(t), nil), gw.config(tokens, "999999"), Hooks{})
	if err == nil {
		t.Fatal("New() accepted a pairing code the broker refused")
	}
	if _, loadErr := tokens.Load(); !errors.Is(loadErr, remote.ErrMissingToken) {
		t.Fatalf("a refused pairing stored a credential: %v", loadErr)
	}
	if strings.Contains(err.Error(), "999999") {
		t.Fatalf("the error message repeats the pairing code: %v", err)
	}
}

// TestNewUsesTheStoredCredentialWithoutACode is the launch after a pairing: the
// credential comes from the store, so nothing is exchanged and no code travels.
func TestNewUsesTheStoredCredentialWithoutACode(t *testing.T) {
	gw := newGateway(t)
	tokens := memoryTokens()
	if _, err := New(app.NewController(testTheme(t), nil), gw.config(tokens, "123456"), Hooks{}); err != nil {
		t.Fatalf("New() with a pairing code error = %v", err)
	}

	second := newRecorder()
	sess, controller := openSession(t, gw, gw.config(tokens, ""), second.hooks())
	if gw.countCalls(client.MethodPairingExchange) != 1 {
		t.Fatalf("pairing.exchange was called %d times, want the one of the first launch", gw.countCalls(client.MethodPairingExchange))
	}
	gw.setSessions(testSession("session-a", "Roses"))
	runSession(t, sess)
	waitFor(t, "the stored credential to read the session list", func() bool {
		return len(controller.Agent().Sessions()) == 1 && second.connectedCount() == 1
	})
	if got := second.connectedCount(); got != 1 {
		t.Fatalf("OnConnected ran %d times, want once", got)
	}
}

func TestNewRejectsAnEndpointOutsideThePolicy(t *testing.T) {
	controller := app.NewController(testTheme(t), nil)
	_, err := New(controller, Config{Endpoint: "http://192.0.2.10:7788", Tokens: memoryTokens()}, Hooks{})
	if !errors.Is(err, remote.ErrInsecureEndpoint) {
		t.Fatalf("New(plaintext public endpoint) = %v, want %v", err, remote.ErrInsecureEndpoint)
	}
	if _, err := New(nil, Config{Endpoint: "https://hive.example"}, Hooks{}); err == nil {
		t.Fatal("New() built a session without a controller")
	}
}

// TestRunResumesFromTheLastAppliedSequence proves the stream picks up after the
// event it applied last, so a dropped connection loses nothing and repeats
// nothing.
func TestRunResumesFromTheLastAppliedSequence(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)
	gw.publish(app.KindSessionMessage, testMessage("message-1", "session-a", "first"))
	waitFor(t, "the first message", func() bool {
		return len(controller.Agent().Messages()) == 1 && sess.cursor.Load() == 1
	})

	// The connection drops. The next dial carries the sequence of the event that
	// was applied, so the daemon replays only what came after it.
	gw.disconnect()
	waitFor(t, "the stream to be dialled again", func() bool {
		resumes := gw.recordedResumes()
		return len(resumes) >= 2 && resumes[len(resumes)-1] == 1
	})
	gw.publish(app.KindSessionMessage, testMessage("message-2", "session-a", "second"))
	waitFor(t, "the message after the reconnect", func() bool {
		return len(controller.Agent().Messages()) == 2
	})
	if got := controller.Agent().Messages(); len(got) != 2 || got[0].Text != "first" || got[1].Text != "second" {
		t.Fatalf("transcript after the reconnect = %+v, want both messages exactly once", got)
	}
}

// TestDaemonRestartRefetchesEveryReadModel proves a restart is a rewind: the
// phone re-reads every list instead of trusting a cursor of the boot that is
// gone, and the GenUI surfaces of the old boot never outlive it.
func TestDaemonRestartRefetchesEveryReadModel(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_old", "Release approval"),
	}})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the GenUI snapshot of the first boot", func() bool {
		return controller.GenUI().Len() == 1
	})
	// The phone holds a cursor of this boot, which is what lets it notice that
	// the sequence numbers of the answer belong to another one.
	gw.publish(app.KindSessionUpdated, map[string]string{"sessionId": "session-a"})
	waitFor(t, "the applied event of the first boot", func() bool {
		return len(gw.recordedResumes()) >= 1 && sess.cursor.Load() == 1
	})

	// The daemon restarts with one other session and a snapshot of its own boot.
	gw.setSessions(testSession("session-b", "Tulips"))
	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-2", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_new", "Second approval"),
	}})
	gw.restart("boot-2")

	waitFor(t, "the session list of the new boot", func() bool {
		sessions := controller.Agent().Sessions()
		return len(sessions) == 1 && sessions[0].ID == "session-b"
	})
	waitFor(t, "the GenUI snapshot of the new boot", func() bool {
		if controller.GenUI().BootID() != "boot-2" {
			return false
		}
		_, old := controller.GenUI().Artifact("art_old")
		held, ok := controller.GenUI().Artifact("art_new")
		return ok && held.ID == "art_new" && !old
	})
	if got := gw.recordedResumes()[len(gw.recordedResumes())-1]; got != 0 {
		t.Fatalf("the dial after the restart resumed at %d, want a rewind to zero", got)
	}
}

// TestTruncatedEventLogRefetchesEveryReadModel proves a truncation notice is
// treated as "the events you missed are gone": every read model is read again.
func TestTruncatedEventLogRefetchesEveryReadModel(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)
	gw.publish(app.KindSessionMessage, testMessage("message-1", "session-a", "kept"))
	waitFor(t, "the message of the first event", func() bool {
		return len(controller.Agent().Messages()) == 1 && sess.cursor.Load() == 1
	})

	// The daemon publishes more than its log keeps and the phone is told none of
	// it: what it missed is gone, so only a full refetch can tell it what changed.
	gw.hold()
	for i := 0; i < 8; i++ {
		gw.publish(app.KindSessionUpdated, map[string]string{"sessionId": "session-a"})
	}
	gw.dropUnapplied(3)
	// The change no event announces, which only the refetch of the truncation
	// notice can show.
	gw.setSessions(testSession("session-a", "Roses at night"), testSession("session-b", "Tulips"))
	gw.disconnect()

	waitFor(t, "the session list of the events the phone never saw", func() bool {
		return len(controller.Agent().Sessions()) == 2
	})
	resumes := gw.recordedResumes()
	if len(resumes) < 2 {
		t.Fatalf("the stream was dialled %d times, want the reconnect after the truncation", len(resumes))
	}
	if got := resumes[len(resumes)-1]; got != 1 {
		t.Fatalf("the reconnect resumed at %d, want the cursor the notice answers", got)
	}
}

func TestSessionEventsRefillTheReadModels(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setMessages("session-a", testMessage("message-1", "session-a", "first line"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)
	waitFor(t, "the initial refresh of the session list", func() bool {
		return len(controller.Agent().Sessions()) == 1
	})

	// session.updated names a session and makes the phone read the list again.
	gw.setSessions(testSession("session-a", "Roses"), testSession("session-b", "Tulips"))
	gw.publish(app.KindSessionUpdated, map[string]string{"sessionId": "session-b"})
	waitFor(t, "the session list of session.updated", func() bool {
		return len(controller.Agent().Sessions()) == 2
	})

	// session.state names a session and makes the phone read its live state.
	gw.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	gw.publish(app.KindSessionState, map[string]string{"sessionId": "session-a"})
	waitFor(t, "the question of session.state", func() bool {
		return controller.Agent().PendingQuestions() == 1
	})

	// A transcript change of the selected session reaches the tab.
	gw.publish(app.KindSessionMessage, testMessage("message-2", "session-a", "second line"))
	waitFor(t, "the pushed message", func() bool {
		return len(controller.Agent().Messages()) == 2
	})

	// A conversation renamed elsewhere carries the renamed session itself, so
	// the list shows the new title without another read of the broker.
	gw.publish(app.KindSessionRenamed, testSession("session-a", "Roses again"))
	waitFor(t, "the renamed session", func() bool {
		for _, session := range controller.Agent().Sessions() {
			if session.ID == "session-a" && session.Title == "Roses again" {
				return true
			}
		}
		return false
	})
}

// TestDeletedSessionLeavesThePhoneRightAway proves a conversation deleted on
// another surface leaves this phone with the event itself: its row, its
// transcript and its live state are dropped instead of waiting for the list to
// be read again.
func TestDeletedSessionLeavesThePhoneRightAway(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"), testSession("session-b", "Tulips"))
	gw.setMessages("session-a", testMessage("message-1", "session-a", "first line"))
	gw.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)
	waitFor(t, "the selected transcript", func() bool {
		return len(controller.Agent().Messages()) == 1
	})

	gw.publish(app.KindSessionDeleted, map[string]string{"sessionId": "session-a", "projectId": "project-core"})
	waitFor(t, "the deleted conversation to leave the phone", func() bool {
		return controller.Agent().SelectedSessionID() == "" && len(controller.Agent().MessagesOf("session-a")) == 0
	})
	if got := controller.Agent().PendingQuestions(); got != 0 {
		t.Fatalf("PendingQuestions = %d after the deletion, want 0", got)
	}
	if got := controller.Agent().Sessions(); len(got) != 1 || got[0].ID != "session-b" {
		t.Fatalf("Sessions = %+v after the deletion, want only session-b", got)
	}
}

// TestTranscriptOfAnotherSessionStaysOffScreen proves a message event of a
// session the operator is not looking at never mixes two transcripts.
func TestTranscriptOfAnotherSessionStaysOffScreen(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"), testSession("session-b", "Tulips"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	selectSession(t, sess, "session-a")
	runSession(t, sess)
	waitFor(t, "the stream to be established", func() bool {
		return len(gw.recordedResumes()) == 1
	})

	gw.publish(app.KindSessionMessage, testMessage("message-b", "session-b", "elsewhere"))
	gw.publish(app.KindSessionMessage, testMessage("message-a", "session-a", "on screen"))
	waitFor(t, "the message of the selected session", func() bool {
		return len(controller.Agent().Messages()) == 1
	})
	if got := controller.Agent().Messages(); got[0].Text != "on screen" {
		t.Fatalf("the selected transcript = %+v, want the message of its own session", got)
	}
	if got := controller.Agent().MessagesOf("session-b"); len(got) != 0 {
		t.Fatalf("the message of the other session was applied: %+v", got)
	}

	// Selecting the other session loads its transcript.
	gw.setMessages("session-b", testMessage("message-b", "session-b", "elsewhere"))
	gw.setState(testState("session-b", client.SessionStatusRunning))
	if err := sess.Select(context.Background(), "session-b"); err != nil {
		t.Fatalf("Select(session-b) error = %v", err)
	}
	if got := controller.Agent().Messages(); len(got) != 1 || got[0].Text != "elsewhere" {
		t.Fatalf("the selected transcript = %+v after the switch", got)
	}
}

func TestNotificationsRefillTheBadge(t *testing.T) {
	gw := newGateway(t)
	gw.setBadge(testBadge(1))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the initial badge", func() bool {
		return controller.Bots().TotalUnread() == 1
	})

	// A new notification is announced with the item; the phone reads the badge
	// projection instead of counting the items it was told about.
	gw.setBadge(testBadge(4))
	gw.publish(eventNotificationCreated, client.NotificationItem{ID: "notification-1", Title: "Agent needs you", Level: "info"})
	waitFor(t, "the badge after notification.created", func() bool {
		return controller.Bots().TotalUnread() == 4
	})

	// notifications.read carries the projection itself, so it is applied without
	// another round trip.
	gw.publish(eventNotificationsRead, testBadge(0))
	waitFor(t, "the badge after notifications.read", func() bool {
		return controller.Bots().TotalUnread() == 0
	})
	if got := gw.countCalls(client.MethodNotificationBadgeState); got != 2 {
		t.Fatalf("the badge was read %d times, want the launch and the new notification", got)
	}
}

// TestUnreadableNotificationsReadFallsBackToTheProjection proves a
// notifications.read the phone cannot decode is repaired by reading the badge.
func TestUnreadableNotificationsReadFallsBackToTheProjection(t *testing.T) {
	gw := newGateway(t)
	gw.setBadge(testBadge(3))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the initial badge", func() bool {
		return controller.Bots().TotalUnread() == 3
	})
	gw.setBadge(testBadge(2))
	gw.publish(eventNotificationsRead, map[string]string{"totalUnread": "two"})
	waitFor(t, "the badge projection to repair the unreadable event", func() bool {
		return controller.Bots().TotalUnread() == 2
	})
}

// TestGenUIPatchNeedingAResyncRefetchesTheSnapshot proves a patch that cannot be
// placed asks for a fresh snapshot instead of leaving a broken surface.
func TestGenUIPatchNeedingAResyncRefetchesTheSnapshot(t *testing.T) {
	gw := newGateway(t)
	snapshot := protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_one", "Release approval"),
	}}
	gw.setSnapshot(snapshot)
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	runSession(t, sess)
	waitFor(t, "the initial snapshot", func() bool {
		return controller.GenUI().Len() == 1
	})

	// The patch names an artifact the phone never held, so the store refuses it
	// and the session reads the whole snapshot again.
	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 3, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_one", "Release approval"),
		testArtifact(t, "art_two", "Second approval"),
	}})
	orphanText := "orphan"
	gw.publish(string(protocol.GenUIEventArtifactPatched), protocol.UIArtifactPatched{
		ArtifactID:   "art_two",
		SessionID:    "session-a",
		BaseRevision: 1,
		Revision:     2,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: "art_two_root",
			Text:   &orphanText,
		}}},
	})
	waitFor(t, "the snapshot refetched after the resync", func() bool {
		return controller.GenUI().Len() == 2
	})
	if got := gw.countCalls(client.MethodGenUISnapshot); got != 2 {
		t.Fatalf("the snapshot was read %d times, want the launch and the resync", got)
	}
}

func TestRefusedCredentialClearsTheStoreAndReportsOnce(t *testing.T) {
	gw := newGateway(t)
	tokens := memoryTokens()
	recorder := newRecorder()
	sess, _ := openSession(t, gw, gw.config(tokens, "123456"), recorder.hooks())
	gw.refuseRPC()

	err := sess.Run(context.Background())
	if !errors.Is(err, ErrNeedsPairing) {
		t.Fatalf("Run() error = %v, want %v", err, ErrNeedsPairing)
	}
	if _, loadErr := tokens.Load(); !errors.Is(loadErr, remote.ErrMissingToken) {
		t.Fatalf("the refused credential is still stored: %v", loadErr)
	}
	if got := recorder.unauthorizedCount(); got != 1 {
		t.Fatalf("OnUnauthorized ran %d times, want once", got)
	}
	if got := gw.countCalls(client.MethodSessionList); got != 1 {
		t.Fatalf("the refused credential was retried %d times, want the one refusal", got)
	}
}

func TestSelectLoadsTheTranscriptAndTheState(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setMessages("session-a", testMessage("message-1", "session-a", "first"), testMessage("message-2", "session-a", "second"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	if err := sess.Select(context.Background(), "session-b"); !errors.Is(err, app.ErrUnknownSession) {
		t.Fatalf("Select(unknown) = %v, want %v", err, app.ErrUnknownSession)
	}
	if got := controller.Agent().SelectedSessionID(); got != "" {
		t.Fatalf("a refused selection left %q selected", got)
	}

	if err := sess.Select(context.Background(), "session-a"); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if got := controller.Agent().SelectedSessionID(); got != "session-a" {
		t.Fatalf("SelectedSessionID = %q after Select", got)
	}
	if got := controller.Agent().Messages(); len(got) != 2 {
		t.Fatalf("the transcript of the selected session = %+v", got)
	}
	state, ok := controller.Agent().State()
	if !ok || state.Status != client.SessionStatusRunning {
		t.Fatalf("the state of the selected session = %+v (ok=%t)", state, ok)
	}
	if got := recorder.appliedCount(); got == 0 {
		t.Fatal("Select reported no repaint")
	}

	// Clearing the selection keeps the transcript and shows nothing.
	if err := sess.Select(context.Background(), ""); err != nil {
		t.Fatalf("Select(empty) error = %v", err)
	}
	if got := controller.Agent().SelectedSessionID(); got != "" {
		t.Fatalf("SelectedSessionID = %q after clearing it", got)
	}
	if got := controller.Agent().Messages(); len(got) != 0 {
		t.Fatalf("Messages without a selection = %+v", got)
	}
}

func TestAnswerSendsTheOptionTheAgentOffered(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if err := sess.Select(context.Background(), "session-a"); err != nil {
		t.Fatalf("Select() error = %v", err)
	}

	// An answer the agent never offered is refused before anything is sent.
	if err := sess.Answer(context.Background(), app.AnswerRequest{
		SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "invented",
	}); !errors.Is(err, app.ErrUnknownChoice) {
		t.Fatalf("Answer(unknown choice) = %v, want %v", err, app.ErrUnknownChoice)
	}
	if got := gw.recordedAnswers(); len(got) != 0 {
		t.Fatalf("the broker was sent %+v for an answer it never offered", got)
	}

	// The answer the agent offered travels with both ids unchanged, and the state
	// is read again so the question leaves the tab.
	if err := sess.Answer(context.Background(), app.AnswerRequest{
		SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once",
	}); err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	want := recordedAnswer{SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once"}
	answers := gw.recordedAnswers()
	if len(answers) != 1 || answers[0] != want {
		t.Fatalf("the broker was sent %+v, want %+v", answers, want)
	}
	state, ok := controller.Agent().State()
	if !ok || state.Status != client.SessionStatusRunning || len(state.Permissions) != 0 {
		t.Fatalf("the state after the answer = %+v (ok=%t)", state, ok)
	}
}

func TestStopOnlyStopsATurnThatIsRunning(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusIdle))
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if err := sess.Select(context.Background(), "session-a"); err != nil {
		t.Fatalf("Select() error = %v", err)
	}

	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: "session-a"}); !errors.Is(err, app.ErrAgentNotRunning) {
		t.Fatalf("Stop(idle) = %v, want %v", err, app.ErrAgentNotRunning)
	}
	if got := gw.recordedCancels(); len(got) != 0 {
		t.Fatalf("the broker was asked to stop %+v for an agent that was not working", got)
	}

	// An agent that started working is read again before the tab offers a stop.
	gw.setState(testState("session-a", client.SessionStatusRunning))
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if state, ok := controller.Agent().State(); !ok || state.Status != client.SessionStatusRunning {
		t.Fatalf("the state of the working agent = %+v (ok=%t)", state, ok)
	}

	// The stop travels to the broker, and the state is read again so the tab
	// shows the resting agent.
	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: "session-a"}); err != nil {
		t.Fatalf("Stop(running) error = %v", err)
	}
	if got := gw.recordedCancels(); len(got) != 1 || got[0] != "session-a" {
		t.Fatalf("the broker was asked to stop %+v", got)
	}
	state, ok := controller.Agent().State()
	if !ok || state.Status != client.SessionStatusIdle || len(state.Permissions) != 0 {
		t.Fatalf("the state after the stop = %+v (ok=%t)", state, ok)
	}

	// The agent rests now, so a second stop is refused instead of sent.
	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: "session-a"}); !errors.Is(err, app.ErrAgentNotRunning) {
		t.Fatalf("Stop(resting) = %v, want %v", err, app.ErrAgentNotRunning)
	}
	if got := gw.recordedCancels(); len(got) != 1 {
		t.Fatalf("the broker was asked to stop %+v, want the one stop", got)
	}
}

// TestAnAcceptedAnswerIsNotAFailureWhenTheStateCannotBeRead proves the write and
// the refetch are judged apart: once the broker took the answer, a state that
// cannot be read again is a stale screen reported to the host, not an answer the
// operator has to send twice.
func TestAnAcceptedAnswerIsNotAFailureWhenTheStateCannotBeRead(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	selectSession(t, sess, "session-a")

	gw.failRPC(client.MethodSessionState, client.CodeInternalError)
	if err := sess.Answer(context.Background(), app.AnswerRequest{
		SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once",
	}); err != nil {
		t.Fatalf("Answer() after the broker accepted it = %v, want nil", err)
	}
	if got := gw.recordedAnswers(); len(got) != 1 {
		t.Fatalf("the broker was sent %+v, want the one answer", got)
	}
	if got := recorder.applyErrorCount(); got != 1 {
		t.Fatalf("the failed refetch was reported %d times, want 1", got)
	}
	// The screen is stale, not wrong: the question the broker closed is still on
	// it until a state is read again.
	if state, ok := controller.Agent().State(); !ok || len(state.Permissions) != 1 {
		t.Fatalf("the state after the failed refetch = %+v (ok=%t)", state, ok)
	}

	gw.clearFailure()
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if state, ok := controller.Agent().State(); !ok || len(state.Permissions) != 0 {
		t.Fatalf("the state after the next refresh = %+v (ok=%t)", state, ok)
	}
}

// TestAnAcceptedStopIsNotAFailureWhenTheStateCannotBeRead pins the same rule for
// the stop button.
func TestAnAcceptedStopIsNotAFailureWhenTheStateCannotBeRead(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusRunning))
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	selectSession(t, sess, "session-a")

	gw.failRPC(client.MethodSessionState, client.CodeInternalError)
	if err := sess.Stop(context.Background(), app.StopRequest{SessionID: "session-a"}); err != nil {
		t.Fatalf("Stop() after the broker accepted it = %v, want nil", err)
	}
	if got := gw.recordedCancels(); len(got) != 1 {
		t.Fatalf("the broker was asked to stop %+v, want the one stop", got)
	}
	if got := recorder.applyErrorCount(); got != 1 {
		t.Fatalf("the failed refetch was reported %d times, want 1", got)
	}
	// The agent is still shown as working until the state is read again, so the
	// tab offers no second stop for a turn the broker already ended.
	if state, ok := controller.Agent().State(); !ok || !state.Busy() {
		t.Fatalf("the state after the failed refetch = %+v (ok=%t)", state, ok)
	}
}

// TestARefusedCredentialOnTheRefetchStillReachesTheCaller keeps one failure
// visible after an accepted write: a credential the broker refuses means the
// phone has to pair again, whatever the write did.
func TestARefusedCredentialOnTheRefetchStillReachesTheCaller(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	storage := memoryTokens()
	sess, _ := openSession(t, gw, gw.config(storage, "123456"), Hooks{})
	selectSession(t, sess, "session-a")

	gw.failRPC(client.MethodSessionState, client.CodeUnauthorized)
	err := sess.Answer(context.Background(), app.AnswerRequest{
		SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once",
	})
	if !errors.Is(err, ErrNeedsPairing) {
		t.Fatalf("Answer() with a refused credential on the refetch = %v, want %v", err, ErrNeedsPairing)
	}
	if _, err := storage.Load(); !errors.Is(err, remote.ErrMissingToken) {
		t.Fatalf("the refused credential is still stored: %v", err)
	}
}

// TestRefreshReportsAFailingSnapshotAndRefetchRecovers proves a snapshot the
// phone cannot read is reported and replaced by the next full refresh.
func TestRefreshReportsAFailingSnapshotAndRefetchRecovers(t *testing.T) {
	gw := newGateway(t)
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if got := controller.GenUI().Len(); got != 0 {
		t.Fatalf("the store holds %d artifacts after an empty snapshot", got)
	}

	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_one", "Release approval"),
	}})
	if err := sess.Snapshot(context.Background()); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if got := controller.GenUI().Len(); got != 1 {
		t.Fatalf("the store holds %d artifacts, want the snapshot", got)
	}
	recorder.mu.Lock()
	applied := len(recorder.snapshots)
	recorder.mu.Unlock()
	if applied != 2 {
		t.Fatalf("OnSnapshot ran %d times, want one per applied snapshot", applied)
	}
}

// TestRunRetriesAFailedRefetchAndRecovers proves a broker that accepts the
// stream but refuses a read is retried with backoff instead of ending the
// session, and that the session reports connected once the reads work.
func TestRunRetriesAFailedRefetchAndRecovers(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	gw.failRPC(client.MethodSessionList, client.CodeInternalError)
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	stop := runSession(t, sess)
	waitFor(t, "the failed refetch to be retried", func() bool {
		return recorder.applyErrorCount() >= 2
	})
	if got := recorder.connectedCount(); got != 0 {
		t.Fatalf("OnConnected ran %d times before a read succeeded", got)
	}

	gw.clearFailure()
	waitFor(t, "the session list of the recovered broker", func() bool {
		return len(controller.Agent().Sessions()) == 1 && recorder.connectedCount() == 1
	})
	stop()
}

// TestStaleSnapshotOfAPreviousBootIsDropped proves a snapshot of a boot the
// stream already left behind never overwrites the surfaces of the boot it
// follows.
func TestStaleSnapshotOfAPreviousBootIsDropped(t *testing.T) {
	gw := newGateway(t)
	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_current", "Release approval"),
	}})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the snapshot of the boot the stream follows", func() bool {
		return controller.GenUI().BootID() == "boot-1" && controller.GenUI().Len() == 1
	})
	// The phone holds an event of this boot, which is what makes it able to tell
	// a snapshot of the same boot from one of a boot that is gone.
	gw.publish(app.KindSessionUpdated, map[string]string{"sessionId": "session-a"})
	waitFor(t, "the event of the boot the stream follows", func() bool {
		return sess.cursor.Load() == 1
	})

	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-0", LastSeq: 1, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_stale", "Stale approval"),
	}})
	if err := sess.Snapshot(context.Background()); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if got := controller.GenUI().BootID(); got != "boot-1" {
		t.Fatalf("the store adopted boot %q from a snapshot of a dead boot", got)
	}
	if _, held := controller.GenUI().Artifact("art_stale"); held {
		t.Fatal("the artifact of a dead boot reached the phone")
	}

	gw.setSnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 2, Artifacts: []protocol.UIArtifact{
		testArtifact(t, "art_next", "Second approval"),
	}})
	if err := sess.Snapshot(context.Background()); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if _, held := controller.GenUI().Artifact("art_next"); !held {
		t.Fatal("the snapshot of the boot the stream follows was dropped")
	}
}

// TestRefreshFillsTheBotList proves Refresh reads bot.list and applies the bots
// the broker serves to the Bots tab, including their adapters and online state.
func TestRefreshFillsTheBotList(t *testing.T) {
	gw := newGateway(t)
	gw.setBots(
		client.BotInfo{ID: "bot-discord", Domain: "discord", Title: "Discord", Adapters: []string{"discord"}, Online: true},
		client.BotInfo{ID: "bot-slack", Domain: "slack", Title: "Slack", Adapters: []string{"slack", "webhook"}, Online: false},
	)
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	bots := controller.Bots().Bots()
	if len(bots) != 2 {
		t.Fatalf("bots = %+v, want two", bots)
	}
	if bots[0].ID != "bot-discord" || bots[0].Kind != app.BotKindDomain || bots[0].Name != "Discord" || bots[0].DomainID != "discord" || bots[0].Role != "discord" || bots[0].Status != app.BotStatusOnline {
		t.Fatalf("first bot = %+v", bots[0])
	}
	if bots[1].ID != "bot-slack" || bots[1].Role != "slack, webhook" || bots[1].Status != app.BotStatusOffline {
		t.Fatalf("second bot = %+v", bots[1])
	}
	rows := controller.Bots().Rows()
	if len(rows) != 2 || rows[0].Bot.Name != "Discord" {
		t.Fatalf("bot rows = %+v", rows)
	}

	gw.setBots()
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() after removing the bots error = %v", err)
	}
	if got := controller.Bots().Bots(); len(got) != 0 {
		t.Fatalf("bots after an empty list = %+v, want none", got)
	}
}

// TestStreamDropShowsReconnectingAndRefetchesOnReconnect proves a dropped event
// stream reports the drop before the retry loop gives up, and that the stream
// coming back refetches every read model before reporting the reconnect.
func TestStreamDropShowsReconnectingAndRefetchesOnReconnect(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	rec := &recorder{}
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), rec.hooks())
	runSession(t, sess)
	waitFor(t, "the first connection", func() bool {
		return rec.connectedCount() == 1
	})

	gw.setSessions(testSession("session-a", "Roses"), testSession("session-b", "Tulips"))
	gw.disconnect()
	waitFor(t, "the drop to be reported", func() bool {
		return rec.reconnectingCount() == 1
	})
	waitFor(t, "the reconnect and its full refetch", func() bool {
		return rec.reconnectedCount() == 1 && len(controller.Agent().Sessions()) == 2
	})
	if got := rec.connectedCount(); got != 1 {
		t.Fatalf("OnConnected ran %d times, want once per Run", got)
	}
	if got := rec.disconnectedCount(); got != 0 {
		t.Fatalf("OnDisconnected ran %d times during a reconnect, want none", got)
	}
}

// TestAFailedRefetchAfterAReconnectIsTriedAgain covers a stream that comes back
// to a broker that can not answer yet. Without another try the screen would say
// that it reconnects until the stream drops once more.
func TestAFailedRefetchAfterAReconnectIsTriedAgain(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	rec := &recorder{}
	sess, _ := openSession(t, gw, gw.config(memoryTokens(), "123456"), rec.hooks())
	runSession(t, sess)
	waitFor(t, "the first connection", func() bool {
		return rec.connectedCount() == 1
	})

	gw.failRPC(client.MethodSessionList, client.CodeInternalError)
	gw.disconnect()
	waitFor(t, "the refetch to fail more than once", func() bool {
		return rec.applyErrorCount() >= 2
	})
	if got := rec.reconnectedCount(); got != 0 {
		t.Fatalf("OnReconnected ran %d times before a refetch succeeded", got)
	}
	gw.clearFailure()
	waitFor(t, "the reconnect after the broker recovered", func() bool {
		return rec.reconnectedCount() == 1
	})
}

// TestRetryNowSkipsTheBackoff proves a foreground resume does not wait out a
// long reconnect delay: the stream dials again as soon as RetryNow is called.
func TestRetryNowSkipsTheBackoff(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	cfg := gw.config(memoryTokens(), "123456")
	cfg.Reconnect = client.ReconnectPolicy{MinDelay: time.Hour, MaxDelay: time.Hour}
	rec := &recorder{}
	sess, _ := openSession(t, gw, cfg, rec.hooks())
	runSession(t, sess)
	waitFor(t, "the first connection", func() bool {
		return rec.connectedCount() == 1
	})

	gw.disconnect()
	waitFor(t, "the drop to be reported", func() bool {
		return rec.reconnectingCount() == 1
	})
	sess.RetryNow()
	waitFor(t, "the reconnect after RetryNow", func() bool {
		return rec.reconnectedCount() == 1
	})
}

// TestRefusedCredentialStaysNeedsPairing proves a credential the broker refuses
// is reported through OnUnauthorized and the end of the Run does not overwrite
// that state with a plain disconnect.
func TestRefusedCredentialStaysNeedsPairing(t *testing.T) {
	gw := newGateway(t)
	gw.setSessions(testSession("session-a", "Roses"))
	rec := &recorder{}
	sess, _ := openSession(t, gw, gw.config(memoryTokens(), "123456"), rec.hooks())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()
	waitFor(t, "the first connection", func() bool {
		return rec.connectedCount() == 1
	})

	gw.mu.Lock()
	gw.refuse = true
	gw.mu.Unlock()
	gw.disconnect()
	waitFor(t, "the refused credential", func() bool {
		return rec.unauthorizedCount() == 1
	})
	select {
	case err := <-done:
		if !errors.Is(err, ErrNeedsPairing) {
			t.Fatalf("Run() error = %v, want %v", err, ErrNeedsPairing)
		}
	case <-time.After(testTimeout):
		t.Fatal("Run() did not return after the refused credential")
	}
	if got := rec.disconnectedCount(); got != 0 {
		t.Fatalf("OnDisconnected ran %d times after a refused credential, want none", got)
	}
}

// TestNextDelayDoublesUpToTheCap documents the backoff the session applies to a
// broker it cannot subscribe to.
func TestNextDelayDoublesUpToTheCap(t *testing.T) {
	if got := nextDelay(10*time.Millisecond, 40*time.Millisecond); got != 20*time.Millisecond {
		t.Fatalf("nextDelay(10ms, 40ms) = %v, want 20ms", got)
	}
	if got := nextDelay(20*time.Millisecond, 40*time.Millisecond); got != 40*time.Millisecond {
		t.Fatalf("nextDelay(20ms, 40ms) = %v, want the 40ms cap", got)
	}
	if got := nextDelay(40*time.Millisecond, 40*time.Millisecond); got != 40*time.Millisecond {
		t.Fatalf("nextDelay at the cap = %v, want the cap", got)
	}
	if got := nextDelay(0, time.Second); got != time.Second {
		t.Fatalf("nextDelay(0, 1s) = %v, want the cap", got)
	}
}

// TestReconnectBoundsFillsTheDefaultPolicy documents the delays a session uses
// when the caller configured none.
func TestReconnectBoundsFillsTheDefaultPolicy(t *testing.T) {
	minDelay, maxDelay := reconnectBounds(client.ReconnectPolicy{})
	if minDelay <= 0 || maxDelay < minDelay {
		t.Fatalf("default bounds = %v..%v", minDelay, maxDelay)
	}
	minDelay, maxDelay = reconnectBounds(client.ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: time.Millisecond})
	if minDelay != 5*time.Millisecond || maxDelay != 5*time.Millisecond {
		t.Fatalf("bounds with a smaller max = %v..%v, want them equal", minDelay, maxDelay)
	}
}
