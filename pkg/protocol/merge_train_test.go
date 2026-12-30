package protocol

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// mergeTrainItem is the queued item every merge train test starts from.
func mergeTrainItem() MergeTrainItem {
	started := refTime().Add(time.Minute)
	return MergeTrainItem{
		PullRequestNumber: 42,
		HeadSHA:           strings.Repeat("a", 40),
		BranchName:        "feat/merge-train",
		Title:             "Add the merge train contract",
		Author:            "worker",
		WorkID:            "hex-tile-7",
		State:             MergeTrainStateQueued,
		EnqueuedAt:        refTime(),
		StartedAt:         &started,
		Attempts:          1,
	}
}

// finishedMergeTrainItem returns the base item moved to state at the given
// offset after the reference time.
func finishedMergeTrainItem(state MergeTrainItemState, offset time.Duration) MergeTrainItem {
	item := mergeTrainItem()
	finished := refTime().Add(offset)
	item.State = state
	item.FinishedAt = &finished
	return item
}

// mergeTrainSnapshotWith returns a valid snapshot holding count queued items.
func mergeTrainSnapshotWith(count int) MergeTrainSnapshot {
	items := make([]MergeTrainItem, 0, count)
	for i := 0; i < count; i++ {
		item := mergeTrainItem()
		item.PullRequestNumber = 100 + i
		items = append(items, item)
	}
	return MergeTrainSnapshot{
		TrainID:    "train_01",
		BaseBranch: "main",
		Policy:     DefaultMergeTrainPolicy(),
		Items:      items,
		UpdatedAt:  refTime(),
	}
}

// inFlightMergeTrainItem returns the base item working in state for one pull
// request, so a test can fill a batch with the items the train is handling now.
func inFlightMergeTrainItem(state MergeTrainItemState, prNumber int) MergeTrainItem {
	item := mergeTrainItem()
	item.PullRequestNumber = prNumber
	item.State = state
	return item
}

// workingSnapshotWith returns a valid snapshot holding count items the train is
// working on right now, spread over the three working states.
func workingSnapshotWith(count int) MergeTrainSnapshot {
	snapshot := mergeTrainSnapshotWith(0)
	working := []MergeTrainItemState{
		MergeTrainStateRebasing, MergeTrainStateTesting, MergeTrainStateMerging,
	}
	for i := 0; i < count; i++ {
		snapshot.Items = append(snapshot.Items, inFlightMergeTrainItem(working[i%len(working)], 100+i))
	}
	return snapshot
}

func TestMergeTrainItemState(t *testing.T) {
	t.Run("accessors", func(t *testing.T) {
		assertEnumAccessors(t, mergeTrainItemStates, MergeTrainItemStateValues,
			MergeTrainItemState.IsValid, MergeTrainItemState.Validate)
	})

	t.Run("frozen spellings", func(t *testing.T) {
		want := []MergeTrainItemState{
			MergeTrainStateQueued, MergeTrainStateRebasing, MergeTrainStateTesting,
			MergeTrainStateMerging, MergeTrainStateMerged, MergeTrainStateConflict,
			MergeTrainStateChecksFailed, MergeTrainStateScopeViolation, MergeTrainStateCanceled,
		}
		if got := MergeTrainItemStateValues(); !reflect.DeepEqual(got, want) {
			t.Fatalf("MergeTrainItemStateValues() = %v, want %v", got, want)
		}
		spellings := map[MergeTrainItemState]string{
			MergeTrainStateQueued:         "queued",
			MergeTrainStateRebasing:       "rebasing",
			MergeTrainStateTesting:        "testing",
			MergeTrainStateMerging:        "merging",
			MergeTrainStateMerged:         "merged",
			MergeTrainStateConflict:       "conflict",
			MergeTrainStateChecksFailed:   "checks_failed",
			MergeTrainStateScopeViolation: "scope_violation",
			MergeTrainStateCanceled:       "canceled",
		}
		for state, spelling := range spellings {
			if string(state) != spelling {
				t.Errorf("state spelling = %q, want %q", string(state), spelling)
			}
		}
	})

	t.Run("terminal states", func(t *testing.T) {
		cases := []struct {
			state MergeTrainItemState
			want  bool
		}{
			{state: MergeTrainStateQueued, want: false},
			{state: MergeTrainStateRebasing, want: false},
			{state: MergeTrainStateTesting, want: false},
			{state: MergeTrainStateMerging, want: false},
			{state: MergeTrainStateMerged, want: true},
			{state: MergeTrainStateConflict, want: true},
			{state: MergeTrainStateChecksFailed, want: true},
			{state: MergeTrainStateScopeViolation, want: true},
			{state: MergeTrainStateCanceled, want: true},
		}
		for _, tc := range cases {
			if got := tc.state.IsTerminal(); got != tc.want {
				t.Errorf("%q.IsTerminal() = %v, want %v", tc.state, got, tc.want)
			}
		}
	})

	t.Run("in flight states", func(t *testing.T) {
		cases := []struct {
			state MergeTrainItemState
			want  bool
		}{
			{state: MergeTrainStateQueued, want: false},
			{state: MergeTrainStateRebasing, want: true},
			{state: MergeTrainStateTesting, want: true},
			{state: MergeTrainStateMerging, want: true},
			{state: MergeTrainStateMerged, want: false},
			{state: MergeTrainStateConflict, want: false},
			{state: MergeTrainStateChecksFailed, want: false},
			{state: MergeTrainStateScopeViolation, want: false},
			{state: MergeTrainStateCanceled, want: false},
		}
		for _, tc := range cases {
			if got := tc.state.IsInFlight(); got != tc.want {
				t.Errorf("%q.IsInFlight() = %v, want %v", tc.state, got, tc.want)
			}
			if tc.state.IsInFlight() && tc.state.IsTerminal() {
				t.Errorf("%q is both in flight and terminal", tc.state)
			}
		}
	})

	t.Run("failure states", func(t *testing.T) {
		cases := []struct {
			state MergeTrainItemState
			want  bool
		}{
			{state: MergeTrainStateQueued, want: false},
			{state: MergeTrainStateMerging, want: false},
			{state: MergeTrainStateMerged, want: false},
			{state: MergeTrainStateConflict, want: true},
			{state: MergeTrainStateChecksFailed, want: true},
			{state: MergeTrainStateScopeViolation, want: true},
			{state: MergeTrainStateCanceled, want: false},
		}
		for _, tc := range cases {
			if got := tc.state.IsFailure(); got != tc.want {
				t.Errorf("%q.IsFailure() = %v, want %v", tc.state, got, tc.want)
			}
		}
	})
}

func TestMergeMethod(t *testing.T) {
	t.Run("accessors", func(t *testing.T) {
		assertEnumAccessors(t, mergeMethods, MergeMethodValues, MergeMethod.IsValid, MergeMethod.Validate)
	})

	t.Run("frozen spellings", func(t *testing.T) {
		want := []MergeMethod{MergeMethodSquash, MergeMethodMerge, MergeMethodRebase}
		if got := MergeMethodValues(); !reflect.DeepEqual(got, want) {
			t.Fatalf("MergeMethodValues() = %v, want %v", got, want)
		}
		spellings := map[MergeMethod]string{
			MergeMethodSquash: "squash",
			MergeMethodMerge:  "merge",
			MergeMethodRebase: "rebase",
		}
		for method, spelling := range spellings {
			if string(method) != spelling {
				t.Errorf("merge method spelling = %q, want %q", string(method), spelling)
			}
		}
	})
}

// mergeTrainPolicyDefault is the policy every policy test compares against.
func mergeTrainPolicyDefault() MergeTrainPolicy {
	return MergeTrainPolicy{
		MaxBatchSize:           6,
		MergeMethod:            MergeMethodSquash,
		DeleteBranchAfterMerge: boolPointer(true),
		RebaseTimeoutSeconds:   600,
	}
}

func TestMergeTrainPolicyDefaults(t *testing.T) {
	t.Run("default policy", func(t *testing.T) {
		got := DefaultMergeTrainPolicy()
		want := mergeTrainPolicyDefault()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DefaultMergeTrainPolicy() = %+v, want %+v", got, want)
		}
		if !got.DeleteBranchAfterMergeEnabled() {
			t.Fatal("DeleteBranchAfterMergeEnabled() = false, want true")
		}
		requireValid(t, got.Validate())
	})

	t.Run("zero value resolves to the defaults", func(t *testing.T) {
		var p MergeTrainPolicy
		if !p.DeleteBranchAfterMergeEnabled() {
			t.Fatal("zero value DeleteBranchAfterMergeEnabled() = false, want true")
		}
		requireValid(t, p.Validate())

		n := p.Normalize()
		want := mergeTrainPolicyDefault()
		if !reflect.DeepEqual(n, want) {
			t.Fatalf("Normalize() = %+v, want %+v", n, want)
		}
		if p.MaxBatchSize != 0 || p.DeleteBranchAfterMerge != nil {
			t.Fatal("Normalize() must not mutate the receiver")
		}
	})

	t.Run("declared constants", func(t *testing.T) {
		checks := []struct {
			name string
			got  int
			want int
		}{
			{"DefaultMergeTrainMaxBatchSize", DefaultMergeTrainMaxBatchSize, 6},
			{"MinMergeTrainMaxBatchSize", MinMergeTrainMaxBatchSize, 1},
			{"MaxMergeTrainMaxBatchSize", MaxMergeTrainMaxBatchSize, 32},
			{"DefaultRebaseTimeoutSeconds", DefaultRebaseTimeoutSeconds, 600},
		}
		for _, tc := range checks {
			if tc.got != tc.want {
				t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.want)
			}
		}
		if DefaultMergeMethod != MergeMethodSquash {
			t.Errorf("DefaultMergeMethod = %q, want %q", DefaultMergeMethod, MergeMethodSquash)
		}
		if !DefaultDeleteBranchAfterMerge {
			t.Error("DefaultDeleteBranchAfterMerge = false, want true")
		}
	})
}

func TestMergeTrainPolicyBatchBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int
	}{
		{name: "zero uses the default", in: 0, want: DefaultMergeTrainMaxBatchSize},
		{name: "minimum stays", in: MinMergeTrainMaxBatchSize, want: MinMergeTrainMaxBatchSize},
		{name: "default stays", in: DefaultMergeTrainMaxBatchSize, want: DefaultMergeTrainMaxBatchSize},
		{name: "ceiling stays", in: MaxMergeTrainMaxBatchSize, want: MaxMergeTrainMaxBatchSize},
		{name: "one above the ceiling clamps", in: MaxMergeTrainMaxBatchSize + 1, want: MaxMergeTrainMaxBatchSize},
		{name: "far above the ceiling clamps", in: 1024, want: MaxMergeTrainMaxBatchSize},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := MergeTrainPolicy{MaxBatchSize: tc.in}
			normalized := policy.Normalize()
			if normalized.MaxBatchSize != tc.want {
				t.Fatalf("Normalize().MaxBatchSize = %d, want %d", normalized.MaxBatchSize, tc.want)
			}
			if policy.MaxBatchSize != tc.in {
				t.Fatal("Normalize() must not mutate the receiver")
			}
			requireValid(t, policy.Validate())
		})
	}

	t.Run("a negative batch is rejected instead of clamped", func(t *testing.T) {
		policy := MergeTrainPolicy{MaxBatchSize: -1}
		if got := policy.Normalize().MaxBatchSize; got != -1 {
			t.Fatalf("Normalize().MaxBatchSize = %d, want -1", got)
		}
		requireFieldViolation(t, policy.Validate(), "maxBatchSize")
	})
}

func TestMergeTrainPolicyValidate(t *testing.T) {
	t.Run("valid policies", func(t *testing.T) {
		cases := []struct {
			name   string
			policy MergeTrainPolicy
		}{
			{name: "default", policy: DefaultMergeTrainPolicy()},
			{name: "rebase merges keep the branch", policy: MergeTrainPolicy{
				MaxBatchSize:           2,
				MergeMethod:            MergeMethodRebase,
				DeleteBranchAfterMerge: boolPointer(false),
				RebaseTimeoutSeconds:   MinResourceSeconds,
			}},
			{name: "merge commits with the longest rebase budget", policy: MergeTrainPolicy{
				MaxBatchSize:         MaxMergeTrainMaxBatchSize,
				MergeMethod:          MergeMethodMerge,
				RebaseTimeoutSeconds: MaxResourceSeconds,
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				requireValid(t, tc.policy.Validate())
			})
		}
	})

	t.Run("invalid policies", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*MergeTrainPolicy)
			field  string
		}{
			{name: "negative batch", mutate: func(p *MergeTrainPolicy) { p.MaxBatchSize = -2 }, field: "maxBatchSize"},
			{name: "unknown merge method", mutate: func(p *MergeTrainPolicy) {
				p.MergeMethod = MergeMethod("octopus")
			}, field: "mergeMethod"},
			{name: "merge method with the wrong case", mutate: func(p *MergeTrainPolicy) {
				p.MergeMethod = MergeMethod("Squash")
			}, field: "mergeMethod"},
			{name: "negative rebase timeout", mutate: func(p *MergeTrainPolicy) { p.RebaseTimeoutSeconds = -1 }, field: "rebaseTimeoutSeconds"},
			{name: "rebase timeout above the ceiling", mutate: func(p *MergeTrainPolicy) {
				p.RebaseTimeoutSeconds = MaxResourceSeconds + 1
			}, field: "rebaseTimeoutSeconds"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				policy := DefaultMergeTrainPolicy()
				tc.mutate(&policy)
				requireFieldViolation(t, policy.Validate(), tc.field)
			})
		}
	})
}

func TestMergeTrainPolicyJSON(t *testing.T) {
	t.Run("empty object decodes to the defaults", func(t *testing.T) {
		var policy MergeTrainPolicy
		if err := unmarshalJSON(t, `{}`, &policy); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !policy.DeleteBranchAfterMergeEnabled() {
			t.Fatal("omitted flag must resolve to true")
		}
		normalized := policy.Normalize()
		want := mergeTrainPolicyDefault()
		if !reflect.DeepEqual(normalized, want) {
			t.Fatalf("Normalize() after {} = %+v, want %+v", normalized, want)
		}
		requireValid(t, normalized.Validate())
	})

	t.Run("explicit false is distinguishable from unset", func(t *testing.T) {
		var policy MergeTrainPolicy
		if err := unmarshalJSON(t, `{"deleteBranchAfterMerge":false}`, &policy); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if policy.DeleteBranchAfterMerge == nil {
			t.Fatal("flag = nil, want an explicit false pointer")
		}
		if policy.DeleteBranchAfterMergeEnabled() {
			t.Fatal("explicit false must stay false")
		}
		if policy.Normalize().DeleteBranchAfterMergeEnabled() {
			t.Fatal("Normalize() must keep an explicit false")
		}
		requireValid(t, policy.Validate())
	})

	t.Run("partial object keeps the omitted defaults", func(t *testing.T) {
		var policy MergeTrainPolicy
		if err := unmarshalJSON(t, `{"maxBatchSize":3,"mergeMethod":"rebase"}`, &policy); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		normalized := policy.Normalize()
		if normalized.MaxBatchSize != 3 || normalized.MergeMethod != MergeMethodRebase {
			t.Fatalf("Normalize() = %+v, want batch 3 and rebase", normalized)
		}
		if normalized.RebaseTimeoutSeconds != DefaultRebaseTimeoutSeconds {
			t.Fatalf("Normalize().RebaseTimeoutSeconds = %d, want %d",
				normalized.RebaseTimeoutSeconds, DefaultRebaseTimeoutSeconds)
		}
		requireValid(t, normalized.Validate())
	})
}

func TestMergeTrainItemValidate(t *testing.T) {
	t.Run("valid items", func(t *testing.T) {
		merged := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
		merged.MergeCommitSHA = strings.Repeat("b", 40)

		conflict := finishedMergeTrainItem(MergeTrainStateConflict, 2*time.Minute)
		conflict.Reason = "rebase conflicted in pkg/protocol/merge_train.go"

		checksFailed := finishedMergeTrainItem(MergeTrainStateChecksFailed, 2*time.Minute)
		checksFailed.Reason = "go test ./pkg/protocol/... failed"

		scopeViolation := finishedMergeTrainItem(MergeTrainStateScopeViolation, 2*time.Minute)
		scopeViolation.Reason = "touched files outside the declared scope"
		scopeViolation.ScopeViolations = []string{"apps/desktop/internal/studio/pullrequests.go"}

		canceled := finishedMergeTrainItem(MergeTrainStateCanceled, 2*time.Minute)

		rebasing := mergeTrainItem()
		rebasing.State = MergeTrainStateRebasing
		rebasing.StartedAt = nil

		merging := mergeTrainItem()
		merging.State = MergeTrainStateMerging

		cases := []struct {
			name string
			item MergeTrainItem
		}{
			{name: "queued", item: mergeTrainItem()},
			{name: "rebasing without a start time", item: rebasing},
			{name: "merging", item: merging},
			{name: "merged", item: merged},
			{name: "conflict", item: conflict},
			{name: "checks failed", item: checksFailed},
			{name: "scope violation", item: scopeViolation},
			{name: "canceled", item: canceled},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				requireValid(t, tc.item.Validate())
			})
		}
	})

	t.Run("invalid items", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*MergeTrainItem)
			field  string
		}{
			{name: "missing pull request number", mutate: func(it *MergeTrainItem) { it.PullRequestNumber = 0 }, field: "pullRequestNumber"},
			{name: "negative pull request number", mutate: func(it *MergeTrainItem) { it.PullRequestNumber = -7 }, field: "pullRequestNumber"},
			{name: "missing head sha", mutate: func(it *MergeTrainItem) { it.HeadSHA = " " }, field: "headSha"},
			{name: "missing branch", mutate: func(it *MergeTrainItem) { it.BranchName = "" }, field: "branchName"},
			{name: "unknown state", mutate: func(it *MergeTrainItem) { it.State = MergeTrainItemState("staging") }, field: "state"},
			{name: "missing state", mutate: func(it *MergeTrainItem) { it.State = "" }, field: "state"},
			{name: "missing enqueue time", mutate: func(it *MergeTrainItem) { it.EnqueuedAt = time.Time{} }, field: "enqueuedAt"},
			{name: "negative attempts", mutate: func(it *MergeTrainItem) { it.Attempts = -1 }, field: "attempts"},
			{name: "started before enqueue", mutate: func(it *MergeTrainItem) {
				earlier := refTime().Add(-time.Minute)
				it.StartedAt = &earlier
			}, field: "startedAt"},
			{name: "merged without a merge commit", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(2 * time.Minute)
				it.State = MergeTrainStateMerged
				it.FinishedAt = &finished
			}, field: "mergeCommitSha"},
			{name: "merged without a finish time", mutate: func(it *MergeTrainItem) {
				it.State = MergeTrainStateMerged
				it.MergeCommitSHA = strings.Repeat("b", 40)
			}, field: "finishedAt"},
			{name: "conflict without a reason", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(2 * time.Minute)
				it.State = MergeTrainStateConflict
				it.FinishedAt = &finished
			}, field: "reason"},
			{name: "checks failed without a reason", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(2 * time.Minute)
				it.State = MergeTrainStateChecksFailed
				it.FinishedAt = &finished
				it.Reason = " "
			}, field: "reason"},
			{name: "scope violation without paths", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(2 * time.Minute)
				it.State = MergeTrainStateScopeViolation
				it.FinishedAt = &finished
				it.Reason = "touched files outside the declared scope"
			}, field: "scopeViolations"},
			{name: "scope violation with an empty path", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(2 * time.Minute)
				it.State = MergeTrainStateScopeViolation
				it.FinishedAt = &finished
				it.Reason = "touched files outside the declared scope"
				it.ScopeViolations = []string{"  "}
			}, field: "scopeViolations[0]"},
			{name: "finished before it started", mutate: func(it *MergeTrainItem) {
				finished := refTime().Add(30 * time.Second)
				it.State = MergeTrainStateCanceled
				it.FinishedAt = &finished
			}, field: "finishedAt"},
			{name: "zero finish time", mutate: func(it *MergeTrainItem) {
				zero := time.Time{}
				it.State = MergeTrainStateCanceled
				it.FinishedAt = &zero
			}, field: "finishedAt"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				item := mergeTrainItem()
				tc.mutate(&item)
				requireFieldViolation(t, item.Validate(), tc.field)
			})
		}
	})
}

func TestMergeTrainItemJSONRoundTrip(t *testing.T) {
	t.Run("round trip keeps every field", func(t *testing.T) {
		item := finishedMergeTrainItem(MergeTrainStateScopeViolation, 2*time.Minute)
		item.Reason = "touched files outside the declared scope"
		item.ScopeViolations = []string{
			"apps/desktop/internal/studio/pullrequests.go",
			"honeycomb/pkg/client/client.go",
		}
		out := assertJSONRoundTrip(t, item)
		if !reflect.DeepEqual(out, item) {
			t.Fatalf("round trip = %+v, want %+v", out, item)
		}
		requireJSONKeys(t, item, "pullRequestNumber", "headSha", "branchName", "title",
			"author", "workId", "state", "enqueuedAt", "startedAt", "finishedAt",
			"attempts", "reason", "scopeViolations")
		requireValid(t, out.Validate())
	})

	t.Run("merged item keeps the landing commit", func(t *testing.T) {
		item := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
		item.MergeCommitSHA = strings.Repeat("b", 40)
		out := assertJSONRoundTrip(t, item)
		if !reflect.DeepEqual(out, item) {
			t.Fatalf("round trip = %+v, want %+v", out, item)
		}
		if out.MergeCommitSHA != item.MergeCommitSHA {
			t.Fatalf("MergeCommitSHA = %q, want %q", out.MergeCommitSHA, item.MergeCommitSHA)
		}
		requireValid(t, out.Validate())
	})

	t.Run("wire names decode into the contract", func(t *testing.T) {
		var decoded MergeTrainItem
		data := `{"pullRequestNumber":7,"headSha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","branchName":"fix/steer","title":"Fix the steer contract","author":"worker","workId":"hex-tile-7","state":"merged","enqueuedAt":"2026-03-04T05:06:07Z","startedAt":"2026-03-04T05:07:07Z","finishedAt":"2026-03-04T05:08:07Z","mergeCommitSha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","attempts":2}`
		if err := unmarshalJSON(t, data, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if decoded.PullRequestNumber != 7 || decoded.State != MergeTrainStateMerged {
			t.Fatalf("decoded = %+v, want pull request 7 in state merged", decoded)
		}
		if decoded.StartedAt == nil || decoded.FinishedAt == nil {
			t.Fatalf("decoded timestamps = %v, %v, want both set", decoded.StartedAt, decoded.FinishedAt)
		}
		if !decoded.StartedAt.Equal(refTime().Add(time.Minute)) ||
			!decoded.FinishedAt.Equal(refTime().Add(2*time.Minute)) {
			t.Fatalf("decoded timestamps = %v, %v", decoded.StartedAt, decoded.FinishedAt)
		}
		requireValid(t, decoded.Validate())
	})
}

func TestMergeTrainSnapshotValidate(t *testing.T) {
	t.Run("valid snapshot", func(t *testing.T) {
		requireValid(t, mergeTrainSnapshotWith(DefaultMergeTrainMaxBatchSize).Validate())
	})

	t.Run("an empty train is valid", func(t *testing.T) {
		requireValid(t, mergeTrainSnapshotWith(0).Validate())
	})

	t.Run("batch size counts only items in flight", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(DefaultMergeTrainMaxBatchSize)
		for i := 0; i < 3; i++ {
			merged := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
			merged.PullRequestNumber = 500 + i
			merged.MergeCommitSHA = strings.Repeat("c", 40)
			snapshot.Items = append(snapshot.Items, merged)
		}
		requireValid(t, snapshot.Validate())
	})

	t.Run("a full batch is valid", func(t *testing.T) {
		requireValid(t, workingSnapshotWith(DefaultMergeTrainMaxBatchSize).Validate())
	})

	t.Run("one item above the batch size is rejected", func(t *testing.T) {
		snapshot := workingSnapshotWith(DefaultMergeTrainMaxBatchSize + 1)
		requireFieldViolation(t, snapshot.Validate(), "items")
	})

	t.Run("the policy batch size caps the train", func(t *testing.T) {
		snapshot := workingSnapshotWith(3)
		snapshot.Policy.MaxBatchSize = 2
		requireFieldViolation(t, snapshot.Validate(), "items")
	})

	t.Run("a queue longer than the batch size is valid", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(DefaultMergeTrainMaxBatchSize * 3)
		requireValid(t, snapshot.Validate())
	})

	t.Run("queued items do not count against the batch size", func(t *testing.T) {
		snapshot := workingSnapshotWith(DefaultMergeTrainMaxBatchSize)
		for i := 0; i < 5; i++ {
			item := mergeTrainItem()
			item.PullRequestNumber = 700 + i
			snapshot.Items = append(snapshot.Items, item)
		}
		requireValid(t, snapshot.Validate())
	})

	t.Run("a full batch with a queue and history is valid", func(t *testing.T) {
		snapshot := workingSnapshotWith(2)
		snapshot.Policy.MaxBatchSize = 2
		merged := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
		merged.PullRequestNumber = 900
		merged.MergeCommitSHA = strings.Repeat("c", 40)
		snapshot.Items = append([]MergeTrainItem{merged}, snapshot.Items...)
		for i := 0; i < 4; i++ {
			item := mergeTrainItem()
			item.PullRequestNumber = 800 + i
			snapshot.Items = append(snapshot.Items, item)
		}
		requireValid(t, snapshot.Validate())
	})

	t.Run("a duplicate pull request is rejected", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(2)
		snapshot.Items[1].PullRequestNumber = snapshot.Items[0].PullRequestNumber
		requireFieldViolation(t, snapshot.Validate(), "items[1].pullRequestNumber")
	})

	t.Run("a queued retry duplicates an item in flight", func(t *testing.T) {
		snapshot := workingSnapshotWith(1)
		retry := mergeTrainItem()
		retry.PullRequestNumber = snapshot.Items[0].PullRequestNumber
		snapshot.Items = append(snapshot.Items, retry)
		requireFieldViolation(t, snapshot.Validate(), "items[1].pullRequestNumber")
	})

	t.Run("a pull request keeps its terminal history", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(1)
		merged := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
		merged.MergeCommitSHA = strings.Repeat("c", 40)
		failed := finishedMergeTrainItem(MergeTrainStateChecksFailed, 3*time.Minute)
		failed.Reason = "unit tests failed"
		snapshot.Items = append([]MergeTrainItem{merged, failed}, snapshot.Items...)
		requireValid(t, snapshot.Validate())
	})

	t.Run("a pull request may not hold two items in flight", func(t *testing.T) {
		snapshot := workingSnapshotWith(2)
		snapshot.Items[1].PullRequestNumber = snapshot.Items[0].PullRequestNumber
		requireFieldViolation(t, snapshot.Validate(), "items[1].pullRequestNumber")
	})

	t.Run("invalid items are reported under their index", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(2)
		snapshot.Items[0].State = MergeTrainItemState("staging")
		requireFieldViolation(t, snapshot.Validate(), "items[0].state")
	})

	t.Run("an invalid policy is reported under the policy prefix", func(t *testing.T) {
		snapshot := mergeTrainSnapshotWith(1)
		snapshot.Policy.MergeMethod = MergeMethod("octopus")
		requireFieldViolation(t, snapshot.Validate(), "policy.mergeMethod")
	})

	t.Run("missing snapshot fields", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*MergeTrainSnapshot)
			field  string
		}{
			{name: "missing train id", mutate: func(s *MergeTrainSnapshot) { s.TrainID = " " }, field: "trainId"},
			{name: "missing base branch", mutate: func(s *MergeTrainSnapshot) { s.BaseBranch = "" }, field: "baseBranch"},
			{name: "missing update time", mutate: func(s *MergeTrainSnapshot) { s.UpdatedAt = time.Time{} }, field: "updatedAt"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				snapshot := mergeTrainSnapshotWith(1)
				tc.mutate(&snapshot)
				requireFieldViolation(t, snapshot.Validate(), tc.field)
			})
		}
	})
}

func TestMergeTrainSnapshotNormalize(t *testing.T) {
	snapshot := mergeTrainSnapshotWith(2)
	snapshot.Policy = MergeTrainPolicy{MaxBatchSize: MaxMergeTrainMaxBatchSize + 10}

	normalized := snapshot.Normalize()
	if normalized.Policy.MaxBatchSize != MaxMergeTrainMaxBatchSize {
		t.Fatalf("Normalize().Policy.MaxBatchSize = %d, want %d",
			normalized.Policy.MaxBatchSize, MaxMergeTrainMaxBatchSize)
	}
	if normalized.Policy.MergeMethod != DefaultMergeMethod {
		t.Fatalf("Normalize().Policy.MergeMethod = %q, want %q",
			normalized.Policy.MergeMethod, DefaultMergeMethod)
	}
	if !normalized.Policy.DeleteBranchAfterMergeEnabled() {
		t.Fatal("Normalize().Policy.DeleteBranchAfterMergeEnabled() = false, want true")
	}
	if normalized.Policy.RebaseTimeoutSeconds != DefaultRebaseTimeoutSeconds {
		t.Fatalf("Normalize().Policy.RebaseTimeoutSeconds = %d, want %d",
			normalized.Policy.RebaseTimeoutSeconds, DefaultRebaseTimeoutSeconds)
	}
	if snapshot.Policy.MaxBatchSize != MaxMergeTrainMaxBatchSize+10 {
		t.Fatal("Normalize() must not mutate the receiver policy")
	}
	if snapshot.Policy.DeleteBranchAfterMerge != nil {
		t.Fatal("Normalize() must not mutate the receiver policy flag")
	}

	normalized.Items[0].PullRequestNumber = 999
	if snapshot.Items[0].PullRequestNumber == 999 {
		t.Fatal("Normalize() must copy the item list")
	}
}

func TestMergeTrainSnapshotJSONRoundTrip(t *testing.T) {
	snapshot := mergeTrainSnapshotWith(2)
	snapshot.Policy.MergeMethod = MergeMethodRebase
	snapshot.Policy.DeleteBranchAfterMerge = boolPointer(false)
	snapshot.Items[1].State = MergeTrainStateMerging

	merged := finishedMergeTrainItem(MergeTrainStateMerged, 2*time.Minute)
	merged.PullRequestNumber = 77
	merged.MergeCommitSHA = strings.Repeat("c", 40)
	snapshot.Items = append(snapshot.Items, merged)

	out := assertJSONRoundTrip(t, snapshot)
	if !reflect.DeepEqual(out, snapshot) {
		t.Fatalf("round trip = %+v, want %+v", out, snapshot)
	}
	requireJSONKeys(t, snapshot, "trainId", "baseBranch", "policy", "items", "updatedAt")
	requireValid(t, out.Validate())
}
