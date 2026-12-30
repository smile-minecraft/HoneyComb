package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The broker-owned merge train tools.
//
// A merge train serializes reviewed pull requests onto one branch: a Lead
// enqueues a reviewed PR together with the head commit it reviewed, watches the
// queue, and withdraws an entry that went stale. Only a protocol.RunRoleLead
// session may enqueue or cancel. The broker resolves the target project and the
// requesting actor from the session context, so an agent argument can neither
// widen the target project nor speak for another requester.
const (
	// MergeTrainToolEnqueue queues one reviewed pull request on the session
	// project's merge train.
	MergeTrainToolEnqueue = "honeycomb_pr_train_enqueue"
	// MergeTrainToolStatus reads the queue and merge results of the session
	// project. It is read-only.
	MergeTrainToolStatus = "honeycomb_pr_train_status"
	// MergeTrainToolCancel withdraws one entry of the session project's merge
	// train before it merges.
	MergeTrainToolCancel = "honeycomb_pr_train_cancel"
)

// The entry states a merge train backend reports back to the broker.
const (
	// MergeTrainEntryQueued is an entry waiting for its turn.
	MergeTrainEntryQueued = "queued"
	// MergeTrainEntryMerging is the entry the train is merging right now.
	MergeTrainEntryMerging = "merging"
	// MergeTrainEntryMerged is an entry the train merged.
	MergeTrainEntryMerged = "merged"
	// MergeTrainEntryFailed is an entry the train could not merge.
	MergeTrainEntryFailed = "failed"
	// MergeTrainEntryCancelled is an entry a Lead withdrew before it merged.
	MergeTrainEntryCancelled = "cancelled"
)

// --- injected backend -----------------------------------------------------

// MergeTrainEntry is one pull request on a project merge train.
type MergeTrainEntry struct {
	EntryID         string   `json:"entryId"`
	ProjectID       string   `json:"projectId"`
	PRNumber        int      `json:"prNumber"`
	ExpectedHeadSHA string   `json:"expectedHeadSha,omitempty"`
	WorkID          string   `json:"workId,omitempty"`
	ScopePaths      []string `json:"scopePaths,omitempty"`
	Title           string   `json:"title,omitempty"`
	RequestedBy     string   `json:"requestedBy,omitempty"`
	Status          string   `json:"status,omitempty"`
	MergeCommitSHA  string   `json:"mergeCommitSha,omitempty"`
	Result          string   `json:"result,omitempty"`
}

// MergeTrainRequest is one broker-bound enqueue request. ProjectID and
// RequestedBy are resolved from the session context and never from agent
// arguments.
type MergeTrainRequest struct {
	ProjectID       string   `json:"projectId"`
	PRNumber        int      `json:"prNumber"`
	ExpectedHeadSHA string   `json:"expectedHeadSha"`
	WorkID          string   `json:"workId,omitempty"`
	ScopePaths      []string `json:"scopePaths,omitempty"`
	Title           string   `json:"title,omitempty"`
	RequestedBy     string   `json:"requestedBy"`
}

// MergeTrainCancelRequest is one broker-bound cancellation. ProjectID and
// RequestedBy come from the session context, so a Lead can only withdraw an
// entry of its own project.
type MergeTrainCancelRequest struct {
	ProjectID   string `json:"projectId"`
	EntryID     string `json:"entryId,omitempty"`
	PRNumber    int    `json:"prNumber,omitempty"`
	RequestedBy string `json:"requestedBy"`
}

// MergeTrainStatus is the queue and merge result view of one project.
type MergeTrainStatus struct {
	ProjectID string            `json:"projectId"`
	Entries   []MergeTrainEntry `json:"entries"`
	Total     int               `json:"total"`
}

// MergeTrainBackend is the host surface the broker-owned merge train tools read
// and write through. The broker owns identity and authorization; the backend
// owns the train state and is only ever called with the project and actor the
// broker resolved from the session context.
type MergeTrainBackend interface {
	// EnqueuePR queues one reviewed pull request on the project's merge train.
	EnqueuePR(ctx context.Context, req MergeTrainRequest) (MergeTrainEntry, error)
	// TrainStatus returns the queue and merge results of one project.
	TrainStatus(ctx context.Context, projectID string) (MergeTrainStatus, error)
	// CancelPR withdraws one entry of one project's merge train.
	CancelPR(ctx context.Context, req MergeTrainCancelRequest) (MergeTrainEntry, error)
}

// --- tool surface ---------------------------------------------------------

// mergeTrainToolset runs the merge train tools against one backend.
type mergeTrainToolset struct {
	backend MergeTrainBackend
}

// MergeTrainTools returns the builtin descriptions of the broker-owned merge
// train tools, ready to be registered on a firewall with WithBuiltin.
func MergeTrainTools() []BuiltinTool { return mergeTrainToolSpecs() }

// mergeTrainToolSpecs returns the builtin descriptions of the merge train tools.
//
// honeycomb_pr_train_enqueue and honeycomb_pr_train_cancel are registered with
// ReadOnly false, so the firewall's read-only gate already refuses them for the
// read-only roles (protocol.RunRoleBot and protocol.RunRoleReviewer) with a
// policy denial. protocol.RunRoleWorker is not a read-only role, so the role
// gate inside each handler is what refuses a WorkBee call. Catalog visibility is
// not authorization: a role that still sees a tool in its catalog is refused by
// the handler.
//
// honeycomb_pr_train_status is read-only: it changes no train state and answers
// only for the project bound to the session.
func mergeTrainToolSpecs() []BuiltinTool {
	return []BuiltinTool{
		{
			Name:        MergeTrainToolEnqueue,
			Description: "Queue one reviewed pull request on this project's merge train with the head commit that was reviewed. Lead sessions only; the project and the requester come from the session context.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"prNumber":{"type":"integer"},"expectedHeadSha":{"type":"string"},"workId":{"type":"string"},"scopePaths":{"type":"array","items":{"type":"string"}},"title":{"type":"string"}},"required":["prNumber","expectedHeadSha"]}`),
		},
		{
			Name:        MergeTrainToolStatus,
			Description: "Read the merge train queue and merge results of this project. Read-only; the project comes from the session context.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"projectId":{"type":"string"}}}`),
		},
		{
			Name:        MergeTrainToolCancel,
			Description: "Withdraw one queued entry from this project's merge train. Lead sessions only; the project and the requester come from the session context.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"entryId":{"type":"string"},"prNumber":{"type":"integer"}}}`),
		},
	}
}

// handler returns the BuiltinHandler of one merge train tool name.
func (t *mergeTrainToolset) handler(name string) BuiltinHandler {
	switch name {
	case MergeTrainToolEnqueue:
		return t.enqueue
	case MergeTrainToolStatus:
		return t.status
	case MergeTrainToolCancel:
		return t.cancel
	default:
		return func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
		}
	}
}

// RegisterMergeTrainTools installs the three broker-owned merge train tools on
// fw.
func RegisterMergeTrainTools(fw *Firewall, backend MergeTrainBackend) error {
	if fw == nil {
		return errors.New("capbroker: merge train tools require a firewall")
	}
	if backend == nil {
		return errors.New("capbroker: merge train tools require a backend")
	}
	toolset := &mergeTrainToolset{backend: backend}
	for _, tool := range mergeTrainToolSpecs() {
		if err := fw.RegisterBuiltin(tool, toolset.handler(tool.Name)); err != nil {
			return err
		}
	}
	return nil
}

// --- authorization --------------------------------------------------------

// deny builds the policy error of one refused merge train call.
func (t *mergeTrainToolset) deny(tool string, sess SessionContext, format string, args ...any) error {
	return &PolicyError{
		Tool:   tool,
		Server: BuiltinServer,
		Role:   sess.Role,
		Reason: fmt.Sprintf(format, args...),
	}
}

// leadOnly refuses every caller that is not a protocol.RunRoleLead session. It
// is the authorization the merge train is built on: a WorkBee, a bot and a
// reviewer may never enqueue or cancel a train entry.
func (t *mergeTrainToolset) leadOnly(tool string, sess SessionContext) error {
	if sess.Role == protocol.RunRoleLead {
		return nil
	}
	return t.deny(tool, sess,
		"role %q may not drive the merge train; only %q may enqueue or cancel a train entry", sess.Role, protocol.RunRoleLead)
}

// projectScope resolves the project a merge train call may touch. The session
// binding is the only project the broker acts on: a session with no project
// binding is refused, and a projectId an agent sent that differs from the
// binding is refused rather than quietly ignored, so an attempt to reach another
// project's train is visible as a policy denial.
func (t *mergeTrainToolset) projectScope(tool string, sess SessionContext, args map[string]any) (string, error) {
	bound := strings.TrimSpace(sess.ProjectID)
	forged := argString(args, "projectId", "project_id")
	if forged != "" && forged != bound {
		return "", t.deny(tool, sess, "project %q is outside the session project %q", forged, bound)
	}
	if bound == "" {
		return "", t.deny(tool, sess, "%s requires a session project binding", tool)
	}
	return bound, nil
}

// bindEntryProject keeps a backend answer inside the session project. An entry
// that names no project is attributed to the project the broker asked about; an
// entry that names another project is refused, so a backend that ignores the
// project it was handed fails closed.
func (t *mergeTrainToolset) bindEntryProject(tool string, sess SessionContext, projectID string, entry MergeTrainEntry) (MergeTrainEntry, error) {
	reported := strings.TrimSpace(entry.ProjectID)
	if reported == "" {
		entry.ProjectID = projectID
		return entry, nil
	}
	if reported != projectID {
		return MergeTrainEntry{}, t.deny(tool, sess,
			"entry %q belongs to project %q, outside the session project %q", entry.EntryID, reported, projectID)
	}
	return entry, nil
}

// --- handlers -------------------------------------------------------------

// enqueue queues one reviewed pull request on the session project's merge
// train. Only a Lead session may call it, and the project and the requester are
// always the session's.
func (t *mergeTrainToolset) enqueue(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := t.leadOnly(MergeTrainToolEnqueue, sess); err != nil {
		return ToolResult{}, err
	}
	projectID, err := t.projectScope(MergeTrainToolEnqueue, sess, args)
	if err != nil {
		return ToolResult{}, err
	}
	prNumber, whole := mergeTrainPRNumber(args)
	if !whole {
		return ErrorResult(fmt.Sprintf("%s: prNumber must be a whole number", MergeTrainToolEnqueue)), nil
	}
	if prNumber <= 0 {
		return ErrorResult(fmt.Sprintf("%s: a positive prNumber is required", MergeTrainToolEnqueue)), nil
	}
	headSHA := argString(args, "expectedHeadSha", "expected_head_sha")
	if !mergeTrainCommitSHA(headSHA) {
		return ErrorResult(fmt.Sprintf("%s: expectedHeadSha must be the reviewed commit sha (got %q)", MergeTrainToolEnqueue, headSHA)), nil
	}
	workID := argString(args, "workId", "work_id")
	if sessionWorkID := strings.TrimSpace(sess.WorkID); sessionWorkID != "" {
		// A session bound to a work item enqueues for that work item only, so a
		// caller cannot file its pull request under somebody else's work.
		if workID != "" && workID != sessionWorkID {
			return ToolResult{}, t.deny(MergeTrainToolEnqueue, sess,
				"a session bound to work %q may not enqueue a pull request for work %q", sessionWorkID, workID)
		}
		workID = sessionWorkID
	}
	if workID == "" {
		return ErrorResult(fmt.Sprintf("%s: a workId is required to enqueue a pull request", MergeTrainToolEnqueue)), nil
	}
	entry, err := t.backend.EnqueuePR(ctx, MergeTrainRequest{
		ProjectID:       projectID,
		PRNumber:        prNumber,
		ExpectedHeadSHA: headSHA,
		WorkID:          workID,
		ScopePaths:      mergeTrainScopePaths(args),
		Title:           argString(args, "title", "name"),
		RequestedBy:     strings.TrimSpace(sess.Actor),
	})
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", MergeTrainToolEnqueue, err)), nil
	}
	entry, err = t.bindEntryProject(MergeTrainToolEnqueue, sess, projectID, entry)
	if err != nil {
		return ToolResult{}, err
	}
	// The broker owns identity: the entry records the session actor whatever the
	// backend echoed back, and the reviewed head is the one the Lead sent.
	entry.RequestedBy = strings.TrimSpace(sess.Actor)
	if entry.PRNumber <= 0 {
		entry.PRNumber = prNumber
	}
	if strings.TrimSpace(entry.ExpectedHeadSHA) == "" {
		entry.ExpectedHeadSHA = headSHA
	}
	return jsonToolResult(entry)
}

// status reports the merge train queue and merge results of the session
// project. It is read-only, so any role bound to a project may read it, and it
// answers for that project only: an entry of another project is dropped from
// the answer instead of being reported.
func (t *mergeTrainToolset) status(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	projectID, err := t.projectScope(MergeTrainToolStatus, sess, args)
	if err != nil {
		return ToolResult{}, err
	}
	status, err := t.backend.TrainStatus(ctx, projectID)
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", MergeTrainToolStatus, err)), nil
	}
	visible := make([]MergeTrainEntry, 0, len(status.Entries))
	for _, entry := range status.Entries {
		reported := strings.TrimSpace(entry.ProjectID)
		if reported != "" && reported != projectID {
			continue
		}
		entry.ProjectID = projectID
		visible = append(visible, entry)
	}
	return jsonToolResult(MergeTrainStatus{
		ProjectID: projectID,
		Entries:   visible,
		Total:     len(visible),
	})
}

// cancel withdraws one entry of the session project's merge train. Only a Lead
// session may call it, and it can only reach an entry of its own project.
func (t *mergeTrainToolset) cancel(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := t.leadOnly(MergeTrainToolCancel, sess); err != nil {
		return ToolResult{}, err
	}
	projectID, err := t.projectScope(MergeTrainToolCancel, sess, args)
	if err != nil {
		return ToolResult{}, err
	}
	entryID := argString(args, "entryId", "entry_id")
	prNumber, whole := mergeTrainPRNumber(args)
	if !whole {
		return ErrorResult(fmt.Sprintf("%s: prNumber must be a whole number", MergeTrainToolCancel)), nil
	}
	if entryID == "" && prNumber <= 0 {
		return ErrorResult(fmt.Sprintf("%s: an entryId or a positive prNumber is required", MergeTrainToolCancel)), nil
	}
	entry, err := t.backend.CancelPR(ctx, MergeTrainCancelRequest{
		ProjectID:   projectID,
		EntryID:     entryID,
		PRNumber:    prNumber,
		RequestedBy: strings.TrimSpace(sess.Actor),
	})
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", MergeTrainToolCancel, err)), nil
	}
	entry, err = t.bindEntryProject(MergeTrainToolCancel, sess, projectID, entry)
	if err != nil {
		return ToolResult{}, err
	}
	if entry.RequestedBy == "" {
		entry.RequestedBy = strings.TrimSpace(sess.Actor)
	}
	return jsonToolResult(entry)
}

// --- argument helpers -----------------------------------------------------

// mergeTrainCommitSHA reports whether value names a git commit: 7 to 64 hex
// characters. The train merges the exact head a Lead reviewed, so a missing or
// malformed head is refused before anything is enqueued.
func mergeTrainCommitSHA(value string) bool {
	if len(value) < 7 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// mergeTrainPRNumber reads the pull request number of a merge train call from
// prNumber or pr_number. It reports whole=false for a number that is not a whole
// number, so 42.9 is refused instead of quietly addressing pull request 42. An
// absent or non-numeric argument reads as zero, which the callers treat as a
// missing pull request number.
func mergeTrainPRNumber(args map[string]any) (prNumber int, whole bool) {
	for _, key := range []string{"prNumber", "pr_number"} {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case int:
			return value, true
		case int64:
			return int(value), true
		case float64:
			if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) ||
				value < -float64(1<<53) || value > float64(1<<53) {
				return 0, false
			}
			return int(value), true
		case json.Number:
			n, err := value.Int64()
			if err != nil {
				return 0, false
			}
			return int(n), true
		default:
			return 0, true
		}
	}
	return 0, true
}

// mergeTrainScopePaths reads the scopePaths argument. A JSON array arrives as
// []any and an in-process caller may pass []string; any other shape is ignored
// rather than trusted. Blank entries are dropped and duplicates collapse while
// the original order is kept, so the train sees each scope once.
func mergeTrainScopePaths(args map[string]any) []string {
	raw, ok := args["scopePaths"]
	if !ok {
		raw = args["scope_paths"]
	}
	var values []string
	switch typed := raw.(type) {
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				values = append(values, text)
			}
		}
	case []string:
		values = append(values, typed...)
	default:
		return nil
	}
	seen := make(map[string]bool, len(values))
	paths := make([]string, 0, len(values))
	for _, value := range values {
		path := strings.TrimSpace(value)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil
	}
	return paths
}
