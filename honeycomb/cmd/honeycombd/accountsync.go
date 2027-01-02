package main

// Capabilities of the isolated accounts of the coding agents.
//
// An added account is a settings folder that one agent is pointed at, and two
// things HoneyComb governs reach into such a folder. Neither of them is a
// credential: the managed skills the policy of the account admits, which are
// projected from the one canonical skill store, and the one MCP server through
// which the agent of the account reaches the capability broker.
//
// The Default sign-in of an agent is the folder of the person at this computer.
// Nothing in this file runs for a conversation without an account: no file is
// written, no link is made and no folder is created in the home folder of a
// person, and the launch of the Default sign-in stays exactly as it was.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/accountcap"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The agents whose isolated account needs more than the settings variable, and
// the folders of the capability projection.
const (
	// claudeAgentID, codexAgentID and piAgentID are the agents HoneyComb keeps
	// two sign-ins apart for and treats differently below.
	claudeAgentID = "claude"
	codexAgentID  = "codex"
	piAgentID     = "pi"

	// canonicalSkillsDirName holds the one canonical copy of every managed skill
	// below the data directory. It is the only copy HoneyComb may project from.
	canonicalSkillsDirName = "skills"
	// accountSkillsDirName is the folder inside the settings folder of an account
	// that its agent reads skills from.
	accountSkillsDirName = "skills"
	// piExtensionCacheDirName holds the capability extension of an isolated Pi
	// below the data directory. It belongs to no account and to no person.
	piExtensionCacheDirName = "cache"
	// capCommandEnv names the program the capability extension of an isolated Pi
	// starts: the mcp-cap command of this daemon.
	capCommandEnv = "HONEYCOMB_CAP_COMMAND"
	// builtinAccountKeySuffix marks the placement receipt of the builtin skills
	// of an account, so the builtin projection and the projection of the
	// canonical store never read each other as their own.
	builtinAccountKeySuffix = "-builtin"
)

// accountCapabilitySync projects the capability settings of one daemon onto the
// settings folder of every isolated account.
//
// The projection is repeatable. It remembers the input each account was last
// projected from, and a policy, a canonical store and a settings folder that did
// not change since cost one fingerprint and no write at all. force projects
// again, which is what a shell asks for when a person wants to see the work
// happen.
type accountCapabilitySync struct {
	d *Daemon

	mu sync.Mutex
	// recovered says whether the crash recovery of the placement state ran. It
	// runs once per boot, before the first projection.
	recovered bool
	// fingerprints is the input each account was last projected from.
	fingerprints map[string]string
	// statuses is the last answer about each account.
	statuses map[string]client.SkillSyncAccountStatus
}

// accountSync returns the coordinator of the capability projection of this
// daemon, or nil for a daemon that keeps no accounts.
func (d *Daemon) accountSync() *accountCapabilitySync {
	if d.accounts == nil {
		return nil
	}
	return d.accounts.capabilitySync(d)
}

// capabilitySync returns the coordinator of the accounts, building it on first
// use: a daemon that never added an account never builds one.
func (a *agentAccounts) capabilitySync(d *Daemon) *accountCapabilitySync {
	a.projectionMu.Lock()
	defer a.projectionMu.Unlock()
	if a.projection == nil {
		a.projection = &accountCapabilitySync{
			d:            d,
			fingerprints: make(map[string]string),
			statuses:     make(map[string]client.SkillSyncAccountStatus),
		}
	}
	return a.projection
}

// dataDirPath is the data directory of the daemon. The accounts store is opened
// below it, so it answers for a daemon that was built without a config, as a
// test builds one.
func (d *Daemon) dataDirPath() string {
	if dir := strings.TrimSpace(d.cfg.DataDir); dir != "" {
		return dir
	}
	if d.accounts != nil {
		return filepath.Dir(d.accounts.path)
	}
	return ""
}

// canonicalStoreDir is where the one canonical copy of every managed skill
// lives.
func (d *Daemon) canonicalStoreDir() string {
	return filepath.Join(d.dataDirPath(), canonicalSkillsDirName)
}

// skillStateDir is where the receipts and journals of the placement engine live.
// They stay out of every settings folder, so an agent scanning its own skills
// never reads a bookkeeping file.
func (d *Daemon) skillStateDir() string {
	return skillplacement.DefaultStateDir(d.dataDirPath())
}

// syncAccountCapabilities projects the skills the policy admits onto one
// isolated account and reports what the account holds afterwards.
//
// The call is repeatable: a policy, a canonical store and a settings folder that
// did not change since the last projection cost one fingerprint and no write at
// all, and force projects again.
func (d *Daemon) syncAccountCapabilities(accountID string, force bool) (client.SkillSyncAccountStatus, error) {
	sync := d.accountSync()
	if sync == nil {
		return client.SkillSyncAccountStatus{}, errors.New("honeycombd: this daemon keeps no accounts")
	}
	return sync.syncAccount(strings.TrimSpace(accountID), force)
}

// syncAllIsolatedAccounts projects the managed skills onto every isolated
// account and reports what each of them holds. One account that can not be
// projected never stops the others: its status says what went wrong.
func (d *Daemon) syncAllIsolatedAccounts(force bool) ([]client.SkillSyncAccountStatus, error) {
	store, err := d.accountsOrErr()
	if err != nil {
		return nil, err
	}
	accounts := store.list()
	out := make([]client.SkillSyncAccountStatus, 0, len(accounts))
	for _, account := range accounts {
		status, err := d.syncAccountCapabilities(account.ID, force)
		if err != nil {
			status = client.SkillSyncAccountStatus{
				AccountID:   account.ID,
				Agent:       account.Agent,
				AccountName: account.Name,
				Status:      client.SkillSyncStatusFailed,
				Error:       d.maskAccountPath(err.Error()),
			}
		}
		out = append(out, status)
	}
	return out, nil
}

// accountCapabilityStatus reports the last projection of every isolated account.
// An account nothing was projected onto yet reads as pending, so a reader never
// mistakes a projection that did not run for one that found nothing to do.
func (d *Daemon) accountCapabilityStatus() []client.SkillSyncAccountStatus {
	store, err := d.accountsOrErr()
	if err != nil {
		return nil
	}
	accounts := store.list()
	sync := d.accountSync()
	out := make([]client.SkillSyncAccountStatus, 0, len(accounts))
	for _, account := range accounts {
		status := client.SkillSyncAccountStatus{
			AccountID:   account.ID,
			Agent:       account.Agent,
			AccountName: account.Name,
			Status:      client.SkillSyncStatusPending,
		}
		if sync != nil {
			sync.mu.Lock()
			if known, ok := sync.statuses[account.ID]; ok {
				status = known
			}
			sync.mu.Unlock()
		}
		out = append(out, status)
	}
	return out
}

// onCapabilityChange re-projects the managed capabilities onto every isolated
// account after the unified capability store of the daemon changed. It is the
// hook a write of the store calls once it is persisted, so an isolated account
// does not wait for its next launch to see a skill that was just enabled.
//
// The fingerprint of an account whose policy and canonical store did not change
// is the same as before, so the hook costs one fingerprint per account and no
// write for the ones that are already right.
func (d *Daemon) onCapabilityChange() {
	if d.accounts == nil || d.capabilities == nil {
		return
	}
	for _, account := range d.accounts.list() {
		if _, err := d.syncAccountCapabilities(account.ID, false); err != nil {
			d.warnAccount("the skills of an account were not projected", account, err)
		}
	}
}

// syncAccount projects the managed skills onto one account.
func (s *accountCapabilitySync) syncAccount(accountID string, force bool) (client.SkillSyncAccountStatus, error) {
	if accountID == "" {
		return client.SkillSyncAccountStatus{}, errors.New("honeycombd: an account id is required to project skills onto it")
	}
	account, ok := s.d.accounts.find(accountID)
	if !ok {
		return client.SkillSyncAccountStatus{}, fmt.Errorf("%w: %s", errAccountNotFound, accountID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fail := func(err error) (client.SkillSyncAccountStatus, error) {
		delete(s.fingerprints, account.ID)
		return s.rememberLocked(account, client.SkillSyncAccountStatus{
			Status: client.SkillSyncStatusFailed,
			Error:  s.d.maskAccountPath(err.Error()),
		}), err
	}
	folder, err := s.accountFolder(account)
	if err != nil {
		return fail(err)
	}
	builtins, builtinSource, err := s.builtinProjection()
	if err != nil {
		return fail(err)
	}
	if s.d.capabilities == nil || !s.d.capabilities.configured() {
		// A daemon that names no capability of its own has no managed skill to
		// project, but the builtin skills of the broker reach the account all the
		// same: they are what a conversation has out of the box.
		if err := s.projectBuiltinSkills(account, folder, builtins, builtinSource); err != nil {
			return fail(err)
		}
		return s.rememberLocked(account, client.SkillSyncAccountStatus{Status: client.SkillSyncStatusSynced}), nil
	}
	desired, err := s.desiredSkills(account)
	if err != nil {
		return fail(err)
	}
	fingerprint, err := s.fingerprint(account, folder, desired, builtins)
	if err != nil {
		return fail(err)
	}
	if !force {
		if last, ok := s.fingerprints[account.ID]; ok && last == fingerprint {
			if status, known := s.statuses[account.ID]; known {
				return status, nil
			}
		}
	}
	if err := s.recoverLocked(); err != nil {
		return fail(err)
	}
	store, err := skillplacement.NewStore(s.d.canonicalStoreDir())
	if err != nil {
		return fail(err)
	}
	engine, err := skillplacement.NewEngine(store, filepath.Join(folder, accountSkillsDirName), s.d.skillStateDir(),
		skillplacement.WithAccountKey(account.ID))
	if err != nil {
		return fail(err)
	}
	result, syncErr := engine.Sync(desired)
	for _, warning := range result.Warnings {
		s.warn("skill projection of an account", account, errors.New(warning))
	}
	status := s.projectionStatus(account, engine.TargetDir(), result, syncErr)
	s.statuses[account.ID] = status
	if syncErr != nil {
		// Nothing is remembered of a projection that did not finish, so the next
		// call tries again instead of answering with the failure it left.
		delete(s.fingerprints, account.ID)
		return status, syncErr
	}
	// The builtin skills of the broker are projected after the managed ones and
	// before the account is fingerprinted, so the folder the next launch compares
	// against holds both.
	if err := s.projectBuiltinSkills(account, folder, builtins, builtinSource); err != nil {
		delete(s.fingerprints, account.ID)
		return s.rememberLocked(account, client.SkillSyncAccountStatus{
			Status: client.SkillSyncStatusFailed,
			Error:  s.d.maskAccountPath(err.Error()),
		}), err
	}
	// What is remembered is the account as the projection left it, not as it was
	// found: the next launch compares its own fingerprint against the folder the
	// agent is about to read, and a folder that is already right costs nothing.
	settled, err := s.fingerprint(account, folder, desired, builtins)
	if err != nil {
		delete(s.fingerprints, account.ID)
		return status, nil
	}
	s.fingerprints[account.ID] = settled
	return status, nil
}

// accountFolder is the settings folder of one account, checked the way a launch
// checks it: it has to be a folder this daemon made, below the accounts folder
// of the data directory, and not a link that leads out of it.
func (s *accountCapabilitySync) accountFolder(account client.Account) (string, error) {
	if err := checkAccountsRoot(s.d.accounts.dir); err != nil {
		return "", err
	}
	folder := s.d.accounts.folder(account.ID)
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		// The path stays out of the message: a paired device reads this state too.
		return "", fmt.Errorf("the settings folder of the account %q is gone; sign the account in again or open a new conversation with another account", account.Name)
	}
	return folder, nil
}

// desiredSkills is the list of canonical skills the policy of one account
// admits, sorted.
//
// A policy that names no skill leaves the account with nothing to read, and a
// name the canonical store does not hold is left out: the store is the only copy
// HoneyComb may project from. Both are reported, because a policy that names a
// skill nobody wrote is a setting a person wants to hear about.
func (s *accountCapabilitySync) desiredSkills(account client.Account) ([]string, error) {
	if s.d.capabilities == nil {
		return nil, nil
	}
	bindings, err := s.d.capabilities.Resolve(PolicyScope{AgentID: account.Agent, AccountID: account.ID})
	if err != nil {
		return nil, err
	}
	if len(bindings.Skills) == 0 {
		return nil, nil
	}
	held, err := canonicalSkillNames(s.d.canonicalStoreDir())
	if err != nil {
		return nil, err
	}
	desired := make([]string, 0, len(bindings.Skills))
	for _, name := range bindings.Skills {
		if held[name] {
			desired = append(desired, name)
			continue
		}
		s.warn("a skill of the policy is not in the canonical store", account, fmt.Errorf("the canonical skill store holds no package named %q", name))
	}
	slices.Sort(desired)
	return desired, nil
}

// canonicalSkillNames lists the skills the canonical store holds. It reads the
// names only: a launch asks this before it decides whether anything changed, and
// reading the content of every package would cost the work the fingerprint is
// there to avoid.
func canonicalSkillNames(root string) (map[string]bool, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]bool{}, nil
		}
		return nil, fmt.Errorf("honeycombd: read the canonical skill store: %w", err)
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		if strings.HasPrefix(name, ".") || strings.EqualFold(name, "node_modules") {
			continue
		}
		if err := skillplacement.ValidateSkillName(name); err != nil {
			continue
		}
		names[name] = true
	}
	return names, nil
}

// builtinProjection materialises the builtin skills of the broker below the data
// directory and reports the ones an isolated account may be projected from,
// together with the read-only source they are placed from.
//
// The materialised copy lives below the state folder of the data directory and
// nowhere else: no folder of the home directory of a person is read or written,
// and a skill of the same name the person already has on disk keeps its place, so
// a builtin never answers beside it.
func (s *accountCapabilitySync) builtinProjection() ([]string, *skillplacement.Store, error) {
	held, err := canonicalSkillNames(s.d.canonicalStoreDir())
	if err != nil {
		return nil, nil, err
	}
	names, err := materializeBuiltinSkills(s.d.dataDirPath(), capbroker.DefaultBuiltinSkills(), held)
	if err != nil {
		return nil, nil, err
	}
	if len(names) == 0 {
		return nil, nil, nil
	}
	source, err := builtinSkillSource(s.d.dataDirPath())
	if err != nil {
		return nil, nil, err
	}
	return names, source, nil
}

// projectBuiltinSkills places the builtin skills of the broker into the skills
// folder of one account.
//
// The projection keeps a receipt of its own, so it counts neither the managed
// skills of the canonical store as its orphans nor the other way round, and the
// status of the account keeps naming the skills the policy of the person admits.
// The source is read-only: the copy the daemon materialised is never touched by
// the projection.
func (s *accountCapabilitySync) projectBuiltinSkills(account client.Account, folder string, names []string, source *skillplacement.Store) error {
	if len(names) == 0 || source == nil {
		return nil
	}
	engine, err := skillplacement.NewEngine(source, filepath.Join(folder, accountSkillsDirName), s.d.skillStateDir(),
		skillplacement.WithAccountKey(account.ID+builtinAccountKeySuffix))
	if err != nil {
		return err
	}
	result, syncErr := engine.Sync(names)
	for _, warning := range result.Warnings {
		s.warn("builtin skill projection of an account", account, errors.New(warning))
	}
	return syncErr
}

// fingerprint is everything one projection is computed from: the account, the
// skills its policy admits, what the canonical store holds for them, the builtin
// skills the account is projected from and what the settings folder of the
// account holds right now. Two equal fingerprints mean the account already has
// what a projection would give it.
//
// It costs one stat per file of the skills that are wanted and one listing of the
// account folder, and never a read of a file: that is what makes a launch that
// changes nothing cheap.
func (s *accountCapabilitySync) fingerprint(account client.Account, folder string, desired, builtins []string) (string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "honeycomb-account-skills/v1\x00%s\x00%s\x00%s\x00", account.ID, account.Agent, folder)
	for _, name := range desired {
		fmt.Fprintf(hash, "%s\x00", name)
	}
	for _, name := range builtins {
		fmt.Fprintf(hash, "builtin:%s\x00", name)
	}
	if err := hashCanonicalSkills(hash, s.d.canonicalStoreDir(), desired); err != nil {
		return "", err
	}
	if err := hashCanonicalSkills(hash, builtinSkillsDir(s.d.dataDirPath()), builtins); err != nil {
		return "", err
	}
	if err := hashAccountSkills(hash, filepath.Join(folder, accountSkillsDirName)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// hashCanonicalSkills writes the shape of the wanted packages into hash: the
// name, size and modification time of every file of each of them. The content is
// not read, so a change of a file shows up as its size or its time changing,
// which is what the engine compares again once the fingerprint differs.
func hashCanonicalSkills(hash io.Writer, root string, names []string) error {
	for _, name := range names {
		dir := filepath.Join(root, name)
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				return relErr
			}
			if entry.IsDir() && rel != "." {
				if strings.HasPrefix(entry.Name(), ".") || strings.EqualFold(entry.Name(), "node_modules") {
					return filepath.SkipDir
				}
			}
			info, infoErr := entry.Info()
			if infoErr != nil {
				return infoErr
			}
			fmt.Fprintf(hash, "%s\x00%s\x00%d\x00%d\x00", name, filepath.ToSlash(rel), info.Size(), info.ModTime().UnixNano())
			return nil
		})
		if err != nil {
			return fmt.Errorf("honeycombd: fingerprint the canonical skill %q: %w", name, err)
		}
	}
	return nil
}

// hashAccountSkills writes what the skills folder of an account holds into hash:
// the name, the kind, the target of a link, the size and the time of every entry.
// A skill that was deleted by hand, a copy that was edited and a link that was
// pointed somewhere else all change it, so the next launch projects again.
func hashAccountSkills(hash io.Writer, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprint(hash, "absent\x00")
			return nil
		}
		return fmt.Errorf("honeycombd: read the skills folder of an account: %w", err)
	}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return fmt.Errorf("honeycombd: read an entry of a skills folder: %w", infoErr)
		}
		target := ""
		if info.Mode()&os.ModeSymlink != 0 {
			target, _ = os.Readlink(filepath.Join(dir, entry.Name()))
		}
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00%d\x00%d\x00", entry.Name(), info.Mode().String(), target,
			info.Size(), info.ModTime().UnixNano())
	}
	return nil
}

// recoverLocked runs the crash recovery of the placement state once per boot,
// before the first projection. A journal left behind by an interrupted run names
// the staging folders of that run, and they are swept before new work starts.
func (s *accountCapabilitySync) recoverLocked() error {
	if s.recovered {
		return nil
	}
	// The journals name the skills directories their staging folders live in.
	// Only the folders of the accounts this daemon manages are swept: a state file
	// that names any other folder is reported and left alone.
	managed := make([]string, 0, len(s.d.accounts.list()))
	for _, account := range s.d.accounts.list() {
		folder, folderErr := s.accountFolder(account)
		if folderErr != nil {
			continue
		}
		managed = append(managed, filepath.Join(folder, accountSkillsDirName))
	}
	recovery, err := skillplacement.Recover(s.d.skillStateDir(), managed...)
	for _, problem := range recovery.Errors {
		s.warn("skill placement recovery", client.Account{}, errors.New(problem))
	}
	if err != nil {
		return fmt.Errorf("honeycombd: recover the skill placement state: %w", err)
	}
	s.recovered = true
	return nil
}

// projectionStatus turns the outcome of one projection into the status a client
// reads: one item per skill, and the worst state of them for the account.
func (s *accountCapabilitySync) projectionStatus(account client.Account, targetDir string, result skillplacement.Result, syncErr error) client.SkillSyncAccountStatus {
	status := client.SkillSyncAccountStatus{Status: client.SkillSyncStatusSynced}
	if syncErr != nil {
		status.Status = client.SkillSyncStatusFailed
		status.Error = s.d.maskAccountPath(syncErr.Error())
		return s.rememberLocked(account, status)
	}
	items := make([]client.SkillSyncItemStatus, 0, len(result.Items))
	mechanisms := make([]skillplacement.Mechanism, 0, len(result.Items))
	reasons := make([]string, 0)
	for _, item := range result.Items {
		entry := client.SkillSyncItemStatus{
			Skill:  item.Name,
			Target: s.d.maskAccountPath(filepath.Join(targetDir, item.Name)),
			Digest: item.Digest,
		}
		switch item.Status {
		case skillplacement.StatusPlaced, skillplacement.StatusUnchanged:
			entry.Status = client.SkillSyncStatusSynced
			entry.Mechanism = skillSyncMechanism(item.Mechanism)
			mechanisms = append(mechanisms, item.Mechanism)
		case skillplacement.StatusRemoved:
			// The skill left the folder, which is what the policy wants.
			entry.Status = client.SkillSyncStatusSynced
		case skillplacement.StatusConflict:
			entry.Status = client.SkillSyncStatusConflict
			entry.Error = s.d.maskAccountPath(item.Reason)
			reasons = append(reasons, entry.Error)
		default:
			entry.Status = client.SkillSyncStatusFailed
			entry.Error = s.d.maskAccountPath(item.Reason)
			reasons = append(reasons, entry.Error)
		}
		items = append(items, entry)
	}
	status.Items = items
	status.Mechanism = projectionMechanism(mechanisms)
	switch {
	case result.Count(skillplacement.StatusFailed) > 0:
		status.Status = client.SkillSyncStatusFailed
	case result.Count(skillplacement.StatusConflict) > 0:
		status.Status = client.SkillSyncStatusConflict
	}
	switch len(reasons) {
	case 0:
	case 1:
		status.Error = reasons[0]
	default:
		status.Error = fmt.Sprintf("%d of %d skills could not be projected", len(reasons), len(items))
	}
	return s.rememberLocked(account, status)
}

// rememberLocked stores the status of one account and fills in what names it.
func (s *accountCapabilitySync) rememberLocked(account client.Account, status client.SkillSyncAccountStatus) client.SkillSyncAccountStatus {
	status.AccountID = account.ID
	status.Agent = account.Agent
	status.AccountName = account.Name
	if status.UpdatedAt.IsZero() {
		status.UpdatedAt = s.now()
	}
	s.statuses[account.ID] = status
	return status
}

// now is the clock of the projection, which a test replaces through the daemon.
func (s *accountCapabilitySync) now() time.Time {
	if s.d != nil && s.d.now != nil {
		return s.d.now().UTC()
	}
	return time.Now().UTC()
}

// skillSyncMechanism names the way one skill reached an account the way a client
// reads it.
func skillSyncMechanism(mechanism skillplacement.Mechanism) string {
	switch mechanism {
	case skillplacement.MechanismAlias:
		if runtime.GOOS == "windows" {
			return client.SkillSyncMechanismJunction
		}
		return client.SkillSyncMechanismSymlink
	case skillplacement.MechanismCopy:
		return client.SkillSyncMechanismCopy
	default:
		return ""
	}
}

// projectionMechanism is the way an account holds its skills. A copy is the
// fallback a filesystem that can not host a link leaves, so an account that
// needed one reports it.
func projectionMechanism(mechanisms []skillplacement.Mechanism) string {
	for _, mechanism := range mechanisms {
		if mechanism == skillplacement.MechanismCopy {
			return client.SkillSyncMechanismCopy
		}
	}
	if len(mechanisms) > 0 {
		return skillSyncMechanism(skillplacement.MechanismAlias)
	}
	return ""
}

// warnAccount writes one line about the capability projection of an account. A
// daemon built without a logger, as a test builds one, stays quiet.
func (d *Daemon) warnAccount(message string, account client.Account, err error) {
	if err == nil || d.logger == nil {
		return
	}
	attributes := []any{daemonlog.ErrorKey, err}
	if account.ID != "" {
		attributes = append([]any{"account", account.ID, "agent", account.Agent}, attributes...)
	}
	d.logger.Warn(message, attributes...)
}

// warn is warnAccount for one coordinator.
func (s *accountCapabilitySync) warn(message string, account client.Account, err error) {
	if s.d == nil {
		return
	}
	s.d.warnAccount(message, account, err)
}

// capabilityBridgeReady reports whether the daemon can serve the capability
// bridge. The built-in capability firewall already serves HiveWork, builtin
// skills, and GenUI tools even when no external MCP server is configured.
func (d *Daemon) capabilityBridgeReady() bool {
	return d.firewall != nil
}

// applyAccountCapabilities prepares the settings folder of an isolated account
// and the launch of the agent that runs in it: the managed skills are projected
// first, and the agent is then handed the bridge of the capability broker in the
// form it reads.
//
// A conversation without an account is the Default sign-in of the agent, whose
// folder is the home folder of the person at this computer. Nothing here writes,
// links or creates anything for it: the launch stays exactly as it was.
func (d *Daemon) applyAccountCapabilities(launch *agentsession.Launch, stored agentsession.Session) error {
	accountID := strings.TrimSpace(stored.Account)
	if accountID == "" || d.accounts == nil {
		return nil
	}
	account, ok := d.accounts.find(accountID)
	if !ok {
		return fmt.Errorf("the account %s of this conversation is gone; open a new conversation with another account", accountID)
	}
	// A server the capability pool already runs for this account is not kept a
	// second time in the settings folder of the account: the agent would start an
	// upstream of its own beside the pooled one, and the machine would pay for
	// both. The edit writes nothing when the folder holds no duplicate.
	d.pruneAccountDuplicateMCPs(account)
	// The skills the policy admits are projected before the agent starts, so a
	// skill that was enabled a moment ago is already in the folder of the
	// account. A projection that failed leaves the launch as it is: the account
	// still runs, and its status says what could not be projected.
	if status, err := d.syncAccountCapabilities(account.ID, false); err != nil {
		d.warnAccount("the skills of an account were not projected", account, err)
	} else if status.Status != client.SkillSyncStatusSynced {
		d.warnAccount("the skills of an account are not all projected", account, errors.New(status.Error))
	}
	switch account.Agent {
	case codexAgentID:
		return d.offerCodexAccountCapabilities(launch, stored, account)
	case piAgentID:
		return d.offerPiAccountCapabilities(launch, stored, account)
	}
	return nil
}

// pruneAccountDuplicateMCPs removes from the settings folder of an isolated
// account every MCP server the capability pool of this computer already runs for
// it, so the agent starts no upstream of its own beside the pooled one.
//
// The names come from the policy the account resolves to, which is what the
// broker serves it. Nothing is written when the folder holds no duplicate, and a
// folder that can not be pruned leaves the launch as it is: the account still
// runs.
func (d *Daemon) pruneAccountDuplicateMCPs(account client.Account) {
	if d.accounts == nil || d.capabilities == nil {
		return
	}
	bindings, err := d.capabilities.Resolve(PolicyScope{AgentID: account.Agent, AccountID: account.ID})
	if err != nil {
		return
	}
	if len(bindings.Servers) == 0 {
		return
	}
	report, err := accountcap.PruneDuplicateAccountMCPs(account.Agent, d.accounts.folder(account.ID), bindings.Servers)
	if err != nil {
		d.warnAccount("the MCP servers an account keeps twice were not removed", account, err)
		return
	}
	if len(report.Removed) > 0 {
		d.logger.Info("duplicate MCP servers of an isolated account were removed",
			"account", account.ID, "servers", report.Removed)
	}
}

// offerCodexAccountCapabilities prepares the settings folder of an isolated Codex
// account and the environment of its process.
//
// Codex keeps its sign-in, the lock of that sign-in and the model cache of the
// account in the folder CODEX_HOME names, so those three are checked before
// anything else: a link in the place of one of them would let a file of the host
// answer for the account, or let the account write into the host, and the agent
// is then not started at all.
//
// The one MCP server HoneyComb adds goes into the block of config.toml that
// HoneyComb owns and holds no credential: a program and its subcommand. The token
// of the session reaches the bridge through the environment of the process.
func (d *Daemon) offerCodexAccountCapabilities(launch *agentsession.Launch, stored agentsession.Session, account client.Account) error {
	folder := d.accounts.folder(account.ID)
	if err := accountcap.ValidateCodexPrivateEntries(folder); err != nil {
		return fmt.Errorf("the settings folder of the account %q can not be used: %s", account.Name, d.maskAccountPath(err.Error()))
	}
	if !d.capabilityBridgeReady() {
		return nil
	}
	self, err := executablePath()
	if err != nil {
		d.warnAccount("the codex account runs without the capability bridge", account, err)
		return nil
	}
	entry := accountcap.CodexMCPEntry{Command: self, Args: []string{capCommand}}
	if err := accountcap.SyncCodexMCPConfig(folder, entry); err != nil {
		return fmt.Errorf("the settings folder of the account %q can not be used: %s", account.Name, d.maskAccountPath(err.Error()))
	}
	d.injectAccountBridgeEnv(launch, stored, account, self)
	return nil
}

// offerPiAccountCapabilities gives an isolated Pi the capability extension it
// reaches HoneyComb through.
//
// Pi reads extensions from its command line, so the extension is written into the
// cache folder of the daemon, which belongs to no account and to no person, and
// the launch is pointed at it. The file holds a program and no credential, and
// the auth.json of the account is never read or written: the token of the session
// reaches the extension through the environment of the process.
func (d *Daemon) offerPiAccountCapabilities(launch *agentsession.Launch, stored agentsession.Session, account client.Account) error {
	if !d.capabilityBridgeReady() {
		return nil
	}
	self, err := executablePath()
	if err != nil {
		d.warnAccount("the pi account runs without the capability bridge", account, err)
		return nil
	}
	extension, err := accountcap.MaterializePiMCPExtension(filepath.Join(d.dataDirPath(), piExtensionCacheDirName))
	if err != nil {
		return fmt.Errorf("the capability extension of the account %q can not be written: %s", account.Name, d.maskAccountPath(err.Error()))
	}
	if launch.Env == nil {
		launch.Env = make(map[string]string)
	}
	launch.Env[acp.PiExtensionEnv] = extension
	d.injectAccountBridgeEnv(launch, stored, account, self)
	return nil
}

// injectAccountBridgeEnv hands the launch of an isolated agent the variables its
// capability bridge is reached with, and ends the token with the process it was
// given to.
//
// The token is a secret of this launch, so the agent is never heard repeating it,
// and its revocation is chained after whatever the launch already ended with, so
// one bridge never takes the end of another away.
func (d *Daemon) injectAccountBridgeEnv(launch *agentsession.Launch, stored agentsession.Session, account client.Account, command string) {
	if d.firewall == nil {
		return
	}
	role, actor, domain, projectID := protocol.RunRoleWorker, "session:"+stored.ID, "", ""
	if d.sessions != nil {
		if record, ok := d.sessions.Find(stored.ID); ok {
			projectID = record.Session.ProjectID
			switch {
			case record.Session.IsBot():
				if d.botStore != nil {
					bot, err := d.botStore.Get(record.Session.BotID)
					if err != nil {
						d.warnAccount("the account runs without the capability bridge", account, err)
						return
					}
					role, actor, domain = protocol.RunRoleBot, botActor(bot.ID), bot.Domain
				} else {
					role = protocol.RunRoleBot
				}
			case record.Session.ParentID == "":
				role = protocol.RunRoleLead
			default:
				role = protocol.RunRoleWorker
			}
		}
	}
	var toolExposure string
	if d.capabilities != nil {
		bindings, err := d.capabilities.Resolve(PolicyScope{ProjectID: projectID, AgentID: account.Agent, AccountID: account.ID})
		if err != nil {
			d.warnAccount("the account runs without the capability bridge", account, err)
			return
		}
		toolExposure = bindings.ToolExposure
	}
	issued, err := d.firewall.IssueSession(capbroker.SessionContext{
		Actor:        actor,
		Role:         role,
		DomainID:     domain,
		ProjectID:    projectID,
		ToolExposure: toolExposure,
	})
	if err != nil {
		d.warnAccount("the account runs without the capability bridge", account, err)
		return
	}
	if launch.Env == nil {
		launch.Env = make(map[string]string)
	}
	launch.Env[capCommandEnv] = command
	launch.Env[capSocketEnv] = d.SocketPath()
	launch.Env[capTokenEnv] = issued.Token
	launch.Secrets = append(launch.Secrets, issued.Token)
	previous := launch.Ended
	launch.Ended = func() {
		_ = d.firewall.RevokeSession(issued.Token)
		if previous != nil {
			previous()
		}
	}
}

// accountHostSessionEnv lists the variables of a session of the host that an
// isolated account must not inherit.
//
// Only Claude Code names any: a Claude Code started inside another session of
// Claude Code takes itself for a child of it, attributes its transcripts to that
// session and answers on the socket of the host. The variables are removed only
// for a launch that points the agent at the settings folder of an account, so the
// Default sign-in keeps the environment it always had.
func (d *Daemon) accountHostSessionEnv(agent string, env map[string]string) []string {
	if d.accounts == nil {
		return nil
	}
	isolation, supported := d.accounts.isolation(agent)
	if !supported || !hasEnvKey(env, isolation.ConfigEnv) {
		return nil
	}
	if agent == claudeAgentID {
		return accountcap.ClaudeHostSessionEnvKeys()
	}
	return nil
}
