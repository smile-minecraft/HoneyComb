package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DefaultEventLogRetention is how long the append-only event log is kept
// before a maintenance pass trims it. A month of events covers every review,
// verification and dispatch that is still being argued about, and drops the
// rest of a log that otherwise grows for the life of the database.
const DefaultEventLogRetention = 30 * 24 * time.Hour

const (
	// defaultPruneBatch is how many event_log rows one DELETE removes, so a
	// large trim never holds the single writer for long.
	defaultPruneBatch = 500

	// defaultVacuumPages bounds the pages one incremental vacuum returns to the
	// file system. Reclaiming everything at once blocks the single writer for
	// as long as a full VACUUM; a bounded pass keeps the pause short.
	defaultVacuumPages = 1024

	// defaultFreeSpaceFactor is how much free space the one-off rebuild needs,
	// as a multiple of the database size: VACUUM writes a complete second copy
	// of the database before it replaces the original.
	defaultFreeSpaceFactor = 2

	// autoVacuumIncremental is the PRAGMA auto_vacuum mode that lets
	// incremental_vacuum hand freed pages back to the file system.
	autoVacuumIncremental = 2
)

// WalCheckpoint is the result of one PRAGMA wal_checkpoint.
type WalCheckpoint struct {
	// Busy reports that another connection held the write lock, so the
	// checkpoint could not finish. Nothing is wrong when this is true: the
	// next pass finishes the work.
	Busy bool `json:"busy"`
	// Log is the number of pages in the write-ahead log.
	Log int64 `json:"log"`
	// Checkpointed is the number of pages moved into the database file.
	Checkpointed int64 `json:"checkpointed"`
}

// MaintenanceOptions configures one maintenance pass. The zero value trims
// nothing worth trimming: the event log keeps DefaultEventLogRetention and a
// negative EventRetention skips trimming altogether.
type MaintenanceOptions struct {
	// EventRetention is how long event_log rows are kept. Zero uses
	// DefaultEventLogRetention; a negative value trims nothing.
	EventRetention time.Duration
	// Now overrides the clock, so a test can age rows without waiting.
	Now func() time.Time
	// PruneBatch bounds the rows one DELETE removes.
	PruneBatch int
	// VacuumPages bounds the pages the incremental vacuum reclaims.
	VacuumPages int
	// Evidence compacts the evidence rows whose output is large enough to be
	// worth compressing. A zero Threshold leaves evidence untouched.
	Evidence EvidenceOptions
}

// MaintenanceReport is what one maintenance pass did.
type MaintenanceReport struct {
	// Retention is the retention the pass applied, zero when it trimmed
	// nothing.
	Retention time.Duration `json:"retention"`
	// EventCutoff is the timestamp event_log rows older than it were trimmed
	// at, zero when the pass trimmed nothing.
	EventCutoff time.Time `json:"event_cutoff"`
	// EventsPruned is the number of event_log rows removed.
	EventsPruned int64 `json:"events_pruned"`
	// Checkpoint is the write-ahead log checkpoint the pass ran.
	Checkpoint WalCheckpoint `json:"checkpoint"`
	// VacuumPages is the number of pages the incremental vacuum reclaimed.
	VacuumPages int64 `json:"vacuum_pages"`
	// Evidence is what the evidence compaction did.
	Evidence EvidenceReport `json:"evidence"`
	// DurationMS is how long the pass took.
	DurationMS int64 `json:"duration_ms"`
}

// PruneEventLog deletes the event_log rows created before the cutoff and
// returns how many it removed. Rows are removed in bounded batches so the
// single writer connection is never held for long, and the sequence numbers of
// the surviving rows are left alone: a subscriber that replays from a sequence
// number keeps seeing every event it had not read yet.
func (s *Store) PruneEventLog(ctx context.Context, before time.Time, batch int) (int64, error) {
	if err := s.checkOpen(); err != nil {
		return 0, err
	}
	if before.IsZero() {
		return 0, fmt.Errorf("%w: event log cutoff is required", ErrInvalidArgument)
	}
	if batch <= 0 {
		batch = defaultPruneBatch
	}
	cutoff := formatTime(before)

	// The write mutex is the same one WithTx holds, so a prune never runs
	// inside, or against, an open write transaction. Callers must not prune
	// from inside a WithTx callback.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		res, err := s.writeDB.ExecContext(ctx, `
			DELETE FROM event_log
			WHERE seq IN (
				SELECT seq FROM event_log WHERE created_at < ? ORDER BY seq LIMIT ?
			)
		`, cutoff, batch)
		if err != nil {
			return total, fmt.Errorf("store: prune event log: %w", err)
		}
		removed, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("store: prune event log: %w", err)
		}
		total += removed
		if removed < int64(batch) {
			return total, nil
		}
	}
}

// CheckpointWAL runs PRAGMA wal_checkpoint(PASSIVE) on the write connection.
// PASSIVE never blocks a reader or a writer: it copies the pages it can and
// leaves the rest for the next pass, which is what daily running wants. The
// blocking modes belong to shutdown, not to background maintenance.
func (s *Store) CheckpointWAL(ctx context.Context) (WalCheckpoint, error) {
	if err := s.checkOpen(); err != nil {
		return WalCheckpoint{}, err
	}

	var (
		checkpoint WalCheckpoint
		busy       int64
	)
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`).
		Scan(&busy, &checkpoint.Log, &checkpoint.Checkpointed); err != nil {
		return WalCheckpoint{}, fmt.Errorf("store: checkpoint write-ahead log: %w", err)
	}
	checkpoint.Busy = busy != 0
	return checkpoint, nil
}

// IncrementalVacuum hands up to pages freed pages back to the file system and
// reports how many it reclaimed. SQLite only moves free pages when the database
// runs with auto_vacuum=INCREMENTAL; on any other database the call is a no-op
// that reclaims nothing, and EnsureIncrementalAutoVacuum is what switches the
// database over once.
func (s *Store) IncrementalVacuum(ctx context.Context, pages int) (int64, error) {
	if err := s.checkOpen(); err != nil {
		return 0, err
	}
	if pages <= 0 {
		pages = defaultVacuumPages
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	return s.incrementalVacuumLocked(ctx, pages)
}

// incrementalVacuumLocked reclaims free pages; the caller holds the write
// mutex.
func (s *Store) incrementalVacuumLocked(ctx context.Context, pages int) (int64, error) {
	before, err := s.freelistCount(ctx)
	if err != nil {
		return 0, err
	}
	if before == 0 {
		return 0, nil
	}
	if _, err := s.writeDB.ExecContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages)); err != nil {
		return 0, fmt.Errorf("store: incremental vacuum: %w", err)
	}
	after, err := s.freelistCount(ctx)
	if err != nil {
		return 0, err
	}
	if after >= before {
		return 0, nil
	}
	return before - after, nil
}

// freelistCount reports how many pages of the database file are free.
func (s *Store) freelistCount(ctx context.Context) (int64, error) {
	var pages int64
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&pages); err != nil {
		return 0, fmt.Errorf("store: read freelist_count: %w", err)
	}
	return pages, nil
}

// AutoVacuumMode reports the PRAGMA auto_vacuum mode the database runs with.
// Zero is none, one is full and two is incremental.
func (s *Store) AutoVacuumMode(ctx context.Context) (int, error) {
	var mode int
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return 0, fmt.Errorf("store: read auto_vacuum: %w", err)
	}
	return mode, nil
}

// AutoVacuumOptions configures the one-off rebuild that switches a database to
// incremental auto-vacuum.
type AutoVacuumOptions struct {
	// FreeSpaceFactor is the multiple of the database size that must be free
	// before the rebuild runs. Zero uses defaultFreeSpaceFactor.
	FreeSpaceFactor int
	// DiskFree overrides the free-space probe, so a test can decide how much
	// room the database has without filling a disk.
	DiskFree func(path string) (uint64, error)
	// Now overrides the clock.
	Now func() time.Time
}

// AutoVacuumReport is what the rebuild decided and did.
type AutoVacuumReport struct {
	// Changed reports that the rebuild ran and the mode is now incremental.
	Changed bool `json:"changed"`
	// ModeBefore and ModeAfter are the PRAGMA auto_vacuum modes around it.
	ModeBefore int `json:"mode_before"`
	ModeAfter  int `json:"mode_after"`
	// DatabaseBytes is the size of the database the check was made against.
	DatabaseBytes int64 `json:"database_bytes"`
	// FreeBytes is the free space the probe reported, zero when the probe
	// could not answer.
	FreeBytes uint64 `json:"free_bytes"`
	// RequiredBytes is FreeSpaceFactor times DatabaseBytes.
	RequiredBytes uint64 `json:"required_bytes"`
	// Skipped explains why the rebuild did not run, empty when it ran or when
	// the database was already incremental.
	Skipped string `json:"skipped"`
}

// EnsureIncrementalAutoVacuum switches the database to auto_vacuum=INCREMENTAL
// once. Changing the mode rewrites the whole database, so it only runs when the
// file system can hold a complete second copy: the probe has to report at
// least FreeSpaceFactor times the database size, and without that much room the
// call reports what it found and leaves the database alone instead of risking a
// full disk in the middle of a rebuild. A database that already runs
// incrementally costs one pragma read and changes nothing.
func (s *Store) EnsureIncrementalAutoVacuum(ctx context.Context, opts AutoVacuumOptions) (AutoVacuumReport, error) {
	if err := s.checkOpen(); err != nil {
		return AutoVacuumReport{}, err
	}
	if opts.FreeSpaceFactor <= 0 {
		opts.FreeSpaceFactor = defaultFreeSpaceFactor
	}
	probe := opts.DiskFree
	if probe == nil {
		probe = diskFreeBytes
	}

	mode, err := s.AutoVacuumMode(ctx)
	if err != nil {
		return AutoVacuumReport{}, err
	}
	report := AutoVacuumReport{ModeBefore: mode, ModeAfter: mode}
	if mode == autoVacuumIncremental {
		return report, nil
	}

	size, err := s.DatabaseBytes()
	if err != nil {
		return report, err
	}
	report.DatabaseBytes = size
	report.RequiredBytes = uint64(size) * uint64(opts.FreeSpaceFactor)

	free, err := probe(filepath.Dir(s.path))
	if err != nil {
		// Without an answer there is no proof the rebuild fits, so the
		// database keeps running the way it is.
		report.Skipped = fmt.Sprintf("free disk space unavailable: %v", err)
		return report, nil
	}
	report.FreeBytes = free
	if free < report.RequiredBytes {
		report.Skipped = fmt.Sprintf("only %d bytes free, %d required", free, report.RequiredBytes)
		return report, nil
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// PRAGMA auto_vacuum and the VACUUM that applies it have to run on one
	// connection, and outside a transaction.
	conn, err := s.writeDB.Conn(ctx)
	if err != nil {
		return report, fmt.Errorf("store: acquire write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA auto_vacuum = %d", autoVacuumIncremental)); err != nil {
		return report, fmt.Errorf("store: set auto_vacuum: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return report, fmt.Errorf("store: vacuum database: %w", err)
	}
	var after int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&after); err != nil {
		return report, fmt.Errorf("store: read auto_vacuum: %w", err)
	}
	report.ModeAfter = after
	if after != autoVacuumIncremental {
		return report, fmt.Errorf("store: auto_vacuum is %d after the rebuild, want %d", after, autoVacuumIncremental)
	}
	report.Changed = true
	return report, nil
}

// DatabaseBytes reports the size of the database file together with its
// write-ahead log, which is the space a rebuild has to be able to copy.
func (s *Store) DatabaseBytes() (int64, error) {
	var total int64
	for _, path := range []string{s.path, s.path + "-wal"} {
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, fmt.Errorf("store: stat %s: %w", path, err)
		}
		total += info.Size()
	}
	return total, nil
}

// RunMaintenance trims the event log, checkpoints the write-ahead log with the
// PASSIVE mode daily running wants, reclaims free pages incrementally and
// compacts the evidence rows that grew large. It is the primitive a scheduler
// calls; it starts no timer and no goroutine of its own.
func (s *Store) RunMaintenance(ctx context.Context, opts MaintenanceOptions) (MaintenanceReport, error) {
	if err := s.checkOpen(); err != nil {
		return MaintenanceReport{}, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	retention := opts.EventRetention
	if retention == 0 {
		retention = DefaultEventLogRetention
	}

	started := time.Now()
	var report MaintenanceReport
	report.Retention = retention

	if retention > 0 {
		cutoff := now().UTC().Add(-retention)
		pruned, err := s.PruneEventLog(ctx, cutoff, opts.PruneBatch)
		if err != nil {
			return report, err
		}
		report.EventCutoff = cutoff
		report.EventsPruned = pruned
	}

	checkpoint, err := s.CheckpointWAL(ctx)
	if err != nil {
		return report, err
	}
	report.Checkpoint = checkpoint

	s.writeMu.Lock()
	reclaimed, err := s.incrementalVacuumLocked(ctx, opts.VacuumPages)
	s.writeMu.Unlock()
	if err != nil {
		return report, err
	}
	report.VacuumPages = reclaimed

	if opts.Evidence.Threshold > 0 {
		evidence, err := s.CompactEvidence(ctx, opts.Evidence)
		if err != nil {
			return report, err
		}
		report.Evidence = evidence
	}

	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}
