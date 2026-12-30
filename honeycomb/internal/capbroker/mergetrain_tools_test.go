package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// reviewedHead is the head commit a Lead reviewed in these tests.
const reviewedHead = "172a354643b1c738751548568cef8f68091f9002"

// fakeMergeTrainBackend is an in-process MergeTrainBackend. It records every
// call so a test can assert what the broker asked for and, just as importantly,
// that a refused call never reached the backend.
type fakeMergeTrainBackend struct {
	mu             sync.Mutex
	calls          []string
	enqueues       []MergeTrainRequest
	cancels        []MergeTrainCancelRequest
	statusProjects []string
	entries        map[string][]MergeTrainEntry
	foreignEntries []MergeTrainEntry
	forceEntry     *MergeTrainEntry
	seq            int
	enqueueErr     error
	statusErr      error
	cancelErr      error
}

func newFakeMergeTrainBackend() *fakeMergeTrainBackend {
	return &fakeMergeTrainBackend{entries: map[string][]MergeTrainEntry{}}
}

func (f *fakeMergeTrainBackend) EnqueuePR(_ context.Context, req MergeTrainRequest) (MergeTrainEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "EnqueuePR")
	f.enqueues = append(f.enqueues, req)
	if f.enqueueErr != nil {
		return MergeTrainEntry{}, f.enqueueErr
	}
	if f.forceEntry != nil {
		return *f.forceEntry, nil
	}
	f.seq++
	entry := MergeTrainEntry{
		EntryID:         fmt.Sprintf("train-%d", f.seq),
		ProjectID:       req.ProjectID,
		PRNumber:        req.PRNumber,
		ExpectedHeadSHA: req.ExpectedHeadSHA,
		WorkID:          req.WorkID,
		ScopePaths:      append([]string(nil), req.ScopePaths...),
		Title:           req.Title,
		RequestedBy:     req.RequestedBy,
		Status:          MergeTrainEntryQueued,
	}
	f.entries[req.ProjectID] = append(f.entries[req.ProjectID], entry)
	return entry, nil
}

func (f *fakeMergeTrainBackend) TrainStatus(_ context.Context, projectID string) (MergeTrainStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "TrainStatus")
	f.statusProjects = append(f.statusProjects, projectID)
	if f.statusErr != nil {
		return MergeTrainStatus{}, f.statusErr
	}
	entries := append([]MergeTrainEntry(nil), f.entries[projectID]...)
	entries = append(entries, f.foreignEntries...)
	return MergeTrainStatus{ProjectID: projectID, Entries: entries, Total: len(entries)}, nil
}

func (f *fakeMergeTrainBackend) CancelPR(_ context.Context, req MergeTrainCancelRequest) (MergeTrainEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "CancelPR")
	f.cancels = append(f.cancels, req)
	if f.cancelErr != nil {
		return MergeTrainEntry{}, f.cancelErr
	}
	if f.forceEntry != nil {
		return *f.forceEntry, nil
	}
	queue := f.entries[req.ProjectID]
	for i := range queue {
		entry := queue[i]
		matchesEntry := req.EntryID != "" && entry.EntryID == req.EntryID
		matchesPR := req.EntryID == "" && req.PRNumber > 0 && entry.PRNumber == req.PRNumber
		if !matchesEntry && !matchesPR {
			continue
		}
		entry.Status = MergeTrainEntryCancelled
		queue[i] = entry
		f.entries[req.ProjectID] = queue
		return entry, nil
	}
	return MergeTrainEntry{}, fmt.Errorf("no queued entry matches %q in project %q", req.EntryID, req.ProjectID)
}

func (f *fakeMergeTrainBackend) recordedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeMergeTrainBackend) recordedEnqueues() []MergeTrainRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]MergeTrainRequest(nil), f.enqueues...)
}

func (f *fakeMergeTrainBackend) recordedCancels() []MergeTrainCancelRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]MergeTrainCancelRequest(nil), f.cancels...)
}

// newMergeTrainFirewall builds a firewall with the merge train tools registered
// over backend.
func newMergeTrainFirewall(t *testing.T, backend MergeTrainBackend) *Firewall {
	t.Helper()
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if err := RegisterMergeTrainTools(fw, backend); err != nil {
		t.Fatalf("RegisterMergeTrainTools: %v", err)
	}
	return fw
}

// mergeTrainSession builds a session context for one role and project.
func mergeTrainSession(role, project, actor string) SessionContext {
	return SessionContext{Role: role, ProjectID: project, Actor: actor}
}

// callMergeTrain runs one merge train tool through the firewall, which is the
// path a real agent call takes.
func callMergeTrain(fw *Firewall, sess SessionContext, tool string, args map[string]any) (ToolResult, error) {
	return fw.CallTool(context.Background(), sess, tool, args)
}

// decodeMergeTrainResult decodes the JSON payload of one successful result.
func decodeMergeTrainResult(t *testing.T, result ToolResult) map[string]any {
	t.Helper()
	if result.IsError {
		t.Fatalf("expected a successful result, got error result %q", resultText(result))
	}
	if len(result.Content) != 1 {
		t.Fatalf("expected one content block, got %d", len(result.Content))
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(result.Content[0].Text), &decoded); err != nil {
		t.Fatalf("decode tool result %q: %v", result.Content[0].Text, err)
	}
	return decoded
}

// resultText returns the text of one tool result.
func resultText(result ToolResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	return result.Content[0].Text
}

// requirePolicyError fails the test unless err is a policy denial of one tool.
func requirePolicyError(t *testing.T, err error, tool, role string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a policy denial of %s for role %q, got no error", tool, role)
	}
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected a policy denial of %s for role %q, got %v", tool, role, err)
	}
	var denied *PolicyError
	if !errors.As(err, &denied) {
		t.Fatalf("expected a *PolicyError, got %T", err)
	}
	if denied.Tool != tool {
		t.Fatalf("policy denial names tool %q, want %q", denied.Tool, tool)
	}
	if denied.Role != role {
		t.Fatalf("policy denial names role %q, want %q", denied.Role, role)
	}
}

// enqueueArgs returns a valid enqueue argument map for one pull request.
func enqueueArgs(prNumber int) map[string]any {
	return map[string]any{
		"prNumber":        float64(prNumber),
		"expectedHeadSha": reviewedHead,
		"workId":          "item-7",
		"scopePaths":      []any{"honeycomb/internal/capbroker/mergetrain_tools.go", "  ", "honeycomb/internal/capbroker/mergetrain_tools.go"},
		"title":           "Add the merge train tools",
	}
}

func TestMergeTrainLeadEnqueueStatusCancel(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	result, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, enqueueArgs(42))
	if err != nil {
		t.Fatalf("lead enqueue: %v", err)
	}
	entry := decodeMergeTrainResult(t, result)
	if entry["entryId"] != "train-1" {
		t.Fatalf("entry id = %v, want train-1", entry["entryId"])
	}
	if entry["projectId"] != "alpha" {
		t.Fatalf("entry project = %v, want alpha", entry["projectId"])
	}
	if entry["requestedBy"] != "lead-1" {
		t.Fatalf("entry requester = %v, want lead-1", entry["requestedBy"])
	}
	if entry["status"] != MergeTrainEntryQueued {
		t.Fatalf("entry status = %v, want %s", entry["status"], MergeTrainEntryQueued)
	}
	if entry["prNumber"] != float64(42) {
		t.Fatalf("entry prNumber = %v, want 42", entry["prNumber"])
	}

	enqueues := backend.recordedEnqueues()
	if len(enqueues) != 1 {
		t.Fatalf("backend saw %d enqueue calls, want 1", len(enqueues))
	}
	request := enqueues[0]
	if request.ProjectID != "alpha" || request.RequestedBy != "lead-1" {
		t.Fatalf("enqueue request = %+v, want project alpha and requester lead-1", request)
	}
	if request.ExpectedHeadSHA != reviewedHead {
		t.Fatalf("enqueue expected head = %q, want %q", request.ExpectedHeadSHA, reviewedHead)
	}
	if request.WorkID != "item-7" {
		t.Fatalf("enqueue work id = %q, want item-7", request.WorkID)
	}
	if len(request.ScopePaths) != 1 || request.ScopePaths[0] != "honeycomb/internal/capbroker/mergetrain_tools.go" {
		t.Fatalf("enqueue scope paths = %v, want the single deduplicated path", request.ScopePaths)
	}

	statusResult, err := callMergeTrain(fw, lead, MergeTrainToolStatus, map[string]any{})
	if err != nil {
		t.Fatalf("lead status: %v", err)
	}
	status := decodeMergeTrainResult(t, statusResult)
	if status["projectId"] != "alpha" {
		t.Fatalf("status project = %v, want alpha", status["projectId"])
	}
	if status["total"] != float64(1) {
		t.Fatalf("status total = %v, want 1", status["total"])
	}
	entries, ok := status["entries"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("status entries = %v, want one entry", status["entries"])
	}
	first, ok := entries[0].(map[string]any)
	if !ok || first["entryId"] != "train-1" {
		t.Fatalf("status entry = %v, want train-1", entries[0])
	}

	cancelResult, err := callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{"entryId": "train-1"})
	if err != nil {
		t.Fatalf("lead cancel: %v", err)
	}
	cancelled := decodeMergeTrainResult(t, cancelResult)
	if cancelled["status"] != MergeTrainEntryCancelled {
		t.Fatalf("cancelled status = %v, want %s", cancelled["status"], MergeTrainEntryCancelled)
	}
	cancels := backend.recordedCancels()
	if len(cancels) != 1 {
		t.Fatalf("backend saw %d cancel calls, want 1", len(cancels))
	}
	if cancels[0].ProjectID != "alpha" || cancels[0].RequestedBy != "lead-1" || cancels[0].EntryID != "train-1" {
		t.Fatalf("cancel request = %+v, want project alpha, requester lead-1, entry train-1", cancels[0])
	}

	finalResult, err := callMergeTrain(fw, lead, MergeTrainToolStatus, map[string]any{})
	if err != nil {
		t.Fatalf("lead status after cancel: %v", err)
	}
	finalStatus := decodeMergeTrainResult(t, finalResult)
	finalEntries, ok := finalStatus["entries"].([]any)
	if !ok || len(finalEntries) != 1 {
		t.Fatalf("status after cancel = %v, want one entry", finalStatus["entries"])
	}
	if entryMap, ok := finalEntries[0].(map[string]any); !ok || entryMap["status"] != MergeTrainEntryCancelled {
		t.Fatalf("status after cancel = %v, want a cancelled entry", finalEntries[0])
	}
}

func TestMergeTrainRejectsNonLeadCallers(t *testing.T) {
	for _, role := range []string{protocol.RunRoleWorker, protocol.RunRoleBot, protocol.RunRoleReviewer} {
		t.Run(role, func(t *testing.T) {
			backend := newFakeMergeTrainBackend()
			fw := newMergeTrainFirewall(t, backend)
			sess := mergeTrainSession(role, "alpha", "caller-1")

			_, err := callMergeTrain(fw, sess, MergeTrainToolEnqueue, enqueueArgs(42))
			requirePolicyError(t, err, MergeTrainToolEnqueue, role)

			_, err = callMergeTrain(fw, sess, MergeTrainToolCancel, map[string]any{"entryId": "train-1"})
			requirePolicyError(t, err, MergeTrainToolCancel, role)

			if calls := backend.recordedCalls(); len(calls) != 0 {
				t.Fatalf("role %q reached the backend: %v", role, calls)
			}
		})
	}
}

func TestMergeTrainRejectsForgedProject(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	forged := enqueueArgs(42)
	forged["projectId"] = "beta"
	_, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, forged)
	requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleLead)

	forgedSnake := enqueueArgs(42)
	forgedSnake["project_id"] = "beta"
	_, err = callMergeTrain(fw, lead, MergeTrainToolEnqueue, forgedSnake)
	requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleLead)

	_, err = callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{"entryId": "train-1", "projectId": "beta"})
	requirePolicyError(t, err, MergeTrainToolCancel, protocol.RunRoleLead)

	_, err = callMergeTrain(fw, lead, MergeTrainToolStatus, map[string]any{"projectId": "beta"})
	requirePolicyError(t, err, MergeTrainToolStatus, protocol.RunRoleLead)

	if calls := backend.recordedCalls(); len(calls) != 0 {
		t.Fatalf("a forged project reached the backend: %v", calls)
	}
}

func TestMergeTrainRequiresProjectBinding(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	unbound := mergeTrainSession(protocol.RunRoleLead, "", "lead-1")

	_, err := callMergeTrain(fw, unbound, MergeTrainToolEnqueue, enqueueArgs(42))
	requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleLead)

	_, err = callMergeTrain(fw, unbound, MergeTrainToolStatus, map[string]any{})
	requirePolicyError(t, err, MergeTrainToolStatus, protocol.RunRoleLead)

	_, err = callMergeTrain(fw, unbound, MergeTrainToolCancel, map[string]any{"entryId": "train-1"})
	requirePolicyError(t, err, MergeTrainToolCancel, protocol.RunRoleLead)

	if calls := backend.recordedCalls(); len(calls) != 0 {
		t.Fatalf("an unbound session reached the backend: %v", calls)
	}
}

func TestMergeTrainEnqueueValidatesArguments(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	cases := []struct {
		name string
		args map[string]any
	}{
		{
			name: "missing pr number",
			args: map[string]any{"expectedHeadSha": reviewedHead, "workId": "item-7"},
		},
		{
			name: "zero pr number",
			args: map[string]any{"prNumber": float64(0), "expectedHeadSha": reviewedHead, "workId": "item-7"},
		},
		{
			name: "missing head sha",
			args: map[string]any{"prNumber": float64(42), "workId": "item-7"},
		},
		{
			name: "malformed head sha",
			args: map[string]any{"prNumber": float64(42), "expectedHeadSha": "not-a-sha", "workId": "item-7"},
		},
		{
			name: "missing work id",
			args: map[string]any{"prNumber": float64(42), "expectedHeadSha": reviewedHead},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, tc.args)
			if err != nil {
				t.Fatalf("enqueue returned an error instead of a tool error: %v", err)
			}
			if !result.IsError {
				t.Fatalf("expected a tool error for %s, got %q", tc.name, resultText(result))
			}
		})
	}
	if calls := backend.recordedCalls(); len(calls) != 0 {
		t.Fatalf("an invalid enqueue reached the backend: %v", calls)
	}

	// A session work binding fills in the work id when the call omits it.
	bound := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")
	bound.WorkID = "item-9"
	result, err := callMergeTrain(fw, bound, MergeTrainToolEnqueue, map[string]any{
		"prNumber":        float64(42),
		"expectedHeadSha": reviewedHead,
	})
	if err != nil {
		t.Fatalf("enqueue with a session work binding: %v", err)
	}
	decodeMergeTrainResult(t, result)
	enqueues := backend.recordedEnqueues()
	if len(enqueues) != 1 || enqueues[0].WorkID != "item-9" {
		t.Fatalf("enqueue requests = %+v, want one carrying work id item-9", enqueues)
	}
}

func TestMergeTrainCancelByPRNumber(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	if _, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, enqueueArgs(42)); err != nil {
		t.Fatalf("lead enqueue: %v", err)
	}
	empty, err := callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{})
	if err != nil {
		t.Fatalf("cancel without a target: %v", err)
	}
	if !empty.IsError {
		t.Fatalf("expected a tool error when cancel carries no target, got %q", resultText(empty))
	}

	result, err := callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{"prNumber": float64(42)})
	if err != nil {
		t.Fatalf("cancel by pr number: %v", err)
	}
	cancelled := decodeMergeTrainResult(t, result)
	if cancelled["status"] != MergeTrainEntryCancelled {
		t.Fatalf("cancelled status = %v, want %s", cancelled["status"], MergeTrainEntryCancelled)
	}
	cancels := backend.recordedCancels()
	if len(cancels) != 1 || cancels[0].PRNumber != 42 || cancels[0].ProjectID != "alpha" {
		t.Fatalf("cancel requests = %+v, want one for pr 42 in project alpha", cancels)
	}
}

func TestMergeTrainBackendFailures(t *testing.T) {
	t.Run("enqueue failure is a tool error", func(t *testing.T) {
		backend := newFakeMergeTrainBackend()
		backend.enqueueErr = errors.New("train is closed")
		fw := newMergeTrainFirewall(t, backend)
		lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

		result, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, enqueueArgs(42))
		if err != nil {
			t.Fatalf("enqueue returned an error instead of a tool error: %v", err)
		}
		if !result.IsError {
			t.Fatalf("expected a tool error, got %q", resultText(result))
		}
	})

	t.Run("status failure is a tool error", func(t *testing.T) {
		backend := newFakeMergeTrainBackend()
		backend.statusErr = errors.New("train unavailable")
		fw := newMergeTrainFirewall(t, backend)
		lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

		result, err := callMergeTrain(fw, lead, MergeTrainToolStatus, map[string]any{})
		if err != nil {
			t.Fatalf("status returned an error instead of a tool error: %v", err)
		}
		if !result.IsError {
			t.Fatalf("expected a tool error, got %q", resultText(result))
		}
	})

	t.Run("cancel failure is a tool error", func(t *testing.T) {
		backend := newFakeMergeTrainBackend()
		backend.cancelErr = errors.New("entry already merged")
		fw := newMergeTrainFirewall(t, backend)
		lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

		result, err := callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{"entryId": "train-1"})
		if err != nil {
			t.Fatalf("cancel returned an error instead of a tool error: %v", err)
		}
		if !result.IsError {
			t.Fatalf("expected a tool error, got %q", resultText(result))
		}
	})

	t.Run("foreign entry from the backend is refused", func(t *testing.T) {
		backend := newFakeMergeTrainBackend()
		backend.forceEntry = &MergeTrainEntry{
			EntryID:     "train-9",
			ProjectID:   "beta",
			PRNumber:    7,
			RequestedBy: "lead-2",
			Status:      MergeTrainEntryQueued,
		}
		fw := newMergeTrainFirewall(t, backend)
		lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

		_, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, enqueueArgs(42))
		requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleLead)

		_, err = callMergeTrain(fw, lead, MergeTrainToolCancel, map[string]any{"entryId": "train-9"})
		requirePolicyError(t, err, MergeTrainToolCancel, protocol.RunRoleLead)
	})
}

func TestMergeTrainStatusFiltersForeignEntries(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	backend.foreignEntries = []MergeTrainEntry{
		{EntryID: "train-foreign", ProjectID: "beta", PRNumber: 9, Status: MergeTrainEntryQueued},
	}
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	if _, err := callMergeTrain(fw, lead, MergeTrainToolEnqueue, enqueueArgs(42)); err != nil {
		t.Fatalf("lead enqueue: %v", err)
	}
	result, err := callMergeTrain(fw, lead, MergeTrainToolStatus, map[string]any{})
	if err != nil {
		t.Fatalf("lead status: %v", err)
	}
	status := decodeMergeTrainResult(t, result)
	if status["total"] != float64(1) {
		t.Fatalf("status total = %v, want 1 after filtering the foreign entry", status["total"])
	}
	entries, ok := status["entries"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("status entries = %v, want one entry", status["entries"])
	}
	if entryMap, ok := entries[0].(map[string]any); !ok || entryMap["projectId"] != "alpha" {
		t.Fatalf("status entry = %v, want an alpha entry", entries[0])
	}
}

func TestMergeTrainStatusIsReadOnlyForAnyProjectRole(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	worker := mergeTrainSession(protocol.RunRoleWorker, "alpha", "bee-1")

	result, err := callMergeTrain(fw, worker, MergeTrainToolStatus, map[string]any{})
	if err != nil {
		t.Fatalf("worker status: %v", err)
	}
	status := decodeMergeTrainResult(t, result)
	if status["projectId"] != "alpha" {
		t.Fatalf("status project = %v, want alpha", status["projectId"])
	}
	entries, ok := status["entries"].([]any)
	if !ok || len(entries) != 0 {
		t.Fatalf("status entries = %v, want an empty array", status["entries"])
	}
	if status["total"] != float64(0) {
		t.Fatalf("status total = %v, want 0", status["total"])
	}
}

func TestMergeTrainCatalogHidesWriteToolsFromReadOnlyRoles(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)

	cases := []struct {
		role string
		want map[string]bool
	}{
		{
			role: protocol.RunRoleLead,
			want: map[string]bool{MergeTrainToolEnqueue: true, MergeTrainToolStatus: true, MergeTrainToolCancel: true},
		},
		{
			role: protocol.RunRoleWorker,
			want: map[string]bool{MergeTrainToolEnqueue: true, MergeTrainToolStatus: true, MergeTrainToolCancel: true},
		},
		{
			role: protocol.RunRoleBot,
			want: map[string]bool{MergeTrainToolEnqueue: false, MergeTrainToolStatus: true, MergeTrainToolCancel: false},
		},
		{
			role: protocol.RunRoleReviewer,
			want: map[string]bool{MergeTrainToolEnqueue: false, MergeTrainToolStatus: true, MergeTrainToolCancel: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			sess := mergeTrainSession(tc.role, "alpha", "caller-1")
			visible := map[string]bool{}
			for _, name := range exposedNames(t, fw, sess) {
				visible[name] = true
			}
			for tool, want := range tc.want {
				if visible[tool] != want {
					t.Fatalf("role %q sees %s = %v, want %v", tc.role, tool, visible[tool], want)
				}
			}
		})
	}
}

// TestMergeTrainSessionWorkBinding pins that a session bound to a work item
// enqueues for that work item only: a call that names a different work id is
// refused instead of quietly filing the pull request under another work.
func TestMergeTrainSessionWorkBinding(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	bound := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")
	bound.WorkID = "item-9"

	forged := enqueueArgs(42)
	forged["workId"] = "item-7"
	_, err := callMergeTrain(fw, bound, MergeTrainToolEnqueue, forged)
	requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleLead)
	var denied *PolicyError
	if !errors.As(err, &denied) {
		t.Fatalf("error = %v, want *PolicyError", err)
	}
	if !strings.Contains(denied.Reason, "item-7") || !strings.Contains(denied.Reason, "item-9") {
		t.Errorf("reason = %q, want it to name both work ids", denied.Reason)
	}
	if calls := backend.recordedCalls(); len(calls) != 0 {
		t.Fatalf("a refused enqueue reached the backend: %v", calls)
	}

	// The session work id itself is accepted, with or without the argument.
	for _, workID := range []string{"item-9", ""} {
		args := enqueueArgs(42)
		if workID == "" {
			delete(args, "workId")
		} else {
			args["workId"] = workID
		}
		result, err := callMergeTrain(fw, bound, MergeTrainToolEnqueue, args)
		if err != nil {
			t.Fatalf("enqueue for the session work id %q: %v", workID, err)
		}
		decodeMergeTrainResult(t, result)
	}
	enqueues := backend.recordedEnqueues()
	if len(enqueues) != 2 {
		t.Fatalf("backend saw %d enqueue calls, want 2", len(enqueues))
	}
	for _, request := range enqueues {
		if request.WorkID != "item-9" {
			t.Fatalf("enqueue work id = %q, want item-9", request.WorkID)
		}
	}
}

// TestMergeTrainRejectsFractionalPRNumber pins that a fractional pull request
// number is refused instead of being truncated into a different pull request.
func TestMergeTrainRejectsFractionalPRNumber(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	fw := newMergeTrainFirewall(t, backend)
	lead := mergeTrainSession(protocol.RunRoleLead, "alpha", "lead-1")

	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{
			name: "enqueue",
			tool: MergeTrainToolEnqueue,
			args: func() map[string]any {
				args := enqueueArgs(42)
				args["prNumber"] = 42.9
				return args
			}(),
		},
		{
			name: "cancel",
			tool: MergeTrainToolCancel,
			args: map[string]any{"prNumber": 42.9},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := callMergeTrain(fw, lead, tc.tool, tc.args)
			if err != nil {
				t.Fatalf("%s returned an error instead of a tool error: %v", tc.tool, err)
			}
			if !result.IsError {
				t.Fatalf("%s accepted a fractional prNumber: %q", tc.tool, resultText(result))
			}
			if text := resultText(result); !strings.Contains(text, "whole number") {
				t.Errorf("%s result = %q, want it to name the whole number requirement", tc.tool, text)
			}
		})
	}
	if calls := backend.recordedCalls(); len(calls) != 0 {
		t.Fatalf("a fractional prNumber reached the backend: %v", calls)
	}
}

func TestMergeTrainPRNumberArgument(t *testing.T) {
	cases := []struct {
		name  string
		args  map[string]any
		want  int
		whole bool
	}{
		{name: "decoded json number", args: map[string]any{"prNumber": float64(42)}, want: 42, whole: true},
		{name: "whole float", args: map[string]any{"prNumber": float64(42.0)}, want: 42, whole: true},
		{name: "fractional float", args: map[string]any{"prNumber": float64(42.9)}, want: 0, whole: false},
		{name: "fractional float on the snake case key", args: map[string]any{"pr_number": float64(42.9)}, want: 0, whole: false},
		{name: "snake case key", args: map[string]any{"pr_number": float64(7)}, want: 7, whole: true},
		{name: "int", args: map[string]any{"prNumber": 42}, want: 42, whole: true},
		{name: "int64", args: map[string]any{"prNumber": int64(42)}, want: 42, whole: true},
		{name: "json number", args: map[string]any{"prNumber": json.Number("42")}, want: 42, whole: true},
		{name: "fractional json number", args: map[string]any{"prNumber": json.Number("42.9")}, want: 0, whole: false},
		{name: "overflow float64", args: map[string]any{"prNumber": 1e30}, want: 0, whole: false},
		{name: "missing", args: map[string]any{}, want: 0, whole: true},
		{name: "nil", args: map[string]any{"prNumber": nil}, want: 0, whole: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, whole := mergeTrainPRNumber(tc.args)
			if got != tc.want || whole != tc.whole {
				t.Fatalf("mergeTrainPRNumber(%v) = (%d, %v), want (%d, %v)", tc.args, got, whole, tc.want, tc.whole)
			}
		})
	}
}

// TestFirewallRecordsBuiltinPolicyDenial pins that a builtin handler refusing a
// call with a *PolicyError is counted and audited by the firewall, and counted
// exactly once even when the handler recorded its own deny on the way out.
func TestFirewallRecordsBuiltinPolicyDenial(t *testing.T) {
	t.Run("a refused merge train call is counted and audited", func(t *testing.T) {
		backend := newFakeMergeTrainBackend()
		sink := &recordingSink{}
		fw, err := NewFirewall(nil, WithEventSinks(sink))
		if err != nil {
			t.Fatalf("NewFirewall: %v", err)
		}
		if err := RegisterMergeTrainTools(fw, backend); err != nil {
			t.Fatalf("RegisterMergeTrainTools: %v", err)
		}
		worker := mergeTrainSession(protocol.RunRoleWorker, "alpha", "workbee-1")

		_, err = callMergeTrain(fw, worker, MergeTrainToolEnqueue, enqueueArgs(42))
		requirePolicyError(t, err, MergeTrainToolEnqueue, protocol.RunRoleWorker)
		if got := fw.PolicyDenies(); got != 1 {
			t.Fatalf("PolicyDenies = %d, want 1", got)
		}
		events := sink.byKind(EventKindPolicyDenied)
		if len(events) != 1 {
			t.Fatalf("policy denied events = %d, want 1", len(events))
		}
		if payload := string(events[0].Payload); !strings.Contains(payload, MergeTrainToolEnqueue) {
			t.Errorf("payload = %s, want the refused tool name", payload)
		}
		if calls := backend.recordedCalls(); len(calls) != 0 {
			t.Fatalf("a refused enqueue reached the backend: %v", calls)
		}
	})

	t.Run("a handler that recorded its own deny is counted once", func(t *testing.T) {
		sink := &recordingSink{}
		fw, err := NewFirewall(nil, WithEventSinks(sink))
		if err != nil {
			t.Fatalf("NewFirewall: %v", err)
		}
		if err := fw.RegisterDeferredTools(); err != nil {
			t.Fatalf("RegisterDeferredTools: %v", err)
		}
		worker := mergeTrainSession(protocol.RunRoleWorker, "alpha", "workbee-1")

		_, err = callMergeTrain(fw, worker, ToolCallToolName, map[string]any{"name": ToolSearchToolName})
		requirePolicyError(t, err, ToolSearchToolName, protocol.RunRoleWorker)
		if got := fw.PolicyDenies(); got != 1 {
			t.Fatalf("PolicyDenies = %d, want 1", got)
		}
		if events := sink.byKind(EventKindPolicyDenied); len(events) != 1 {
			t.Fatalf("policy denied events = %d, want 1", len(events))
		}
	})
}

func TestRegisterMergeTrainToolsRequiresFirewallAndBackend(t *testing.T) {
	backend := newFakeMergeTrainBackend()
	if err := RegisterMergeTrainTools(nil, backend); err == nil {
		t.Fatal("RegisterMergeTrainTools accepted a nil firewall")
	}
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if err := RegisterMergeTrainTools(fw, nil); err == nil {
		t.Fatal("RegisterMergeTrainTools accepted a nil backend")
	}
	if tools := MergeTrainTools(); len(tools) != 3 {
		t.Fatalf("MergeTrainTools returned %d tools, want 3", len(tools))
	}
}
