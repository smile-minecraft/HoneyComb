package skillplacement

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mode selects how a skill reaches an account.
type Mode string

const (
	// ModeAliasThenCopy links every skill into the account and only falls back
	// to a verified copy when the link cannot be created.
	ModeAliasThenCopy Mode = "alias_then_copy"
	// ModeCopyOnly always copies, which is the safe choice on filesystems that
	// cannot host a link.
	ModeCopyOnly Mode = "copy_only"
)

// AliasFunc creates the platform link from dest to target. Tests replace it to
// exercise the copy fallback without depending on filesystem privileges.
type AliasFunc func(dest, target string) error

// Status is the outcome for one skill.
type Status string

const (
	// StatusPlaced means the skill was linked or copied into the account.
	StatusPlaced Status = "placed"
	// StatusUnchanged means the account already held the right content.
	StatusUnchanged Status = "unchanged"
	// StatusRemoved means a skill that is no longer wanted was cleaned up.
	StatusRemoved Status = "removed"
	// StatusConflict means the engine found something it does not own and left
	// it untouched.
	StatusConflict Status = "conflict"
	// StatusFailed means the skill could not be placed.
	StatusFailed Status = "failed"
)

// Item is the outcome for one skill in one sync.
type Item struct {
	Name      string    `json:"name"`
	Status    Status    `json:"status"`
	Mechanism Mechanism `json:"mechanism,omitempty"`
	Digest    string    `json:"digest,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

// Result is the outcome of one sync.
type Result struct {
	Items    []Item   `json:"items"`
	Warnings []string `json:"warnings,omitempty"`
}

// Conflicts returns the items the engine refused to overwrite.
func (r Result) Conflicts() []Item {
	conflicts := make([]Item, 0, len(r.Items))
	for _, item := range r.Items {
		if item.Status == StatusConflict {
			conflicts = append(conflicts, item)
		}
	}
	return conflicts
}

// Count returns how many items ended with the given status.
func (r Result) Count(status Status) int {
	total := 0
	for _, item := range r.Items {
		if item.Status == status {
			total++
		}
	}
	return total
}

type engineConfig struct {
	mode       Mode
	protect    bool
	accountKey string
	now        func() time.Time
	alias      AliasFunc
}

// EngineOption customises an Engine.
type EngineOption func(*engineConfig)

// WithMode selects the placement mechanism.
func WithMode(mode Mode) EngineOption {
	return func(c *engineConfig) { c.mode = mode }
}

// WithProtectCanonicalReadOnly decides whether a managed canonical package is
// marked read-only before it is placed. It is on by default.
func WithProtectCanonicalReadOnly(on bool) EngineOption {
	return func(c *engineConfig) { c.protect = on }
}

// WithAccountKey names the account a receipt belongs to.
func WithAccountKey(key string) EngineOption {
	return func(c *engineConfig) { c.accountKey = key }
}

// WithClock overrides the clock used in receipts and journals.
func WithClock(now func() time.Time) EngineOption {
	return func(c *engineConfig) { c.now = now }
}

// WithAliasFunc overrides the platform link creator.
func WithAliasFunc(fn AliasFunc) EngineOption {
	return func(c *engineConfig) { c.alias = fn }
}

// Engine projects canonical skill packages into one account's skill directory.
type Engine struct {
	mu       sync.Mutex
	store    *Store
	target   string
	stateDir string
	account  string
	mode     Mode
	protect  bool
	now      func() time.Time
	alias    AliasFunc
}

// NewEngine builds an engine that places store into targetDir and keeps its
// receipt and journal under stateDir.
func NewEngine(store *Store, targetDir, stateDir string, opts ...EngineOption) (*Engine, error) {
	if store == nil {
		return nil, errors.New("skillplacement: store is required")
	}
	target, err := absDir(targetDir, "account skills directory")
	if err != nil {
		return nil, err
	}
	state, err := absDir(stateDir, "placement state directory")
	if err != nil {
		return nil, err
	}
	cfg := engineConfig{
		mode:       ModeAliasThenCopy,
		protect:    true,
		accountKey: "default",
		now:        time.Now,
		alias:      createAlias,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.mode != ModeAliasThenCopy && cfg.mode != ModeCopyOnly {
		return nil, fmt.Errorf("skillplacement: unknown placement mode %q", cfg.mode)
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.alias == nil {
		cfg.alias = createAlias
	}
	return &Engine{
		store:    store,
		target:   target,
		stateDir: state,
		account:  AccountKey(cfg.accountKey),
		mode:     cfg.mode,
		protect:  cfg.protect,
		now:      cfg.now,
		alias:    cfg.alias,
	}, nil
}

func absDir(raw, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("skillplacement: %s is required", label)
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("skillplacement: resolve %s: %w", label, err)
	}
	return abs, nil
}

// TargetDir is the account skill directory this engine manages.
func (e *Engine) TargetDir() string { return e.target }

// StateDir is where receipts and journals live.
func (e *Engine) StateDir() string { return e.stateDir }

// AccountKey is the normalised account this engine keeps state for.
func (e *Engine) AccountKey() string { return e.account }

// ReceiptPath is this engine's receipt file.
func (e *Engine) ReceiptPath() string {
	return filepath.Join(e.stateDir, receiptsDirName, e.account+".json")
}

// JournalPath is this engine's journal file.
func (e *Engine) JournalPath() string {
	return filepath.Join(e.stateDir, journalsDirName, e.account+".json")
}

// Sync reconciles the account skill directory with the wanted skill names.
// Skills that are wanted are linked or copied from the store; skills this
// engine placed earlier and that are no longer wanted are cleaned up. Anything
// the engine does not own is reported as a conflict and left untouched.
func (e *Engine) Sync(desired []string) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncLocked(desired)
}

func (e *Engine) syncLocked(desired []string) (Result, error) {
	result := Result{}
	if err := os.MkdirAll(e.target, 0o755); err != nil {
		return result, fmt.Errorf("skillplacement: create account skills directory: %w", err)
	}
	for _, dir := range []string{receiptsDirName, journalsDirName} {
		if err := os.MkdirAll(filepath.Join(e.stateDir, dir), 0o755); err != nil {
			return result, fmt.Errorf("skillplacement: create state directory: %w", err)
		}
	}

	receipt, found, err := readReceipt(e.ReceiptPath())
	if err != nil {
		return result, err
	}
	if !found {
		receipt = Receipt{Version: receiptVersion}
	}
	if receipt.TargetDir != "" && !samePath(receipt.TargetDir, e.target) {
		// A receipt that names another folder is not a record of this skills
		// directory, so nothing it names may be removed here.
		result.Warnings = append(result.Warnings, "the placement receipt names another skills directory; its entries were ignored")
		receipt.Entries = nil
	}
	prior := make(map[string]ReceiptEntry, len(receipt.Entries))
	for _, entry := range receipt.Entries {
		prior[entry.Name] = entry
	}

	// Anything left over from an interrupted run is swept before new work
	// starts, so a stale staging directory can never be mistaken for content.
	if removed, sweepErr := sweepStaging(e.target); sweepErr != nil {
		result.Warnings = append(result.Warnings, sweepErr.Error())
	} else {
		for _, path := range removed {
			result.Warnings = append(result.Warnings, "removed stale staging directory "+path)
		}
	}

	wanted, rejected := normalizeDesired(desired)
	result.Items = append(result.Items, rejected...)

	journal := Journal{
		Version:    journalVersion,
		AccountKey: e.account,
		TargetDir:  e.target,
		StartedAt:  e.now().UTC(),
		Desired:    wanted,
	}
	if err := writeJSONAtomic(e.JournalPath(), journal); err != nil {
		return result, err
	}

	next := make([]ReceiptEntry, 0, len(wanted)+len(prior))
	for _, name := range wanted {
		priorEntry, hasPrior := prior[name]
		item, entry, warnings := e.placeOne(name, priorEntry, hasPrior)
		result.Items = append(result.Items, item)
		result.Warnings = append(result.Warnings, warnings...)
		switch {
		case entry != nil:
			next = append(next, *entry)
		case hasPrior:
			// Keep tracking whatever this engine already owns so a failed
			// update is retried instead of being mistaken for a foreign path.
			next = append(next, priorEntry)
		}
	}

	wantedSet := make(map[string]bool, len(wanted))
	for _, name := range wanted {
		wantedSet[name] = true
	}
	orphans := make([]string, 0, len(prior))
	for name := range prior {
		if wantedSet[name] {
			continue
		}
		orphans = append(orphans, name)
	}
	sort.Strings(orphans)
	for _, name := range orphans {
		entry := prior[name]
		item, gone := e.removeOrphan(entry)
		result.Items = append(result.Items, item)
		if !gone {
			// Still ours: keep the entry so the next sync reports it again.
			next = append(next, entry)
		}
	}

	sort.Slice(next, func(i, j int) bool { return next[i].Name < next[j].Name })
	updated := Receipt{
		Version:    receiptVersion,
		AccountKey: e.account,
		SourceDir:  e.store.Root(),
		TargetDir:  e.target,
		UpdatedAt:  e.now().UTC(),
		Entries:    next,
	}
	if err := writeJSONAtomic(e.ReceiptPath(), updated); err != nil {
		return result, err
	}
	if err := os.Remove(e.JournalPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return result, fmt.Errorf("skillplacement: remove journal: %w", err)
	}
	return result, nil
}

// normalizeDesired validates, de-duplicates and sorts the wanted skill names.
func normalizeDesired(desired []string) ([]string, []Item) {
	seen := make(map[string]bool, len(desired))
	wanted := make([]string, 0, len(desired))
	rejected := make([]Item, 0)
	for _, raw := range desired {
		name := strings.TrimSpace(raw)
		if err := ValidateSkillName(name); err != nil {
			rejected = append(rejected, Item{Name: raw, Status: StatusFailed, Reason: err.Error()})
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		wanted = append(wanted, name)
	}
	sort.Strings(wanted)
	if len(wanted) > MaxSkillCandidates {
		for _, name := range wanted[MaxSkillCandidates:] {
			rejected = append(rejected, Item{
				Name:   name,
				Status: StatusFailed,
				Reason: fmt.Sprintf("more than %d skills requested", MaxSkillCandidates),
			})
		}
		wanted = wanted[:MaxSkillCandidates]
	}
	return wanted, rejected
}

// targetState describes what currently sits at a target path.
type targetState struct {
	exists  bool
	link    bool
	managed bool
}

// inspectTarget reports whether the target exists and whether it is a link
// that already points at the canonical package.
func inspectTarget(target, pkgDir string) (targetState, error) {
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return targetState{}, nil
		}
		return targetState{}, fmt.Errorf("skillplacement: inspect %s: %w", target, err)
	}
	state := targetState{exists: true}
	if info.Mode()&os.ModeSymlink != 0 {
		state.link = true
	}
	if link, ok := readAlias(target); ok {
		state.link = true
		state.managed = samePath(link, pkgDir)
	}
	return state, nil
}

// placeOne places a single skill and returns the receipt entry it earned, or
// nil when the engine must not claim ownership of the target.
func (e *Engine) placeOne(name string, prior ReceiptEntry, hasPrior bool) (Item, *ReceiptEntry, []string) {
	var warnings []string
	if e.protect && e.store.Managed() {
		// A missing package is reported by Resolve below, so it is not worth a
		// hardening warning of its own.
		if _, statErr := os.Lstat(filepath.Join(e.store.Root(), name)); statErr == nil {
			if err := e.store.ProtectPackage(name); err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: canonical package stays writable: %v", name, err))
			}
		}
	}
	pkg, err := e.store.Resolve(name)
	if err != nil {
		return Item{Name: name, Status: StatusFailed, Reason: err.Error()}, nil, warnings
	}
	target := filepath.Join(e.target, name)

	state, err := inspectTarget(target, pkg.Dir)
	if err != nil {
		return Item{Name: name, Status: StatusFailed, Reason: err.Error()}, nil, warnings
	}

	now := e.now().UTC()
	if state.exists {
		switch {
		case state.managed:
			// A link that already points at this package is ours, whether or
			// not the receipt remembers it.
			if hasPrior && prior.Mechanism == MechanismAlias && prior.Digest == pkg.Digest && samePath(prior.Target, target) {
				entry := ReceiptEntry{Name: name, Mechanism: MechanismAlias, Digest: pkg.Digest, Target: target, PlacedAt: prior.PlacedAt}
				return Item{Name: name, Status: StatusUnchanged, Mechanism: MechanismAlias, Digest: pkg.Digest}, &entry, warnings
			}
		case state.link:
			return conflictItem(name, "target is a link this engine does not own"), nil, warnings
		case hasPrior && prior.Mechanism == MechanismCopy:
			current, digestErr := PackageDigest(target)
			if digestErr != nil {
				return conflictItem(name, "the recorded copy can no longer be read: "+digestErr.Error()), nil, warnings
			}
			if current.Sum != prior.Digest {
				return conflictItem(name, "the copy in the account was modified after it was placed"), nil, warnings
			}
			if prior.Digest == pkg.Digest && samePath(prior.Target, target) {
				entry := ReceiptEntry{Name: name, Mechanism: MechanismCopy, Digest: pkg.Digest, Target: target, PlacedAt: prior.PlacedAt}
				return Item{Name: name, Status: StatusUnchanged, Mechanism: MechanismCopy, Digest: pkg.Digest}, &entry, warnings
			}
		default:
			return conflictItem(name, "target exists and is not a managed link or a recorded copy"), nil, warnings
		}
	}

	mechanism := MechanismCopy
	switch e.mode {
	case ModeCopyOnly:
		copyWarnings, err := e.placeCopy(pkg, target, state.exists)
		warnings = append(warnings, copyWarnings...)
		if err != nil {
			return Item{Name: name, Status: StatusFailed, Reason: err.Error()}, nil, warnings
		}
	default:
		aliasErr := e.placeAlias(pkg, target, state.exists)
		if aliasErr == nil {
			mechanism = MechanismAlias
			break
		}
		warnings = append(warnings, fmt.Sprintf("%s: link unavailable, falling back to a verified copy: %v", name, aliasErr))
		copyWarnings, err := e.placeCopy(pkg, target, state.exists)
		warnings = append(warnings, copyWarnings...)
		if err != nil {
			return Item{Name: name, Status: StatusFailed, Reason: err.Error()}, nil, warnings
		}
	}

	entry := ReceiptEntry{Name: name, Mechanism: mechanism, Digest: pkg.Digest, Target: target, PlacedAt: now}
	return Item{Name: name, Status: StatusPlaced, Mechanism: mechanism, Digest: pkg.Digest}, &entry, warnings
}

func conflictItem(name, reason string) Item {
	return Item{Name: name, Status: StatusConflict, Reason: reason}
}

// placeAlias replaces the target with a link to the canonical package.
func (e *Engine) placeAlias(pkg Package, target string, exists bool) error {
	if exists {
		if err := removeAllForce(target); err != nil {
			return fmt.Errorf("skillplacement: clear %s: %w", target, err)
		}
	}
	if err := e.alias(target, pkg.Dir); err != nil {
		// Never leave a half-made link behind for the next run to trip over.
		if _, statErr := os.Lstat(target); statErr == nil {
			_ = removeAllForce(target)
		}
		return err
	}
	return nil
}

// placeCopy publishes a copy of the canonical package, but only after the copy
// digest proves it is byte for byte the same package. It reports the entries the
// copy left out, which are the ones the package digest leaves out as well.
func (e *Engine) placeCopy(pkg Package, target string, exists bool) ([]string, error) {
	stage := target + stageMarker + randomSuffix()
	if err := removeAllForce(stage); err != nil {
		return nil, fmt.Errorf("skillplacement: clear staging directory: %w", err)
	}
	warnings, err := copyTree(pkg.Dir, stage)
	if err != nil {
		_ = removeAllForce(stage)
		return nil, fmt.Errorf("skillplacement: copy %s: %w", pkg.Name, err)
	}
	copied, err := PackageDigest(stage)
	if err != nil {
		_ = removeAllForce(stage)
		return nil, fmt.Errorf("skillplacement: digest %s copy: %w", pkg.Name, err)
	}
	if copied.Sum != pkg.Digest {
		_ = removeAllForce(stage)
		return nil, fmt.Errorf("%w: %s copied %s, canonical %s", ErrDigestMismatch, pkg.Name, copied.Sum, pkg.Digest)
	}
	if !exists {
		if err := os.Rename(stage, target); err != nil {
			_ = removeAllForce(stage)
			return nil, fmt.Errorf("skillplacement: publish %s: %w", target, err)
		}
		return warnings, nil
	}
	trash := target + trashMarker + randomSuffix()
	if err := os.Rename(target, trash); err != nil {
		_ = removeAllForce(stage)
		return nil, fmt.Errorf("skillplacement: move aside %s: %w", target, err)
	}
	if err := os.Rename(stage, target); err != nil {
		// Put the previous content back so the account is never left empty.
		_ = os.Rename(trash, target)
		_ = removeAllForce(stage)
		return nil, fmt.Errorf("skillplacement: publish %s: %w", target, err)
	}
	_ = removeAllForce(trash)
	return warnings, nil
}

// removeOrphan cleans up a skill this engine placed earlier that is no longer
// wanted. It only removes something it can still prove it owns.
func (e *Engine) removeOrphan(entry ReceiptEntry) (Item, bool) {
	item := Item{Name: entry.Name, Mechanism: entry.Mechanism, Digest: entry.Digest}
	// The receipt is a state file in the data directory, so what it names is
	// checked before anything is removed: an entry this engine did not place is
	// refused instead of trusted.
	expected := filepath.Join(e.target, entry.Name)
	if err := ValidateSkillName(entry.Name); err != nil {
		item.Status = StatusConflict
		item.Reason = "the receipt names a skill this engine does not own"
		return item, false
	}
	target := entry.Target
	if target == "" {
		target = expected
	}
	if !samePath(target, expected) {
		item.Status = StatusConflict
		item.Reason = "the receipt names a folder outside the skills directory of this account"
		return item, false
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			item.Status = StatusRemoved
			item.Reason = "already gone"
			return item, true
		}
		item.Status = StatusFailed
		item.Reason = err.Error()
		return item, false
	}
	switch entry.Mechanism {
	case MechanismAlias:
		link, ok := readAlias(target)
		if !ok || !samePath(link, filepath.Join(e.store.Root(), entry.Name)) {
			item.Status = StatusConflict
			item.Reason = "the recorded link was replaced by something this engine does not own"
			return item, false
		}
		if err := os.Remove(target); err != nil {
			item.Status = StatusFailed
			item.Reason = err.Error()
			return item, false
		}
		item.Status = StatusRemoved
		return item, true
	case MechanismCopy:
		if !info.IsDir() {
			item.Status = StatusConflict
			item.Reason = "the recorded copy was replaced by something this engine does not own"
			return item, false
		}
		current, digestErr := PackageDigest(target)
		if digestErr != nil {
			item.Status = StatusConflict
			item.Reason = "the recorded copy can no longer be read: " + digestErr.Error()
			return item, false
		}
		if current.Sum != entry.Digest {
			item.Status = StatusConflict
			item.Reason = "the recorded copy was modified inside the account"
			return item, false
		}
		if err := removeAllForce(target); err != nil {
			item.Status = StatusFailed
			item.Reason = err.Error()
			return item, false
		}
		item.Status = StatusRemoved
		return item, true
	default:
		item.Status = StatusConflict
		item.Reason = "the receipt records an unknown placement mechanism"
		return item, false
	}
}
