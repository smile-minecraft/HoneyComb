package protocol

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// StorageClass names one kind of data HoneyComb keeps on disk. The governor
// accounts and collects garbage per class, so the worktrees of running agents
// never compete with the log files of last week for the same budget.
type StorageClass string

const (
	// StorageClassDatabase is the SQLite store of the daemon.
	StorageClassDatabase StorageClass = "database"
	// StorageClassWorktree is the git worktrees of sessions and dispatches.
	StorageClassWorktree StorageClass = "worktree"
	// StorageClassCache is the rebuildable caches: build caches, provider
	// metadata, downloaded agents.
	StorageClassCache StorageClass = "cache"
	// StorageClassLogs is the event log, the transcripts and the command output.
	StorageClassLogs StorageClass = "logs"
	// StorageClassArtifacts is produced files: screenshots, builds, recordings.
	StorageClassArtifacts StorageClass = "artifacts"
	// StorageClassTemp is scratch space that is safe to drop at any time.
	StorageClassTemp StorageClass = "temp"
	// StorageClassSecrets is the secret store. It is reported in the usage
	// snapshot and never collected: it is hard protected as a class.
	StorageClassSecrets StorageClass = "secrets"
)

var storageClasses = newEnumSet("class",
	StorageClassDatabase, StorageClassWorktree, StorageClassCache, StorageClassLogs,
	StorageClassArtifacts, StorageClassTemp, StorageClassSecrets)

// StorageClassValues returns every defined storage class.
func StorageClassValues() []StorageClass { return storageClasses.Values() }

// IsValid reports whether c is a defined storage class.
func (c StorageClass) IsValid() bool { return storageClasses.IsValid(c) }

// Validate returns a *ValidationError when c is not a defined storage class.
func (c StorageClass) Validate() error { return storageClasses.Validate(c) }

// Collectable reports whether the governor may collect garbage from the class.
// The database of the daemon and the secret store are never collected by the
// governor: one is compacted by the store itself and the other is never deleted.
func (c StorageClass) Collectable() bool {
	switch c {
	case StorageClassDatabase, StorageClassSecrets:
		return false
	default:
		return true
	}
}

// StorageQuota is the share of the disk one class may use. The soft limit is
// where the governor starts collecting garbage from the class; the hard limit is
// the ceiling it holds before admitting more work.
type StorageQuota struct {
	// Class is the class the quota governs.
	Class StorageClass `json:"class"`
	// SoftLimitBytes is the size above which the governor collects garbage from
	// the class.
	SoftLimitBytes int64 `json:"softLimitBytes"`
	// HardLimitBytes is the ceiling of the class. Zero means the class has no
	// ceiling of its own and only the total budget of the machine applies.
	HardLimitBytes int64 `json:"hardLimitBytes"`
	// MinKeepBytes is the floor the collector leaves in the class however full
	// the disk is, so a full disk never wipes the last useful cache or the logs
	// that explain how it filled up.
	MinKeepBytes int64 `json:"minKeepBytes,omitempty"`
}

// Validate returns a *ValidationError describing every invalid quota field.
func (q StorageQuota) Validate() error {
	var v ValidationError
	v.absorb("class", q.Class.Validate())
	requirePositive(&v, "softLimitBytes", q.SoftLimitBytes)
	requireNonNegative(&v, "hardLimitBytes", q.HardLimitBytes)
	requireNonNegative(&v, "minKeepBytes", q.MinKeepBytes)
	if q.HardLimitBytes > 0 && q.HardLimitBytes < q.SoftLimitBytes {
		v.add("hardLimitBytes", fmt.Sprintf("must not be below softLimitBytes (%d < %d)", q.HardLimitBytes, q.SoftLimitBytes))
	}
	if q.MinKeepBytes > q.SoftLimitBytes {
		v.add("minKeepBytes", fmt.Sprintf("must not exceed softLimitBytes (%d > %d)", q.MinKeepBytes, q.SoftLimitBytes))
	}
	return v.err()
}

// StorageUsage is the measured usage of one class at one moment.
type StorageUsage struct {
	// Class is the class the numbers belong to.
	Class StorageClass `json:"class"`
	// Bytes and Files are what the class holds right now.
	Bytes int64 `json:"bytes"`
	Files int64 `json:"files"`
	// LimitBytes is the hard limit of the class, zero when it has none.
	LimitBytes int64 `json:"limitBytes"`
	// Percent is Bytes against LimitBytes, zero when the class has no limit.
	Percent float64 `json:"percent"`
	// ReclaimableBytes is how much of Bytes the governor may collect without
	// touching a protected path.
	ReclaimableBytes int64 `json:"reclaimableBytes"`
	// UpdatedAt is when the numbers were measured.
	UpdatedAt time.Time `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid usage field.
func (u StorageUsage) Validate() error {
	var v ValidationError
	v.absorb("class", u.Class.Validate())
	requireNonNegative(&v, "bytes", u.Bytes)
	requireNonNegative(&v, "files", u.Files)
	requireNonNegative(&v, "limitBytes", u.LimitBytes)
	requireNonNegative(&v, "reclaimableBytes", u.ReclaimableBytes)
	if u.ReclaimableBytes > u.Bytes {
		v.add("reclaimableBytes", fmt.Sprintf("must not exceed bytes (%d > %d)", u.ReclaimableBytes, u.Bytes))
	}
	if u.LimitBytes > 0 {
		requireRange(&v, "percent", u.Percent, 0, 100)
	} else if u.Percent != 0 {
		v.add("percent", fmt.Sprintf("must be zero when the class has no limit (got %g)", u.Percent))
	}
	if !u.Class.Collectable() && u.ReclaimableBytes != 0 {
		v.add("reclaimableBytes", fmt.Sprintf("must be zero for class %q: it is never collected", u.Class))
	}
	requireTime(&v, "updatedAt", u.UpdatedAt)
	return v.err()
}

// StorageUsageSnapshot is the usage of every class at one moment, taken
// together so the totals and the classes always add up.
type StorageUsageSnapshot struct {
	// Entries is the usage of every class that holds something, sorted by class.
	Entries []StorageUsage `json:"entries,omitempty"`
	// TotalBytes is the sum of the entries and TotalLimitBytes the sum of their
	// limits.
	TotalBytes      int64 `json:"totalBytes"`
	TotalLimitBytes int64 `json:"totalLimitBytes"`
	// Percent is TotalBytes against TotalLimitBytes, zero without a limit.
	Percent float64 `json:"percent"`
	// FreeDiskBytes is how much room the filesystem has left, when the governor
	// could read it.
	FreeDiskBytes int64     `json:"freeDiskBytes,omitempty"`
	ComputedAt    time.Time `json:"computedAt"`
}

// Validate returns a *ValidationError describing every invalid snapshot field.
func (s StorageUsageSnapshot) Validate() error {
	var v ValidationError
	seen := make(map[StorageClass]struct{}, len(s.Entries))
	var total, totalLimit int64
	for i, entry := range s.Entries {
		prefix := fmt.Sprintf("entries[%d]", i)
		v.absorb(prefix, entry.Validate())
		if _, duplicate := seen[entry.Class]; duplicate {
			v.add(prefix+".class", fmt.Sprintf("duplicate class %q", entry.Class))
			continue
		}
		seen[entry.Class] = struct{}{}
		total += entry.Bytes
		if entry.LimitBytes > 0 {
			totalLimit += entry.LimitBytes
		}
	}
	requireNonNegative(&v, "totalBytes", s.TotalBytes)
	requireNonNegative(&v, "totalLimitBytes", s.TotalLimitBytes)
	requireNonNegative(&v, "freeDiskBytes", s.FreeDiskBytes)
	if len(s.Entries) > 0 && s.TotalBytes != total {
		v.add("totalBytes", fmt.Sprintf("must equal the sum of the entries (%d, got %d)", total, s.TotalBytes))
	}
	if len(s.Entries) > 0 && s.TotalLimitBytes != totalLimit {
		v.add("totalLimitBytes", fmt.Sprintf("must equal the sum of the entry limits (%d, got %d)", totalLimit, s.TotalLimitBytes))
	}
	if s.TotalLimitBytes > 0 {
		requireRange(&v, "percent", s.Percent, 0, 100)
	} else if s.Percent != 0 {
		v.add("percent", fmt.Sprintf("must be zero without a limit (got %g)", s.Percent))
	}
	requireTime(&v, "computedAt", s.ComputedAt)
	return v.err()
}

// StorageProtectionKind names why a path is on the hard protection whitelist.
type StorageProtectionKind string

const (
	// StorageProtectionActiveWorktree marks the worktree of a running or
	// reviewable session or dispatch.
	StorageProtectionActiveWorktree StorageProtectionKind = "active-worktree"
	// StorageProtectionUnpushedBranch marks a worktree or branch whose commits
	// no remote holds yet. Dropping it would lose the only copy of the work.
	StorageProtectionUnpushedBranch StorageProtectionKind = "unpushed-branch"
	// StorageProtectionEnvFile marks an environment file such as .env.
	StorageProtectionEnvFile StorageProtectionKind = "env-file"
	// StorageProtectionCredential marks a credential file: a key, a token store,
	// a netrc or a certificate.
	StorageProtectionCredential StorageProtectionKind = "credential"
	// StorageProtectionActiveSession marks the state of a session that is
	// running or waiting for a person.
	StorageProtectionActiveSession StorageProtectionKind = "active-session"
)

var storageProtectionKinds = newEnumSet("kind",
	StorageProtectionActiveWorktree, StorageProtectionUnpushedBranch,
	StorageProtectionEnvFile, StorageProtectionCredential, StorageProtectionActiveSession)

// StorageProtectionKindValues returns every defined protection kind.
func StorageProtectionKindValues() []StorageProtectionKind {
	return storageProtectionKinds.Values()
}

// IsValid reports whether k is a defined protection kind.
func (k StorageProtectionKind) IsValid() bool { return storageProtectionKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined protection kind.
func (k StorageProtectionKind) Validate() error { return storageProtectionKinds.Validate(k) }

// StorageProtectedEntry is one path the governor must never delete, together
// with why it is protected. The whitelist is hard: a collector that would delete
// a protected path skips it and reports the skip instead of asking again.
type StorageProtectedEntry struct {
	// Path is the protected path or directory.
	Path string `json:"path"`
	// Kind is why the path is protected.
	Kind StorageProtectionKind `json:"kind"`
	// Reason is the one line a person reads when a collection skips the path.
	Reason string `json:"reason,omitempty"`
	// WorkID, SessionID and BranchName name what the protection belongs to.
	WorkID     string `json:"workId,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	BranchName string `json:"branchName,omitempty"`
	// ExpiresAt is when the protection lapses on its own, for a time bound
	// protection such as a worktree kept for a review.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid entry field.
func (e StorageProtectedEntry) Validate() error {
	var v ValidationError
	requireField(&v, "path", e.Path)
	v.absorb("kind", e.Kind.Validate())
	if strings.ContainsAny(e.Path, "\x00\n\r") {
		v.add("path", "must not contain a newline or a control character")
	}
	if strings.Contains(e.Path, "..") {
		v.add("path", fmt.Sprintf("must not climb out with a parent segment (got %q)", e.Path))
	}
	if e.Kind == StorageProtectionUnpushedBranch && strings.TrimSpace(e.BranchName) == "" && strings.TrimSpace(e.WorkID) == "" {
		v.add("branchName", "is required for an unpushed branch protection: the branch or the work item names what would be lost")
	}
	if e.Kind == StorageProtectionActiveSession && strings.TrimSpace(e.SessionID) == "" {
		v.add("sessionId", "is required for an active session protection")
	}
	return v.err()
}

// StorageProtection is the hard protection whitelist: every path the governor
// must leave alone. It answers for both the enumerated entries and the file
// names that are always protected, so a credential file that never made it onto
// the list still cannot be collected.
type StorageProtection []StorageProtectedEntry

// Validate returns a *ValidationError describing every invalid entry.
func (p StorageProtection) Validate() error {
	var v ValidationError
	seen := make(map[string]struct{}, len(p))
	for i, entry := range p {
		prefix := fmt.Sprintf("protected[%d]", i)
		v.absorb(prefix, entry.Validate())
		if _, duplicate := seen[entry.Path]; duplicate {
			v.add(prefix+".path", fmt.Sprintf("duplicate protected path %q", entry.Path))
			continue
		}
		seen[entry.Path] = struct{}{}
	}
	return v.err()
}

// Protects reports whether the whitelist protects a path, and why. An entry
// protects its own path and everything below it, and the always protected file
// names are protected whether or not an entry names them.
func (p StorageProtection) Protects(path string) (StorageProtectionKind, bool) {
	cleaned := cleanStoragePath(path)
	if cleaned == "" {
		return StorageProtectionCredential, true
	}
	if kind, protected := hardProtectedPath(cleaned); protected {
		return kind, true
	}
	// The deepest matching entry wins, so a worktree protection nested inside a
	// cache folder reports the worktree as the reason.
	matched := StorageProtectionKind("")
	bestLen := -1
	for _, entry := range p {
		held := cleanStoragePath(entry.Path)
		if held == "" {
			continue
		}
		if cleaned != held && !strings.HasPrefix(cleaned, held+"/") {
			continue
		}
		if len(held) > bestLen {
			bestLen = len(held)
			matched = entry.Kind
		}
	}
	return matched, bestLen >= 0
}

// cleanStoragePath normalises a path for comparison: forward slashes, no
// duplicated separator, no trailing slash.
func cleanStoragePath(path string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(path, "\\", "/"))
	for strings.Contains(trimmed, "//") {
		trimmed = strings.ReplaceAll(trimmed, "//", "/")
	}
	return strings.TrimSuffix(trimmed, "/")
}

// hardProtectedFileNames are the file names that are always protected, whatever
// the whitelist says: environment files and credentials.
var hardProtectedFileNames = map[string]StorageProtectionKind{
	".env":             StorageProtectionEnvFile,
	".envrc":           StorageProtectionEnvFile,
	".npmrc":           StorageProtectionCredential,
	".netrc":           StorageProtectionCredential,
	".pypirc":          StorageProtectionCredential,
	".git-credentials": StorageProtectionCredential,
	"credentials":      StorageProtectionCredential,
	"credentials.json": StorageProtectionCredential,
	"id_rsa":           StorageProtectionCredential,
	"id_dsa":           StorageProtectionCredential,
	"id_ecdsa":         StorageProtectionCredential,
	"id_ed25519":       StorageProtectionCredential,
	"secrets.json":     StorageProtectionCredential,
}

// hardProtectedFileSuffixes are the file name endings that are always protected.
var hardProtectedFileSuffixes = []struct {
	suffix string
	kind   StorageProtectionKind
}{
	{".env", StorageProtectionEnvFile},
	{".pem", StorageProtectionCredential},
	{".key", StorageProtectionCredential},
	{".p12", StorageProtectionCredential},
	{".pfx", StorageProtectionCredential},
	{".jks", StorageProtectionCredential},
}

// hardProtectedPath reports whether a path is protected by name alone: an
// environment file, a credential file, anything inside a git metadata folder or
// the secret store of the daemon.
func hardProtectedPath(path string) (StorageProtectionKind, bool) {
	lowered := strings.ToLower(path)
	segments := strings.Split(lowered, "/")
	for _, segment := range segments {
		if segment == ".git" {
			return StorageProtectionActiveWorktree, true
		}
	}
	for _, segment := range segments {
		if segment == "secretstore" || segment == ".honeycomb-secrets" {
			return StorageProtectionCredential, true
		}
	}
	name := segments[len(segments)-1]
	if kind, protected := hardProtectedFileNames[name]; protected {
		return kind, true
	}
	for _, rule := range hardProtectedFileSuffixes {
		if strings.HasSuffix(name, rule.suffix) {
			return rule.kind, true
		}
	}
	if strings.HasPrefix(name, ".env.") {
		return StorageProtectionEnvFile, true
	}
	return "", false
}

// StorageGCRequest is the payload of storage.gc. DryRun asks the governor to
// report what it would collect without deleting anything, which is how a person
// checks a collection before letting it run.
type StorageGCRequest struct {
	// DryRun reports what would be collected and deletes nothing.
	DryRun bool `json:"dryRun"`
	// Classes limits the collection to some classes. It is empty when every
	// collectable class may be collected.
	Classes []StorageClass `json:"classes,omitempty"`
	// Origin identifies who asked for the collection.
	Origin ConfigOrigin `json:"origin"`
	// TargetBytes asks the governor to keep collecting until this many bytes are
	// reclaimed. Zero means collect everything collectable.
	TargetBytes int64 `json:"targetBytes,omitempty"`
	// Reason is the one line a person reads in the storage history.
	Reason string `json:"reason,omitempty"`
}

// Validate returns a *ValidationError describing every invalid request field.
func (r StorageGCRequest) Validate() error {
	var v ValidationError
	v.absorb("origin", r.Origin.Validate())
	requireNonNegative(&v, "targetBytes", r.TargetBytes)
	seen := make(map[StorageClass]struct{}, len(r.Classes))
	for i, class := range r.Classes {
		prefix := fmt.Sprintf("classes[%d]", i)
		v.absorb(prefix, class.Validate())
		if _, duplicate := seen[class]; duplicate {
			v.add(prefix, fmt.Sprintf("duplicate class %q", class))
			continue
		}
		seen[class] = struct{}{}
		if !class.Collectable() {
			v.add(prefix, fmt.Sprintf("class %q is never collected", class))
		}
	}
	return v.err()
}

// StorageGCCandidate is one path the collector picked, with the size it would
// free.
type StorageGCCandidate struct {
	// Path is the path the collector picked.
	Path string `json:"path"`
	// Class is the storage class the path belongs to.
	Class StorageClass `json:"class"`
	// Bytes is the size the path holds.
	Bytes int64 `json:"bytes"`
	// LastUsedAt is when the path was last used, when the governor knows.
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid candidate field.
func (c StorageGCCandidate) Validate() error {
	var v ValidationError
	requireField(&v, "path", c.Path)
	v.absorb("class", c.Class.Validate())
	requireNonNegative(&v, "bytes", c.Bytes)
	if !c.Class.Collectable() {
		v.add("class", fmt.Sprintf("class %q is never collected", c.Class))
	}
	return v.err()
}

// StorageGCSkip is one path the collector refused to collect because the hard
// protection whitelist holds it.
type StorageGCSkip struct {
	// Path is the path the collector skipped.
	Path string `json:"path"`
	// Class is the class the path would have belonged to.
	Class StorageClass `json:"class,omitempty"`
	// Kind is why the path is protected.
	Kind StorageProtectionKind `json:"kind"`
	// Reason is the one line explaining the protection.
	Reason string `json:"reason,omitempty"`
	// Bytes is the size that stayed on disk.
	Bytes int64 `json:"bytes,omitempty"`
}

// Validate returns a *ValidationError describing every invalid skip field.
func (s StorageGCSkip) Validate() error {
	var v ValidationError
	requireField(&v, "path", s.Path)
	if s.Class != "" {
		v.absorb("class", s.Class.Validate())
	}
	v.absorb("kind", s.Kind.Validate())
	requireNonNegative(&v, "bytes", s.Bytes)
	return v.err()
}

// StorageGCResult is the answer of storage.gc: what was collected, what was
// skipped and how much room came back. A dry run reports the same candidates
// with ReclaimedBytes zero, because nothing was deleted.
type StorageGCResult struct {
	// DryRun reports that nothing was deleted.
	DryRun bool `json:"dryRun"`
	// ReclaimedBytes is how much room the collection freed. It is zero for a dry
	// run.
	ReclaimedBytes int64 `json:"reclaimedBytes"`
	// Candidates are the paths the collector collected, or would collect for a
	// dry run.
	Candidates []StorageGCCandidate `json:"candidates,omitempty"`
	// Skipped are the paths the hard protection whitelist held back.
	Skipped []StorageGCSkip `json:"skipped,omitempty"`
	// Origin identifies who asked for the collection.
	Origin ConfigOrigin `json:"origin"`
	// StartedAt and FinishedAt bound the collection.
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
}

// Validate returns a *ValidationError describing every invalid result field.
func (r StorageGCResult) Validate() error {
	var v ValidationError
	requireNonNegative(&v, "reclaimedBytes", r.ReclaimedBytes)
	if r.DryRun && r.ReclaimedBytes != 0 {
		v.add("reclaimedBytes", fmt.Sprintf("must be zero on a dry run (got %d): nothing was deleted", r.ReclaimedBytes))
	}
	var reclaimed int64
	for i, candidate := range r.Candidates {
		prefix := fmt.Sprintf("candidates[%d]", i)
		v.absorb(prefix, candidate.Validate())
		reclaimed += candidate.Bytes
	}
	if !r.DryRun && len(r.Candidates) > 0 && r.ReclaimedBytes != reclaimed {
		v.add("reclaimedBytes", fmt.Sprintf("must equal the sum of the collected candidates (%d, got %d)", reclaimed, r.ReclaimedBytes))
	}
	for i, skipped := range r.Skipped {
		v.absorb(fmt.Sprintf("skipped[%d]", i), skipped.Validate())
	}
	v.absorb("origin", r.Origin.Validate())
	requireTime(&v, "startedAt", r.StartedAt)
	requireTime(&v, "finishedAt", r.FinishedAt)
	requireNotBefore(&v, "finishedAt", r.StartedAt, r.FinishedAt)
	return v.err()
}

// StoragePressure is how full the disk is as the governor sees it.
type StoragePressure string

const (
	// StoragePressureOK means every class is under its soft limit.
	StoragePressureSoft = "soft"
	// StoragePressureHard means a class reached its hard limit or the disk is
	// nearly out of room.
	StoragePressureHard StoragePressure = "hard"
	// StoragePressureOK means there is nothing to do.
	StoragePressureOK StoragePressure = "ok"
)

var storagePressures = newEnumSet("pressure",
	StoragePressureOK, StoragePressureSoft, StoragePressureHard)

// StoragePressureValues returns every defined storage pressure.
func StoragePressureValues() []StoragePressure { return storagePressures.Values() }

// IsValid reports whether p is a defined storage pressure.
func (p StoragePressure) IsValid() bool { return storagePressures.IsValid(p) }

// Validate returns a *ValidationError when p is not a defined pressure.
func (p StoragePressure) Validate() error { return storagePressures.Validate(p) }

// StorageStatus is the answer of storage.status: the unified disk budget of the
// daemon, what each class holds, what the governor may not touch and how full
// the disk is.
type StorageStatus struct {
	// Usage is the usage of every class, taken together.
	Usage StorageUsageSnapshot `json:"usage"`
	// Quotas are the per-class limits the governor enforces.
	Quotas []StorageQuota `json:"quotas,omitempty"`
	// Protected is the hard protection whitelist as it stands.
	Protected []StorageProtectedEntry `json:"protected,omitempty"`
	// LastGC is the last collection, when one ran.
	LastGC *StorageGCResult `json:"lastGc,omitempty"`
	// Pressure is how full the disk is right now.
	Pressure StoragePressure `json:"pressure"`
	// ComputedAt is when the status was computed.
	ComputedAt time.Time `json:"computedAt"`
}

// Validate returns a *ValidationError describing every invalid status field.
func (s StorageStatus) Validate() error {
	var v ValidationError
	v.absorb("usage", s.Usage.Validate())
	seen := make(map[StorageClass]struct{}, len(s.Quotas))
	for i, quota := range s.Quotas {
		prefix := fmt.Sprintf("quotas[%d]", i)
		v.absorb(prefix, quota.Validate())
		if _, duplicate := seen[quota.Class]; duplicate {
			v.add(prefix+".class", fmt.Sprintf("duplicate class %q", quota.Class))
			continue
		}
		seen[quota.Class] = struct{}{}
	}
	v.absorb("protected", StorageProtection(s.Protected).Validate())
	if s.LastGC != nil {
		v.absorb("lastGc", s.LastGC.Validate())
	}
	v.absorb("pressure", s.Pressure.Validate())
	requireTime(&v, "computedAt", s.ComputedAt)
	return v.err()
}

// StorageGovernor is the abstraction the unified disk budget of the daemon
// satisfies: one governor accounts every class, enforces the quotas, holds the
// hard protection whitelist and collects garbage only from what nobody needs.
// A native runtime and an opt-in ACP fallback both answer to the same governor,
// so a worktree of either is protected the same way.
type StorageGovernor interface {
	// Status reports the unified disk budget: usage per class, the quotas, the
	// hard protection whitelist and how full the disk is.
	Status(ctx context.Context) (StorageStatus, error)
	// GC collects garbage. With DryRun set it reports the candidates and deletes
	// nothing, and with TargetBytes set it stops once that much room is free.
	GC(ctx context.Context, req StorageGCRequest) (StorageGCResult, error)
	// Protection returns the hard protection whitelist as it stands.
	Protection() StorageProtection
	// Protect adds one path to the hard protection whitelist.
	Protect(entry StorageProtectedEntry) error
	// Release drops one protection again. A path the always on rules protect,
	// such as an environment file, stays protected whatever this call says.
	Release(path string, kind StorageProtectionKind) error
}
