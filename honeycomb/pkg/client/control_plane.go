package client

import (
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods of the config control plane: the one place a client
// reads the schema of the daemon config, patches it and rolls it back.
//
// The group extends the control plane without changing any earlier method, so a
// daemon that predates one answers method-not-found. Every patch carries the
// revision it was built against and every change event carries the origin of
// the change, so two windows, the CLI and a lead agent editing the same setting
// never overwrite each other silently.
//
// Wire shape of the four methods, frozen here so the daemon, the CLI and the
// desktop studio agree on it:
//
//   - config.schema takes no parameter and answers a ConfigSchemaView: the
//     reflected protocol.ConfigSchema, the revision a patch has to name and the
//     caller scope the answer was built for.
//   - config.patch takes a protocol.ConfigPatch and answers a
//     protocol.ConfigPatchResult. A patch without expectedRevision is refused
//     before anything is written.
//   - config.rollback takes a protocol.ConfigRollback and answers a
//     protocol.ConfigRollbackResult: the config keeps a new revision whose
//     values are those of the target one.
//   - config.changed is the event the daemon publishes for every change. Its
//     payload is a protocol.ConfigChangedEvent and it always carries the origin
//     and the revision.
const (
	// MethodConfigSchema returns the config schema of the daemon together with
	// the revision a patch has to name.
	MethodConfigSchema = "config.schema"
	// MethodConfigPatch applies a patch built against a known revision.
	MethodConfigPatch = "config.patch"
	// MethodConfigRollback restores the values of an earlier revision.
	MethodConfigRollback = "config.rollback"
)

// Event the daemon publishes whenever the config changes.
const (
	// EventConfigChanged reports that the config changed, who changed it and
	// which revision came out of it.
	EventConfigChanged = "config.changed"
)

// ConfigReadOnlyMethods lists the config methods a paired device may call. A
// phone reads the schema to render the settings it is allowed to show; it never
// writes the config of the computer it paired with.
func ConfigReadOnlyMethods() []string {
	return []string{MethodConfigSchema}
}

// ConfigPrivilegedMethods lists the config methods that stay on the trusted
// local transport. Patching and rolling back rewrite the configuration of this
// computer and are decisions of the person at it, so a paired device must never
// reach one.
func ConfigPrivilegedMethods() []string {
	return []string{MethodConfigPatch, MethodConfigRollback}
}

// ConfigSchemaView is the answer of config.schema: the reflected config schema,
// the revision a patch has to name and the caller scope the answer was built
// for.
type ConfigSchemaView struct {
	// Schema is the config schema reflected from the settings struct of the
	// daemon.
	Schema protocol.ConfigSchema `json:"schema"`
	// Revision is the config revision a config.patch has to name in
	// expectedRevision. It is zero when the daemon has not written a config yet.
	Revision int64 `json:"revision"`
	// CallerScope is the scope the daemon resolved for the connection that
	// asked, so a screen can grey out the fields this caller may not write.
	CallerScope protocol.CallerScope `json:"callerScope"`
}

// Field returns the schema field at one dot separated path.
func (v ConfigSchemaView) Field(path string) (protocol.ConfigField, bool) {
	return v.Schema.Field(path)
}

// WritableByCaller reports whether the caller the view was built for may patch
// the field. A read only field and a field whose write scopes exclude the caller
// both answer false, so a screen disables exactly the fields the daemon would
// refuse.
func (v ConfigSchemaView) WritableByCaller(path string) bool {
	field, ok := v.Schema.Field(path)
	if !ok {
		return false
	}
	if field.ReadOnly {
		return false
	}
	return field.WritableBy(v.CallerScope)
}

// Control-plane methods of the storage governor: the unified disk budget of the
// daemon, what each class of data holds and the collection of garbage.
//
// Wire shape of the two methods, frozen here so the daemon, the CLI and the
// desktop studio agree on it:
//
//   - storage.status takes no parameter and answers a protocol.StorageStatus:
//     the usage of every class, the per-class quotas, the hard protection
//     whitelist and how full the disk is.
//   - storage.gc takes a protocol.StorageGCRequest and answers a
//     protocol.StorageGCResult. A request with dryRun set reports the candidates
//     and deletes nothing, and reclaimedBytes is zero because nothing was
//     deleted.
//
// A collection never deletes a path the hard protection whitelist holds: an
// active worktree, a worktree with commits no remote has, an environment file,
// a credential or the state of a running session. The governor reports those as
// skipped instead.
const (
	// MethodStorageStatus returns the unified disk budget of the daemon.
	MethodStorageStatus = "storage.status"
	// MethodStorageGC collects garbage, or reports what it would collect for a
	// dry run.
	MethodStorageGC = "storage.gc"
)

// StorageReadOnlyMethods lists the storage methods a paired device may call. A
// phone may show how full the computer is; it may not free space on it.
func StorageReadOnlyMethods() []string {
	return []string{MethodStorageStatus}
}

// StoragePrivilegedMethods lists the storage methods that stay on the trusted
// local transport. A collection deletes files on this computer, so a paired
// device must never reach one.
func StoragePrivilegedMethods() []string {
	return []string{MethodStorageGC}
}

// Control-plane methods of the dispatch reports: the one line progress
// checkpoint a running dispatch posts and the structured completion report it
// posts when it stops.
//
// Wire shape of the two methods, frozen here so the daemon, the CLI and the
// desktop studio agree on it:
//
//   - dispatch.progress takes a protocol.ProgressCheckpoint with an empty id and
//     an empty timestamp and answers the checkpoint as the daemon stored it,
//     with the identifier and the timestamp filled. One call posts one line;
//     the run does not have to end a turn for it.
//   - dispatch.complete takes a protocol.CompletionReport and answers the report
//     as the daemon stored it.
//
// Both methods stay on the trusted local transport: the caller is a run on this
// computer, and a paired device reads the checkpoints and the completion report
// through the events below instead of writing them.
const (
	// MethodDispatchProgress appends one progress checkpoint to a dispatch.
	MethodDispatchProgress = "dispatch.progress"
	// MethodDispatchComplete stores the structured completion report of a
	// dispatch.
	MethodDispatchComplete = "dispatch.complete"
)

// Events the daemon publishes for the reviews and the plan view, so a screen
// joins a run to its dispatch instead of polling it.
const (
	// EventDispatchCheckpoint reports a new progress checkpoint of a dispatch.
	// Its payload is a protocol.ProgressCheckpoint.
	EventDispatchCheckpoint = "dispatch.checkpoint"
	// EventDispatchCompleted reports the completion report of a dispatch. Its
	// payload is a protocol.CompletionReport.
	EventDispatchCompleted = "dispatch.completed"
)

// DispatchReportPrivilegedMethods lists the dispatch report methods that stay
// on the trusted local transport. A run posts its own progress and its own
// completion report, so neither a paired device nor a remote caller may write
// one.
func DispatchReportPrivilegedMethods() []string {
	return []string{MethodDispatchProgress, MethodDispatchComplete}
}

// ProgressCheckpointRequest is the payload of dispatch.progress before the
// daemon fills the identity of the checkpoint: a caller sends the content of
// the line and the daemon stamps the identifier and the time. It renders to the
// same one line a stored checkpoint does.
type ProgressCheckpointRequest struct {
	// DispatchID is the dispatch the checkpoint reports on.
	DispatchID string `json:"dispatchId"`
	// WorkID is the work item of the dispatch, when the caller knows it.
	WorkID string `json:"workId,omitempty"`
	// Sequence orders the checkpoints of one dispatch.
	Sequence int64 `json:"sequence"`
	// Phase is the orchestration phase the run is in.
	Phase protocol.OrchestrationPhase `json:"phase"`
	// Percent is how far the run believes it is, from 0 to 100.
	Percent float64 `json:"percent"`
	// Activity is the one line about what the run is doing right now.
	Activity string `json:"activity"`
}

// Checkpoint fills the identity of the checkpoint from the request, so the line
// a caller renders before sending matches the one the daemon stores.
func (r ProgressCheckpointRequest) Checkpoint(id string, at time.Time) protocol.ProgressCheckpoint {
	return protocol.ProgressCheckpoint{
		ID:         strings.TrimSpace(id),
		DispatchID: strings.TrimSpace(r.DispatchID),
		WorkID:     strings.TrimSpace(r.WorkID),
		Sequence:   r.Sequence,
		Phase:      r.Phase,
		Percent:    r.Percent,
		Activity:   strings.TrimSpace(r.Activity),
		At:         at,
	}
}
