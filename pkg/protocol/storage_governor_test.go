package protocol

import (
	"context"
	"testing"
	"time"
)

func TestStorageEnums(t *testing.T) {
	t.Run("StorageClass", func(t *testing.T) {
		assertEnumAccessors(t, storageClasses, StorageClassValues, StorageClass.IsValid, StorageClass.Validate)
	})
	t.Run("StorageProtectionKind", func(t *testing.T) {
		assertEnumAccessors(t, storageProtectionKinds, StorageProtectionKindValues,
			StorageProtectionKind.IsValid, StorageProtectionKind.Validate)
	})
	t.Run("StoragePressure", func(t *testing.T) {
		assertEnumAccessors(t, storagePressures, StoragePressureValues, StoragePressure.IsValid, StoragePressure.Validate)
	})
}

func TestStorageClassCollectable(t *testing.T) {
	t.Run("the database and the secret store are never collected", func(t *testing.T) {
		if StorageClassDatabase.Collectable() {
			t.Fatalf("the database is compacted by its store, not collected")
		}
		if StorageClassSecrets.Collectable() {
			t.Fatalf("the secret store is never collected")
		}
	})
	t.Run("the scratch classes are collectable", func(t *testing.T) {
		for _, class := range []StorageClass{
			StorageClassWorktree, StorageClassCache, StorageClassLogs, StorageClassArtifacts, StorageClassTemp,
		} {
			if !class.Collectable() {
				t.Fatalf("class %q should be collectable", class)
			}
		}
	})
}

func TestStorageQuotaValidate(t *testing.T) {
	quota := StorageQuota{
		Class:          StorageClassCache,
		SoftLimitBytes: 4 << 30,
		HardLimitBytes: 8 << 30,
		MinKeepBytes:   256 << 20,
	}

	t.Run("a quota validates", func(t *testing.T) {
		requireValid(t, quota.Validate())
	})

	t.Run("the hard limit never sits below the soft limit", func(t *testing.T) {
		broken := quota
		broken.HardLimitBytes = 2 << 30
		requireFieldViolation(t, broken.Validate(), "hardLimitBytes")
	})

	t.Run("the kept floor never exceeds the soft limit", func(t *testing.T) {
		broken := quota
		broken.MinKeepBytes = 6 << 30
		requireFieldViolation(t, broken.Validate(), "minKeepBytes")
	})

	t.Run("the soft limit is required", func(t *testing.T) {
		broken := quota
		broken.SoftLimitBytes = 0
		requireFieldViolation(t, broken.Validate(), "softLimitBytes")
	})

	t.Run("an unlimited class is allowed", func(t *testing.T) {
		unlimited := quota
		unlimited.HardLimitBytes = 0
		requireValid(t, unlimited.Validate())
	})

	t.Run("an unknown class is refused", func(t *testing.T) {
		broken := quota
		broken.Class = "snapshots"
		requireFieldViolation(t, broken.Validate(), "class")
	})
}

func TestStorageUsageValidate(t *testing.T) {
	usage := StorageUsage{
		Class:            StorageClassCache,
		Bytes:            2 << 30,
		Files:            1200,
		LimitBytes:       8 << 30,
		Percent:          25,
		ReclaimableBytes: 1 << 30,
		UpdatedAt:        refTime(),
	}

	t.Run("a usage entry validates", func(t *testing.T) {
		requireValid(t, usage.Validate())
	})

	t.Run("reclaimable bytes never exceed the usage", func(t *testing.T) {
		broken := usage
		broken.ReclaimableBytes = 3 << 30
		requireFieldViolation(t, broken.Validate(), "reclaimableBytes")
	})

	t.Run("a class without a limit reports no percentage", func(t *testing.T) {
		unlimited := usage
		unlimited.LimitBytes = 0
		unlimited.Percent = 0
		requireValid(t, unlimited.Validate())
		unlimited.Percent = 12
		requireFieldViolation(t, unlimited.Validate(), "percent")
	})

	t.Run("the never collected classes report nothing reclaimable", func(t *testing.T) {
		for _, class := range []StorageClass{StorageClassDatabase, StorageClassSecrets} {
			entry := usage
			entry.Class = class
			entry.ReclaimableBytes = 0
			requireValid(t, entry.Validate())
			entry.ReclaimableBytes = 1 << 20
			requireFieldViolation(t, entry.Validate(), "reclaimableBytes")
		}
	})

	t.Run("a percentage above a hundred is refused", func(t *testing.T) {
		broken := usage
		broken.Percent = 140
		requireFieldViolation(t, broken.Validate(), "percent")
	})
}

// testUsageSnapshot returns a snapshot whose totals add up.
func testUsageSnapshot() StorageUsageSnapshot {
	cache := StorageUsage{
		Class: StorageClassCache, Bytes: 2 << 30, Files: 400, LimitBytes: 8 << 30,
		Percent: 25, ReclaimableBytes: 1 << 30, UpdatedAt: refTime(),
	}
	worktrees := StorageUsage{
		Class: StorageClassWorktree, Bytes: 1 << 30, Files: 12, LimitBytes: 4 << 30,
		Percent: 25, ReclaimableBytes: 256 << 20, UpdatedAt: refTime(),
	}
	return StorageUsageSnapshot{
		Entries:         []StorageUsage{cache, worktrees},
		TotalBytes:      3 << 30,
		TotalLimitBytes: 12 << 30,
		Percent:         25,
		FreeDiskBytes:   100 << 30,
		ComputedAt:      refTime(),
	}
}

func TestStorageUsageSnapshotValidate(t *testing.T) {
	t.Run("a snapshot validates", func(t *testing.T) {
		requireValid(t, testUsageSnapshot().Validate())
	})

	t.Run("the totals have to add up", func(t *testing.T) {
		broken := testUsageSnapshot()
		broken.TotalBytes++
		requireFieldViolation(t, broken.Validate(), "totalBytes")
		broken = testUsageSnapshot()
		broken.TotalLimitBytes++
		requireFieldViolation(t, broken.Validate(), "totalLimitBytes")
	})

	t.Run("a duplicated class is refused", func(t *testing.T) {
		broken := testUsageSnapshot()
		broken.Entries = append(broken.Entries, broken.Entries[0])
		broken.TotalBytes += broken.Entries[0].Bytes
		broken.TotalLimitBytes += broken.Entries[0].LimitBytes
		requireFieldViolation(t, broken.Validate(), "entries[2].class")
	})

	t.Run("an empty snapshot validates without totals", func(t *testing.T) {
		requireValid(t, StorageUsageSnapshot{ComputedAt: refTime()}.Validate())
	})

	t.Run("a snapshot without a time is refused", func(t *testing.T) {
		broken := testUsageSnapshot()
		broken.ComputedAt = zeroRefTime()
		requireFieldViolation(t, broken.Validate(), "computedAt")
	})

	t.Run("a snapshot survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, testUsageSnapshot())
		requireValid(t, out.Validate())
		if out.TotalBytes != (3 << 30) {
			t.Fatalf("round trip changed the total: %d", out.TotalBytes)
		}
	})
}

// testStorageProtection returns a whitelist of one worktree, one unpushed
// branch and one running session.
func testStorageProtection() StorageProtection {
	return StorageProtection{
		{
			Path:   "/data/worktrees/honeycomb-1",
			Kind:   StorageProtectionActiveWorktree,
			Reason: "a session is working in this worktree",
			WorkID: "work_1",
		},
		{
			Path:       "/data/worktrees/honeycomb-2",
			Kind:       StorageProtectionUnpushedBranch,
			Reason:     "the branch has commits no remote holds",
			BranchName: "feat/schema-protocol-foundation",
		},
		{
			Path:      "/data/sessions/sess_1",
			Kind:      StorageProtectionActiveSession,
			Reason:    "the session is waiting for a person",
			SessionID: "sess_1",
		},
	}
}

func TestStorageProtectedEntryValidate(t *testing.T) {
	t.Run("the whitelist validates", func(t *testing.T) {
		requireValid(t, testStorageProtection().Validate())
	})

	t.Run("an entry names its path and kind", func(t *testing.T) {
		entry := StorageProtectedEntry{Kind: StorageProtectionActiveWorktree}
		requireFieldViolation(t, entry.Validate(), "path")
		entry = StorageProtectedEntry{Path: "/data/cache"}
		requireFieldViolation(t, entry.Validate(), "kind")
	})

	t.Run("an unpushed branch protection says which branch or work item", func(t *testing.T) {
		entry := StorageProtectedEntry{Path: "/data/worktrees/honeycomb-2", Kind: StorageProtectionUnpushedBranch}
		requireFieldViolation(t, entry.Validate(), "branchName")
		entry.WorkID = "work_1"
		requireValid(t, entry.Validate())
	})

	t.Run("an active session protection names the session", func(t *testing.T) {
		entry := StorageProtectedEntry{Path: "/data/sessions/x", Kind: StorageProtectionActiveSession}
		requireFieldViolation(t, entry.Validate(), "sessionId")
		entry.SessionID = "sess_1"
		requireValid(t, entry.Validate())
	})

	t.Run("a path never climbs out of its root", func(t *testing.T) {
		entry := StorageProtectedEntry{Path: "/data/../etc/passwd", Kind: StorageProtectionEnvFile}
		requireFieldViolation(t, entry.Validate(), "path")
	})

	t.Run("a path carries no newline", func(t *testing.T) {
		entry := StorageProtectedEntry{Path: "/data/cache\n/etc", Kind: StorageProtectionEnvFile}
		requireFieldViolation(t, entry.Validate(), "path")
	})
}

func TestStorageProtectionProtects(t *testing.T) {
	protection := testStorageProtection()

	t.Run("an enumerated path and everything below it is protected", func(t *testing.T) {
		kind, protected := protection.Protects("/data/worktrees/honeycomb-1")
		if !protected || kind != StorageProtectionActiveWorktree {
			t.Fatalf("kind=%q protected=%v", kind, protected)
		}
		kind, protected = protection.Protects("/data/worktrees/honeycomb-1/pkg/protocol/quota.go")
		if !protected || kind != StorageProtectionActiveWorktree {
			t.Fatalf("kind=%q protected=%v", kind, protected)
		}
	})

	t.Run("a sibling path is not protected", func(t *testing.T) {
		if _, protected := protection.Protects("/data/worktrees/honeycomb-10"); protected {
			t.Fatalf("a sibling worktree must not be protected by prefix")
		}
		if _, protected := protection.Protects("/data/cache/build"); protected {
			t.Fatalf("a cache path is not on the whitelist")
		}
	})

	t.Run("the deepest entry wins", func(t *testing.T) {
		nested := append(testStorageProtection(), StorageProtectedEntry{
			Path: "/data/worktrees/honeycomb-1/cache", Kind: StorageProtectionEnvFile,
		})
		kind, protected := nested.Protects("/data/worktrees/honeycomb-1/cache/tmp.bin")
		if !protected || kind != StorageProtectionEnvFile {
			t.Fatalf("kind=%q protected=%v", kind, protected)
		}
	})

	t.Run("an environment file is protected even when nobody listed it", func(t *testing.T) {
		for _, path := range []string{"/data/worktrees/honeycomb-3/.env", "/data/app/.env.local", "/data/.envrc"} {
			kind, protected := protection.Protects(path)
			if !protected || kind != StorageProtectionEnvFile {
				t.Fatalf("%q: kind=%q protected=%v", path, kind, protected)
			}
		}
	})

	t.Run("a credential file is protected even when nobody listed it", func(t *testing.T) {
		for _, path := range []string{
			"/data/credentials.json", "/home/person/.ssh/id_rsa", "/data/certs/server.pem",
			"/data/tls/server.key", "/home/person/.netrc", "/data/secretstore/keys.db",
		} {
			kind, protected := protection.Protects(path)
			if !protected || kind != StorageProtectionCredential {
				t.Fatalf("%q: kind=%q protected=%v", path, kind, protected)
			}
		}
	})

	t.Run("git metadata is never collected", func(t *testing.T) {
		kind, protected := protection.Protects("/data/worktrees/honeycomb-3/.git/objects/ab/cdef")
		if !protected || kind != StorageProtectionActiveWorktree {
			t.Fatalf("kind=%q protected=%v", kind, protected)
		}
	})

	t.Run("a path that cannot be compared is treated as protected", func(t *testing.T) {
		if _, protected := protection.Protects("  "); !protected {
			t.Fatalf("an empty path must be treated as protected")
		}
	})

	t.Run("a path with a different separator is still matched", func(t *testing.T) {
		if _, protected := protection.Protects("/data/worktrees/honeycomb-1\\cache"); !protected {
			t.Fatalf("a windows separator should still match")
		}
	})
}

func TestStorageGCRequestValidate(t *testing.T) {
	request := StorageGCRequest{
		DryRun: true,
		Origin: testOrigin(),
		Reason: "the cache grew past its soft limit",
	}

	t.Run("a dry run request validates", func(t *testing.T) {
		requireValid(t, request.Validate())
	})

	t.Run("a request names who asked", func(t *testing.T) {
		broken := request
		broken.Origin = ConfigOrigin{}
		requireFieldViolation(t, broken.Validate(), "origin")
	})

	t.Run("a never collected class cannot be asked for", func(t *testing.T) {
		broken := request
		broken.Classes = []StorageClass{StorageClassCache, StorageClassSecrets}
		requireFieldViolation(t, broken.Validate(), "classes[1]")
		broken.Classes = []StorageClass{StorageClassDatabase}
		requireFieldViolation(t, broken.Validate(), "classes[0]")
	})

	t.Run("a duplicated class is refused", func(t *testing.T) {
		broken := request
		broken.Classes = []StorageClass{StorageClassCache, StorageClassCache}
		requireFieldViolation(t, broken.Validate(), "classes[1]")
	})

	t.Run("an unknown class is refused", func(t *testing.T) {
		broken := request
		broken.Classes = []StorageClass{"snapshots"}
		requireFieldViolation(t, broken.Validate(), "classes[0]")
	})

	t.Run("a target size must not be negative", func(t *testing.T) {
		broken := request
		broken.TargetBytes = -1
		requireFieldViolation(t, broken.Validate(), "targetBytes")
	})

	t.Run("a request survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, request)
		requireValid(t, out.Validate())
		if !out.DryRun {
			t.Fatalf("round trip lost the dry run flag")
		}
	})
}

func TestStorageGCResultValidate(t *testing.T) {
	candidate := StorageGCCandidate{
		Path: "/data/cache/build-1", Class: StorageClassCache, Bytes: 512 << 20, LastUsedAt: refTimePtr(),
	}
	skip := StorageGCSkip{
		Path: "/data/worktrees/honeycomb-1", Class: StorageClassWorktree,
		Kind: StorageProtectionActiveWorktree, Reason: "a session is working here", Bytes: 1 << 30,
	}

	t.Run("a dry run reports candidates and frees nothing", func(t *testing.T) {
		result := StorageGCResult{
			DryRun:     true,
			Candidates: []StorageGCCandidate{candidate},
			Skipped:    []StorageGCSkip{skip},
			Origin:     testOrigin(),
			StartedAt:  refTime(),
			FinishedAt: refTime().Add(time.Second),
		}
		requireValid(t, result.Validate())
	})

	t.Run("a dry run that claims to have reclaimed bytes is refused", func(t *testing.T) {
		result := StorageGCResult{
			DryRun:         true,
			ReclaimedBytes: candidate.Bytes,
			Candidates:     []StorageGCCandidate{candidate},
			Origin:         testOrigin(),
			StartedAt:      refTime(),
			FinishedAt:     refTime().Add(time.Second),
		}
		requireFieldViolation(t, result.Validate(), "reclaimedBytes")
	})

	t.Run("a real collection reports the bytes it freed", func(t *testing.T) {
		result := StorageGCResult{
			ReclaimedBytes: candidate.Bytes,
			Candidates:     []StorageGCCandidate{candidate},
			Origin:         testOrigin(),
			StartedAt:      refTime(),
			FinishedAt:     refTime().Add(time.Second),
		}
		requireValid(t, result.Validate())

		broken := result
		broken.ReclaimedBytes = candidate.Bytes - 1
		requireFieldViolation(t, broken.Validate(), "reclaimedBytes")
	})

	t.Run("a candidate from a never collected class is refused", func(t *testing.T) {
		broken := StorageGCCandidate{Path: "/data/honeycomb.db", Class: StorageClassDatabase, Bytes: 1 << 30}
		requireFieldViolation(t, broken.Validate(), "class")
	})

	t.Run("the collection cannot finish before it started", func(t *testing.T) {
		result := StorageGCResult{
			Origin:     testOrigin(),
			StartedAt:  refTime(),
			FinishedAt: refTime().Add(-time.Second),
		}
		requireFieldViolation(t, result.Validate(), "finishedAt")
	})

	t.Run("a skip names why the path stayed", func(t *testing.T) {
		broken := StorageGCSkip{Path: "/data/worktrees/honeycomb-1"}
		requireFieldViolation(t, broken.Validate(), "kind")
	})

	t.Run("a result survives a json round trip", func(t *testing.T) {
		result := StorageGCResult{
			ReclaimedBytes: candidate.Bytes,
			Candidates:     []StorageGCCandidate{candidate},
			Skipped:        []StorageGCSkip{skip},
			Origin:         testOrigin(),
			StartedAt:      refTime(),
			FinishedAt:     refTime().Add(time.Second),
		}
		out := assertJSONRoundTrip(t, result)
		requireValid(t, out.Validate())
		if len(out.Skipped) != 1 || out.Skipped[0].Kind != StorageProtectionActiveWorktree {
			t.Fatalf("round trip lost the skip: %+v", out.Skipped)
		}
	})
}

func TestStorageStatusValidate(t *testing.T) {
	status := StorageStatus{
		Usage: testUsageSnapshot(),
		Quotas: []StorageQuota{
			{Class: StorageClassCache, SoftLimitBytes: 4 << 30, HardLimitBytes: 8 << 30},
			{Class: StorageClassWorktree, SoftLimitBytes: 2 << 30, HardLimitBytes: 4 << 30},
		},
		Protected:  testStorageProtection(),
		Pressure:   StoragePressureSoft,
		ComputedAt: refTime(),
	}

	t.Run("a status validates", func(t *testing.T) {
		requireValid(t, status.Validate())
	})

	t.Run("a quota per class at most", func(t *testing.T) {
		broken := status
		broken.Quotas = append(append([]StorageQuota(nil), status.Quotas...), status.Quotas[0])
		requireFieldViolation(t, broken.Validate(), "quotas[2].class")
	})

	t.Run("an unknown pressure is refused", func(t *testing.T) {
		broken := status
		broken.Pressure = "melting"
		requireFieldViolation(t, broken.Validate(), "pressure")
	})

	t.Run("a status carries the last collection when one ran", func(t *testing.T) {
		withGC := status
		withGC.LastGC = &StorageGCResult{
			Origin:     testOrigin(),
			StartedAt:  refTime(),
			FinishedAt: refTime().Add(time.Second),
		}
		requireValid(t, withGC.Validate())
		withGC.LastGC.DryRun = true
		withGC.LastGC.ReclaimedBytes = 5
		requireFieldViolation(t, withGC.Validate(), "lastGc.reclaimedBytes")
	})

	t.Run("a status survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, status)
		requireValid(t, out.Validate())
		if len(out.Protected) != len(status.Protected) {
			t.Fatalf("round trip lost the whitelist: %+v", out.Protected)
		}
	})
}

// fakeStorageGovernor is a governor used to pin the interface shape and to check
// that a dry run never deletes anything.
type fakeStorageGovernor struct {
	status     StorageStatus
	protection StorageProtection
	collected  []string
}

var _ StorageGovernor = (*fakeStorageGovernor)(nil)

func (f *fakeStorageGovernor) Status(context.Context) (StorageStatus, error) { return f.status, nil }

func (f *fakeStorageGovernor) GC(_ context.Context, req StorageGCRequest) (StorageGCResult, error) {
	if err := req.Validate(); err != nil {
		return StorageGCResult{}, err
	}
	result := StorageGCResult{
		DryRun:     req.DryRun,
		Origin:     req.Origin,
		StartedAt:  refTime(),
		FinishedAt: refTime().Add(time.Second),
	}
	for _, candidate := range []StorageGCCandidate{
		{Path: "/data/cache/build-1", Class: StorageClassCache, Bytes: 256 << 20},
		{Path: "/data/worktrees/honeycomb-1/src", Class: StorageClassWorktree, Bytes: 512 << 20},
	} {
		if kind, protected := f.protection.Protects(candidate.Path); protected {
			result.Skipped = append(result.Skipped, StorageGCSkip{
				Path: candidate.Path, Class: candidate.Class, Kind: kind, Bytes: candidate.Bytes,
			})
			continue
		}
		result.Candidates = append(result.Candidates, candidate)
		if !req.DryRun {
			f.collected = append(f.collected, candidate.Path)
			result.ReclaimedBytes += candidate.Bytes
		}
	}
	return result, nil
}

func (f *fakeStorageGovernor) Protection() StorageProtection { return f.protection }

func (f *fakeStorageGovernor) Protect(entry StorageProtectedEntry) error {
	if err := entry.Validate(); err != nil {
		return err
	}
	f.protection = append(f.protection, entry)
	return nil
}

func (f *fakeStorageGovernor) Release(path string, kind StorageProtectionKind) error {
	kept := make(StorageProtection, 0, len(f.protection))
	for _, entry := range f.protection {
		if entry.Path == path && entry.Kind == kind {
			continue
		}
		kept = append(kept, entry)
	}
	f.protection = kept
	return nil
}

func TestStorageGovernorInterface(t *testing.T) {
	governor := &fakeStorageGovernor{protection: testStorageProtection()}
	governor.status = StorageStatus{
		Usage: testUsageSnapshot(), Protected: governor.protection,
		Pressure: StoragePressureSoft, ComputedAt: refTime(),
	}
	ctx := context.Background()

	t.Run("status reports the unified budget", func(t *testing.T) {
		status, err := governor.Status(ctx)
		requireValid(t, err)
		requireValid(t, status.Validate())
	})

	t.Run("a dry run never deletes anything", func(t *testing.T) {
		result, err := governor.GC(ctx, StorageGCRequest{DryRun: true, Origin: testOrigin()})
		requireValid(t, err)
		requireValid(t, result.Validate())
		if len(result.Candidates) != 1 {
			t.Fatalf("candidates = %+v", result.Candidates)
		}
		if len(result.Skipped) != 1 || result.Skipped[0].Kind != StorageProtectionActiveWorktree {
			t.Fatalf("skipped = %+v", result.Skipped)
		}
		if len(governor.collected) != 0 {
			t.Fatalf("a dry run collected %v", governor.collected)
		}
	})

	t.Run("a real collection skips the protected worktree", func(t *testing.T) {
		result, err := governor.GC(ctx, StorageGCRequest{Origin: testOrigin()})
		requireValid(t, err)
		requireValid(t, result.Validate())
		if len(governor.collected) != 1 || governor.collected[0] != "/data/cache/build-1" {
			t.Fatalf("collected = %v", governor.collected)
		}
		if result.ReclaimedBytes != 256<<20 {
			t.Fatalf("reclaimed = %d", result.ReclaimedBytes)
		}
	})

	t.Run("a protection can be added and released", func(t *testing.T) {
		added := StorageProtectedEntry{
			Path:       "/data/worktrees/honeycomb-2",
			Kind:       StorageProtectionUnpushedBranch,
			BranchName: "feat/x",
		}
		requireValid(t, governor.Protect(added))
		if _, protected := governor.Protection().Protects("/data/worktrees/honeycomb-2/src"); !protected {
			t.Fatalf("the added protection is missing")
		}
		requireValid(t, governor.Release(added.Path, added.Kind))
		if _, protected := governor.Protection().Protects("/data/worktrees/honeycomb-2/src"); protected {
			t.Fatalf("the released protection is still there")
		}
	})

	t.Run("protecting an invalid entry is refused", func(t *testing.T) {
		if err := governor.Protect(StorageProtectedEntry{Path: "/data/x"}); err == nil {
			t.Fatalf("expected an error for an entry without a kind")
		}
	})
}
