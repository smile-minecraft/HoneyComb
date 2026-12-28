package skillplacement

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fixture is a canonical store plus one account to place skills into.
type fixture struct {
	t        *testing.T
	root     string
	storeDir string
	target   string
	stateDir string
	store    *Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	storeDir := filepath.Join(root, "canonical", "skills")
	target := filepath.Join(root, "accounts", "codex", "skills")
	stateDir := filepath.Join(root, "state", "skill-placement")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relaxTree(t, root) })
	store, err := NewStore(storeDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return &fixture{t: t, root: root, storeDir: storeDir, target: target, stateDir: stateDir, store: store}
}

func (f *fixture) engine(opts ...EngineOption) *Engine {
	f.t.Helper()
	engine, err := NewEngine(f.store, f.target, f.stateDir, opts...)
	if err != nil {
		f.t.Fatalf("NewEngine: %v", err)
	}
	return engine
}

func (f *fixture) writeSkill(name string, files map[string]string) {
	f.t.Helper()
	writePackage(f.t, f.storeDir, name, files)
}

func (f *fixture) read(target, rel string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(rel)))
	if err != nil {
		f.t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func TestSyncLinksSkillIntoAccount(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{
		"SKILL.md":     "---\nname: alpha\n---\nalpha body\n",
		"notes/one.md": "note\n",
	})
	engine := f.engine(WithAccountKey("codex"))

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if result.Count(StatusPlaced) != 1 {
		t.Fatalf("items = %+v, want one placement", result.Items)
	}
	placed := result.Items[0]
	if placed.Mechanism != MechanismAlias {
		t.Fatalf("mechanism = %q, want %q", placed.Mechanism, MechanismAlias)
	}
	target := filepath.Join(f.target, "alpha")
	link, ok := readAlias(target)
	if !ok {
		t.Fatalf("%s is not a link", target)
	}
	if !samePath(link, filepath.Join(f.storeDir, "alpha")) {
		t.Fatalf("link target = %q, want %q", link, filepath.Join(f.storeDir, "alpha"))
	}
	if got := f.read(target, "SKILL.md"); !strings.Contains(got, "alpha body") {
		t.Fatalf("skill body through the link = %q", got)
	}
	if runtime.GOOS != "windows" {
		raw, err := os.Readlink(target)
		if err != nil {
			t.Fatalf("Readlink: %v", err)
		}
		if filepath.IsAbs(raw) {
			t.Fatalf("link stores the absolute path %q, want a relative one", raw)
		}
	}
}

func TestSyncFallsBackToVerifiedCopyWhenAliasFails(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{
		"SKILL.md":     "alpha body\n",
		"notes/one.md": "note\n",
	})
	engine := f.engine(
		WithAccountKey("codex"),
		WithAliasFunc(func(string, string) error { return errors.New("link refused") }),
	)

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if result.Count(StatusPlaced) != 1 {
		t.Fatalf("items = %+v, want one placement", result.Items)
	}
	if result.Items[0].Mechanism != MechanismCopy {
		t.Fatalf("mechanism = %q, want %q", result.Items[0].Mechanism, MechanismCopy)
	}
	target := filepath.Join(f.target, "alpha")
	if _, isLink := readAlias(target); isLink {
		t.Fatalf("%s is still a link, want a copy", target)
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() {
		t.Fatalf("stat %s: %v", target, err)
	}
	if got := f.read(target, "notes/one.md"); got != "note\n" {
		t.Fatalf("copied note = %q", got)
	}
	pkg, err := f.store.Resolve("alpha")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	copied, err := PackageDigest(target)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if copied.Sum != pkg.Digest {
		t.Fatalf("copy digest = %s, canonical = %s", copied.Sum, pkg.Digest)
	}
	entries, err := os.ReadDir(f.target)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if isScratchName(entry.Name()) {
			t.Fatalf("staging directory %s survived the sync", entry.Name())
		}
	}
}

func TestSyncReportsConflictForForeignTarget(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "canonical\n"})
	foreign := writePackage(t, f.target, "alpha", map[string]string{"SKILL.md": "hand written\n"})
	engine := f.engine(WithAccountKey("codex"))

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	conflicts := result.Conflicts()
	if len(conflicts) != 1 || conflicts[0].Name != "alpha" {
		t.Fatalf("conflicts = %+v, want alpha", result.Items)
	}
	if got := f.read(foreign, "SKILL.md"); got != "hand written\n" {
		t.Fatalf("foreign content was overwritten with %q", got)
	}
}

func TestSyncReportsConflictWhenRecordedCopyWasEdited(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "canonical\n"})
	engine := f.engine(WithAccountKey("codex"), WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	target := filepath.Join(f.target, "alpha")
	edited := filepath.Join(target, "SKILL.md")
	if err := os.WriteFile(edited, []byte("agent edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if result.Count(StatusConflict) != 1 {
		t.Fatalf("items = %+v, want one conflict", result.Items)
	}
	if got := f.read(target, "SKILL.md"); got != "agent edited\n" {
		t.Fatalf("edited copy was overwritten with %q", got)
	}
}

func TestSyncRemovesOrphanWhenSkillIsDisabled(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	f.writeSkill("beta", map[string]string{"SKILL.md": "beta\n"})
	engine := f.engine(WithAccountKey("codex"))

	if _, err := engine.Sync([]string{"alpha", "beta"}); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if result.Count(StatusRemoved) != 1 {
		t.Fatalf("items = %+v, want one removal", result.Items)
	}
	if _, err := os.Lstat(filepath.Join(f.target, "beta")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan beta survived: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.storeDir, "beta")); err != nil {
		t.Fatalf("the canonical beta package must not be touched: %v", err)
	}
	receipt, found, err := readReceipt(engine.ReceiptPath())
	if err != nil || !found {
		t.Fatalf("receipt: found=%v err=%v", found, err)
	}
	if len(receipt.Entries) != 1 || receipt.Entries[0].Name != "alpha" {
		t.Fatalf("receipt entries = %+v, want only alpha", receipt.Entries)
	}
}

func TestSyncKeepsEditedOrphan(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	f.writeSkill("beta", map[string]string{"SKILL.md": "beta\n"})
	engine := f.engine(WithAccountKey("codex"), WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))

	if _, err := engine.Sync([]string{"alpha", "beta"}); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	target := filepath.Join(f.target, "beta")
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("local notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if result.Count(StatusConflict) != 1 {
		t.Fatalf("items = %+v, want one conflict", result.Items)
	}
	if got := f.read(target, "SKILL.md"); got != "local notes\n" {
		t.Fatalf("edited orphan was overwritten with %q", got)
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	second, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if second.Count(StatusUnchanged) != 1 {
		t.Fatalf("items = %+v, want one unchanged skill", second.Items)
	}
}

func TestSyncReplacesWhenCanonicalChanges(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "version one\n"})
	engine := f.engine(WithAccountKey("codex"))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	if err := f.store.ReleasePackage("alpha"); err != nil {
		t.Fatalf("ReleasePackage: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.storeDir, "alpha", "SKILL.md"), []byte("version two\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if result.Count(StatusPlaced) != 1 {
		t.Fatalf("items = %+v, want the skill to be placed again", result.Items)
	}
	if got := f.read(filepath.Join(f.target, "alpha"), "SKILL.md"); got != "version two\n" {
		t.Fatalf("account content = %q, want the new version", got)
	}
}

func TestSyncProtectsCanonicalPackage(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(f.storeDir, "alpha", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("canonical SKILL.md mode = %v, want read-only", info.Mode().Perm())
	}
}

func TestSyncHonoursDisabledCanonicalProtection(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"), WithProtectCanonicalReadOnly(false))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(f.storeDir, "alpha", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 == 0 {
		t.Fatalf("canonical SKILL.md mode = %v, want writable", info.Mode().Perm())
	}
}

func TestSyncRejectsInvalidAndMissingSkills(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))

	result, err := engine.Sync([]string{"../escape", "", "ghost"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if result.Count(StatusFailed) != 3 {
		t.Fatalf("items = %+v, want three failures", result.Items)
	}
	entries, err := os.ReadDir(f.target)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("account skills directory holds %d entries, want none", len(entries))
	}
	if _, err := os.Lstat(filepath.Join(f.root, "accounts", "codex", "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected name escaped into the account: %v", err)
	}
}

func TestSyncKeepsBookkeepingOutOfAccountSkills(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	entries, err := os.ReadDir(f.target)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			t.Fatalf("account skills directory holds bookkeeping file %s", entry.Name())
		}
	}
	if _, err := os.Stat(engine.ReceiptPath()); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if _, err := os.Stat(engine.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal survived a finished sync: %v", err)
	}
	if !strings.HasPrefix(engine.ReceiptPath(), f.stateDir) {
		t.Fatalf("receipt %s is outside the state directory %s", engine.ReceiptPath(), f.stateDir)
	}
}
