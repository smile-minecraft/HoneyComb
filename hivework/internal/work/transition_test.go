package work

import (
	"strings"
	"testing"
	"time"
)

func TestTransitionTable(t *testing.T) {
	tests := []struct {
		from Status
		to   Status
		want bool
	}{
		{from: StatusOpen, to: StatusInProgress, want: true},
		{from: StatusOpen, to: StatusBlocked, want: true},
		{from: StatusOpen, to: StatusCancelled, want: true},
		{from: StatusOpen, to: StatusReview, want: false},
		{from: StatusOpen, to: StatusDone, want: false},
		{from: StatusInProgress, to: StatusOpen, want: true},
		{from: StatusInProgress, to: StatusBlocked, want: true},
		{from: StatusInProgress, to: StatusReview, want: true},
		{from: StatusInProgress, to: StatusCancelled, want: true},
		{from: StatusInProgress, to: StatusDone, want: false},
		{from: StatusBlocked, to: StatusOpen, want: true},
		{from: StatusBlocked, to: StatusInProgress, want: true},
		{from: StatusBlocked, to: StatusCancelled, want: true},
		{from: StatusBlocked, to: StatusReview, want: false},
		{from: StatusReview, to: StatusInProgress, want: true},
		{from: StatusReview, to: StatusBlocked, want: true},
		{from: StatusReview, to: StatusCancelled, want: true},
		{from: StatusReview, to: StatusOpen, want: false},
		{from: StatusReview, to: StatusDone, want: false},
		{from: StatusDone, to: StatusOpen, want: false},
		{from: StatusDone, to: StatusInProgress, want: false},
		{from: StatusCancelled, to: StatusOpen, want: false},
		{from: StatusCancelled, to: StatusInProgress, want: false},
	}
	for _, test := range tests {
		t.Run(string(test.from)+"_to_"+string(test.to), func(t *testing.T) {
			if got := allowedTransition(test.from, test.to); got != test.want {
				t.Fatalf("allowedTransition(%q, %q) = %v, want %v", test.from, test.to, got, test.want)
			}
		})
	}
}

func TestUpdateRejectsDisallowedTransition(t *testing.T) {
	tests := []struct {
		name string
		seed func(*fixture, Work) Work
		to   Status
	}{
		{
			name: "open cannot jump to review",
			seed: func(f *fixture, work Work) Work { return work },
			to:   StatusReview,
		},
		{
			name: "open cannot jump to done",
			seed: func(f *fixture, work Work) Work { return work },
			to:   StatusDone,
		},
		{
			name: "cancelled is terminal",
			seed: func(f *fixture, work Work) Work {
				return f.transition(work, StatusCancelled)
			},
			to: StatusInProgress,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			created := f.create(CreateInput{Title: "transition guard"})
			seeded := test.seed(f, created)
			_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
				WorkID:          seeded.WorkID,
				ExpectedVersion: seeded.Version,
				Actor:           testActor,
				Status:          statusPtr(test.to),
			})
			expectCode(t, err, CodeInvalidTransition)
		})
	}
}

// transition drives a plain status change on the fixture, failing the test when
// the state machine or a gate refuses it.
func (f *fixture) transition(work Work, target Status) Work {
	f.t.Helper()
	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           testActor,
		Status:          statusPtr(target),
	})
	if err != nil {
		f.t.Fatalf("UpdateWork(%s) error = %v", target, err)
	}
	return updated
}

func TestClaimBindsOwnerLeaseAndFreezesAcceptance(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "claim me", Acceptance: []string{"tests pass"}})
	worktree := f.worktree("claim-me")
	branch := "feat/claim-me"
	session := "session-claim-me"

	claimTime := f.clock.Now()
	claimed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Status:          statusPtr(StatusInProgress),
		WorktreePath:    &worktree,
		BranchName:      &branch,
		WorkerSessionID: &session,
	})
	if err != nil {
		t.Fatalf("UpdateWork(claim) error = %v", err)
	}

	if claimed.Status != StatusInProgress {
		t.Errorf("status = %q, want in_progress", claimed.Status)
	}
	if claimed.Owner != testActor {
		t.Errorf("owner = %q, want %q", claimed.Owner, testActor)
	}
	if claimed.WorktreePath != worktree {
		t.Errorf("worktree_path = %q, want %q", claimed.WorktreePath, worktree)
	}
	if claimed.BranchName != branch {
		t.Errorf("branch_name = %q, want %q", claimed.BranchName, branch)
	}
	if claimed.WorkerSessionID != session {
		t.Errorf("worker_session_id = %q, want %q", claimed.WorkerSessionID, session)
	}
	if !claimed.AcceptanceFrozen {
		t.Error("acceptance_frozen = false, want true after the claim")
	}
	if claimed.LeaseExpiresAt == nil {
		t.Fatal("lease_expires_at = nil, want the default lease")
	}
	wantLease := claimTime.Add(defaultLeaseTTL)
	if !claimed.LeaseExpiresAt.Equal(wantLease) {
		t.Errorf("lease_expires_at = %s, want %s", claimed.LeaseExpiresAt, wantLease)
	}
	if got := f.countEvents(created.WorkID, EventWorkClaimed); got != 1 {
		t.Errorf("work.claimed events = %d, want 1", got)
	}
}

func TestLeaseTTLValidation(t *testing.T) {
	tests := []struct {
		name    string
		ttl     time.Duration
		wantErr bool
	}{
		{name: "sub second is rejected", ttl: 500 * time.Millisecond, wantErr: true},
		{name: "one second is the floor", ttl: time.Second},
		{name: "default five minutes", ttl: defaultLeaseTTL},
		{name: "one day is the ceiling", ttl: 86400 * time.Second},
		{name: "beyond one day is rejected", ttl: 86401 * time.Second, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			created := f.create(CreateInput{Title: "lease bounds"})
			worktree := f.worktree("lease")
			ttl := test.ttl
			claimed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
				WorkID:          created.WorkID,
				ExpectedVersion: created.Version,
				Actor:           testActor,
				Status:          statusPtr(StatusInProgress),
				WorktreePath:    &worktree,
				LeaseTTL:        &ttl,
			})
			if test.wantErr {
				expectCode(t, err, CodeInvalidArgument)
				return
			}
			if err != nil {
				t.Fatalf("UpdateWork() error = %v", err)
			}
			if claimed.LeaseExpiresAt == nil {
				t.Fatal("lease_expires_at = nil")
			}
			want := f.clock.Now().Add(ttl)
			if !claimed.LeaseExpiresAt.Equal(want) {
				t.Errorf("lease_expires_at = %s, want %s", claimed.LeaseExpiresAt, want)
			}
		})
	}
}

func TestClaimConflictWhileLeaseIsActive(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "exclusive claim"})
	claimed := f.claim(created, "exclusive")

	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           "worker-z",
		Owner:           stringPtr("worker-z"),
		Status:          statusPtr(StatusInProgress),
	})
	structured := expectCode(t, err, CodeWorkAlreadyClaimed)
	if structured.Details["owner"] != testActor {
		t.Errorf("details owner = %v, want %q", structured.Details["owner"], testActor)
	}
	if got := f.reload(claimed.WorkID).Owner; got != testActor {
		t.Errorf("owner = %q, want the original holder", got)
	}
}

func TestClaimRenewalBySameOwnerExtendsLease(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "renew me"})
	claimed := f.claim(created, "renew")
	firstLease := *claimed.LeaseExpiresAt

	f.clock.Advance(2 * time.Minute)
	renewed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Status:          statusPtr(StatusInProgress),
	})
	if err != nil {
		t.Fatalf("UpdateWork(renew) error = %v", err)
	}
	if renewed.LeaseExpiresAt == nil {
		t.Fatal("lease_expires_at = nil after renewal")
	}
	if !renewed.LeaseExpiresAt.After(firstLease) {
		t.Errorf("lease_expires_at = %s, want later than %s", renewed.LeaseExpiresAt, firstLease)
	}
	if want := f.clock.Now().Add(defaultLeaseTTL); !renewed.LeaseExpiresAt.Equal(want) {
		t.Errorf("lease_expires_at = %s, want %s", renewed.LeaseExpiresAt, want)
	}
	if got := f.countEvents(created.WorkID, EventWorkLeaseRenewed); got != 1 {
		t.Errorf("work.lease_renewed events = %d, want 1", got)
	}
	if got := f.countEvents(created.WorkID, EventWorkClaimed); got != 1 {
		t.Errorf("work.claimed events = %d, want 1", got)
	}
}

func TestExpiredLeaseTakeover(t *testing.T) {
	tests := []struct {
		name     string
		takeover bool
		handoff  bool
		wantCode string
	}{
		{name: "expired lease without authorisation is refused", wantCode: CodeWorkAlreadyClaimed},
		{name: "expired lease with takeover flag is taken over", takeover: true},
		{name: "expired lease with handoff evidence is taken over", handoff: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			created := f.create(CreateInput{Title: "takeover"})
			claimed := f.claim(created, "takeover")
			f.clock.Advance(defaultLeaseTTL + time.Minute)

			evidence := []EvidenceInput{}
			if test.handoff {
				evidence = append(evidence, EvidenceInput{Kind: EvidenceHandoff, Summary: "handed over by worker-a"})
			}
			taken, err := f.svc.UpdateWork(f.ctx, UpdateInput{
				WorkID:          claimed.WorkID,
				ExpectedVersion: claimed.Version,
				Actor:           "worker-b",
				Owner:           stringPtr("worker-b"),
				Status:          statusPtr(StatusInProgress),
				Takeover:        test.takeover,
				Evidence:        evidence,
			})
			if test.wantCode != "" {
				structured := expectCode(t, err, test.wantCode)
				if structured.Details["takeover_required"] != true {
					t.Errorf("details = %v, want takeover_required", structured.Details)
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateWork(takeover) error = %v", err)
			}
			if taken.Owner != "worker-b" {
				t.Errorf("owner = %q, want worker-b", taken.Owner)
			}
			if taken.LeaseExpiresAt == nil || !taken.LeaseExpiresAt.After(f.clock.Now()) {
				t.Errorf("lease_expires_at = %v, want a fresh lease", taken.LeaseExpiresAt)
			}
		})
	}
}

func TestReleaseClearsClaim(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "release me"})
	claimed := f.claim(created, "release")

	released := f.transition(claimed, StatusOpen)
	if released.Owner != "" {
		t.Errorf("owner = %q, want empty after release", released.Owner)
	}
	if released.LeaseExpiresAt != nil {
		t.Errorf("lease_expires_at = %v, want nil after release", released.LeaseExpiresAt)
	}
	if released.WorkerSessionID != "" {
		t.Errorf("worker_session_id = %q, want empty after release", released.WorkerSessionID)
	}
	if !released.AcceptanceFrozen {
		t.Error("acceptance_frozen = false, want the criteria to stay frozen after release")
	}
	if got := f.countEvents(created.WorkID, EventWorkReleased); got != 1 {
		t.Errorf("work.released events = %d, want 1", got)
	}
}

func TestAcceptanceFreezeRequiresRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "frozen acceptance", Acceptance: []string{"unit tests pass"}})
	claimed := f.claim(created, "frozen")

	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Acceptance:      stringsPtr([]string{"unit tests pass", "race detector clean"}),
	})
	structured := expectCode(t, err, CodeAcceptanceFrozen)
	if structured.Details["frozen"] != true {
		t.Errorf("details = %v, want frozen", structured.Details)
	}

	changed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Acceptance:      stringsPtr([]string{"unit tests pass", "race detector clean"}),
		Evidence: []EvidenceInput{{
			Kind:    EvidenceRuling,
			Summary: "extra criterion agreed with the requester",
			Details: map[string]any{"topic": TopicAcceptanceChange, "decision": "add race detector", "rationale": "shared store"},
		}},
	})
	if err != nil {
		t.Fatalf("UpdateWork(acceptance change) error = %v", err)
	}
	if got, want := strings.Join(changed.Acceptance, "|"), "unit tests pass|race detector clean"; got != want {
		t.Errorf("acceptance = %q, want %q", got, want)
	}

	// Reordering the same criteria is not a change and needs no ruling.
	reordered, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          changed.WorkID,
		ExpectedVersion: changed.Version,
		Actor:           testActor,
		Acceptance:      stringsPtr([]string{"race detector clean", "unit tests pass"}),
	})
	if err != nil {
		t.Fatalf("UpdateWork(reorder) error = %v", err)
	}
	if len(reordered.Acceptance) != 2 {
		t.Errorf("acceptance = %v, want two criteria", reordered.Acceptance)
	}
}

func TestAcceptanceIsMutableWhileOpen(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "open acceptance", Acceptance: []string{"first"}})
	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Acceptance:      stringsPtr([]string{"second"}),
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}
	if got := strings.Join(updated.Acceptance, ","); got != "second" {
		t.Errorf("acceptance = %q, want second", got)
	}
}

func TestBlockedWorkIsNotHeldExclusively(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "blocked claim"})
	claimed := f.claim(created, "blocked")
	blocked := f.transition(claimed, StatusBlocked)

	if blocked.Owner != testActor {
		t.Fatalf("owner = %q, want %q while blocked", blocked.Owner, testActor)
	}
	taken, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          blocked.WorkID,
		ExpectedVersion: blocked.Version,
		Actor:           "worker-b",
		Owner:           stringPtr("worker-b"),
		Status:          statusPtr(StatusInProgress),
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}
	if taken.Owner != "worker-b" {
		t.Errorf("owner = %q, want worker-b to take over a blocked item", taken.Owner)
	}
	if taken.Status != StatusInProgress {
		t.Errorf("status = %q, want in_progress", taken.Status)
	}
}

func TestCancelRecordsResolution(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "cancel me"})
	cancelled := f.transition(created, StatusCancelled)
	if cancelled.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled", cancelled.Status)
	}
	if cancelled.Resolution != "cancelled" {
		t.Errorf("resolution = %q, want cancelled", cancelled.Resolution)
	}
	if got := f.countEvents(created.WorkID, EventWorkStatusChanged); got != 1 {
		t.Errorf("work.status_changed events = %d, want 1", got)
	}
}
