package knowledge

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// editEntry writes one content revision of an entry through Update.
func editEntry(t *testing.T, f *fixture, knowledgeID, title, body string, tags []string, actor string) protocol.KnowledgeEntry {
	t.Helper()
	updated, err := f.svc.Update(f.ctx, protocol.KnowledgeEntry{
		KnowledgeID: knowledgeID,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeDecision,
		Title:       title,
		Description: "description of " + title,
		Body:        body,
		Tags:        tags,
		UpdatedBy:   actor,
	})
	if err != nil {
		t.Fatalf("Update(%q -> %q): %v", knowledgeID, title, err)
	}
	return updated
}

func TestHistoryRecordsEveryVersion(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-history", "First title"))
	second := editEntry(t, f, created.KnowledgeID, "Second title", "second body", []string{"sqlite"}, "reviewer")
	third := editEntry(t, f, created.KnowledgeID, "Third title", "third body", []string{"sqlite", "rrf"}, "operator")

	if created.CurrentVersion != 1 || second.CurrentVersion != 2 || third.CurrentVersion != 3 {
		t.Fatalf("versions = %d, %d, %d, want 1, 2, 3",
			created.CurrentVersion, second.CurrentVersion, third.CurrentVersion)
	}

	history, err := f.svc.History(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("History(): %v", err)
	}
	if len(history) != 3 {
		t.Fatalf("history length = %d, want 3", len(history))
	}

	wantTitles := []string{"First title", "Second title", "Third title"}
	wantBodies := []string{created.Body, "second body", "third body"}
	wantActors := []string{created.CreatedBy, "reviewer", "operator"}
	for i, revision := range history {
		if revision.Version != int64(i+1) {
			t.Fatalf("history[%d].Version = %d, want %d", i, revision.Version, i+1)
		}
		if revision.Title != wantTitles[i] {
			t.Fatalf("history[%d].Title = %q, want %q", i, revision.Title, wantTitles[i])
		}
		if revision.Body != wantBodies[i] {
			t.Fatalf("history[%d].Body = %q, want %q", i, revision.Body, wantBodies[i])
		}
		if revision.UpdatedBy != wantActors[i] {
			t.Fatalf("history[%d].UpdatedBy = %q, want %q", i, revision.UpdatedBy, wantActors[i])
		}
		if revision.CreatedAt.IsZero() {
			t.Fatalf("history[%d].CreatedAt is zero", i)
		}
	}
	if !sameStrings(history[2].Tags, []string{"sqlite", "rrf"}) {
		t.Fatalf("newest snapshot tags = %v, want [sqlite rrf]", history[2].Tags)
	}
	if len(history[0].Tags) != 0 {
		t.Fatalf("first snapshot tags = %v, want none", history[0].Tags)
	}
}

func TestSnapshotReturnsOneRecordedVersion(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-snapshot", "Original"))
	editEntry(t, f, created.KnowledgeID, "Edited", "edited body", []string{"sqlite"}, "reviewer")

	snapshot, err := f.svc.Snapshot(f.ctx, created.KnowledgeID, 1)
	if err != nil {
		t.Fatalf("Snapshot(v1): %v", err)
	}
	if snapshot.Title != "Original" || snapshot.Body != created.Body {
		t.Fatalf("Snapshot(v1) = %+v, want the original content", snapshot)
	}
	if snapshot.EntryID != created.ID {
		t.Fatalf("Snapshot(v1).EntryID = %d, want %d", snapshot.EntryID, created.ID)
	}

	_, err = f.svc.Snapshot(f.ctx, created.KnowledgeID, 9)
	requireNotFound(t, err, "Snapshot(v9)")

	_, err = f.svc.Snapshot(f.ctx, created.KnowledgeID, 0)
	requireInvalidArgument(t, err, "Snapshot(v0)")

	_, err = f.svc.Snapshot(f.ctx, "kn-missing", 1)
	requireNotFound(t, err, "Snapshot(unknown entry)")
}

func TestRevertRestoresEarlierContent(t *testing.T) {
	f := newFixture(t)
	first := f.projectEntry("kn-revert", "First title")
	first.Tags = []string{"original"}
	first.ScopePaths = []string{"hivework/internal/knowledge"}
	created := f.createEntry(t, first)
	editEntry(t, f, created.KnowledgeID, "Second title", "second body", []string{"sqlite"}, "reviewer")
	third := editEntry(t, f, created.KnowledgeID, "Third title", "third body", []string{"sqlite", "rrf"}, "operator")

	reverted, err := f.svc.Revert(f.ctx, created.KnowledgeID, 1, "operator")
	if err != nil {
		t.Fatalf("Revert(v1): %v", err)
	}
	if reverted.CurrentVersion != third.CurrentVersion+1 {
		t.Fatalf("version after revert = %d, want %d", reverted.CurrentVersion, third.CurrentVersion+1)
	}
	if reverted.Title != created.Title || reverted.Body != created.Body || reverted.Description != created.Description {
		t.Fatalf("reverted content = %+v, want the content of v1", reverted)
	}
	if !sameStrings(reverted.Tags, created.Tags) {
		t.Fatalf("reverted tags = %v, want %v", reverted.Tags, created.Tags)
	}
	if !sameStrings(reverted.ScopePaths, created.ScopePaths) {
		t.Fatalf("reverted scope paths = %v, want %v", reverted.ScopePaths, created.ScopePaths)
	}
	if reverted.UpdatedBy != "operator" {
		t.Fatalf("reverted UpdatedBy = %q, want operator", reverted.UpdatedBy)
	}
	if reverted.CreatedAt != created.CreatedAt {
		t.Fatalf("reverted CreatedAt = %v, want %v", reverted.CreatedAt, created.CreatedAt)
	}

	loaded, err := f.svc.Get(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("Get() after revert: %v", err)
	}
	if loaded.Title != created.Title || loaded.CurrentVersion != reverted.CurrentVersion {
		t.Fatalf("stored entry after revert = %+v, want the content of v1", loaded)
	}

	// The history stays append-only: the reverted content becomes a new version
	// and every intermediate version remains readable.
	history, err := f.svc.History(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("History(): %v", err)
	}
	if len(history) != 4 {
		t.Fatalf("history length after revert = %d, want 4", len(history))
	}
	if history[3].Title != created.Title || history[3].Body != created.Body {
		t.Fatalf("newest snapshot = %+v, want the content of v1", history[3])
	}
	if history[2].Title != "Third title" {
		t.Fatalf("snapshot v3 = %+v, want it untouched", history[2])
	}

	events := f.events(t, EventKnowledgeReverted)
	if len(events) != 1 {
		t.Fatalf("reverted events = %d, want 1", len(events))
	}
	payload := eventPayload(t, events[0])
	if payload["reverted_to"] != float64(1) || payload["version"] != float64(4) || payload["previous_version"] != float64(3) {
		t.Fatalf("reverted event payload = %v", payload)
	}

	// An entry keeps working after a revert.
	next := editEntry(t, f, created.KnowledgeID, "Fourth title", "fourth body", []string{"sqlite"}, "operator")
	if next.CurrentVersion != 5 {
		t.Fatalf("version after later edit = %d, want 5", next.CurrentVersion)
	}
}

func TestRevertRejectsBadTargets(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-revert-bad", "First title"))
	second := editEntry(t, f, created.KnowledgeID, "Second title", "second body", nil, "reviewer")

	_, err := f.svc.Revert(f.ctx, created.KnowledgeID, second.CurrentVersion, "operator")
	requireInvalidArgument(t, err, "Revert(current version)")

	_, err = f.svc.Revert(f.ctx, created.KnowledgeID, 99, "operator")
	requireNotFound(t, err, "Revert(unknown version)")

	_, err = f.svc.Revert(f.ctx, created.KnowledgeID, 0, "operator")
	requireInvalidArgument(t, err, "Revert(v0)")

	_, err = f.svc.Revert(f.ctx, "  ", 1, "operator")
	requireInvalidArgument(t, err, "Revert(blank id)")

	_, err = f.svc.Revert(f.ctx, "kn-missing", 1, "operator")
	requireNotFound(t, err, "Revert(unknown entry)")

	// No rejected attempt may add a version or an event.
	history, err := f.svc.History(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("History(): %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history length = %d, want 2", len(history))
	}
	if reverted := f.events(t, EventKnowledgeReverted); len(reverted) != 0 {
		t.Fatalf("reverted events = %d, want 0", len(reverted))
	}
}

func TestHistoryOfUnknownEntry(t *testing.T) {
	f := newFixture(t)

	_, err := f.svc.History(f.ctx, "kn-missing")
	requireNotFound(t, err, "History(unknown entry)")

	_, err = f.svc.History(f.ctx, " ")
	requireInvalidArgument(t, err, "History(blank id)")
}

func TestSnapshotsSurviveSoftRetirement(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-retired-history", "First title"))
	editEntry(t, f, created.KnowledgeID, "Second title", "second body", nil, "reviewer")
	if _, err := f.svc.Retire(f.ctx, created.KnowledgeID, "operator", "obsolete"); err != nil {
		t.Fatalf("Retire(): %v", err)
	}

	history, err := f.svc.History(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("History(): %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history length = %d, want 2", len(history))
	}

	reverted, err := f.svc.Revert(f.ctx, created.KnowledgeID, 1, "operator")
	if err != nil {
		t.Fatalf("Revert() of a retired entry: %v", err)
	}
	if reverted.Status != protocol.KnowledgeStatusRetired {
		t.Fatalf("status after revert = %q, want retired", reverted.Status)
	}
	if reverted.Title != created.Title {
		t.Fatalf("title after revert = %q, want %q", reverted.Title, created.Title)
	}
	if events := f.events(t, EventKnowledgeReverted); len(events) != 1 {
		t.Fatalf("reverted events = %d, want 1", len(events))
	}
}

// TestRevertRejectsEmptySnapshotWithoutWriting covers a version whose content
// was left empty, the way an incomplete legacy import leaves it. Reverting to it
// must fail before anything is written: a check after the commit would report
// the failure while the entry already holds the empty content and the history
// already carries the new version.
func TestRevertRejectsEmptySnapshotWithoutWriting(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-revert-empty", "First title"))
	second := editEntry(t, f, created.KnowledgeID, "Second title", "second body", nil, "reviewer")

	if _, err := f.store.DB().ExecContext(f.ctx,
		`UPDATE knowledge_revisions SET title = '', description = '', body = '' WHERE entry_id = ? AND version = 1`,
		created.ID); err != nil {
		t.Fatalf("blank the v1 snapshot: %v", err)
	}

	_, err := f.svc.Revert(f.ctx, created.KnowledgeID, 1, "operator")
	requireInvalidArgument(t, err, "Revert(empty snapshot)")

	loaded, err := f.svc.Get(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("Get() after the rejected revert: %v", err)
	}
	if loaded.Title != "Second title" || loaded.Body != "second body" {
		t.Fatalf("stored entry after the rejected revert = %+v, want the content untouched", loaded)
	}
	if loaded.CurrentVersion != second.CurrentVersion {
		t.Fatalf("current version after the rejected revert = %d, want %d", loaded.CurrentVersion, second.CurrentVersion)
	}

	history, err := f.svc.History(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("History() after the rejected revert: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history length after the rejected revert = %d, want 2", len(history))
	}
	if reverted := f.events(t, EventKnowledgeReverted); len(reverted) != 0 {
		t.Fatalf("reverted events after the rejected revert = %d, want 0", len(reverted))
	}
}
