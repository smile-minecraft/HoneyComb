package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// skillDirName is the folder of the data directory that holds the canonical copy
// of every skill, one directory per skill name.
const skillDirName = "skills"

// skillFileName is the markdown document of one skill package.
const skillFileName = "SKILL.md"

// The layers a skill of the catalog is read from. The canonical store is the copy
// the daemon owns, every other folder is somebody else's, and a builtin is
// compiled into the broker binary: the catalog lists it, and no file on disk
// backs one, so a removal is refused and the layer is the read-only marker a
// client reads.
const (
	skillLayerCanonical = "canonical"
	skillLayerExternal  = "external"
	skillLayerBuiltin   = "builtin"
)

// skillEntry is one skill the catalog found on disk: the summary a client reads
// and the body it fetches with skill.get.
type skillEntry struct {
	summary client.SkillSummary
	content string
}

// skillScanRoot is one folder the catalog walks and the layer its skills belong
// to.
type skillScanRoot struct {
	root  string
	layer string
}

// skillFrontmatter is the header of a skill document.
type skillFrontmatter struct {
	Name        string
	Description string
	Triggers    []string
	StackTags   []string
	Roles       []string
}

// canonicalSkillRoot is the folder the daemon owns: one directory per skill, and
// the master copy an account follows a link back to.
func (d *Daemon) canonicalSkillRoot() string {
	return filepath.Join(d.cfg.DataDir, skillDirName)
}

// placementModeName is the projection the daemon prefers on this platform: a
// symbolic link on Unix, a directory junction on Windows.
func placementModeName() string {
	if runtime.GOOS == "windows" {
		return client.SkillSyncMechanismJunction
	}
	return client.SkillSyncMechanismSymlink
}

// handleSkillList answers skill.list.
func (d *Daemon) handleSkillList(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SkillListParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	entries, err := d.scanSkills()
	if err != nil {
		return nil, internalError(err)
	}
	out := make([]client.SkillSummary, 0, len(entries))
	for _, entry := range entries {
		if entry.summary.Disabled && !p.IncludeDisabled {
			continue
		}
		if !skillMatchesFilter(entry.summary, p) {
			continue
		}
		out = append(out, entry.summary)
	}
	return out, nil
}

// handleSkillGet answers skill.get.
func (d *Daemon) handleSkillGet(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, invalidParams("name is required")
	}
	entry, ok, err := d.findSkill(name)
	if err != nil {
		return nil, internalError(err)
	}
	if !ok {
		return nil, notFound("skill %q is not in the catalog", name)
	}
	return client.SkillDetail{SkillSummary: entry.summary, Content: entry.content}, nil
}

// handleSkillUpsert answers skill.upsert.
func (d *Daemon) handleSkillUpsert(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SkillUpsert
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if err := skillplacement.ValidateSkillName(name); err != nil {
		return nil, invalidParams("skill name %v", err)
	}
	if err := validateSkillRoles(p.Roles); err != nil {
		return nil, invalidParams("skill %q: %v", name, err)
	}
	document := renderSkillDocument(p, skillBody(p.Content))

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	if err := d.writeCanonicalSkill(name, document); err != nil {
		return nil, internalError(err)
	}
	// The off switch of a skill is global, so it belongs to the document rather
	// than to the package: an agent reads the package either way.
	if err := d.updateCapabilities(func(next *CapabilitiesConfig) error {
		next.Skills.Disabled = setMembership(next.Skills.Disabled, name, p.Disabled)
		return nil
	}); err != nil {
		return nil, internalError(err)
	}
	entry, ok, err := d.findSkill(name)
	if err != nil {
		return nil, internalError(err)
	}
	if !ok {
		return nil, internalError(fmt.Errorf("honeycombd: the skill %q was written and the catalog does not hold it", name))
	}
	// The compiler of the running daemon indexes the file the moment it is
	// written, so honeycomb_skill_load reads the skill without a restart.
	d.reloadSkillCompiler()
	d.publish(client.EventSkillChanged, capabilityChangeEvent{Subject: name, Action: "upsert"})
	return client.SkillDetail{SkillSummary: entry.summary, Content: entry.content}, nil
}

// handleSkillRemove answers skill.remove.
func (d *Daemon) handleSkillRemove(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if err := skillplacement.ValidateSkillName(name); err != nil {
		return nil, invalidParams("skill name %v", err)
	}

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	// A builtin skill is compiled into the daemon, so there is no file of it in
	// the store: a removal is refused instead of reported as done, and nothing
	// on disk is touched. A canonical skill of the same name shadows the
	// builtin, so removing that one is allowed and reveals the builtin again.
	if !d.canonicalSkillExists(name) && isBuiltinSkill(name) {
		return nil, invalidParams("skill %q is a builtin skill this build ships: it is read-only and has no file in the skill store to remove", name)
	}
	if err := d.removeCanonicalSkill(name); err != nil {
		return nil, err
	}
	if err := d.updateCapabilities(func(next *CapabilitiesConfig) error {
		next.Skills.Disabled = withoutName(next.Skills.Disabled, name)
		next.Skills.Enabled = withoutName(next.Skills.Enabled, name)
		return nil
	}); err != nil {
		return nil, internalError(err)
	}
	// The removed skill leaves the index of the running daemon, so a load of it
	// fails right away instead of serving a skill the store no longer holds.
	d.reloadSkillCompiler()
	d.publish(client.EventSkillChanged, capabilityChangeEvent{Subject: name, Action: "remove"})
	return map[string]any{"ok": true, "name": name}, nil
}

// handleSkillSourcesSet answers skill.sources.set.
func (d *Daemon) handleSkillSourcesSet(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SkillSourcesSet
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	sources := make([]client.SkillSourceConfig, 0, len(p.Sources))
	seen := make(map[string]bool, len(p.Sources))
	for i, source := range p.Sources {
		path := strings.TrimSpace(source.Path)
		if path == "" {
			return nil, invalidParams("skill source %d needs a path", i)
		}
		if seen[path] {
			return nil, invalidParams("skill source %q is listed twice", path)
		}
		seen[path] = true
		sources = append(sources, client.SkillSourceConfig{
			Path:    path,
			Enabled: source.Enabled,
			Label:   strings.TrimSpace(source.Label),
		})
	}

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	// The enabled folders go into the capability document, because that is the
	// list the compiler of the agents indexes; the label and the switch of every
	// folder live in the record beside it.
	if err := d.updateCapabilities(func(next *CapabilitiesConfig) error {
		paths := make([]string, 0, len(sources))
		for _, source := range sources {
			if source.Enabled {
				paths = append(paths, source.Path)
			}
		}
		next.Skills.Paths = paths
		return nil
	}); err != nil {
		return nil, internalError(err)
	}
	if err := d.updateCapabilityGovernance(func(governance *capabilityGovernance) {
		governance.SkillSources = sources
	}); err != nil {
		return nil, internalError(err)
	}
	// The folders of the index are part of what the compiler was built with, so
	// the new list replaces the old one of the running daemon.
	d.reloadSkillCompiler()
	d.publish(client.EventSkillChanged, capabilityChangeEvent{Action: "sources"})
	return sources, nil
}

// handleSkillSync answers skill.sync.
func (d *Daemon) handleSkillSync(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SkillSyncParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	accounts, err := d.syncAccounts(p.AccountIDs)
	if err != nil {
		return nil, err
	}

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	store, err := skillplacement.NewStore(d.canonicalSkillRoot())
	if err != nil {
		return nil, internalError(err)
	}
	desired, err := d.desiredSkillNames()
	if err != nil {
		return nil, internalError(err)
	}
	stateDir := skillplacement.DefaultStateDir(d.cfg.DataDir)
	statuses := make([]client.SkillSyncAccountStatus, 0, len(accounts))
	for _, account := range accounts {
		statuses = append(statuses, d.syncAccountSkills(store, stateDir, account, desired))
	}
	d.publish(client.EventCapabilitySyncUpdated, capabilitySyncEvent{Accounts: statuses})
	return statuses, nil
}

// syncAccounts resolves the accounts a sync projects onto. An empty list names
// every isolated account of this computer.
func (d *Daemon) syncAccounts(ids []string) ([]client.Account, error) {
	if d.accounts == nil {
		return nil, internalError(errors.New("honeycombd: the account store is not open"))
	}
	accounts := d.accounts.list()
	if len(ids) == 0 {
		return accounts, nil
	}
	byID := make(map[string]client.Account, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	out := make([]client.Account, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if seen[id] {
			continue
		}
		seen[id] = true
		account, ok := byID[id]
		if !ok {
			return nil, notFound("account %q is not one of this computer", id)
		}
		out = append(out, account)
	}
	return out, nil
}

// desiredSkillNames is what every account should hold: the canonical skills that
// are not turned off.
func (d *Daemon) desiredSkillNames() ([]string, error) {
	store, err := skillplacement.NewStore(d.canonicalSkillRoot())
	if err != nil {
		return nil, err
	}
	packages, err := store.List()
	if err != nil {
		return nil, err
	}
	disabled, err := d.disabledSkillNames()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(packages))
	for _, pkg := range packages {
		if disabled[pkg.Name] {
			continue
		}
		names = append(names, pkg.Name)
	}
	return names, nil
}

// syncAccountSkills projects the canonical skills onto one account and reports
// what the placement engine did. A conflict is something the engine does not own
// and leaves untouched, so it is reported and never overwritten.
func (d *Daemon) syncAccountSkills(store *skillplacement.Store, stateDir string, account client.Account, desired []string) client.SkillSyncAccountStatus {
	target := filepath.Join(d.accounts.folder(account.ID), skillDirName)
	status := client.SkillSyncAccountStatus{
		AccountID:   account.ID,
		Agent:       account.Agent,
		AccountName: account.Name,
		UpdatedAt:   d.now().UTC(),
	}
	engine, err := skillplacement.NewEngine(store, target, stateDir,
		skillplacement.WithAccountKey(account.ID),
		skillplacement.WithClock(d.now),
	)
	if err != nil {
		status.Status = client.SkillSyncStatusFailed
		status.Error = err.Error()
		return status
	}
	result, err := engine.Sync(desired)
	if err != nil {
		status.Status = client.SkillSyncStatusFailed
		status.Error = err.Error()
		return status
	}
	status.Status = client.SkillSyncStatusSynced
	conflicts, failed := false, false
	for _, item := range result.Items {
		if item.Status == skillplacement.StatusRemoved {
			// A skill that is no longer wanted was cleaned up: there is nothing
			// left of it in the account to report.
			continue
		}
		entry := client.SkillSyncItemStatus{
			Skill:     item.Name,
			Target:    filepath.Join(target, item.Name),
			Status:    skillSyncItemStatus(item.Status),
			Mechanism: skillSyncMechanism(item.Mechanism),
			Digest:    item.Digest,
			Error:     item.Reason,
			UpdatedAt: d.now().UTC(),
		}
		switch item.Status {
		case skillplacement.StatusConflict:
			conflicts = true
		case skillplacement.StatusFailed:
			failed = true
		}
		if status.Mechanism == "" {
			status.Mechanism = entry.Mechanism
		}
		status.Items = append(status.Items, entry)
	}
	switch {
	case failed:
		status.Status = client.SkillSyncStatusFailed
	case conflicts:
		status.Status = client.SkillSyncStatusConflict
	}
	return status
}

// skillSyncStatuses reports the projection of the canonical skills onto every
// isolated account, as the receipt of the placement engine recorded it. It reads
// the receipts and places nothing.
func (d *Daemon) skillSyncStatuses() ([]client.SkillSyncAccountStatus, error) {
	if d.accounts == nil {
		return nil, nil
	}
	accounts := d.accounts.list()
	if len(accounts) == 0 {
		return nil, nil
	}
	stateDir := skillplacement.DefaultStateDir(d.cfg.DataDir)
	out := make([]client.SkillSyncAccountStatus, 0, len(accounts))
	for _, account := range accounts {
		out = append(out, d.accountSkillStatus(stateDir, account))
	}
	return out, nil
}

// accountSkillStatus reads the receipt of one account.
func (d *Daemon) accountSkillStatus(stateDir string, account client.Account) client.SkillSyncAccountStatus {
	status := client.SkillSyncAccountStatus{
		AccountID:   account.ID,
		Agent:       account.Agent,
		AccountName: account.Name,
		Status:      client.SkillSyncStatusPending,
	}
	raw, err := os.ReadFile(skillplacement.ReceiptPath(stateDir, account.ID))
	if err != nil {
		return status
	}
	var receipt skillplacement.Receipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return status
	}
	status.UpdatedAt = receipt.UpdatedAt
	status.Status = client.SkillSyncStatusSynced
	for _, entry := range receipt.Entries {
		item := client.SkillSyncItemStatus{
			Skill:     entry.Name,
			Target:    entry.Target,
			Status:    client.SkillSyncStatusSynced,
			Mechanism: skillSyncMechanism(entry.Mechanism),
			Digest:    entry.Digest,
			UpdatedAt: entry.PlacedAt,
		}
		if status.Mechanism == "" {
			status.Mechanism = item.Mechanism
		}
		status.Items = append(status.Items, item)
	}
	return status
}

// skillSyncItemStatus words the outcome of one skill for a client.
func skillSyncItemStatus(status skillplacement.Status) string {
	switch status {
	case skillplacement.StatusConflict:
		return client.SkillSyncStatusConflict
	case skillplacement.StatusFailed:
		return client.SkillSyncStatusFailed
	case skillplacement.StatusPlaced, skillplacement.StatusUnchanged:
		return client.SkillSyncStatusSynced
	default:
		return client.SkillSyncStatusPending
	}
}

// skillSummaries reports every skill the catalog holds, with the off switch of
// each one.
func (d *Daemon) skillSummaries() ([]client.SkillSummary, error) {
	entries, err := d.scanSkills()
	if err != nil {
		return nil, err
	}
	out := make([]client.SkillSummary, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.summary)
	}
	return out, nil
}

// findSkill looks one skill up in the catalog.
func (d *Daemon) findSkill(name string) (skillEntry, bool, error) {
	entries, err := d.scanSkills()
	if err != nil {
		return skillEntry{}, false, err
	}
	for _, entry := range entries {
		if entry.summary.Name == name {
			return entry, true, nil
		}
	}
	return skillEntry{}, false, nil
}

// skillMatchesFilter applies the filter of skill.list. A zero filter matches
// every skill.
func skillMatchesFilter(summary client.SkillSummary, params client.SkillListParams) bool {
	if layer := strings.TrimSpace(params.Layer); layer != "" && !strings.EqualFold(summary.Layer, layer) {
		return false
	}
	if role := strings.TrimSpace(params.Role); role != "" && len(summary.Roles) > 0 && !slices.Contains(summary.Roles, role) {
		// A skill that names no role is offered to every role.
		return false
	}
	query := strings.ToLower(strings.TrimSpace(params.Query))
	if query == "" {
		return true
	}
	haystack := strings.ToLower(summary.Name + " " + summary.Description + " " + strings.Join(summary.Triggers, " "))
	return strings.Contains(haystack, query)
}

// disabledSkillNames reports the skills the document turned off for everybody.
func (d *Daemon) disabledSkillNames() (map[string]bool, error) {
	config, err := d.capabilities.Config()
	if err != nil {
		return nil, err
	}
	return keySet(trimmedList(config.Skills.Disabled)), nil
}

// skillSourceConfigs reports the external folders the catalog scans, in the order
// the person set them. The canonical store is not one of them: it is the copy the
// daemon owns rather than a folder somebody configured.
func (d *Daemon) skillSourceConfigs() ([]client.SkillSourceConfig, error) {
	governance, err := d.loadCapabilityGovernance()
	if err != nil {
		return nil, err
	}
	if len(governance.SkillSources) > 0 {
		return slices.Clone(governance.SkillSources), nil
	}
	config, err := d.capabilities.Config()
	if err != nil {
		return nil, err
	}
	sources := make([]client.SkillSourceConfig, 0, len(config.Skills.Paths))
	for _, path := range config.Skills.Paths {
		if path = strings.TrimSpace(path); path == "" {
			continue
		}
		sources = append(sources, client.SkillSourceConfig{Path: path, Enabled: true})
	}
	return sources, nil
}

// skillScanRoots lists the folders the catalog walks: the canonical store first,
// then every external folder that is switched on.
func (d *Daemon) skillScanRoots() ([]skillScanRoot, error) {
	roots := []skillScanRoot{{root: d.canonicalSkillRoot(), layer: skillLayerCanonical}}
	sources, err := d.skillSourceConfigs()
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		layer := strings.TrimSpace(source.Label)
		if layer == "" {
			layer = skillLayerExternal
		}
		roots = append(roots, skillScanRoot{root: source.Path, layer: layer})
	}
	return roots, nil
}

// scanSkills walks every skill root and reports one entry per SKILL.md. The
// canonical store comes first, so the copy the daemon owns wins over one of the
// same name from elsewhere, and the builtin skills of the broker close the list
// so a person reads the whole catalog a run indexes. Nothing here writes: a scan
// only reads.
func (d *Daemon) scanSkills() ([]skillEntry, error) {
	disabled, err := d.disabledSkillNames()
	if err != nil {
		return nil, err
	}
	roots, err := d.skillScanRoots()
	if err != nil {
		return nil, err
	}
	entries := make([]skillEntry, 0, 8)
	seen := make(map[string]bool, 8)
	visited := 0
	for _, root := range roots {
		scanSkillRoot(root, seen, &visited, &entries)
	}
	entries = append(entries, builtinSkillEntries(seen)...)
	for i := range entries {
		entries[i].summary.Disabled = disabled[entries[i].summary.Name]
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].summary.Name < entries[j].summary.Name
	})
	return entries, nil
}

// scanSkillRoot walks one skill root under the published scan limits, so a folder
// that an agent cannot have placed can also never stall the catalog.
func scanSkillRoot(root skillScanRoot, seen map[string]bool, visited *int, out *[]skillEntry) {
	info, err := os.Stat(root.root)
	if err != nil || !info.IsDir() {
		return
	}
	rootAbs, err := filepath.Abs(root.root)
	if err != nil {
		return
	}
	_ = filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != rootAbs {
			*visited = *visited + 1
			if *visited > skillplacement.MaxScanEntries {
				return fs.SkipAll
			}
			if rel, relErr := filepath.Rel(rootAbs, path); relErr == nil {
				depth := strings.Count(filepath.ToSlash(rel), "/") + 1
				if entry.IsDir() && depth >= skillplacement.MaxScanDepth {
					return filepath.SkipDir
				}
				if depth > skillplacement.MaxScanDepth {
					return nil
				}
			}
		}
		if entry.Type()&os.ModeSymlink != 0 {
			// A link in a skill root is not a skill of this computer.
			return nil
		}
		if entry.IsDir() {
			if path != rootAbs && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(entry.Name(), skillFileName) {
			return nil
		}
		skill, ok := readSkillEntry(path, root.layer)
		if !ok || seen[skill.summary.Name] {
			return nil
		}
		seen[skill.summary.Name] = true
		*out = append(*out, skill)
		return nil
	})
}

// builtinSkillEntries reports the skills compiled into the broker binary as
// catalog entries, in the order the broker ships them. A name the catalog
// already holds from disk is left out, so a file with the same name replaces the
// builtin instead of being listed twice. The layer of every entry is the builtin
// layer, which is the read-only marker a client reads.
func builtinSkillEntries(seen map[string]bool) []skillEntry {
	builtins := capbroker.DefaultBuiltinSkills()
	entries := make([]skillEntry, 0, len(builtins))
	for _, builtin := range builtins {
		name := strings.TrimSpace(builtin.Name)
		if name == "" || seen[name] || skillplacement.ValidateSkillName(name) != nil {
			continue
		}
		_, body, err := parseSkillDocument(builtin.Content)
		if err != nil {
			continue
		}
		seen[name] = true
		entries = append(entries, skillEntry{
			summary: client.SkillSummary{
				Name:        name,
				Description: strings.TrimSpace(builtin.Description),
				Layer:       skillLayerBuiltin,
				Path:        strings.TrimSpace(builtin.Path),
				BodyTokens:  capbroker.EstimateTokens(builtin.Content),
				LazyLoad:    true,
				Triggers:    builtin.Triggers,
				StackTags:   builtin.StackTags,
				Roles:       builtin.Roles,
			},
			content: body,
		})
	}
	return entries
}

// isBuiltinSkill reports whether the broker ships a skill of that name.
func isBuiltinSkill(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	return slices.ContainsFunc(capbroker.DefaultBuiltinSkills(), func(builtin capbroker.BuiltinSkill) bool {
		return strings.TrimSpace(builtin.Name) == name
	})
}

// reloadSkillCompiler re-indexes the skills of this daemon after the store
// changed, so honeycomb_skill_load and the skill index of the next session read
// what the store holds now instead of what it held at boot. The folders are
// replaced before the reload, so a source the person added or removed is
// indexed the same way.
func (d *Daemon) reloadSkillCompiler() {
	if d.skillCompiler == nil {
		return
	}
	if d.capabilities != nil {
		d.skillCompiler.SetSources(d.capabilities.skillSources())
	}
	d.skillCompiler.Reload()
}

// readSkillEntry reads one SKILL.md into the summary a client sees and the body
// skill.get serves. A file that does not parse is left out of the catalog rather
// than served half read.
func readSkillEntry(path, layer string) (skillEntry, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > skillplacement.MaxFileBytes {
		return skillEntry{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return skillEntry{}, false
	}
	front, body, err := parseSkillDocument(string(raw))
	if err != nil {
		return skillEntry{}, false
	}
	name := strings.TrimSpace(front.Name)
	if name == "" {
		name = filepath.Base(filepath.Dir(path))
	}
	if err := skillplacement.ValidateSkillName(name); err != nil {
		return skillEntry{}, false
	}
	return skillEntry{
		summary: client.SkillSummary{
			Name:        name,
			Description: strings.TrimSpace(front.Description),
			Layer:       layer,
			Path:        filepath.Dir(path),
			BodyTokens:  capbroker.EstimateTokens(string(raw)),
			LazyLoad:    true,
			Triggers:    front.Triggers,
			StackTags:   front.StackTags,
			Roles:       front.Roles,
		},
		content: body,
	}, true
}

// writeCanonicalSkill stores one skill in the canonical store. The document is
// written and synced to a temporary file and renamed over its target, so an agent
// that follows a link into the store never reads half a skill. The package is
// marked read-only afterwards, so an agent cannot edit the master copy through
// the link it was given.
func (d *Daemon) writeCanonicalSkill(name, document string) error {
	root := d.canonicalSkillRoot()
	if err := os.MkdirAll(root, 0o750); err != nil {
		return fmt.Errorf("honeycombd: create the skill store: %w", err)
	}
	store, err := skillplacement.NewStore(root)
	if err != nil {
		return err
	}
	if err := store.ReleasePackage(name); err != nil && !errors.Is(err, skillplacement.ErrSkillNotFound) {
		return err
	}
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("honeycombd: create the skill folder: %w", err)
	}
	if err := writeCapabilityFile(filepath.Join(dir, skillFileName), []byte(document), 0o640); err != nil {
		return err
	}
	if err := store.ProtectPackage(name); err != nil {
		return err
	}
	return nil
}

// removeCanonicalSkill deletes one skill of the canonical store. A package the
// daemon protected is released first, so the removal can take it away.
func (d *Daemon) removeCanonicalSkill(name string) error {
	root := d.canonicalSkillRoot()
	dir := filepath.Join(root, name)
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return notFound("skill %q is not in the canonical store", name)
		}
		return internalError(err)
	}
	if store, err := skillplacement.NewStore(root); err == nil {
		if err := store.ReleasePackage(name); err != nil && !errors.Is(err, skillplacement.ErrSkillNotFound) {
			return internalError(err)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return internalError(fmt.Errorf("honeycombd: remove the skill %q: %w", name, err))
	}
	return nil
}

// parseSkillDocument splits a skill document into its frontmatter and its body.
// The subset is the one the skill compiler reads, so a skill the daemon writes
// here is indexed exactly the same way as one it reads from a folder.
func parseSkillDocument(content string) (skillFrontmatter, string, error) {
	var front skillFrontmatter
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return front, normalized, nil
	}
	rest := strings.TrimPrefix(normalized, "---\n")
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		return front, strings.TrimPrefix(rest, "---\n"), nil
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return front, normalized, errors.New("unterminated frontmatter block")
	}
	header := rest[:end]
	body := strings.TrimPrefix(rest[end+len("\n---"):], "\n")

	currentList := ""
	for i, raw := range strings.Split(header, "\n") {
		line := strings.TrimSpace(stripSkillComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "-") {
			item := unquoteSkillValue(strings.TrimSpace(strings.TrimPrefix(line, "-")))
			if item == "" {
				continue
			}
			switch currentList {
			case "triggers":
				front.Triggers = append(front.Triggers, item)
			case "stack_tags":
				front.StackTags = append(front.StackTags, item)
			case "roles":
				front.Roles = append(front.Roles, item)
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return front, body, fmt.Errorf("frontmatter line %d: expected key: value", i+1)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		currentList = ""
		if value == "" {
			switch key {
			case "triggers", "stack_tags", "roles":
				currentList = key
			}
			continue
		}
		switch key {
		case "name":
			front.Name = unquoteSkillValue(value)
		case "description":
			front.Description = unquoteSkillValue(value)
		case "triggers":
			front.Triggers = append(front.Triggers, skillListValue(value)...)
		case "stack_tags", "stack-tags", "stacktags":
			front.StackTags = append(front.StackTags, skillListValue(value)...)
		case "roles":
			front.Roles = append(front.Roles, skillListValue(value)...)
		}
	}
	return front, body, nil
}

// stripSkillComment removes a trailing comment from one frontmatter line. A hash
// inside a quoted value is part of the value.
func stripSkillComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '#':
			return line[:i]
		}
	}
	return line
}

// unquoteSkillValue strips the quotes around one frontmatter value.
func unquoteSkillValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// skillListValue reads an inline "[a, b]" list or a single scalar.
func skillListValue(value string) []string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		if scalar := unquoteSkillValue(value); scalar != "" {
			return []string{scalar}
		}
		return nil
	}
	inner := strings.TrimSpace(value[1 : len(value)-1])
	if inner == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(inner, ",") {
		if item := unquoteSkillValue(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// renderSkillDocument writes one skill as the markdown the compiler indexes: the
// frontmatter it reads, then the body.
func renderSkillDocument(upsert client.SkillUpsert, body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", skillScalar(upsert.Name))
	if description := strings.TrimSpace(upsert.Description); description != "" {
		fmt.Fprintf(&b, "description: %s\n", skillScalar(description))
	}
	writeSkillList(&b, "triggers", upsert.Triggers)
	writeSkillList(&b, "stack_tags", upsert.StackTags)
	writeSkillList(&b, "roles", upsert.Roles)
	b.WriteString("---\n")
	if body = strings.TrimLeft(body, "\n"); body != "" {
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// writeSkillList writes one frontmatter list, block style.
func writeSkillList(b *strings.Builder, key string, values []string) {
	cleaned := trimmedList(values)
	if len(cleaned) == 0 {
		return
	}
	fmt.Fprintf(b, "%s:\n", key)
	for _, value := range cleaned {
		fmt.Fprintf(b, "  - %s\n", skillScalar(value))
	}
}

// skillScalar renders one frontmatter value. A value that could be read as a
// comment, a second key or a list is quoted, so reading the document back yields
// what was written.
func skillScalar(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "\"\""
	}
	needsQuote := strings.ContainsAny(value, ":#\"'\n\r\t") ||
		strings.HasPrefix(value, "-") || strings.HasPrefix(value, "[") || strings.HasPrefix(value, " ")
	if !needsQuote {
		return value
	}
	escaped := strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + escaped + "\""
}

// skillBody is the body of a skill the caller sent. A document that still
// carries its own frontmatter block contributes the body below it, so a skill
// read with skill.get can be written back the way it came.
func skillBody(content string) string {
	if !strings.HasPrefix(strings.ReplaceAll(content, "\r\n", "\n"), "---\n") {
		return content
	}
	_, body, err := parseSkillDocument(content)
	if err != nil {
		return content
	}
	return body
}

// validateSkillRoles refuses a role the compiler would reject, so a skill the
// daemon stores is always one it can index.
func validateSkillRoles(roles []string) error {
	cleaned := trimmedList(roles)
	if len(cleaned) == 0 {
		return nil
	}
	manifest := protocol.SkillManifest{
		Name:  "skill",
		Path:  skillFileName,
		Layer: protocol.KnowledgeLayerGlobal,
		Roles: cleaned,
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	return nil
}

// setMembership returns the list with name added or removed.
func setMembership(list []string, name string, member bool) []string {
	out := withoutName(list, name)
	if !member {
		return out
	}
	return append(out, name)
}

// withoutName returns the list without name, trimmed and in order.
func withoutName(list []string, name string) []string {
	out := make([]string, 0, len(list))
	for _, entry := range trimmedList(list) {
		if entry == name {
			continue
		}
		out = append(out, entry)
	}
	return out
}
