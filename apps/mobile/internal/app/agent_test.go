package app

import (
	"errors"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func TestAgentStateReplacesSessionsAndDropsAGoneSelection(t *testing.T) {
	state := NewAgentState()
	if got := state.Sessions(); len(got) != 0 {
		t.Fatalf("fresh state lists %d sessions, want 0", len(got))
	}
	if got := state.SelectedSessionID(); got != "" {
		t.Fatalf("fresh selection = %q, want none", got)
	}
	state.SetSessions([]client.Session{testSession("session-a", "Roses"), testSession("session-b", "Tulips")})
	if err := state.SelectSession("session-b"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	if got := state.SelectedSessionID(); got != "session-b" {
		t.Fatalf("SelectedSessionID = %q, want session-b", got)
	}
	selected, ok := state.SelectedSession()
	if !ok || selected.Title != "Tulips" {
		t.Fatalf("SelectedSession = %+v (ok=%t)", selected, ok)
	}

	// A session that the broker no longer lists can not stay selected: the tab
	// must never render a transcript of a session that is gone.
	state.SetSessions([]client.Session{testSession("session-a", "Roses")})
	if got := state.SelectedSessionID(); got != "" {
		t.Fatalf("selection = %q after the selected session was dropped from the list", got)
	}
	if _, ok := state.SelectedSession(); ok {
		t.Fatal("a dropped session is still reported as selected")
	}
	if err := state.SelectSession("session-b"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("SelectSession(unknown) = %v, want %v", err, ErrUnknownSession)
	}
	if err := state.SelectSession(""); err != nil {
		t.Fatalf("SelectSession(empty) = %v, want the selection cleared", err)
	}
	if got := state.SelectedSessionID(); got != "" {
		t.Fatalf("selection = %q after clearing it", got)
	}
}

func TestAgentStateUpsertsOneSession(t *testing.T) {
	state := NewAgentState()
	state.UpsertSession(testSession("session-a", "Roses"))
	state.UpsertSession(client.Session{})
	state.UpsertSession(testSession("session-b", "Tulips"))
	sessions := state.Sessions()
	if len(sessions) != 2 || sessions[0].ID != "session-a" || sessions[1].ID != "session-b" {
		t.Fatalf("Sessions = %+v, want the two inserted sessions in order", sessions)
	}

	renamed := testSession("session-a", "Roses at night")
	state.UpsertSession(renamed)
	sessions = state.Sessions()
	if len(sessions) != 2 {
		t.Fatalf("Sessions = %d entries after an upsert, want 2", len(sessions))
	}
	if sessions[0].Title != "Roses at night" {
		t.Fatalf("Sessions[0].Title = %q after an upsert", sessions[0].Title)
	}
	if sessions[1].ID != "session-b" {
		t.Fatalf("an upsert moved the other session: %+v", sessions)
	}
}

func TestAgentStateCopiesWhatItReturns(t *testing.T) {
	state := NewAgentState()
	state.SetSessions([]client.Session{testSession("session-a", "Roses")})
	state.SetMessages("session-a", []client.SessionMessage{testMessage("message-1", "session-a", "hello")})
	if err := state.SetState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if err := state.SelectSession("session-a"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}

	state.Sessions()[0].Title = "mutated"
	state.MessagesOf("session-a")[0].Text = "mutated"
	state.Messages()[0].Text = "mutated"
	state.Questions()[0].Title = "mutated"

	if got := state.Sessions()[0].Title; got != "Roses" {
		t.Errorf("Sessions title = %q after the caller mutated its copy", got)
	}
	if got := state.MessagesOf("session-a")[0].Text; got != "hello" {
		t.Errorf("MessagesOf text = %q after the caller mutated its copy", got)
	}
	if got := state.Messages()[0].Text; got != "hello" {
		t.Errorf("Messages text = %q after the caller mutated its copy", got)
	}
	if got := state.Questions()[0].Title; got != "Run the test suite" {
		t.Errorf("Questions title = %q after the caller mutated its copy", got)
	}
}

func TestAgentStateKeepsOneTranscriptPerSession(t *testing.T) {
	state := NewAgentState()
	state.SetSessions([]client.Session{testSession("session-a", "Roses"), testSession("session-b", "Tulips")})
	state.SetMessages("session-a", []client.SessionMessage{testMessage("message-1", "session-a", "first")})
	state.SetMessages("session-b", []client.SessionMessage{testMessage("message-9", "session-b", "elsewhere")})
	state.SetMessages("", []client.SessionMessage{testMessage("message-x", "", "dropped")})

	if got := len(state.MessagesOf("")); got != 0 {
		t.Fatalf("a transcript for the empty session id was stored: %d messages", got)
	}
	if got := state.Messages(); len(got) != 0 {
		t.Fatalf("Messages without a selection = %d entries, want 0", len(got))
	}

	// A pushed message belongs to the session its payload names, whether or not
	// that session is on screen.
	state.ApplyMessage(testMessage("message-2", "session-a", "second"))
	state.ApplyMessage(testMessage("message-3", "session-b", "third"))
	state.ApplyMessage(testMessage("", "session-a", "no id"))
	state.ApplyMessage(client.SessionMessage{ID: "message-4", Text: "no session"})

	messages := state.MessagesOf("session-a")
	if len(messages) != 3 {
		t.Fatalf("session-a holds %d messages, want 3: %+v", len(messages), messages)
	}
	if messages[1].Text != "second" || messages[2].Text != "no id" {
		t.Fatalf("session-a transcript = %+v, want the pushed messages in order", messages)
	}
	if got := state.MessagesOf("session-b"); len(got) != 2 || got[1].Text != "third" {
		t.Fatalf("session-b transcript = %+v, want its own two messages", got)
	}

	// A replay after a reconnect repeats messages the transcript already holds.
	state.ApplyMessage(testMessage("message-2", "session-a", "second"))
	if got := state.MessagesOf("session-a"); len(got) != 3 {
		t.Fatalf("session-a holds %d messages after a replayed event, want 3", len(got))
	}

	// Replacing the transcript of one session leaves the other one alone.
	state.SetMessages("session-a", []client.SessionMessage{testMessage("message-5", "session-a", "reloaded")})
	if got := state.MessagesOf("session-a"); len(got) != 1 || got[0].Text != "reloaded" {
		t.Fatalf("session-a transcript = %+v after the reload", got)
	}
	if got := state.MessagesOf("session-b"); len(got) != 2 {
		t.Fatalf("reloading session-a changed session-b to %+v", got)
	}
}

func TestAgentStateRecordsLiveState(t *testing.T) {
	state := NewAgentState()
	if err := state.SetState(client.SessionState{}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("SetState(no session) = %v, want %v", err, ErrUnknownSession)
	}
	if _, ok := state.State(); ok {
		t.Fatal("fresh state reports a live session state")
	}
	if got := state.PendingQuestions(); got != 0 {
		t.Fatalf("PendingQuestions = %d on a fresh state", got)
	}

	state.SetSessions([]client.Session{testSession("session-a", "Roses"), testSession("session-b", "Tulips")})
	running := testState("session-a", client.SessionStatusRunning)
	if err := state.SetState(running); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if _, ok := state.State(); ok {
		t.Fatal("a state was reported for a session that is not selected")
	}

	if err := state.SelectSession("session-a"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	held, ok := state.State()
	if !ok || held.Status != client.SessionStatusRunning || held.SessionID != "session-a" {
		t.Fatalf("State = %+v (ok=%t)", held, ok)
	}

	// The question an agent asks replaces the state of that session and reaches
	// the Agent badge.
	asking := testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1"), testQuestion("ask-2"))
	if err := state.SetState(asking); err != nil {
		t.Fatalf("SetState(asking): %v", err)
	}
	questions := state.Questions()
	if len(questions) != 2 || questions[0].ID != "ask-1" || questions[1].ID != "ask-2" {
		t.Fatalf("Questions = %+v, want both questions in the order the agent asked them", questions)
	}
	if got := state.PendingQuestions(); got != 2 {
		t.Fatalf("PendingQuestions = %d, want 2", got)
	}

	// The state of a session that is not selected never becomes the shown one,
	// but its question still reaches the badge: an agent somewhere is waiting.
	if err := state.SetState(testState("session-b", client.SessionStatusRunning, testQuestion("ask-9"))); err != nil {
		t.Fatalf("SetState(session-b): %v", err)
	}
	if got := state.PendingQuestions(); got != 3 {
		t.Fatalf("PendingQuestions = %d after another session asked, want 3", got)
	}
	if got := state.Questions(); len(got) != 2 || got[0].ID != "ask-1" {
		t.Fatalf("Questions = %+v after another session changed", got)
	}
}

// TestRemoveSessionForgetsOneConversation covers the deletion of a conversation:
// its row, its transcript and its live state leave the tab, and the conversation
// the operator is reading survives untouched.
func TestRemoveSessionForgetsOneConversation(t *testing.T) {
	state := NewAgentState()
	state.RemoveSession("")
	state.RemoveSession("session-never-seen")
	state.SetSessions([]client.Session{testSession("session-a", "Roses"), testSession("session-b", "Tulips")})
	state.SetMessages("session-a", []client.SessionMessage{testMessage("message-1", "session-a", "hello")})
	state.SetMessages("session-b", []client.SessionMessage{testMessage("message-2", "session-b", "hello")})
	if err := state.SetState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState(session-a): %v", err)
	}
	if err := state.SetState(testState("session-b", client.SessionStatusRunning)); err != nil {
		t.Fatalf("SetState(session-b): %v", err)
	}
	if err := state.SelectSession("session-b"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}

	state.RemoveSession("session-a")
	if got := state.Sessions(); len(got) != 1 || got[0].ID != "session-b" {
		t.Fatalf("Sessions = %+v, want only session-b", got)
	}
	if got := state.MessagesOf("session-a"); len(got) != 0 {
		t.Fatalf("the deleted transcript = %+v, want it forgotten", got)
	}
	if _, ok := state.StateOf("session-a"); ok {
		t.Fatal("the deleted session still holds a live state")
	}
	if got := state.PendingQuestions(); got != 0 {
		t.Fatalf("PendingQuestions = %d, want 0 once the asking session is gone", got)
	}
	// The conversation on screen is not disturbed by a deletion elsewhere.
	if got := state.SelectedSessionID(); got != "session-b" {
		t.Fatalf("SelectedSessionID = %q, want session-b", got)
	}
	if got := state.MessagesOf("session-b"); len(got) != 1 {
		t.Fatalf("the kept transcript = %+v", got)
	}

	state.RemoveSession("session-b")
	if got := state.SelectedSessionID(); got != "" {
		t.Fatalf("SelectedSessionID = %q after the shown session was deleted, want none", got)
	}
}

// TestPendingQuestionsCountsEveryWaitingSession pins the Agent badge: an agent
// waiting on an answer somewhere in the list is a question to answer, whether or
// not its conversation is on screen.
func TestPendingQuestionsCountsEveryWaitingSession(t *testing.T) {
	state := NewAgentState()
	state.SetSessions([]client.Session{testSession("session-a", "Roses"), testSession("session-b", "Tulips")})
	if err := state.SelectSession("session-a"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	if err := state.SetState(testState("session-b", client.SessionStatusAwaitingPermission, testQuestion("ask-b1"), testQuestion("ask-b2"))); err != nil {
		t.Fatalf("SetState(session-b): %v", err)
	}
	if got := state.PendingQuestions(); got != 2 {
		t.Fatalf("PendingQuestions = %d, want the 2 questions of the session that is not on screen", got)
	}
	if got := state.Questions(); len(got) != 0 {
		t.Fatalf("Questions = %+v, want the questions of the selected session only", got)
	}
	if err := state.SetState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-a1"))); err != nil {
		t.Fatalf("SetState(session-a): %v", err)
	}
	if got := state.PendingQuestions(); got != 3 {
		t.Fatalf("PendingQuestions = %d, want every waiting question", got)
	}
}

func TestAgentStateAnswerChecksTheQuestionAndTheChoice(t *testing.T) {
	state := NewAgentState()
	if _, err := state.Answer("session-a", "ask-1", "once"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Answer(unknown session) = %v, want %v", err, ErrUnknownSession)
	}
	state.SetSessions([]client.Session{testSession("session-a", "Roses")})
	if err := state.SelectSession("session-a"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	if err := state.SetState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if _, err := state.Answer("session-a", "ask-9", "once"); !errors.Is(err, ErrNoQuestion) {
		t.Fatalf("Answer(unknown question) = %v, want %v", err, ErrNoQuestion)
	}
	if _, err := state.Answer("session-a", "ask-1", "invented"); !errors.Is(err, ErrUnknownChoice) {
		t.Fatalf("Answer(unknown choice) = %v, want %v", err, ErrUnknownChoice)
	}
	if _, err := state.Answer("session-a", "ask-1", ""); !errors.Is(err, ErrUnknownChoice) {
		t.Fatalf("Answer(empty choice) = %v, want %v", err, ErrUnknownChoice)
	}

	answer, err := state.Answer("session-a", "ask-1", "once")
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	want := AnswerRequest{SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once"}
	if answer != want {
		t.Fatalf("Answer = %+v, want %+v", answer, want)
	}

	// The question is answered on the daemon side only: the state the companion
	// holds still waits on it until the next session.state replaces it.
	if got := state.PendingQuestions(); got != 1 {
		t.Fatalf("PendingQuestions = %d before the state was refetched, want 1", got)
	}
	if err := state.SetState(testState("session-a", client.SessionStatusRunning)); err != nil {
		t.Fatalf("SetState(running): %v", err)
	}
	if _, err := state.Answer("session-a", "ask-1", "once"); !errors.Is(err, ErrNoQuestion) {
		t.Fatalf("Answer(a question that is gone) = %v, want %v", err, ErrNoQuestion)
	}
}

func TestAgentStateStopOnlyForABusyAgent(t *testing.T) {
	state := NewAgentState()
	if _, err := state.Stop("session-a"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Stop(unknown session) = %v, want %v", err, ErrUnknownSession)
	}

	for _, status := range []string{
		client.SessionStatusStarting,
		client.SessionStatusRunning,
		client.SessionStatusAwaitingPermission,
	} {
		if err := state.SetState(testState("session-a", status)); err != nil {
			t.Fatalf("SetState(%q): %v", status, err)
		}
		stop, err := state.Stop("session-a")
		if err != nil {
			t.Fatalf("Stop with status %q: %v", status, err)
		}
		if stop.SessionID != "session-a" {
			t.Fatalf("Stop = %+v with status %q", stop, status)
		}
	}

	for _, status := range []string{client.SessionStatusIdle, client.SessionStatusFailed} {
		if err := state.SetState(testState("session-a", status)); err != nil {
			t.Fatalf("SetState(%q): %v", status, err)
		}
		if _, err := state.Stop("session-a"); !errors.Is(err, ErrAgentNotRunning) {
			t.Fatalf("Stop with status %q = %v, want %v", status, err, ErrAgentNotRunning)
		}
	}
}

// TestAgentStateIsSafeForConcurrentUse exercises the state the event stream,
// the UI and an answer write at the same time under the race detector.
func TestAgentStateIsSafeForConcurrentUse(t *testing.T) {
	state := NewAgentState()
	state.SetSessions([]client.Session{testSession("session-a", "Roses")})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 6 {
			case 0:
				state.SetSessions([]client.Session{testSession("session-a", "Roses")})
			case 1:
				state.ApplyMessage(testMessage("message-"+string(rune('a'+i)), "session-a", "line"))
			case 2:
				_ = state.SetState(testState("session-a", client.SessionStatusRunning, testQuestion("ask-1")))
			case 3:
				_ = state.SelectSession("session-a")
			case 4:
				_, _ = state.Answer("session-a", "ask-1", "once")
			default:
				_ = state.Sessions()
				_ = state.MessagesOf("session-a")
				_ = state.PendingQuestions()
				_, _ = state.Stop("session-a")
			}
		}(i)
	}
	wg.Wait()
}
