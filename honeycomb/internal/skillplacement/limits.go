package skillplacement

import "errors"

// Scan limits. They bound how much work one skill package or one source
// directory may cost, so a hostile or accidental tree can never stall a scan.
const (
	// MaxScanDepth is the deepest directory level a scan descends. A package
	// nested deeper than this is rejected rather than silently half-read.
	MaxScanDepth = 6
	// MaxScanEntries is the total number of entries one scan may visit.
	MaxScanEntries = 8192
	// MaxSkillCandidates is the number of skill packages one store or one sync
	// may carry.
	MaxSkillCandidates = 256
	// MaxFileBytes is the largest single file a package may contain.
	MaxFileBytes = 1 << 20
)

// Errors reported by the placement engine.
var (
	// ErrSkillName is returned for a name that is not a safe identifier.
	ErrSkillName = errors.New("skillplacement: invalid skill name")
	// ErrSkillNotFound is returned when the store holds no such package.
	ErrSkillNotFound = errors.New("skillplacement: skill package not found")
	// ErrScanLimit is returned when a scan exceeds its entry budget.
	ErrScanLimit = errors.New("skillplacement: scan limit exceeded")
	// ErrScanDepth is returned when a tree is nested deeper than MaxScanDepth.
	ErrScanDepth = errors.New("skillplacement: scan depth exceeded")
	// ErrFileTooLarge is returned for a file larger than MaxFileBytes.
	ErrFileTooLarge = errors.New("skillplacement: file exceeds the maximum size")
	// ErrDigestMismatch is returned when a copy does not reproduce the
	// canonical package byte for byte.
	ErrDigestMismatch = errors.New("skillplacement: package digest mismatch")
)
