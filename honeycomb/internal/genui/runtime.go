package genui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultMaxEphemeralSurfaces is the per-session cap on live ephemeral
// surfaces when no other limit is configured.
const DefaultMaxEphemeralSurfaces = 32

// DefaultBootID is the host boot id used when WithBootID is not supplied.
const DefaultBootID = "genui-boot"

// DefaultMaxProcessedRequests is the per-session cap on requestId idempotency
// records. The oldest settled record is dropped first.
const DefaultMaxProcessedRequests = 512

// DefaultProcessedRequestTTL is how long a settled requestId replays its ack.
const DefaultProcessedRequestTTL = 24 * time.Hour

// MaxActionValuesBytes caps the total size of the values map of one
// UIActionEvent (keys plus values), so an agent or client cannot push an
// unbounded payload into the session document.
const MaxActionValuesBytes = 64 << 10

// MaxRequestIDLength caps the requestId a UIActionEvent may carry. The id is a
// map key inside the session document, so the limit keeps one client from
// growing a record without bound.
const MaxRequestIDLength = 128

// MaxEphemeralTTL is the longest time-to-live an ephemeral surface may ask
// for. A longer ttlSeconds is refused with ErrTTLTooLong rather than clamped,
// so an agent learns that its request was not honoured.
const MaxEphemeralTTL = time.Hour

// MaxSessionArtifacts is how many non-ephemeral artifacts one session may hold
// open at the same time. Rendering a new artifact id beyond the limit is
// refused with ErrSessionArtifactLimit; replacing an artifact the session
// already holds is always allowed.
const MaxSessionArtifacts = 256

// DefaultPendingRequestTTL is how long an in-flight placeholder guards one
// delivery. A placeholder older than this is settled as an error ack instead
// of blocking the requestId for ever, and the client retries with a new one.
const DefaultPendingRequestTTL = 5 * time.Minute

// DefaultMaxClosedArtifactIndex caps how many retired artifact ids the
// ownership index keeps. The least recently closed entry is dropped first, so
// the index stays small while a late duplicate of a just-closed artifact still
// reaches the session that recorded its outcome.
const DefaultMaxClosedArtifactIndex = 1024

// MaxResolvedFormKeys caps how many single-use form decisions one artifact
// remembers. A decided form stays decided for the whole life of its artifact -
// it is not reclaimed when the tree stops carrying the form - so the set is
// bounded: once the cap is reached the oldest decision is dropped.
const MaxResolvedFormKeys = 64

// maxIndexConflicts caps how many skipped index conflicts a Runtime remembers.
const maxIndexConflicts = 64

// Publisher receives the GenUI transport events the runtime emits. T2B wires
// the gateway event source behind it; tests inject a recording double.
//
// Payloads are the pkg/protocol wire structs: protocol.UIArtifact for
// genui.artifact.upserted, protocol.UIArtifactPatched for
// genui.artifact.patched, protocol.UIArtifactClosed for genui.artifact.closed
// and protocol.UIActionResolved for genui.action.resolved.
type Publisher interface {
	Publish(ctx context.Context, kind protocol.GenUIEventType, payload any) error
}

// PublisherFunc adapts a function to Publisher. A nil function drops every
// event.
type PublisherFunc func(ctx context.Context, kind protocol.GenUIEventType, payload any) error

// Publish implements Publisher.
func (f PublisherFunc) Publish(ctx context.Context, kind protocol.GenUIEventType, payload any) error {
	if f == nil {
		return nil
	}
	return f(ctx, kind, payload)
}

// ActionRouter delivers one validated action whose requestId has not been
// handled before to the component behind its target: agent_reply to the bot
// or ACP runtime, approval_decision to the approval chain and ui_navigate to
// the client. T2B implements it; the Runtime keeps every bookkeeping duty
// around the call (idempotency, single-decision tracking, revision bumps and
// event publication).
//
// RouteAction returns the ack the host settled on and must use one of
// delivered, queued, denied, session_inactive or error. The Runtime fills in
// RequestID and UpdatedRevision, persists the ack and never routes the same
// requestId twice. A returned error is recorded as an "error" ack carrying
// err.Error().
//
// Contract for implementations:
//
//   - RouteAction is called while the Runtime lock is held, so the whole
//     Runtime is blocked for its duration. It must never call back into the
//     Runtime (Render, Patch, Close, HandleAction, Snapshot, Artifact): that
//     would deadlock.
//   - It must return promptly. Delivery that can take time - an agent turn, a
//     network call, a human waiting on a decision - belongs in the router's own
//     goroutine; the router answers "queued" and reports the outcome later.
//   - The artifact it receives is a deep copy: mutating it changes nothing.
type ActionRouter interface {
	RouteAction(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error)
}

// ActionRouterFunc adapts a function to ActionRouter.
type ActionRouterFunc func(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error)

// RouteAction implements ActionRouter.
func (f ActionRouterFunc) RouteAction(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	if f == nil {
		return protocol.UIActionAck{}, errors.New("genui: no action router is configured")
	}
	return f(ctx, event, artifact)
}

// Option configures a Runtime.
type Option func(*Runtime) error

// WithPublisher installs the event publisher. Without one the runtime still
// advances its sequence numbers but emits nothing.
func WithPublisher(p Publisher) Option {
	return func(r *Runtime) error { r.publisher = p; return nil }
}

// WithActionRouter installs the router that delivers resolved actions.
func WithActionRouter(router ActionRouter) Option {
	return func(r *Runtime) error { r.router = router; return nil }
}

// WithClock replaces the wall clock. Tests inject a deterministic clock to
// drive TTL expiry and timestamps.
func WithClock(now func() time.Time) Option {
	return func(r *Runtime) error {
		if now == nil {
			return errors.New("genui: the clock is required")
		}
		r.now = now
		return nil
	}
}

// WithMaxEphemeralSurfaces caps how many ephemeral surfaces one session may
// keep alive. The least recently used surface is evicted first. A limit of
// zero disables the cap.
func WithMaxEphemeralSurfaces(limit int) Option {
	return func(r *Runtime) error {
		if limit < 0 {
			return fmt.Errorf("genui: the ephemeral surface limit must not be negative (got %d)", limit)
		}
		r.maxEphemeral = limit
		return nil
	}
}

// WithMaxProcessedRequests caps how many requestId idempotency records one
// session keeps. A limit of zero disables the cap.
func WithMaxProcessedRequests(limit int) Option {
	return func(r *Runtime) error {
		if limit < 0 {
			return fmt.Errorf("genui: the processed request limit must not be negative (got %d)", limit)
		}
		r.maxProcessed = limit
		return nil
	}
}

// WithProcessedRequestTTL bounds how long a settled requestId replays its ack.
// A zero TTL disables expiry.
func WithProcessedRequestTTL(ttl time.Duration) Option {
	return func(r *Runtime) error {
		if ttl < 0 {
			return fmt.Errorf("genui: the processed request ttl must not be negative (got %s)", ttl)
		}
		r.processedTTL = ttl
		return nil
	}
}

// WithPendingRequestTTL bounds how long an in-flight placeholder guards one
// delivery before it is settled as an error ack. A zero TTL disables the
// convergence, which leaves a crashed delivery blocking its requestId for ever.
func WithPendingRequestTTL(ttl time.Duration) Option {
	return func(r *Runtime) error {
		if ttl < 0 {
			return fmt.Errorf("genui: the pending request ttl must not be negative (got %s)", ttl)
		}
		r.pendingTTL = ttl
		return nil
	}
}

// WithMaxSessionArtifacts caps how many non-ephemeral artifacts one session may
// hold. A limit of zero disables the cap.
func WithMaxSessionArtifacts(limit int) Option {
	return func(r *Runtime) error {
		if limit < 0 {
			return fmt.Errorf("genui: the session artifact limit must not be negative (got %d)", limit)
		}
		r.maxSessionArtifacts = limit
		return nil
	}
}

// WithMaxClosedArtifactIndex caps how many retired artifact ids the ownership
// index remembers. A limit of zero disables the cap.
func WithMaxClosedArtifactIndex(limit int) Option {
	return func(r *Runtime) error {
		if limit < 0 {
			return fmt.Errorf("genui: the closed artifact index limit must not be negative (got %d)", limit)
		}
		r.maxClosedIndex = limit
		return nil
	}
}

// WithBootID sets the host boot id reported by Snapshot.
func WithBootID(id string) Option {
	return func(r *Runtime) error {
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("genui: the boot id is required")
		}
		r.bootID = id
		return nil
	}
}

// WithAbandonedDecisionObserver installs the observer of the queued approval
// decisions a boot drops because the worker that queued them died with an
// earlier boot. The host uses it to leave an audit trail: the runtime itself
// only publishes the terminal error resolution of each abandoned decision.
func WithAbandonedDecisionObserver(fn func(AbandonedDecision)) Option {
	return func(r *Runtime) error {
		r.abandonedDecisionObserver = fn
		return nil
	}
}

// artifactEntry is the in-memory form of one ArtifactRecord.
type artifactEntry struct {
	artifact  protocol.UIArtifact
	expiresAt time.Time
	useSeq    int64
	// resolved holds the single-use form keys this artifact has already
	// decided. The set does not shrink with the tree: a form that was
	// submitted stays submitted for as long as the artifact lives.
	resolved map[string]bool
	// resolvedOrder keeps those keys in the order they were first decided, so
	// the bounded set always drops the oldest key first.
	resolvedOrder []string
}

// rememberResolvedFormKey records one decided single-use form key and keeps the
// set under MaxResolvedFormKeys.
func (e *artifactEntry) rememberResolvedFormKey(key string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	if e.resolved == nil {
		e.resolved = make(map[string]bool)
	}
	if !e.resolved[key] {
		e.resolved[key] = true
		e.resolvedOrder = append(e.resolvedOrder, key)
	}
	e.resolved, e.resolvedOrder = trimResolvedFormKeys(e.resolved, e.resolvedOrder)
}

// processedEntry is the in-memory form of one ProcessedRequest. A pending
// entry is the in-flight placeholder the runtime persists before it calls the
// ActionRouter, so a retry - in this process or after a restart - replays its
// ack instead of delivering the action twice.
type processedEntry struct {
	ack        protocol.UIActionAck
	recordedAt time.Time
	seq        int64
	pending    bool
	artifactID string
	nodeID     string
	actionID   string
}

// sessionState is the in-memory form of one SessionRecord.
type sessionState struct {
	sessionID string
	entries   map[string]*artifactEntry
	processed map[string]*processedEntry
	// decidedApprovals holds the approvalId of every approval this session has
	// already decided, so an approval re-rendered under a new nodeId can never
	// be decided a second time.
	decidedApprovals map[string]bool
	// pending holds the queued approval decisions of this session that have not
	// settled yet, keyed by the requestId that queued them. The card stays
	// pending while a decision is in flight; see pending.go.
	pending map[string]*PendingDecision
	// quarantined holds the stored records skipped as ownership conflicts
	// when the document was loaded. They are written back unchanged on every
	// save, so a conflict never deletes the only copy of an artifact.
	quarantined []ArtifactRecord
}

// Runtime is the GenUI host state machine: one process-wide instance owns the
// artifacts of every session, the requestId idempotency records and the event
// sequence. Every exported method is safe for concurrent use.
type Runtime struct {
	mu           sync.Mutex
	store        ArtifactStore
	publisher    Publisher
	router       ActionRouter
	now          func() time.Time
	maxEphemeral int
	bootID       string
	seq          int64
	useSeq       int64
	processedSeq int64
	maxProcessed int
	processedTTL time.Duration
	pendingTTL   time.Duration
	sessions     map[string]*sessionState
	// artifactSession indexes the open artifact ids to the session that owns
	// them, so a request that names only an artifact id can find its session
	// document without opening any other one.
	artifactSession map[string]string
	// closedSession indexes recently retired artifact ids the same way. It is
	// the only route a request for a closed artifact may take: the runtime
	// replays the recorded outcome of the owning session and never scans the
	// other sessions for a matching requestId.
	closedSession map[string]string
	// closedOrder keeps the closed ids in least-recently-closed-first order so
	// the index stays bounded.
	closedOrder    []string
	maxClosedIndex int
	// maxSessionArtifacts caps the non-ephemeral artifacts one session holds.
	maxSessionArtifacts int
	indexLoaded         bool
	// indexConflicts records the artifacts a session load skipped because the
	// ownership index files them under another session, so an inconsistency is
	// visible instead of silently breaking a session.
	indexConflicts []IndexConflict
	// pendingDecisions indexes the queued approval decisions this runtime holds
	// in flight. The runtime idempotency key is the pair (sessionId, requestId),
	// so the index is keyed by both: two sessions that use the same requestId
	// stay independent, and a terminal report settles only the decision of its
	// own session.
	pendingDecisions map[pendingDecisionKey]struct{}
	// abandonedDecisionObserver is told about every queued decision a session
	// load withdrew because the boot that queued it is gone.
	abandonedDecisionObserver func(AbandonedDecision)
}

// pendingDecisionKey identifies one queued approval decision: the session the
// decision was recorded in plus the requestId that queued it.
type pendingDecisionKey struct {
	sessionID string
	requestID string
}

// IndexConflict is one artifact a session document holds while the ownership
// index files it under another session. The runtime skips such an artifact when
// it loads that session rather than failing the whole document.
type IndexConflict struct {
	ArtifactID string
	SessionID  string
	Owner      string
	Reason     string
}

// IndexConflicts returns the inconsistencies the runtime worked around while
// loading session documents, oldest first.
func (r *Runtime) IndexConflicts() []IndexConflict {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]IndexConflict(nil), r.indexConflicts...)
}

// recordIndexConflictLocked remembers one skipped artifact. The list is bounded
// so a store that keeps producing the same inconsistency cannot grow it without
// limit; the most recent conflicts are the ones kept.
func (r *Runtime) recordIndexConflictLocked(conflict IndexConflict) {
	r.indexConflicts = append(r.indexConflicts, conflict)
	if len(r.indexConflicts) > maxIndexConflicts {
		r.indexConflicts = append([]IndexConflict(nil), r.indexConflicts[len(r.indexConflicts)-maxIndexConflicts:]...)
	}
}

// NewRuntime builds a Runtime over store. The store is required: artifacts and
// the requestId idempotency records must outlive the process.
func NewRuntime(store ArtifactStore, opts ...Option) (*Runtime, error) {
	if store == nil {
		return nil, ErrArtifactStoreRequired
	}
	r := &Runtime{
		store:               store,
		now:                 time.Now,
		maxEphemeral:        DefaultMaxEphemeralSurfaces,
		maxProcessed:        DefaultMaxProcessedRequests,
		processedTTL:        DefaultProcessedRequestTTL,
		pendingTTL:          DefaultPendingRequestTTL,
		maxClosedIndex:      DefaultMaxClosedArtifactIndex,
		maxSessionArtifacts: MaxSessionArtifacts,
		bootID:              DefaultBootID,
		sessions:            make(map[string]*sessionState),
		pendingDecisions:    make(map[pendingDecisionKey]struct{}),
		artifactSession:     make(map[string]string),
		closedSession:       make(map[string]string),
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(r); err != nil {
			return nil, err
		}
	}
	// The ownership index is loaded - and repaired - at startup rather than on
	// first use: a crash between the session rename and the index rename is
	// mended before the first request, and the repair reads the session
	// documents exactly once.
	if err := r.loadIndexLocked(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
}

// BootID returns the boot id reported by snapshots.
func (r *Runtime) BootID() string { return r.bootID }

// nowTime is the runtime clock in UTC, so persisted timestamps are stable.
func (r *Runtime) nowTime() time.Time { return r.now().UTC() }

// nextUseSeqLocked hands out the next LRU stamp.
func (r *Runtime) nextUseSeqLocked() int64 {
	r.useSeq++
	return r.useSeq
}

// cloneArtifact deep-copies an artifact so callers never alias runtime state.
func cloneArtifact(artifact protocol.UIArtifact) protocol.UIArtifact {
	out := artifact
	out.Tree = artifact.Tree.Clone()
	if artifact.ResolvedActions != nil {
		out.ResolvedActions = append([]protocol.UIResolvedAction(nil), artifact.ResolvedActions...)
	} else {
		out.ResolvedActions = nil
	}
	return out
}

// clonePatch deep-copies a patch so the published payload never aliases the
// stored artifact or the caller's slices.
func clonePatch(patch protocol.UIPatch) protocol.UIPatch {
	data, err := json.Marshal(patch)
	if err != nil {
		return patch
	}
	var out protocol.UIPatch
	if err := json.Unmarshal(data, &out); err != nil {
		return patch
	}
	return out
}

// snapshotEntriesLocked copies the artifact table of one session so a failed
// save can restore it unchanged.
func (r *Runtime) snapshotEntriesLocked(st *sessionState) map[string]*artifactEntry {
	prev := make(map[string]*artifactEntry, len(st.entries))
	for id, entry := range st.entries {
		prev[id] = entry
	}
	return prev
}

// restoreEntriesLocked puts back a snapshot taken by snapshotEntriesLocked and
// repairs the artifact index.
func (r *Runtime) restoreEntriesLocked(st *sessionState, prev map[string]*artifactEntry) {
	for id := range st.entries {
		if _, ok := prev[id]; !ok && r.artifactSession[id] == st.sessionID {
			delete(r.artifactSession, id)
		}
	}
	for id := range prev {
		r.artifactSession[id] = st.sessionID
	}
	st.entries = prev
}

// loadSessionLocked loads one session document into memory on first use.
func (r *Runtime) loadSessionLocked(ctx context.Context, sessionID string) (*sessionState, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	if st, ok := r.sessions[sessionID]; ok {
		return st, nil
	}
	record, err := r.store.LoadSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if record.SessionID != "" && record.SessionID != sessionID {
		return nil, fmt.Errorf("genui: session record names %q, want %q", record.SessionID, sessionID)
	}
	st := &sessionState{
		sessionID:        sessionID,
		entries:          make(map[string]*artifactEntry, len(record.Artifacts)),
		processed:        make(map[string]*processedEntry, len(record.Processed)),
		decidedApprovals: make(map[string]bool, len(record.DecidedApprovalIDs)),
		pending:          make(map[string]*PendingDecision, len(record.PendingDecisions)),
	}
	for _, rec := range record.Artifacts {
		artifact := cloneArtifact(rec.Artifact)
		if err := artifact.Validate(); err != nil {
			return nil, fmt.Errorf("genui: stored artifact %q is invalid: %w", artifact.ID, err)
		}
		// A crash between the session rename and the index rename can leave an
		// artifact id filed under another session, either in the document
		// itself or in the ownership index. The conflicting artifact is skipped
		// and recorded instead of failing the whole session, so the rest of the
		// document and Snapshot keep working. The message stays generic on
		// purpose: an error surfaced to an agent must never name another
		// session.
		if artifact.SessionID != sessionID {
			r.recordIndexConflictLocked(IndexConflict{
				ArtifactID: artifact.ID,
				SessionID:  sessionID,
				Owner:      artifact.SessionID,
				Reason:     "the stored artifact names another session",
			})
			st.quarantined = append(st.quarantined, rec)
			continue
		}
		if owner, ok := r.artifactSession[artifact.ID]; ok && owner != sessionID {
			r.recordIndexConflictLocked(IndexConflict{
				ArtifactID: artifact.ID,
				SessionID:  sessionID,
				Owner:      owner,
				Reason:     "the ownership index files the artifact under another session",
			})
			st.quarantined = append(st.quarantined, rec)
			continue
		}
		entry := &artifactEntry{artifact: artifact, useSeq: rec.UseSeq, resolved: make(map[string]bool, len(rec.ResolvedNodeIDs))}
		if rec.ExpiresAt != nil {
			entry.expiresAt = rec.ExpiresAt.UTC()
		} else if artifact.SurfaceKind == protocol.UISurfaceEphemeralSurface && artifact.TTLSeconds > 0 {
			entry.expiresAt = artifact.UpdatedAt.Add(time.Duration(artifact.TTLSeconds) * time.Second)
		}
		for _, key := range rec.ResolvedNodeIDs {
			entry.rememberResolvedFormKey(key)
		}
		st.entries[artifact.ID] = entry
		r.artifactSession[artifact.ID] = sessionID
		if entry.useSeq > r.useSeq {
			r.useSeq = entry.useSeq
		}
	}
	for _, approvalID := range record.DecidedApprovalIDs {
		if strings.TrimSpace(approvalID) != "" {
			st.decidedApprovals[approvalID] = true
		}
	}
	for _, proc := range record.Processed {
		if strings.TrimSpace(proc.RequestID) == "" {
			continue
		}
		st.processed[proc.RequestID] = &processedEntry{
			ack:        proc.Ack,
			recordedAt: proc.RecordedAt.UTC(),
			seq:        proc.Seq,
			pending:    proc.Pending,
			artifactID: proc.ArtifactID,
			nodeID:     proc.NodeID,
			actionID:   proc.ActionID,
		}
		if proc.Seq > r.processedSeq {
			r.processedSeq = proc.Seq
		}
	}
	// A queued decision this document carried in belongs to the boot that
	// queued it, and that boot - and its router worker - is gone. Load the
	// record and withdraw it at once: no worker can settle it any more, so
	// keeping it would lock the approvalId against every later decision.
	for _, pending := range record.PendingDecisions {
		requestID := strings.TrimSpace(pending.RequestID)
		if requestID == "" {
			continue
		}
		decision := pending
		decision.RequestID = requestID
		st.pending[requestID] = &decision
	}
	if err := r.withdrawAbandonedLocked(ctx, st); err != nil {
		return nil, err
	}
	r.sessions[sessionID] = st
	return st, nil
}

// saveSessionLocked rebuilds the persisted record of one session from memory
// and hands it to the store.
func (r *Runtime) saveSessionLocked(ctx context.Context, st *sessionState) error {
	record := SessionRecord{Version: recordVersion, SessionID: st.sessionID}
	ids := make([]string, 0, len(st.entries))
	for id := range st.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := st.entries[id]
		rec := ArtifactRecord{Artifact: cloneArtifact(entry.artifact), UseSeq: entry.useSeq}
		if !entry.expiresAt.IsZero() {
			expires := entry.expiresAt
			rec.ExpiresAt = &expires
		}
		if len(entry.resolved) > 0 {
			nodeIDs := make([]string, 0, len(entry.resolved))
			for nodeID := range entry.resolved {
				nodeIDs = append(nodeIDs, nodeID)
			}
			sort.Strings(nodeIDs)
			rec.ResolvedNodeIDs = nodeIDs
		}
		record.Artifacts = append(record.Artifacts, rec)
	}
	// A quarantined record keeps its id out of this session's live entries;
	// one whose id this session has since taken over is superseded.
	for _, rec := range st.quarantined {
		if _, live := st.entries[rec.Artifact.ID]; live {
			continue
		}
		record.Artifacts = append(record.Artifacts, rec)
	}
	reqIDs := make([]string, 0, len(st.processed))
	for id := range st.processed {
		reqIDs = append(reqIDs, id)
	}
	sort.Strings(reqIDs)
	for _, id := range reqIDs {
		entry := st.processed[id]
		if entry == nil {
			continue
		}
		req := ProcessedRequest{
			RequestID:  id,
			Ack:        entry.ack,
			Seq:        entry.seq,
			Pending:    entry.pending,
			ArtifactID: entry.artifactID,
			NodeID:     entry.nodeID,
			ActionID:   entry.actionID,
		}
		if !entry.recordedAt.IsZero() {
			recordedAt := entry.recordedAt.UTC()
			req.RecordedAt = recordedAt
		}
		record.Processed = append(record.Processed, req)
	}
	if len(st.decidedApprovals) > 0 {
		approvalIDs := make([]string, 0, len(st.decidedApprovals))
		for id := range st.decidedApprovals {
			approvalIDs = append(approvalIDs, id)
		}
		sort.Strings(approvalIDs)
		record.DecidedApprovalIDs = approvalIDs
	}
	if len(st.pending) > 0 {
		pendingIDs := make([]string, 0, len(st.pending))
		for id := range st.pending {
			pendingIDs = append(pendingIDs, id)
		}
		sort.Strings(pendingIDs)
		for _, id := range pendingIDs {
			decision := st.pending[id]
			if decision == nil {
				continue
			}
			record.PendingDecisions = append(record.PendingDecisions, *decision)
		}
	}
	return r.store.SaveSession(ctx, record)
}

// publishLocked advances the event sequence and forwards one event.
func (r *Runtime) publishLocked(ctx context.Context, kind protocol.GenUIEventType, payload any) error {
	r.seq++
	if r.publisher == nil {
		return nil
	}
	if err := r.publisher.Publish(ctx, kind, payload); err != nil {
		return fmt.Errorf("genui: publishing %s: %w", kind, err)
	}
	return nil
}

// publishUpsertedLocked publishes the newest revision of a whole artifact.
func (r *Runtime) publishUpsertedLocked(ctx context.Context, artifact protocol.UIArtifact) error {
	payload := cloneArtifact(artifact)
	if err := payload.Validate(); err != nil {
		return fmt.Errorf("%w: genui.artifact.upserted payload: %w", ErrInvalidArtifact, err)
	}
	return r.publishLocked(ctx, protocol.GenUIEventArtifactUpserted, payload)
}

// closeArtifactLocked removes one artifact from its session and publishes
// genui.artifact.closed. The caller persists the session.
func (r *Runtime) closeArtifactLocked(ctx context.Context, st *sessionState, artifactID, reason string) error {
	payload := protocol.UIArtifactClosed{ArtifactID: artifactID, SessionID: st.sessionID, Reason: reason}
	if err := payload.Validate(); err != nil {
		return fmt.Errorf("%w: genui.artifact.closed payload: %w", ErrInvalidArtifact, err)
	}
	return r.publishLocked(ctx, protocol.GenUIEventArtifactClosed, payload)
}

// sweepSessionLocked retires every ephemeral surface of one session whose TTL
// has elapsed.
func (r *Runtime) sweepSessionLocked(ctx context.Context, st *sessionState, now time.Time) error {
	var expired []string
	for id, entry := range st.entries {
		if entry.expiresAt.IsZero() || now.Before(entry.expiresAt) {
			continue
		}
		expired = append(expired, id)
	}
	if len(expired) == 0 {
		return nil
	}
	sort.Strings(expired)
	prev := r.snapshotEntriesLocked(st)
	for _, id := range expired {
		delete(st.entries, id)
	}
	if err := r.saveSessionLocked(ctx, st); err != nil {
		r.restoreEntriesLocked(st, prev)
		return err
	}
	for _, id := range expired {
		r.rememberClosedLocked(id, st.sessionID)
	}
	var firstErr error
	if err := r.saveIndexLocked(ctx); err != nil {
		firstErr = err
	}
	for _, id := range expired {
		if err := r.closeArtifactLocked(ctx, st, id, "expired"); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// sweepLoadedLocked retires expired ephemeral surfaces in every session this
// process already knows.
func (r *Runtime) sweepLoadedLocked(ctx context.Context, now time.Time) error {
	ids := make([]string, 0, len(r.sessions))
	for id := range r.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var firstErr error
	for _, id := range ids {
		if err := r.sweepSessionLocked(ctx, r.sessions[id], now); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// locateArtifactLocked finds the artifact and the session that owns it. The
// ownership index answers which session holds an artifact id, so the lookup
// opens that one session document - the session that rendered the artifact
// before a daemon restart included - and never reads another session.
func (r *Runtime) locateArtifactLocked(ctx context.Context, artifactID string) (*artifactEntry, *sessionState, error) {
	if err := r.loadIndexLocked(ctx); err != nil {
		return nil, nil, err
	}
	sessionID, ok := r.artifactSession[artifactID]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrArtifactNotFound, artifactID)
	}
	st, err := r.loadSessionLocked(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	if entry, ok := st.entries[artifactID]; ok {
		return entry, st, nil
	}
	// The index still listed the artifact as open while its session no longer
	// holds it: it was retired. Move the id to the closed half so a late
	// duplicate still reaches the session that recorded its outcome.
	r.rememberClosedLocked(artifactID, sessionID)
	return nil, nil, fmt.Errorf("%w: %q", ErrArtifactNotFound, artifactID)
}

// loadIndexLocked loads the persisted ownership index into memory once.
func (r *Runtime) loadIndexLocked(ctx context.Context) error {
	if r.indexLoaded {
		return nil
	}
	index, err := r.store.LoadArtifactIndex(ctx)
	if err != nil {
		return err
	}
	for id, sessionID := range index.Owners {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(sessionID) == "" {
			continue
		}
		if _, ok := r.artifactSession[id]; !ok {
			r.artifactSession[id] = sessionID
		}
	}
	for _, closed := range index.Closed {
		if strings.TrimSpace(closed.ArtifactID) == "" || strings.TrimSpace(closed.SessionID) == "" {
			continue
		}
		if _, ok := r.closedSession[closed.ArtifactID]; ok {
			continue
		}
		r.closedSession[closed.ArtifactID] = closed.SessionID
		r.closedOrder = append(r.closedOrder, closed.ArtifactID)
	}
	repaired, err := r.repairIndexLocked(ctx)
	if err != nil {
		return err
	}
	r.indexLoaded = true
	if !repaired {
		return nil
	}
	// The repaired index is written straight away, so the next boot finds the
	// owners it was missing and no request ever sees the half-repaired state.
	return r.saveIndexLocked(ctx)
}

// repairIndexLocked files every artifact a session document holds under the
// session that holds it, for the artifact ids the ownership index has no owner
// for. That is the crash window between the session rename and the index
// rename: the artifact is durable in its session document while the index still
// knows nothing about it, which would let another session render the same id
// and create a second owner.
//
// The session documents are read for this once, at startup, and never again: a
// lookup still opens only the one session the index names. Sessions are visited
// in sorted order so the repair is deterministic when two documents carry the
// same artifact id, and a document that cannot be read is skipped - it reports
// its own error when that session is actually used.
func (r *Runtime) repairIndexLocked(ctx context.Context) (bool, error) {
	sessionIDs, err := r.store.ListSessions(ctx)
	if err != nil {
		return false, err
	}
	sort.Strings(sessionIDs)
	repaired := false
	for _, sessionID := range sessionIDs {
		if strings.TrimSpace(sessionID) == "" {
			continue
		}
		record, err := r.store.LoadSession(ctx, sessionID)
		if err != nil {
			continue
		}
		for _, rec := range record.Artifacts {
			artifactID := strings.TrimSpace(rec.Artifact.ID)
			if artifactID == "" {
				continue
			}
			if _, ok := r.artifactSession[artifactID]; ok {
				continue
			}
			// A retired id stays retired: the closed half of the index already
			// names the session that recorded its outcome.
			if _, ok := r.closedSession[artifactID]; ok {
				continue
			}
			// Use the rule loadSessionLocked applies: a record that names
			// another session is never filed under this document, or the
			// artifact would be skipped by both sessions and become unreachable.
			if rec.Artifact.SessionID != sessionID {
				continue
			}
			r.artifactSession[artifactID] = sessionID
			repaired = true
		}
	}
	return repaired, nil
}

// saveIndexLocked persists the ownership index. The session document is always
// written first, so the index never names an artifact the store does not hold.
func (r *Runtime) saveIndexLocked(ctx context.Context) error {
	index := ArtifactIndex{Version: recordVersion}
	if len(r.artifactSession) > 0 {
		index.Owners = make(map[string]string, len(r.artifactSession))
		for id, sessionID := range r.artifactSession {
			index.Owners[id] = sessionID
		}
	}
	for _, id := range r.closedOrder {
		sessionID, ok := r.closedSession[id]
		if !ok {
			continue
		}
		index.Closed = append(index.Closed, ClosedArtifact{ArtifactID: id, SessionID: sessionID})
	}
	if err := r.store.SaveArtifactIndex(ctx, index); err != nil {
		return fmt.Errorf("genui: persisting the artifact index: %w", err)
	}
	return nil
}

// rememberOpenLocked records that sessionID owns artifactID and drops the id
// from the closed half of the index.
func (r *Runtime) rememberOpenLocked(artifactID, sessionID string) {
	if strings.TrimSpace(artifactID) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	r.artifactSession[artifactID] = sessionID
	if _, ok := r.closedSession[artifactID]; !ok {
		return
	}
	delete(r.closedSession, artifactID)
	for i, id := range r.closedOrder {
		if id == artifactID {
			r.closedOrder = append(r.closedOrder[:i], r.closedOrder[i+1:]...)
			break
		}
	}
}

// rememberClosedLocked moves one artifact id into the closed half of the
// ownership index and keeps that half bounded by dropping the least recently
// closed id first.
func (r *Runtime) rememberClosedLocked(artifactID, sessionID string) {
	delete(r.artifactSession, artifactID)
	if strings.TrimSpace(artifactID) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	if _, ok := r.closedSession[artifactID]; !ok {
		r.closedOrder = append(r.closedOrder, artifactID)
	}
	r.closedSession[artifactID] = sessionID
	if r.maxClosedIndex <= 0 {
		return
	}
	for len(r.closedOrder) > r.maxClosedIndex {
		oldest := r.closedOrder[0]
		r.closedOrder = r.closedOrder[1:]
		delete(r.closedSession, oldest)
	}
}

// Render creates an artifact or replaces a whole one. The runtime owns
// revision and timestamps: a new artifact starts at revision 1 and an existing
// one is bumped by one, so a client never sees a revision go backwards.
//
// Render is the validating entry point: the artifact must pass
// protocol.UIArtifact.Validate, every action id its tree exposes must be listed
// in ResolvedActions, and an approval node may only carry a status that is
// already stored or pending (an agent can never approve on a human's behalf).
// Ephemeral surfaces require a positive ttlSeconds.
func (r *Runtime) Render(ctx context.Context, artifact protocol.UIArtifact) (protocol.UIArtifact, error) {
	if strings.TrimSpace(artifact.ID) == "" {
		return protocol.UIArtifact{}, fmt.Errorf("%w: id is required", ErrInvalidArtifact)
	}
	if strings.TrimSpace(artifact.SessionID) == "" {
		return protocol.UIArtifact{}, fmt.Errorf("%w: sessionId is required", ErrInvalidArtifact)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The ownership index is consulted before a new artifact id is accepted, so
	// an id the index files under another session - including one the startup
	// repair recovered from a session document - can never gain a second owner.
	if err := r.loadIndexLocked(ctx); err != nil {
		return protocol.UIArtifact{}, err
	}
	now := r.nowTime()
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return protocol.UIArtifact{}, err
	}
	st, err := r.loadSessionLocked(ctx, artifact.SessionID)
	if err != nil {
		return protocol.UIArtifact{}, err
	}
	var existing *artifactEntry
	if owner, ok := r.artifactSession[artifact.ID]; ok {
		// generic on purpose: the caller learns that the id is taken, never
		// which other session holds it.
		if owner != artifact.SessionID {
			return protocol.UIArtifact{}, fmt.Errorf("%w: artifact %q is already open in another session", ErrArtifactConflict, artifact.ID)
		}
		existing = st.entries[artifact.ID]
	}
	next := cloneArtifact(artifact)
	next.SessionID = st.sessionID
	if existing != nil {
		next.Revision = existing.artifact.Revision + 1
		next.CreatedAt = existing.artifact.CreatedAt
	} else {
		if next.SurfaceKind != protocol.UISurfaceEphemeralSurface {
			if err := r.checkSessionArtifactLimitLocked(st); err != nil {
				return protocol.UIArtifact{}, err
			}
		}
		next.Revision = 1
		next.CreatedAt = now
	}
	next.UpdatedAt = now
	if next.UpdatedAt.Before(next.CreatedAt) {
		next.UpdatedAt = next.CreatedAt
	}
	if next.SurfaceKind == protocol.UISurfaceEphemeralSurface {
		if next.TTLSeconds <= 0 {
			return protocol.UIArtifact{}, ErrTTLRequired
		}
		// Refused rather than clamped: the caller learns that the requested
		// lifetime was not granted instead of silently getting a shorter one.
		if ttl := time.Duration(next.TTLSeconds) * time.Second; ttl > MaxEphemeralTTL {
			return protocol.UIArtifact{}, fmt.Errorf("%w: ttlSeconds %d is longer than the %s limit",
				ErrTTLTooLong, next.TTLSeconds, MaxEphemeralTTL)
		}
	}
	if err := next.Validate(); err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %w", ErrInvalidArtifact, err)
	}
	if err := validateActionBindings(next); err != nil {
		return protocol.UIArtifact{}, err
	}
	var prevTree *protocol.DeclarativeUINode
	if existing != nil {
		prev := existing.artifact.Tree.Clone()
		prevTree = &prev
	}
	if err := validateApprovalStatuses(next.Tree, prevTree, st.decidedApprovals); err != nil {
		return protocol.UIArtifact{}, err
	}

	entry := &artifactEntry{artifact: next, useSeq: r.nextUseSeqLocked(), resolved: make(map[string]bool)}
	if existing != nil {
		entry.resolved, entry.resolvedOrder = inheritResolved(existing.resolved, existing.resolvedOrder)
	}
	if next.SurfaceKind == protocol.UISurfaceEphemeralSurface && next.TTLSeconds > 0 {
		entry.expiresAt = next.UpdatedAt.Add(time.Duration(next.TTLSeconds) * time.Second)
	}

	prevEntries := r.snapshotEntriesLocked(st)
	st.entries[next.ID] = entry
	r.rememberOpenLocked(next.ID, st.sessionID)
	evicted := r.evictEphemeralLocked(st)
	if err := r.saveSessionLocked(ctx, st); err != nil {
		r.restoreEntriesLocked(st, prevEntries)
		return protocol.UIArtifact{}, err
	}
	for _, id := range evicted {
		r.rememberClosedLocked(id, st.sessionID)
	}
	if err := r.saveIndexLocked(ctx); err != nil {
		return cloneArtifact(next), err
	}
	if err := r.publishUpsertedLocked(ctx, next); err != nil {
		return cloneArtifact(next), err
	}
	var firstErr error
	for _, id := range evicted {
		if err := r.closeArtifactLocked(ctx, st, id, "evicted"); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return cloneArtifact(next), firstErr
}

// checkSessionArtifactLimitLocked refuses a new artifact id once the session
// already holds MaxSessionArtifacts non-ephemeral artifacts. Ephemeral surfaces
// are bounded by their own cap and TTL, so they are not counted here.
func (r *Runtime) checkSessionArtifactLimitLocked(st *sessionState) error {
	if r.maxSessionArtifacts <= 0 {
		return nil
	}
	count := 0
	for _, entry := range st.entries {
		if entry.artifact.SurfaceKind == protocol.UISurfaceEphemeralSurface {
			continue
		}
		count++
	}
	if count >= r.maxSessionArtifacts {
		return fmt.Errorf("%w: session %q already holds %d non-ephemeral artifacts",
			ErrSessionArtifactLimit, st.sessionID, count)
	}
	return nil
}

// inheritResolved hands the single-use form decisions of an artifact to its
// replacement version. A decision is kept whether or not the new tree still
// carries the form: dropping it when the agent re-renders the artifact without
// the form would make the form submittable a second time as soon as it comes
// back, and a client resending the old form identity under a new requestId
// would route the submission again instead of being answered already_resolved.
//
// A form identity is its node id plus the optional formId prop, so a tree that
// gives the form a new formId is a fresh, submittable form: its key is not in
// the set. A new node id is a new form for the same reason.
//
// Approvals are not tracked here at all: a decision is recorded by approvalId
// in the session's decided set, so an approval that comes back under the same
// node id with a new approvalId is a new approval, while the old approvalId can
// never be reopened.
//
// The set only ever grows, so it is bounded: trimResolvedFormKeys drops the
// oldest decision once MaxResolvedFormKeys are recorded.
func inheritResolved(prev map[string]bool, order []string) (map[string]bool, []string) {
	out := make(map[string]bool, len(prev))
	if len(prev) == 0 {
		return out, nil
	}
	next := make([]string, 0, len(prev))
	for _, key := range order {
		if !prev[key] || out[key] {
			continue
		}
		out[key] = true
		next = append(next, key)
	}
	// A record written before the order was kept still carries its decisions:
	// the remaining keys join in a deterministic order.
	rest := make([]string, 0, len(prev)-len(next))
	for key := range prev {
		if !out[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		out[key] = true
		next = append(next, key)
	}
	return trimResolvedFormKeys(out, next)
}

// trimResolvedFormKeys bounds the recorded single-use form decisions by
// dropping the oldest key first. It never aliases the caller's slice.
func trimResolvedFormKeys(keys map[string]bool, order []string) (map[string]bool, []string) {
	for len(order) > MaxResolvedFormKeys {
		delete(keys, order[0])
		order = order[1:]
	}
	return keys, append([]string(nil), order...)
}

// evictEphemeralLocked enforces the per-session ephemeral surface cap by
// dropping the least recently used surfaces. It mutates only memory and returns
// the evicted ids in eviction order; the caller persists and publishes.
func (r *Runtime) evictEphemeralLocked(st *sessionState) []string {
	if r.maxEphemeral <= 0 {
		return nil
	}
	type candidate struct {
		id     string
		useSeq int64
	}
	var ephemerals []candidate
	for id, entry := range st.entries {
		if entry.artifact.SurfaceKind != protocol.UISurfaceEphemeralSurface {
			continue
		}
		ephemerals = append(ephemerals, candidate{id: id, useSeq: entry.useSeq})
	}
	if len(ephemerals) <= r.maxEphemeral {
		return nil
	}
	sort.Slice(ephemerals, func(i, j int) bool {
		if ephemerals[i].useSeq != ephemerals[j].useSeq {
			return ephemerals[i].useSeq < ephemerals[j].useSeq
		}
		return ephemerals[i].id < ephemerals[j].id
	})
	evicted := make([]string, 0, len(ephemerals)-r.maxEphemeral)
	for _, c := range ephemerals[:len(ephemerals)-r.maxEphemeral] {
		delete(st.entries, c.id)
		delete(r.artifactSession, c.id)
		evicted = append(evicted, c.id)
	}
	return evicted
}

// PatchRequest asks the runtime to apply one atomic UIPatch to an artifact
// computed against BaseRevision. SessionID is optional; when set it must match
// the session that owns the artifact.
type PatchRequest struct {
	ArtifactID   string
	SessionID    string
	BaseRevision int
	Patch        protocol.UIPatch
}

// Patch applies one atomic patch. A baseRevision that is not the stored
// revision is an explicit ErrRevisionConflict and leaves the artifact
// untouched, as does any invalid resulting tree. The stored revision becomes
// baseRevision+1.
func (r *Runtime) Patch(ctx context.Context, req PatchRequest) (protocol.UIArtifact, error) {
	if strings.TrimSpace(req.ArtifactID) == "" {
		return protocol.UIArtifact{}, fmt.Errorf("%w: artifactId is required", ErrInvalidArtifact)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowTime()
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return protocol.UIArtifact{}, err
	}
	entry, st, err := r.locateArtifactLocked(ctx, req.ArtifactID)
	if err != nil {
		return protocol.UIArtifact{}, err
	}
	if req.SessionID != "" && req.SessionID != st.sessionID {
		return protocol.UIArtifact{}, fmt.Errorf("%w: artifact %q is not open in the requested session", ErrSessionMismatch, req.ArtifactID)
	}
	current := entry.artifact
	if req.BaseRevision != current.Revision {
		return protocol.UIArtifact{}, fmt.Errorf("%w: baseRevision %d does not match the current revision %d of %q",
			ErrRevisionConflict, req.BaseRevision, current.Revision, current.ID)
	}
	nextTree, err := protocol.ApplyUIPatch(current.Tree, req.Patch)
	if err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %w", ErrInvalidPatch, err)
	}
	next := cloneArtifact(current)
	next.Tree = nextTree
	next.Revision = current.Revision + 1
	next.UpdatedAt = now
	if next.UpdatedAt.Before(next.CreatedAt) {
		next.UpdatedAt = next.CreatedAt
	}
	if err := next.Validate(); err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %w", ErrInvalidArtifact, err)
	}
	if err := validateActionBindings(next); err != nil {
		return protocol.UIArtifact{}, err
	}
	prevTree := current.Tree.Clone()
	if err := validateApprovalStatuses(next.Tree, &prevTree, st.decidedApprovals); err != nil {
		return protocol.UIArtifact{}, err
	}
	payload := protocol.UIArtifactPatched{
		ArtifactID:   next.ID,
		SessionID:    next.SessionID,
		BaseRevision: current.Revision,
		Revision:     next.Revision,
		Patch:        clonePatch(req.Patch),
	}
	if err := payload.Validate(); err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: genui.artifact.patched payload: %w", ErrInvalidArtifact, err)
	}
	newEntry := &artifactEntry{artifact: next, useSeq: r.nextUseSeqLocked()}
	newEntry.resolved, newEntry.resolvedOrder = inheritResolved(entry.resolved, entry.resolvedOrder)
	if next.SurfaceKind == protocol.UISurfaceEphemeralSurface && next.TTLSeconds > 0 {
		newEntry.expiresAt = next.UpdatedAt.Add(time.Duration(next.TTLSeconds) * time.Second)
	}
	prevEntries := r.snapshotEntriesLocked(st)
	st.entries[next.ID] = newEntry
	if err := r.saveSessionLocked(ctx, st); err != nil {
		r.restoreEntriesLocked(st, prevEntries)
		return protocol.UIArtifact{}, err
	}
	if err := r.publishLocked(ctx, protocol.GenUIEventArtifactPatched, payload); err != nil {
		return cloneArtifact(next), err
	}
	return cloneArtifact(next), nil
}

// CloseRequest asks the runtime to retire one artifact. SessionID is optional;
// when set it must match the session that owns the artifact. Reason is free
// text carried by the genui.artifact.closed event.
type CloseRequest struct {
	ArtifactID string
	SessionID  string
	Reason     string
}

// Close retires an artifact and reports whether one was closed. Closing an
// artifact that is already gone is not an error and reports false.
func (r *Runtime) Close(ctx context.Context, req CloseRequest) (bool, error) {
	if strings.TrimSpace(req.ArtifactID) == "" {
		return false, fmt.Errorf("%w: artifactId is required", ErrInvalidArtifact)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowTime()
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return false, err
	}
	entry, st, err := r.locateArtifactLocked(ctx, req.ArtifactID)
	if err != nil {
		if errors.Is(err, ErrArtifactNotFound) {
			return false, nil
		}
		return false, err
	}
	_ = entry
	if req.SessionID != "" && req.SessionID != st.sessionID {
		return false, fmt.Errorf("%w: artifact %q is not open in the requested session", ErrSessionMismatch, req.ArtifactID)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "closed"
	}
	payload := protocol.UIArtifactClosed{ArtifactID: req.ArtifactID, SessionID: st.sessionID, Reason: reason}
	if err := payload.Validate(); err != nil {
		return false, fmt.Errorf("%w: genui.artifact.closed payload: %w", ErrInvalidArtifact, err)
	}
	prevEntries := r.snapshotEntriesLocked(st)
	delete(st.entries, req.ArtifactID)
	if err := r.saveSessionLocked(ctx, st); err != nil {
		r.restoreEntriesLocked(st, prevEntries)
		return false, err
	}
	// The id moves to the closed half of the index rather than disappearing,
	// so a late duplicate of an already handled action still replays the
	// outcome its session recorded.
	r.rememberClosedLocked(req.ArtifactID, st.sessionID)
	if err := r.saveIndexLocked(ctx); err != nil {
		return true, err
	}
	if err := r.publishLocked(ctx, protocol.GenUIEventArtifactClosed, payload); err != nil {
		return true, err
	}
	return true, nil
}

// Artifact returns one stored artifact without touching its LRU stamp.
func (r *Runtime) Artifact(ctx context.Context, artifactID string) (protocol.UIArtifact, bool, error) {
	if strings.TrimSpace(artifactID) == "" {
		return protocol.UIArtifact{}, false, fmt.Errorf("%w: artifactId is required", ErrInvalidArtifact)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowTime()
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return protocol.UIArtifact{}, false, err
	}
	entry, _, err := r.locateArtifactLocked(ctx, artifactID)
	if err != nil {
		if errors.Is(err, ErrArtifactNotFound) {
			return protocol.UIArtifact{}, false, nil
		}
		return protocol.UIArtifact{}, false, err
	}
	return cloneArtifact(entry.artifact), true, nil
}

// Snapshot returns every live artifact that matches the filters, sorted by
// session id and artifact id. An empty projectID or sessionID matches every
// value. Expired ephemeral surfaces are swept first, so a snapshot never
// returns an artifact it just retired.
func (r *Runtime) Snapshot(ctx context.Context, projectID, sessionID string) (protocol.GenUISnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowTime()
	snapshot := protocol.GenUISnapshot{BootID: r.bootID}
	var sessionIDs []string
	if sessionID != "" {
		sessionIDs = []string{sessionID}
	} else {
		ids, err := r.store.ListSessions(ctx)
		if err != nil {
			return protocol.GenUISnapshot{}, err
		}
		sessionIDs = ids
	}
	for _, id := range sessionIDs {
		if _, err := r.loadSessionLocked(ctx, id); err != nil {
			return protocol.GenUISnapshot{}, err
		}
	}
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return protocol.GenUISnapshot{}, err
	}
	seen := make(map[string]bool)
	for _, id := range sessionIDs {
		st := r.sessions[id]
		if st == nil {
			continue
		}
		artifactIDs := make([]string, 0, len(st.entries))
		for artifactID := range st.entries {
			artifactIDs = append(artifactIDs, artifactID)
		}
		sort.Strings(artifactIDs)
		for _, artifactID := range artifactIDs {
			artifact := st.entries[artifactID].artifact
			if projectID != "" && artifact.ProjectID != projectID {
				continue
			}
			if sessionID != "" && artifact.SessionID != sessionID {
				continue
			}
			if seen[artifact.ID] {
				continue
			}
			seen[artifact.ID] = true
			snapshot.Artifacts = append(snapshot.Artifacts, cloneArtifact(artifact))
		}
	}
	sort.Slice(snapshot.Artifacts, func(i, j int) bool {
		if snapshot.Artifacts[i].SessionID != snapshot.Artifacts[j].SessionID {
			return snapshot.Artifacts[i].SessionID < snapshot.Artifacts[j].SessionID
		}
		return snapshot.Artifacts[i].ID < snapshot.Artifacts[j].ID
	})
	snapshot.LastSeq = r.seq
	if err := snapshot.Validate(); err != nil {
		return protocol.GenUISnapshot{}, fmt.Errorf("%w: genui snapshot: %w", ErrInvalidArtifact, err)
	}
	return snapshot, nil
}
