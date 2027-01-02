package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestEnsureDomainCreatesThenUpdates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}

	created, err := s.EnsureDomain(ctx, Domain{
		DomainID:    "dom-1",
		Slug:        "hivework",
		Name:        "HiveWork",
		Description: "worker orchestration",
		BotProfile:  "default",
	})
	if err != nil {
		t.Fatalf("EnsureDomain(): %v", err)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("timestamps not set: %+v", created)
	}
	if !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("created_at %v != updated_at %v on insert", created.CreatedAt, created.UpdatedAt)
	}

	ev := readEvent(t, stream)
	if ev.Kind != EventDomainCreated {
		t.Fatalf("event kind = %q, want %q", ev.Kind, EventDomainCreated)
	}
	if ev.DomainID != "dom-1" || ev.Actor != registryActor {
		t.Fatalf("event = %+v", ev)
	}
	payload := decodePayload(t, ev)
	if payload["slug"] != "hivework" {
		t.Fatalf("event payload = %v", payload)
	}
	if ev.Seq != 1 {
		t.Fatalf("event seq = %d, want 1", ev.Seq)
	}

	stored, err := s.GetDomain(ctx, "dom-1")
	if err != nil {
		t.Fatalf("GetDomain(): %v", err)
	}
	if stored != created {
		t.Fatalf("GetDomain() = %+v, want %+v", stored, created)
	}

	updated, err := s.EnsureDomain(ctx, Domain{
		DomainID:    "dom-1",
		Slug:        "hivework",
		Name:        "HiveWork Core",
		Description: "updated",
		BotProfile:  "strict",
	})
	if err != nil {
		t.Fatalf("EnsureDomain() update: %v", err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("created_at changed on update: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}
	if updated.UpdatedAt.Before(created.UpdatedAt) {
		t.Fatalf("updated_at went backwards: %v -> %v", created.UpdatedAt, updated.UpdatedAt)
	}
	if updated.Name != "HiveWork Core" || updated.BotProfile != "strict" {
		t.Fatalf("update was not stored: %+v", updated)
	}

	ev = readEvent(t, stream)
	if ev.Kind != EventDomainUpdated {
		t.Fatalf("event kind = %q, want %q", ev.Kind, EventDomainUpdated)
	}

	if got := countRows(t, s, "domains"); got != 1 {
		t.Fatalf("domains rows = %d, want 1", got)
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestEnsureDomainValidationAndConflicts(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	invalid := []Domain{
		{Slug: "no-id", Name: "Missing id"},
		{DomainID: "dom-no-slug", Name: "Missing slug"},
		{DomainID: "dom-no-name", Slug: "no-name"},
	}
	for _, d := range invalid {
		if _, err := s.EnsureDomain(ctx, d); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("EnsureDomain(%+v) error = %v, want ErrInvalidArgument", d, err)
		}
	}
	if got := countRows(t, s, "domains"); got != 0 {
		t.Fatalf("domains rows = %d, want 0", got)
	}

	if _, err := s.EnsureDomain(ctx, Domain{DomainID: "dom-1", Slug: "shared", Name: "One"}); err != nil {
		t.Fatalf("EnsureDomain(): %v", err)
	}
	if _, err := s.EnsureDomain(ctx, Domain{DomainID: "dom-2", Slug: "shared", Name: "Two"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting slug error = %v, want ErrConflict", err)
	}
	if got := countRows(t, s, "domains"); got != 1 {
		t.Fatalf("domains rows = %d, want 1", got)
	}
	if got := countRows(t, s, "event_log"); got != 1 {
		t.Fatalf("event_log rows = %d, want 1 (the conflict must not emit an event)", got)
	}
}

func TestGetDomainNotFound(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	if _, err := s.GetDomain(ctx, "dom-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetDomain() error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetDomain(ctx, "  "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("GetDomain(blank) error = %v, want ErrInvalidArgument", err)
	}
}

func TestListDomainsOrderedBySlug(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	for _, d := range []Domain{
		{DomainID: "dom-c", Slug: "charlie", Name: "Charlie"},
		{DomainID: "dom-a", Slug: "alpha", Name: "Alpha"},
		{DomainID: "dom-b", Slug: "bravo", Name: "Bravo"},
	} {
		if _, err := s.EnsureDomain(ctx, d); err != nil {
			t.Fatalf("EnsureDomain(%q): %v", d.Slug, err)
		}
	}

	domains, err := s.ListDomains(ctx)
	if err != nil {
		t.Fatalf("ListDomains(): %v", err)
	}
	if len(domains) != 3 {
		t.Fatalf("domains = %d, want 3", len(domains))
	}
	for i, want := range []string{"alpha", "bravo", "charlie"} {
		if domains[i].Slug != want {
			t.Fatalf("domains[%d].Slug = %q, want %q", i, domains[i].Slug, want)
		}
	}
}

func TestRegisterProjectRequiresExistingDomain(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	_, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-1",
		DomainID:  "dom-missing",
		CommonDir: "/tmp/repo/.git",
		RootPath:  "/tmp/repo",
		Name:      "repo",
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("RegisterProject() error = %v, want ErrNotFound", err)
	}
	if got := countRows(t, s, "projects"); got != 0 {
		t.Fatalf("projects rows = %d, want 0", got)
	}
	if got := countRows(t, s, "event_log"); got != 0 {
		t.Fatalf("event_log rows = %d, want 0", got)
	}
}

func TestRegisterProjectValidatesInput(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	invalid := []Project{
		{DomainID: "dom-1", CommonDir: "/tmp/a/.git", RootPath: "/tmp/a", Name: "a"},
		{ProjectID: "p", CommonDir: "/tmp/a/.git", RootPath: "/tmp/a", Name: "a"},
		{ProjectID: "p", DomainID: "dom-1", RootPath: "/tmp/a", Name: "a"},
		{ProjectID: "p", DomainID: "dom-1", CommonDir: "/tmp/a/.git", Name: "a"},
		{ProjectID: "p", DomainID: "dom-1", CommonDir: "/tmp/a/.git", RootPath: "/tmp/a"},
	}
	for _, p := range invalid {
		if _, err := s.RegisterProject(ctx, p); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("RegisterProject(%+v) error = %v, want ErrInvalidArgument", p, err)
		}
	}
}

func TestRegisterProjectLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	domains := []Domain{
		{DomainID: "dom-1", Slug: "hivework", Name: "HiveWork"},
		{DomainID: "dom-2", Slug: "honeycomb", Name: "HoneyComb"},
	}
	for _, d := range domains {
		if _, err := s.EnsureDomain(ctx, d); err != nil {
			t.Fatalf("EnsureDomain(%q): %v", d.DomainID, err)
		}
	}
	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	// Drain the domain events.
	for range domains {
		readEvent(t, stream)
	}

	first, err := s.RegisterProject(ctx, Project{
		ProjectID:   "proj-1",
		DomainID:    "dom-1",
		CommonDir:   "/tmp/one/.git",
		RootPath:    "/tmp/one",
		Name:        "one",
		LeadProfile: "lead-a",
	})
	if err != nil {
		t.Fatalf("RegisterProject(proj-1): %v", err)
	}
	if first.CreatedAt.IsZero() || first.LastSeenAt.IsZero() {
		t.Fatalf("timestamps not set: %+v", first)
	}

	ev := readEvent(t, stream)
	if ev.Kind != EventProjectRegistered || ev.ProjectID != "proj-1" || ev.DomainID != "dom-1" {
		t.Fatalf("event = %+v", ev)
	}
	if payload := decodePayload(t, ev); payload["common_dir"] != "/tmp/one/.git" {
		t.Fatalf("event payload = %v", payload)
	}

	if _, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-2",
		DomainID:  "dom-1",
		CommonDir: "/tmp/two/.git",
		RootPath:  "/tmp/two",
		Name:      "two",
	}); err != nil {
		t.Fatalf("RegisterProject(proj-2): %v", err)
	}
	if ev := readEvent(t, stream); ev.Kind != EventProjectRegistered || ev.ProjectID != "proj-2" {
		t.Fatalf("event = %+v", ev)
	}

	if _, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-3",
		DomainID:  "dom-2",
		CommonDir: "/tmp/three/.git",
		RootPath:  "/tmp/three",
		Name:      "three",
	}); err != nil {
		t.Fatalf("RegisterProject(proj-3): %v", err)
	}
	if ev := readEvent(t, stream); ev.Kind != EventProjectRegistered || ev.ProjectID != "proj-3" {
		t.Fatalf("event = %+v", ev)
	}

	stored, err := s.GetProject(ctx, "proj-1")
	if err != nil {
		t.Fatalf("GetProject(): %v", err)
	}
	if stored != first {
		t.Fatalf("GetProject() = %+v, want %+v", stored, first)
	}
	if _, err := s.GetProject(ctx, "proj-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProject(unknown) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetProject(ctx, ""); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("GetProject(blank) error = %v, want ErrInvalidArgument", err)
	}

	all, err := s.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects(): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListProjects() = %d rows, want 3", len(all))
	}
	for i, want := range []string{"proj-1", "proj-2", "proj-3"} {
		if all[i].ProjectID != want {
			t.Fatalf("ListProjects()[%d] = %q, want %q", i, all[i].ProjectID, want)
		}
	}

	byDomain, err := s.ListProjectsByDomain(ctx, "dom-1")
	if err != nil {
		t.Fatalf("ListProjectsByDomain(): %v", err)
	}
	if len(byDomain) != 2 || byDomain[0].ProjectID != "proj-1" || byDomain[1].ProjectID != "proj-2" {
		t.Fatalf("ListProjectsByDomain(dom-1) = %+v", byDomain)
	}
	if _, err := s.ListProjectsByDomain(ctx, "  "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ListProjectsByDomain(blank) error = %v, want ErrInvalidArgument", err)
	}

	// Refreshing an existing project keeps created_at and emits an update.
	seen := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	refreshed, err := s.RegisterProject(ctx, Project{
		ProjectID:   "proj-1",
		DomainID:    "dom-2",
		CommonDir:   "/tmp/one-moved/.git",
		RootPath:    "/tmp/one-moved",
		Name:        "one renamed",
		LeadProfile: "lead-b",
		LastSeenAt:  seen,
	})
	if err != nil {
		t.Fatalf("RegisterProject() update: %v", err)
	}
	if !refreshed.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("created_at changed on update: %v -> %v", first.CreatedAt, refreshed.CreatedAt)
	}
	if !refreshed.LastSeenAt.Equal(seen) {
		t.Fatalf("last_seen_at = %v, want %v", refreshed.LastSeenAt, seen)
	}
	if refreshed.Name != "one renamed" || refreshed.DomainID != "dom-2" {
		t.Fatalf("update was not stored: %+v", refreshed)
	}
	if ev := readEvent(t, stream); ev.Kind != EventProjectUpdated || ev.ProjectID != "proj-1" {
		t.Fatalf("event = %+v", ev)
	}

	// A second project cannot claim an existing common_dir.
	if _, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-4",
		DomainID:  "dom-1",
		CommonDir: "/tmp/one-moved/.git",
		RootPath:  "/tmp/four",
		Name:      "four",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting common_dir error = %v, want ErrConflict", err)
	}
	if got := countRows(t, s, "projects"); got != 3 {
		t.Fatalf("projects rows = %d, want 3", got)
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestUpsertWorktreeLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)
	_, project := seedRegistry(t, s)

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	for i := 0; i < 2; i++ {
		readEvent(t, stream)
	}

	first, err := s.UpsertWorktree(ctx, Worktree{
		ProjectID:    project.ProjectID,
		WorktreePath: "/tmp/wt-a",
		BranchName:   "feat/a",
		GitDir:       "/tmp/repo/.git/worktrees/wt-a",
	})
	if err != nil {
		t.Fatalf("UpsertWorktree(): %v", err)
	}
	ev := readEvent(t, stream)
	if ev.Kind != EventWorktreeUpserted || ev.ProjectID != project.ProjectID {
		t.Fatalf("event = %+v", ev)
	}
	if payload := decodePayload(t, ev); payload["worktree_path"] != "/tmp/wt-a" {
		t.Fatalf("event payload = %v", payload)
	}

	if _, err := s.UpsertWorktree(ctx, Worktree{
		ProjectID:    project.ProjectID,
		WorktreePath: "/tmp/wt-b",
		BranchName:   "feat/b",
	}); err != nil {
		t.Fatalf("UpsertWorktree(wt-b): %v", err)
	}
	readEvent(t, stream)

	// Upserting an existing worktree preserves created_at.
	seen := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	refreshed, err := s.UpsertWorktree(ctx, Worktree{
		ProjectID:    project.ProjectID,
		WorktreePath: "/tmp/wt-a",
		BranchName:   "feat/a-rebased",
		GitDir:       "/tmp/repo/.git/worktrees/wt-a",
		LastSeenAt:   seen,
	})
	if err != nil {
		t.Fatalf("UpsertWorktree() refresh: %v", err)
	}
	if !refreshed.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("created_at changed on upsert: %v -> %v", first.CreatedAt, refreshed.CreatedAt)
	}
	if refreshed.BranchName != "feat/a-rebased" {
		t.Fatalf("branch_name = %q", refreshed.BranchName)
	}
	if !refreshed.LastSeenAt.Equal(seen) {
		t.Fatalf("last_seen_at = %v, want %v", refreshed.LastSeenAt, seen)
	}
	if ev := readEvent(t, stream); ev.Kind != EventWorktreeUpserted {
		t.Fatalf("event = %+v", ev)
	}

	worktrees, err := s.ListWorktrees(ctx, project.ProjectID)
	if err != nil {
		t.Fatalf("ListWorktrees(): %v", err)
	}
	if len(worktrees) != 2 || worktrees[0].WorktreePath != "/tmp/wt-a" || worktrees[1].WorktreePath != "/tmp/wt-b" {
		t.Fatalf("ListWorktrees() = %+v", worktrees)
	}
	if _, err := s.ListWorktrees(ctx, ""); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ListWorktrees(blank) error = %v, want ErrInvalidArgument", err)
	}

	if err := s.DeleteWorktree(ctx, project.ProjectID, "/tmp/wt-b"); err != nil {
		t.Fatalf("DeleteWorktree(): %v", err)
	}
	if ev := readEvent(t, stream); ev.Kind != EventWorktreeRemoved || ev.ProjectID != project.ProjectID {
		t.Fatalf("event = %+v", ev)
	}
	worktrees, err = s.ListWorktrees(ctx, project.ProjectID)
	if err != nil {
		t.Fatalf("ListWorktrees(): %v", err)
	}
	if len(worktrees) != 1 || worktrees[0].WorktreePath != "/tmp/wt-a" {
		t.Fatalf("ListWorktrees() after delete = %+v", worktrees)
	}

	if err := s.DeleteWorktree(ctx, project.ProjectID, "/tmp/wt-b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteWorktree() error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteWorktree(ctx, "", "/tmp/wt-a"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("DeleteWorktree(blank) error = %v, want ErrInvalidArgument", err)
	}

	// Deleting the project cascades to its remaining worktrees.
	execSQL(t, s, `DELETE FROM projects WHERE project_id = ?`, project.ProjectID)
	if got := countRows(t, s, "project_worktrees"); got != 0 {
		t.Fatalf("project_worktrees after cascade = %d, want 0", got)
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestUpsertWorktreeRejectsUnknownProjectAndForeignPath(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	domain, projectOne := seedRegistry(t, s)

	projectTwo, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-2",
		DomainID:  domain.DomainID,
		CommonDir: "/tmp/second/.git",
		RootPath:  "/tmp/second",
		Name:      "second",
	})
	if err != nil {
		t.Fatalf("RegisterProject(): %v", err)
	}

	if _, err := s.UpsertWorktree(ctx, Worktree{ProjectID: "proj-missing", WorktreePath: "/tmp/wt-x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpsertWorktree(unknown project) error = %v, want ErrNotFound", err)
	}
	if _, err := s.UpsertWorktree(ctx, Worktree{ProjectID: projectOne.ProjectID}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("UpsertWorktree(blank path) error = %v, want ErrInvalidArgument", err)
	}

	if _, err := s.UpsertWorktree(ctx, Worktree{
		ProjectID:    projectOne.ProjectID,
		WorktreePath: "/tmp/wt-shared",
		BranchName:   "feat/shared",
	}); err != nil {
		t.Fatalf("UpsertWorktree(): %v", err)
	}
	if _, err := s.UpsertWorktree(ctx, Worktree{
		ProjectID:    projectTwo.ProjectID,
		WorktreePath: "/tmp/wt-shared",
		BranchName:   "feat/shared",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpsertWorktree(foreign path) error = %v, want ErrConflict", err)
	}
	if got := countRows(t, s, "project_worktrees"); got != 1 {
		t.Fatalf("project_worktrees rows = %d, want 1", got)
	}
}

// decodePayload parses the JSON payload of an event.
func decodePayload(t *testing.T, ev EventRecord) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(ev.Payload), &payload); err != nil {
		t.Fatalf("decode payload %q: %v", ev.Payload, err)
	}
	return payload
}

func TestRemoveProjectUnregistersWithoutTouchingDisk(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	rootDir := t.TempDir()
	sentinel := rootDir + "/keep.txt"
	if err := os.WriteFile(sentinel, []byte("do not delete"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	dom, err := s.EnsureDomain(ctx, Domain{DomainID: "dom-rm", Slug: "rm", Name: "RM"})
	if err != nil {
		t.Fatalf("EnsureDomain: %v", err)
	}
	proj, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-rm",
		DomainID:  dom.DomainID,
		CommonDir: rootDir + "/.git",
		RootPath:  rootDir,
		Name:      "rm-repo",
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	removed, err := s.RemoveProject(ctx, proj.ProjectID)
	if err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	if removed.ProjectID != proj.ProjectID {
		t.Fatalf("removed.ProjectID = %q, want %q", removed.ProjectID, proj.ProjectID)
	}
	if _, err := s.GetProject(ctx, proj.ProjectID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProject after remove = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("RemoveProject touched disk file %q: %v", sentinel, err)
	}
	if _, err := s.RemoveProject(ctx, proj.ProjectID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second RemoveProject = %v, want ErrNotFound", err)
	}
	found := false
	deadline := time.After(2 * time.Second)
	for !found {
		select {
		case ev := <-stream:
			if ev.Kind == EventProjectRemoved && ev.ProjectID == proj.ProjectID {
				found = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q event for %q", EventProjectRemoved, proj.ProjectID)
		}
	}
}
