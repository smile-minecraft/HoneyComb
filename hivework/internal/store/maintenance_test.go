package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedEvents commits count events created at stamp.
func seedEvents(t *testing.T, s *Store, kind string, stamp time.Time, count int) {
	t.Helper()
	ctx := context.Background()
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 0; i < count; i++ {
			ev := EventRecord{Kind: kind, Actor: "tester", Payload: fmt.Sprintf("{\"index\":%d}", i), CreatedAt: stamp}
			if err := s.AppendEventTx(ctx, tx, &ev); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed %d %s events: %v", count, kind, err)
	}
}

func TestPruneEventLogRemovesOnlyRowsOlderThanTheCutoff(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	now := time.Now().UTC()

	seedEvents(t, s, "test.old", now.Add(-40*24*time.Hour), 3)
	seedEvents(t, s, "test.fresh", now, 2)

	removed, err := s.PruneEventLog(ctx, now.Add(-30*24*time.Hour), 0)
	if err != nil {
		t.Fatalf("PruneEventLog(): %v", err)
	}
	if removed != 3 {
		t.Fatalf("PruneEventLog() removed %d rows, want 3", removed)
	}

	events, err := s.ListEventsAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("event_log after prune holds %d rows, want the 2 fresh ones", len(events))
	}
	for _, ev := range events {
		if ev.Kind != "test.fresh" {
			t.Fatalf("event_log after prune holds %q, want only fresh events", ev.Kind)
		}
	}

	// A second pass over the same cutoff finds nothing left to trim.
	if again, err := s.PruneEventLog(ctx, now.Add(-30*24*time.Hour), 0); err != nil {
		t.Fatalf("second PruneEventLog(): %v", err)
	} else if again != 0 {
		t.Fatalf("second PruneEventLog() removed %d rows, want 0", again)
	}
}

func TestPruneEventLogWalksEveryBatch(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	now := time.Now().UTC()
	seedEvents(t, s, "test.old", now.Add(-31*24*time.Hour), 25)

	removed, err := s.PruneEventLog(ctx, now.Add(-30*24*time.Hour), 4)
	if err != nil {
		t.Fatalf("PruneEventLog(): %v", err)
	}
	if removed != 25 {
		t.Fatalf("PruneEventLog() with batch 4 removed %d rows, want 25", removed)
	}
	if got := countRows(t, s, "event_log"); got != 0 {
		t.Fatalf("event_log holds %d rows after the prune, want 0", got)
	}
}

func TestPruneEventLogRejectsAnEmptyCutoff(t *testing.T) {
	s := newEventTestStore(t)
	if _, err := s.PruneEventLog(context.Background(), time.Time{}, 0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("PruneEventLog() with a zero cutoff error = %v, want invalid argument", err)
	}
}

func TestPruneEventLogRefusesAClosedStore(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if _, err := s.PruneEventLog(ctx, time.Now().Add(-time.Hour), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("PruneEventLog() on a closed store error = %v, want ErrClosed", err)
	}
}

func TestMigrateSwitchesTheDatabaseToIncrementalAutoVacuum(t *testing.T) {
	s := newEventTestStore(t)
	mode, err := s.AutoVacuumMode(context.Background())
	if err != nil {
		t.Fatalf("AutoVacuumMode(): %v", err)
	}
	if mode != autoVacuumIncremental {
		t.Fatalf("PRAGMA auto_vacuum after Migrate() = %d, want %d", mode, autoVacuumIncremental)
	}
}

func TestEnsureIncrementalAutoVacuumSkipsAStationWithoutRoom(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.DB().ExecContext(ctx, "CREATE TABLE notes (note TEXT NOT NULL) STRICT"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := s.DB().ExecContext(ctx, "INSERT INTO notes (note) VALUES ('keep me')"); err != nil {
		t.Fatalf("insert note: %v", err)
	}

	report, err := s.EnsureIncrementalAutoVacuum(ctx, AutoVacuumOptions{
		DiskFree: func(string) (uint64, error) { return 1, nil },
	})
	if err != nil {
		t.Fatalf("EnsureIncrementalAutoVacuum() with no room: %v", err)
	}
	if report.Changed {
		t.Fatal("EnsureIncrementalAutoVacuum() rebuilt the database with 1 byte free")
	}
	if report.Skipped == "" || !strings.Contains(report.Skipped, "free") {
		t.Fatalf("report.Skipped = %q, want the reason the rebuild was skipped", report.Skipped)
	}
	if report.RequiredBytes < uint64(2*report.DatabaseBytes) {
		t.Fatalf("report.RequiredBytes = %d for a %d byte database, want at least twice that", report.RequiredBytes, report.DatabaseBytes)
	}
	mode, err := s.AutoVacuumMode(ctx)
	if err != nil {
		t.Fatalf("AutoVacuumMode(): %v", err)
	}
	if mode == autoVacuumIncremental {
		t.Fatal("auto_vacuum changed although there was no room for the rebuild")
	}
	if got := countRows(t, s, "notes"); got != 1 {
		t.Fatalf("notes holds %d rows after a skipped rebuild, want 1", got)
	}
}

func TestEnsureIncrementalAutoVacuumRebuildsOnceThereIsRoom(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.DB().ExecContext(ctx, "CREATE TABLE notes (note TEXT NOT NULL) STRICT"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := s.DB().ExecContext(ctx, "INSERT INTO notes (note) VALUES ('keep me')"); err != nil {
		t.Fatalf("insert note: %v", err)
	}

	probe := func(string) (uint64, error) { return 1 << 40, nil }
	report, err := s.EnsureIncrementalAutoVacuum(ctx, AutoVacuumOptions{DiskFree: probe})
	if err != nil {
		t.Fatalf("EnsureIncrementalAutoVacuum(): %v", err)
	}
	if !report.Changed || report.ModeAfter != autoVacuumIncremental {
		t.Fatalf("EnsureIncrementalAutoVacuum() = %+v, want a rebuild to incremental", report)
	}
	if report.Skipped != "" {
		t.Fatalf("report.Skipped = %q, want empty after a rebuild", report.Skipped)
	}

	var note string
	if err := s.ReadDB().QueryRowContext(ctx, "SELECT note FROM notes").Scan(&note); err != nil {
		t.Fatalf("read note after the rebuild: %v", err)
	}
	if note != "keep me" {
		t.Fatalf("note after the rebuild = %q, want it preserved", note)
	}

	// The rebuild happens once: the next call reads the mode and changes
	// nothing, even with a disk that has no room left.
	second, err := s.EnsureIncrementalAutoVacuum(ctx, AutoVacuumOptions{
		DiskFree: func(string) (uint64, error) { return 1, nil },
	})
	if err != nil {
		t.Fatalf("second EnsureIncrementalAutoVacuum(): %v", err)
	}
	if second.Changed || second.ModeBefore != autoVacuumIncremental {
		t.Fatalf("second EnsureIncrementalAutoVacuum() = %+v, want nothing to do", second)
	}
}

func TestEnsureIncrementalAutoVacuumSkipsWhenTheProbeCannotAnswer(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.DB().ExecContext(ctx, "CREATE TABLE notes (note TEXT NOT NULL) STRICT"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	report, err := s.EnsureIncrementalAutoVacuum(ctx, AutoVacuumOptions{
		DiskFree: func(string) (uint64, error) { return 0, errors.New("no probe here") },
	})
	if err != nil {
		t.Fatalf("EnsureIncrementalAutoVacuum(): %v", err)
	}
	if report.Changed || !strings.Contains(report.Skipped, "no probe here") {
		t.Fatalf("EnsureIncrementalAutoVacuum() = %+v, want a skip naming the failed probe", report)
	}
}

func TestIncrementalVacuumReclaimsFreePages(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	seedEvents(t, s, "test.bulk", time.Now().UTC(), 400)
	if _, err := s.DB().ExecContext(ctx, "DELETE FROM event_log"); err != nil {
		t.Fatalf("delete events: %v", err)
	}

	before, err := s.freelistCount(ctx)
	if err != nil {
		t.Fatalf("freelistCount(): %v", err)
	}
	if before == 0 {
		t.Skip("the database kept no free page to reclaim")
	}
	reclaimed, err := s.IncrementalVacuum(ctx, 0)
	if err != nil {
		t.Fatalf("IncrementalVacuum(): %v", err)
	}
	if reclaimed == 0 {
		t.Fatalf("IncrementalVacuum() reclaimed nothing of %d free pages", before)
	}
	after, err := s.freelistCount(ctx)
	if err != nil {
		t.Fatalf("freelistCount(): %v", err)
	}
	if after != before-reclaimed {
		t.Fatalf("freelist_count = %d after reclaiming %d of %d, want %d", after, reclaimed, before, before-reclaimed)
	}
}

func TestCheckpointWALCopiesPagesWithoutBlocking(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	seedEvents(t, s, "test.wal", time.Now().UTC(), 50)

	checkpoint, err := s.CheckpointWAL(ctx)
	if err != nil {
		t.Fatalf("CheckpointWAL(): %v", err)
	}
	if checkpoint.Busy {
		t.Fatalf("CheckpointWAL() reported a busy log: %+v", checkpoint)
	}
	if checkpoint.Checkpointed == 0 {
		t.Fatalf("CheckpointWAL() copied no page: %+v", checkpoint)
	}
}

func TestRunMaintenanceTrimsTheEventLogAndCheckpoints(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	seedEvents(t, s, "test.old", now.Add(-45*24*time.Hour), 20)
	seedEvents(t, s, "test.fresh", now, 3)

	report, err := s.RunMaintenance(ctx, MaintenanceOptions{
		Now:      func() time.Time { return now },
		Evidence: EvidenceOptions{Threshold: -1},
	})
	if err != nil {
		t.Fatalf("RunMaintenance(): %v", err)
	}
	if report.Retention != DefaultEventLogRetention {
		t.Fatalf("report.Retention = %s, want the 30 day default", report.Retention)
	}
	if report.EventsPruned != 20 {
		t.Fatalf("report.EventsPruned = %d, want 20", report.EventsPruned)
	}
	if got, want := report.EventCutoff, now.Add(-DefaultEventLogRetention); !got.Equal(want) {
		t.Fatalf("report.EventCutoff = %s, want %s", got, want)
	}
	if report.Checkpoint.Busy {
		t.Fatalf("report.Checkpoint = %+v, want a passive checkpoint that never blocks", report.Checkpoint)
	}
	if got := countRows(t, s, "event_log"); got != 3 {
		t.Fatalf("event_log holds %d rows after maintenance, want the 3 fresh ones", got)
	}
	if report.DurationMS < 0 {
		t.Fatalf("report.DurationMS = %d, want a non-negative duration", report.DurationMS)
	}
}

func TestRunMaintenanceWithNegativeRetentionTrimsNothing(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	now := time.Now().UTC()
	seedEvents(t, s, "test.ancient", now.Add(-400*24*time.Hour), 2)

	report, err := s.RunMaintenance(ctx, MaintenanceOptions{
		EventRetention: -1,
		Now:            func() time.Time { return now },
		Evidence:       EvidenceOptions{Threshold: -1},
	})
	if err != nil {
		t.Fatalf("RunMaintenance(): %v", err)
	}
	if report.EventsPruned != 0 || report.Retention != -1 {
		t.Fatalf("RunMaintenance() = %+v, want nothing trimmed", report)
	}
	if got := countRows(t, s, "event_log"); got != 2 {
		t.Fatalf("event_log holds %d rows, want both kept", got)
	}
}
