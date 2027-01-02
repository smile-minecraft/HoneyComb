package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// steerTrainStub answers the steering and merge train methods in front of a
// real honeycombd, so a test decides what the running turn and the train hold
// while projects, sessions and the rest of the daemon stay its own.
type steerTrainStub struct {
	mu sync.Mutex
	// steer is what the stub answers to session.steer; nil accepts the text
	// in flight.
	steer func(protocol.SteerRequest) (protocol.SteerResult, *daemonlink.RPCError)
	// status is the train the stub answers to pr.train.status.
	status protocol.MergeTrainSnapshot
	// missing makes every new method answer method-not-found, the way a daemon
	// that predates them does.
	missing          bool
	agent            string
	supportsSteer    *bool
	holdStatusAt     int
	holdStatus       chan struct{}
	heldStatusCalled chan struct{}
	steers           []protocol.SteerRequest
	sends            []string
	enqueue          []daemonlink.PRTrainEnqueueRequest
	cancels          []daemonlink.PRTrainCancelRequest
	reads            int
}

func (s *steerTrainStub) recordedSteers() []protocol.SteerRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.SteerRequest(nil), s.steers...)
}

func (s *steerTrainStub) recordedSends() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sends...)
}

func (s *steerTrainStub) recordedEnqueues() []daemonlink.PRTrainEnqueueRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]daemonlink.PRTrainEnqueueRequest(nil), s.enqueue...)
}

func (s *steerTrainStub) recordedCancels() []daemonlink.PRTrainCancelRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]daemonlink.PRTrainCancelRequest(nil), s.cancels...)
}

func (s *steerTrainStub) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *steerTrainStub) answer(method string, params json.RawMessage) (result any, refusal *daemonlink.RPCError, handled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.missing && (method == daemonlink.MethodSessionSteer ||
		method == daemonlink.MethodPRTrainStatus ||
		method == daemonlink.MethodPRTrainEnqueue ||
		method == daemonlink.MethodPRTrainCancel ||
		method == daemonlink.MethodPRTrainPolicyGet ||
		method == daemonlink.MethodPRTrainPolicySet) {
		return nil, &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}, true
	}
	switch method {
	case daemonlink.MethodSessionState:
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		agent := s.agent
		if agent == "" {
			agent = "workbee"
		}
		supportsSteer := true
		if s.supportsSteer != nil {
			supportsSteer = *s.supportsSteer
		}
		return daemonlink.SessionRun{
			SessionID:            p.SessionID,
			Agent:                agent,
			SupportsSessionSteer: supportsSteer,
			Status:               daemonlink.RunRunning,
			Turn: &protocol.TurnWorkGroup{
				ID:        "run-1",
				SessionID: p.SessionID,
				Title:     "Working",
				Status:    protocol.TurnStatusRunning,
				StartedAt: fixedNow(),
			},
		}, nil, true
	case daemonlink.MethodSessionSteer:
		var req protocol.SteerRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &daemonlink.RPCError{Code: -32602, Message: err.Error()}, true
		}
		s.steers = append(s.steers, req)
		if s.steer != nil {
			result, refusal := s.steer(req)
			return result, refusal, true
		}
		return protocol.SteerResult{
			SessionID:  req.SessionID,
			RunID:      req.RunID,
			Mode:       req.Mode,
			Accepted:   true,
			AcceptedAt: fixedNow(),
		}, nil, true
	case daemonlink.MethodSessionSend:
		var p struct {
			SessionID string `json:"sessionId"`
			Text      string `json:"text"`
		}
		_ = json.Unmarshal(params, &p)
		s.sends = append(s.sends, p.Text)
		return map[string]bool{"ok": true}, nil, true
	case daemonlink.MethodPRTrainStatus:
		s.reads++
		stale := s.status
		hold := s.holdStatus
		started := s.heldStatusCalled
		if s.holdStatusAt > 0 && s.reads == s.holdStatusAt && hold != nil {
			s.mu.Unlock()
			if started != nil {
				close(started)
			}
			<-hold
			s.mu.Lock()
			return stale, nil, true
		}
		return stale, nil, true
	case daemonlink.MethodPRTrainEnqueue:
		var req daemonlink.PRTrainEnqueueRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &daemonlink.RPCError{Code: -32602, Message: err.Error()}, true
		}
		s.enqueue = append(s.enqueue, req)
		for _, item := range req.PullRequests {
			s.status.Items = append(s.status.Items, protocol.MergeTrainItem{
				PullRequestNumber: item.PullRequestNumber,
				HeadSHA:           item.HeadSHA,
				BranchName:        item.BranchName,
				Title:             item.Title,
				Author:            item.Author,
				State:             protocol.MergeTrainStateQueued,
				EnqueuedAt:        fixedNow(),
			})
		}
		s.status.UpdatedAt = fixedNow()
		return s.status, nil, true
	case daemonlink.MethodPRTrainCancel:
		var req daemonlink.PRTrainCancelRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &daemonlink.RPCError{Code: -32602, Message: err.Error()}, true
		}
		s.cancels = append(s.cancels, req)
		kept := make([]protocol.MergeTrainItem, 0, len(s.status.Items))
		for _, item := range s.status.Items {
			if item.PullRequestNumber != req.PullRequestNumber {
				kept = append(kept, item)
			}
		}
		s.status.Items = kept
		s.status.UpdatedAt = fixedNow()
		return s.status, nil, true
	default:
		return nil, nil, false
	}
}

// front serves the stub and passes everything else on to the daemon.
func (s *steerTrainStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rpc" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var request struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(body, &request)
			if result, refusal, handled := s.answer(request.Method, request.Params); handled {
				answer := map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
				if refusal != nil {
					answer = map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": refusal.Code, "message": refusal.Message}}
				}
				_ = json.NewEncoder(w).Encode(answer)
				return
			}
			r.Header.Set("X-Stub-Method", request.Method)
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("stub listens on %v", server.Listener.Addr())
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: address.IP.String(), Port: address.Port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

func openSteerWindow(t *testing.T, stub *steerTrainStub) (*Model, *ui.Tester, string) {
	t.Helper()
	daemon, _, _, session, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.run.session == session.ID && model.run.run.SessionID == session.ID
	}, "the run of the session is read")
	return model, tt, session.ID
}

func TestSteerRunningTurnFromComposer(t *testing.T) {
	stub := &steerTrainStub{}
	model, tt, sessionID := openSteerWindow(t, stub)

	if tt.HasText("Steer running turn") {
		t.Error("the steer action is offered before the draft has anything to send")
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("focus on the failing test")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("Steer")
	}, "the steer action to appear while the agent runs")
	click(t, tt, "Steer running turn")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(stub.recordedSteers()) == 1
	}, "the steer request to reach the daemon")
	steers := stub.recordedSteers()
	got := steers[0]
	if got.SessionID != sessionID || got.RunID != "run-1" || got.Text != "focus on the failing test" ||
		got.Mode != protocol.SteerDeliveryInFlight {
		t.Errorf("steer request = %+v, want the draft in flight to run-1", got)
	}
	if len(stub.recordedSends()) != 0 {
		t.Errorf("session.send calls = %v, want none when the daemon takes the steer", stub.recordedSends())
	}
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("The running turn took the steer message.")
	}, "the steer notice to show")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return model.composerDraft.Peek() == ""
	}, "the draft to clear once the turn took the text")
}

func TestSteerShowsQueueForNonNativeSteerProvider(t *testing.T) {
	noSteer := false
	stub := &steerTrainStub{
		agent:         "codex",
		supportsSteer: &noSteer,
	}
	model, tt, _ := openSteerWindow(t, stub)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("check edge cases after this turn")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("Queue")
	}, "the Queue action to appear for a non-native steer provider")
	if tt.HasText("Steer") {
		t.Fatal("non-native steer provider showed Steer instead of Queue")
	}
	click(t, tt, "Queue for next turn")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(stub.recordedSends()) == 1
	}, "the queued message to be sent via session.send without interrupting")
	if len(stub.recordedSteers()) != 0 {
		t.Fatalf("session.steer calls = %v, want none for non-native steer provider", stub.recordedSteers())
	}
	if got := stub.recordedSends()[0]; got != "check edge cases after this turn" {
		t.Errorf("queued send text = %q, want %q", got, "check edge cases after this turn")
	}
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("The steer message was queued for the next turn.")
	}, "the queued notice to show")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return model.composerDraft.Peek() == ""
	}, "the draft to clear once queued")
}

func TestSteerDegradesToNormalMessageOnOlderDaemon(t *testing.T) {
	stub := &steerTrainStub{missing: true}
	_, tt, _ := openSteerWindow(t, stub)

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("ship it anyway")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("Steer")
	}, "the steer action to appear while the agent runs")
	click(t, tt, "Steer running turn")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(stub.recordedSends()) == 1
	}, "the text to fall back to a normal message")
	if got := stub.recordedSends()[0]; got != "ship it anyway" {
		t.Errorf("fallback message = %q, want the draft text", got)
	}
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("The background service does not support steering yet. The message was sent normally.")
	}, "the fallback notice to show")
}

const mergeTrainList = `[
  {
    "number": 12,
    "title": "Add steer",
    "state": "OPEN",
    "url": "https://github.com/acme/app/pull/12",
    "headRefName": "feat/steer",
    "baseRefName": "main",
    "isDraft": false,
    "reviewDecision": "APPROVED",
    "additions": 42,
    "deletions": 4,
    "updatedAt": "2026-12-19T10:00:00Z",
    "author": {"login": "agy"}
  },
  {
    "number": 15,
    "title": "Fix tests",
    "state": "OPEN",
    "url": "https://github.com/acme/app/pull/15",
    "headRefName": "feat/tests",
    "baseRefName": "main",
    "isDraft": false,
    "reviewDecision": "APPROVED",
    "additions": 8,
    "deletions": 1,
    "updatedAt": "2026-12-19T10:00:00Z",
    "author": {"login": "codex"}
  }
]`

func trainSnapshot() protocol.MergeTrainSnapshot {
	finished := fixedNow()
	policy := protocol.DefaultMergeTrainPolicy()
	policy.MaxBatchSize = 6
	return protocol.MergeTrainSnapshot{
		TrainID:    "main",
		BaseBranch: "main",
		Policy:     policy,
		Items: []protocol.MergeTrainItem{
			{
				PullRequestNumber: 12,
				HeadSHA:           "aaaaaaa1111111111111111111111111111111111",
				BranchName:        "feat/steer",
				Title:             "Add steer",
				Author:            "agy",
				State:             protocol.MergeTrainStateQueued,
				EnqueuedAt:        fixedNow(),
			},
			{
				PullRequestNumber: 13,
				HeadSHA:           "bbbbbbb1111111111111111111111111111111111",
				BranchName:        "feat/conflict",
				Title:             "Conflicting change",
				Author:            "claude",
				State:             protocol.MergeTrainStateConflict,
				EnqueuedAt:        fixedNow(),
				FinishedAt:        &finished,
				Reason:            "conflicts with main",
			},
			{
				PullRequestNumber: 14,
				HeadSHA:           "ccccccc1111111111111111111111111111111111",
				BranchName:        "feat/merged",
				Title:             "Already landed",
				Author:            "pi",
				State:             protocol.MergeTrainStateMerged,
				EnqueuedAt:        fixedNow(),
				FinishedAt:        &finished,
				MergeCommitSHA:    "ddddddd1111111111111111111111111111111111",
			},
		},
		UpdatedAt: fixedNow(),
	}
}

func openTrainPanel(t *testing.T, stub *steerTrainStub) (*Model, *ui.Tester) {
	t.Helper()
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	env := newPRPanelEnv()
	env.on("gh pr list --state open ", mergeTrainList)
	env.install(model)
	click(t, tt, "Open a surface")
	click(t, tt, "Pull request")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Merge train")
	}, "the merge train section to arrive")
	return model, tt
}

func TestMergeTrainPanelShowsQueueAndActions(t *testing.T) {
	stub := &steerTrainStub{status: trainSnapshot()}
	model, tt := openTrainPanel(t, stub)

	for _, want := range []string{
		"Merge train",
		"Base branch main",
		"Batch size 6",
		"0 in flight, 1 queued, 1 merged",
		"1 failed",
		"#12",
		"Add steer",
		"#13",
		"Conflicting change",
		"Conflicts with main. Rebase and resolve the conflicts, then enqueue it again.",
		"#14",
		"Already landed",
		"In merge train",
	} {
		if !tt.HasText(want) {
			t.Errorf("pull request surface misses %q (texts: %q)", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("Remove pull request #12 from the merge train"); !ok {
		t.Error("the queued pull request offers no withdraw action")
	}
	if _, ok := tt.Find("Enqueue pull request #15 in the merge train"); !ok {
		t.Error("the open pull request offers no enqueue action")
	}

	click(t, tt, "Enqueue pull request #15 in the merge train")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(stub.recordedEnqueues()) == 1
	}, "the enqueue request to reach the daemon")
	enqueues := stub.recordedEnqueues()
	if len(enqueues[0].PullRequests) != 1 || enqueues[0].PullRequests[0].PullRequestNumber != 15 ||
		enqueues[0].BaseBranch != "main" || enqueues[0].TrainID != "main" {
		t.Errorf("enqueue request = %+v, want pull request #15 on the main train", enqueues[0])
	}
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("Pull request #15 joined the merge train.")
	}, "the enqueue notice to show")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("#15")
	}, "the joined pull request to show in the train")

	click(t, tt, "Remove pull request #12 from the merge train")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(stub.recordedCancels()) == 1
	}, "the withdraw request to reach the daemon")
	cancels := stub.recordedCancels()
	if cancels[0].PullRequestNumber != 12 || cancels[0].BaseBranch != "main" {
		t.Errorf("cancel request = %+v, want pull request #12 of the main train", cancels[0])
	}
	waitUntil(t, tt, 3*time.Second, func() bool {
		return tt.HasText("Pull request #12 left the merge train.")
	}, "the withdraw notice to show")

	// A pr.train.updated event reloads the train once the window rebuilds.
	before := stub.readCount()
	model.live.mu.Lock()
	model.live.reloads++
	model.live.mu.Unlock()
	stub.mu.Lock()
	stub.status = trainSnapshot()
	stub.mu.Unlock()
	model.refresh()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return stub.readCount() > before
	}, "a daemon event to read the train again")
}

func TestMergeTrainDegradesOnOlderDaemon(t *testing.T) {
	stub := &steerTrainStub{missing: true}
	_, tt := openTrainPanel(t, stub)

	if !tt.HasText("Merge train is not available on this background service.") {
		t.Errorf("older daemon surface misses the quiet notice (texts: %q)", tt.Texts())
	}
	if tt.HasText("Merge train unavailable") {
		t.Error("older daemon shows a merge train failure instead of degrading quietly")
	}
	if _, ok := tt.Find("Enqueue pull request #12 in the merge train"); ok {
		t.Error("older daemon still offers the enqueue action")
	}
}

func TestMergeTrainStaleStatusDoesNotOverwriteNewerEnqueue(t *testing.T) {
	hold := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			close(hold)
		}
	}
	defer release()

	stub := &steerTrainStub{
		status:           trainSnapshot(),
		holdStatusAt:     2,
		holdStatus:       hold,
		heldStatusCalled: make(chan struct{}),
	}
	model, tt := openTrainPanel(t, stub)

	// Trigger a second pr.train.status read (as on a daemon reload) and hold
	// its older response in flight while the user enqueues PR #12.
	model.live.mu.Lock()
	model.live.reloads++
	model.live.mu.Unlock()
	model.refresh()
	waitUntil(t, tt, 5*time.Second, func() bool {
		select {
		case <-stub.heldStatusCalled:
			return true
		default:
			return false
		}
	}, "second pr.train.status call to start")

	click(t, tt, "Enqueue pull request #15 in the merge train")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Pull request #15 joined the merge train.")
	}, "the enqueue notice to appear")
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := tt.Find("Remove pull request #15 from the merge train")
		return ok
	}, "the joined pull request to show in the train")

	// Release the older pr.train.status response that does not contain PR #15.
	release()
	waitUntil(t, tt, 5*time.Second, func() bool {
		state := model.prState()
		return state != nil && !state.train.loading
	}, "the stale status response to finish")
	model.refresh()

	if _, ok := tt.Find("Remove pull request #15 from the merge train"); !ok {
		t.Errorf("stale status response overwrote newer enqueue result (texts: %q)", tt.Texts())
	}
}
