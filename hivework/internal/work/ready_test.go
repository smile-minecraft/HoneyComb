package work

import (
	"strings"
	"testing"
	"time"
)

func TestScopeOverlapTable(t *testing.T) {
	tests := []struct {
		name  string
		left  string
		right string
		want  bool
	}{
		{name: "directory glob covers nested file", left: "a/**", right: "a/b.go", want: true},
		{name: "trailing slash covers child", left: "dir/", right: "dir/x", want: true},
		{name: "trailing slash equals explicit glob", left: "dir/", right: "dir/**", want: true},
		{name: "top level wildcard covers everything", left: "**", right: "hivework/internal/**", want: true},
		{name: "siblings do not overlap", left: "a/**", right: "b/**", want: false},
		{name: "single segment star does not cross directories", left: "src/*.ts", right: "src/a/b.ts", want: false},
		{name: "single segment star on both sides overlaps", left: "src/*.ts", right: "src/index.ts", want: true},
		{name: "nested glob overlap", left: "src/**/*.ts", right: "src/a/b.ts", want: true},
		{name: "disjoint top level directories", left: "docs/**", right: "hivework/internal/work/**", want: false},
		{name: "same path overlaps", left: "hivework/internal/work/**", right: "hivework/internal/work/**", want: true},
		{name: "prefix without separator is not a directory", left: "a/**", right: "ab/c.go", want: false},
		{name: "leading dot slash is normalised", left: "./a/**", right: "a/b.go", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, _, _ := ScopeOverlap([]string{test.left}, []string{test.right})
			if got != test.want {
				t.Fatalf("ScopeOverlap(%q, %q) = %v, want %v", test.left, test.right, got, test.want)
			}
		})
	}
}

func TestScopeOverlapReportsPatterns(t *testing.T) {
	overlap, left, right, found := func() (bool, string, string, bool) {
		ok, l, r := ScopeOverlap([]string{"a/**"}, []string{"b/**", "a/c/**"})
		return ok, l, r, ok
	}()
	if !overlap || !found {
		t.Fatalf("ScopeOverlap() = %v, want an overlap", overlap)
	}
	if left != "a/**" || right != "a/c/**" {
		t.Errorf("patterns = (%q, %q), want (a/**, a/c/**)", left, right)
	}

	if ok, _, _ := ScopeOverlap(nil, []string{"a/**"}); ok {
		t.Error("ScopeOverlap(empty) = true, want false because no scope is declared")
	}
}

func TestPathWithinScopeTable(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		patterns []string
		want     bool
	}{
		{name: "inside directory glob", path: "hivework/internal/work/service.go", patterns: []string{"hivework/internal/work/**"}, want: true},
		{name: "outside directory glob", path: "hivework/go.mod", patterns: []string{"hivework/internal/work/**"}, want: false},
		{name: "trailing slash shorthand", path: "dir/x", patterns: []string{"dir/"}, want: true},
		{name: "exact path", path: "README.md", patterns: []string{"README.md"}, want: true},
		{name: "no scope declared is unrestricted", path: "anything/at/all.go", patterns: nil, want: true},
		{name: "blank patterns are ignored", path: "x/y.go", patterns: []string{"  "}, want: true},
		{name: "double star matches deep path", path: "a/b/c/d.go", patterns: []string{"a/**"}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := PathWithinScope(test.path, test.patterns); got != test.want {
				t.Fatalf("PathWithinScope(%q, %v) = %v, want %v", test.path, test.patterns, got, test.want)
			}
		})
	}
}

func TestReadyWorkRespectsDependencies(t *testing.T) {
	f := newFixture(t)
	prerequisite := f.create(CreateInput{Title: "prerequisite", Priority: PriorityHigh})
	dependent := f.create(CreateInput{Title: "dependent", DependsOn: []string{prerequisite.WorkID}})

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Ready) != 1 || ready.Ready[0].WorkID != prerequisite.WorkID {
		t.Fatalf("ready = %v, want only the prerequisite", workIDs(ready.Ready))
	}

	if _, err := f.store.DB().ExecContext(f.ctx, "UPDATE work_items SET status = 'done' WHERE work_id = ?", prerequisite.WorkID); err != nil {
		t.Fatalf("mark prerequisite done error = %v", err)
	}
	ready, err = f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Ready) != 1 || ready.Ready[0].WorkID != dependent.WorkID {
		t.Fatalf("ready = %v, want the dependent once its prerequisite is done", workIDs(ready.Ready))
	}
}

func TestReadyWorkExcludesScopeConflicts(t *testing.T) {
	f := newFixture(t)
	inFlight := f.create(CreateInput{Title: "in flight", ScopePaths: []string{"a/**"}})
	claimed := f.claim(inFlight, "in-flight")
	if claimed.Status != StatusInProgress {
		t.Fatalf("status = %q, want in_progress", claimed.Status)
	}
	conflicting := f.create(CreateInput{Title: "conflicting", ScopePaths: []string{"a/b.go"}})
	disjoint := f.create(CreateInput{Title: "disjoint", ScopePaths: []string{"b/**"}})

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project, ExcludeConflicting: true})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Ready) != 1 || ready.Ready[0].WorkID != disjoint.WorkID {
		t.Fatalf("ready = %v, want only the disjoint candidate", workIDs(ready.Ready))
	}
	if len(ready.Excluded) != 1 {
		t.Fatalf("excluded = %+v, want one entry", ready.Excluded)
	}
	excluded := ready.Excluded[0]
	if excluded.WorkID != conflicting.WorkID {
		t.Errorf("excluded work = %q, want %q", excluded.WorkID, conflicting.WorkID)
	}
	if excluded.Reason != ReasonScopeConflict {
		t.Errorf("reason = %q, want %q", excluded.Reason, ReasonScopeConflict)
	}
	if excluded.ConflictingWorkID != claimed.WorkID {
		t.Errorf("conflicting work = %q, want %q", excluded.ConflictingWorkID, claimed.WorkID)
	}
	if excluded.ScopePattern != "a/b.go" || excluded.ConflictPattern != "a/**" {
		t.Errorf("patterns = (%q, %q), want (a/b.go, a/**)", excluded.ScopePattern, excluded.ConflictPattern)
	}

	// Without the exclusion flag both candidates are ready.
	unfiltered, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(unfiltered.Ready) != 2 {
		t.Errorf("ready = %v, want both candidates", workIDs(unfiltered.Ready))
	}
}

func TestReadyWorkDisjointBatch(t *testing.T) {
	f := newFixture(t)
	wrapper := f.create(CreateInput{Title: "wrapper", Priority: PriorityHigh, ScopePaths: []string{"a/**"}})
	nested := f.create(CreateInput{Title: "nested", Priority: PriorityNormal, ScopePaths: []string{"a/x.go"}})
	sibling := f.create(CreateInput{Title: "sibling", Priority: PriorityNormal, ScopePaths: []string{"b/**"}})
	unscoped := f.create(CreateInput{Title: "unscoped", Priority: PriorityLow})

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project, DisjointBatch: true})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if got := workIDs(ready.Ready); len(got) != 4 {
		t.Fatalf("ready = %v, want all four candidates", got)
	}
	wantBatch := []string{wrapper.WorkID, sibling.WorkID, unscoped.WorkID}
	if got := workIDs(ready.Batch); strings.Join(got, ",") != strings.Join(wantBatch, ",") {
		t.Fatalf("batch = %v, want %v", got, wantBatch)
	}
	for _, item := range ready.Batch {
		if item.WorkID == nested.WorkID {
			t.Fatalf("batch contains %q, which overlaps the wrapper scope", nested.WorkID)
		}
	}
}

func TestReadyWorkOrdersByPriorityThenAge(t *testing.T) {
	f := newFixture(t)
	low := f.create(CreateInput{Title: "low", Priority: PriorityLow})
	normal := f.create(CreateInput{Title: "normal", Priority: PriorityNormal})
	high := f.create(CreateInput{Title: "high", Priority: PriorityHigh})
	laterHigh := f.create(CreateInput{Title: "later high", Priority: PriorityHigh})

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	want := []string{high.WorkID, laterHigh.WorkID, normal.WorkID, low.WorkID}
	if got := workIDs(ready.Ready); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ready order = %v, want %v", got, want)
	}
}

func TestReadyWorkReportsExpiredLeases(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "stale lease"})
	claimed := f.claim(created, "stale")

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.ExpiredLeases) != 0 {
		t.Fatalf("expired leases = %+v, want none while the lease is live", ready.ExpiredLeases)
	}

	f.clock.Advance(defaultLeaseTTL + time.Second)
	ready, err = f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.ExpiredLeases) != 1 {
		t.Fatalf("expired leases = %+v, want one entry", ready.ExpiredLeases)
	}
	lease := ready.ExpiredLeases[0]
	if lease.WorkID != claimed.WorkID || lease.Owner != testActor {
		t.Errorf("expired lease = %+v, want the claimed work item of %q", lease, testActor)
	}
	if lease.LeaseExpiresAt.IsZero() {
		t.Error("lease_expires_at = zero, want the recorded expiry")
	}
}

func TestReadyWorkDetectsDependencyCycle(t *testing.T) {
	f := newFixture(t)
	first := f.create(CreateInput{Title: "first"})
	second := f.create(CreateInput{Title: "second"})

	now := formatStamp(f.clock.Now())
	for _, edge := range [][2]string{{first.WorkID, second.WorkID}, {second.WorkID, first.WorkID}} {
		if _, err := f.store.DB().ExecContext(f.ctx,
			"INSERT INTO work_dependencies (work_id, depends_on_work_id, created_at) VALUES (?, ?, ?)",
			edge[0], edge[1], now,
		); err != nil {
			t.Fatalf("insert cycle edge error = %v", err)
		}
	}
	if _, err := f.store.DB().ExecContext(f.ctx, "UPDATE work_items SET status = 'done' WHERE work_id = ?", second.WorkID); err != nil {
		t.Fatalf("mark second done error = %v", err)
	}

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Cycles) != 1 {
		t.Fatalf("cycles = %v, want one cycle", ready.Cycles)
	}
	if len(ready.Cycles[0]) != 2 {
		t.Fatalf("cycle = %v, want both members", ready.Cycles[0])
	}
	smallest := first.WorkID
	if second.WorkID < smallest {
		smallest = second.WorkID
	}
	if ready.Cycles[0][0] != smallest {
		t.Errorf("cycle = %v, want the rotation to start at %s", ready.Cycles[0], smallest)
	}
	if len(ready.Ready) != 0 {
		t.Fatalf("ready = %v, want the cycle member withheld", workIDs(ready.Ready))
	}
	if len(ready.Excluded) != 1 || ready.Excluded[0].Reason != ReasonDependencyCycle {
		t.Fatalf("excluded = %+v, want one dependency-cycle entry", ready.Excluded)
	}
}

func TestReadyWorkRespectsLimit(t *testing.T) {
	f := newFixture(t)
	for index := 0; index < 3; index++ {
		f.create(CreateInput{Title: "item"})
	}
	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project, Limit: 2, DisjointBatch: true})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Ready) != 2 {
		t.Errorf("ready = %d, want 2", len(ready.Ready))
	}
	if len(ready.Batch) != 2 {
		t.Errorf("batch = %d, want 2", len(ready.Batch))
	}
}

// workIDs extracts the identifiers of a work slice for order assertions.
func workIDs(works []Work) []string {
	ids := make([]string, 0, len(works))
	for _, work := range works {
		ids = append(ids, work.WorkID)
	}
	return ids
}
