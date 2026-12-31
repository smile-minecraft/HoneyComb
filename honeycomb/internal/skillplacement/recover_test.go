package skillplacement

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoverCleansCrashLeftovers(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"), WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))

	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Simulate a crash in the middle of a copy: a journal is on disk and two
	// staging directories were never published.
	journal := Journal{
		Version:    journalVersion,
		AccountKey: "codex",
		TargetDir:  f.target,
		StartedAt:  time.Now().UTC(),
		Desired:    []string{"alpha"},
	}
	if err := writeJSONAtomic(engine.JournalPath(), journal); err != nil {
		t.Fatalf("write journal: %v", err)
	}
	stage := filepath.Join(f.target, "alpha"+stageMarker+"aaaaaaaaaaaa")
	trash := filepath.Join(f.target, "alpha"+trashMarker+"bbbbbbbbbbbb")
	for _, dir := range []string{stage, trash} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("half written\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	recovery, err := Recover(f.stateDir, f.target)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(recovery.Journals) != 1 {
		t.Fatalf("recovery journals = %v, want one", recovery.Journals)
	}
	if len(recovery.Staging) != 2 {
		t.Fatalf("recovery staging = %v, want two", recovery.Staging)
	}
	if len(recovery.Errors) != 0 {
		t.Fatalf("recovery errors = %v", recovery.Errors)
	}
	for _, dir := range []string{stage, trash} {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staging directory %s survived recovery: %v", dir, err)
		}
	}
	if _, err := os.Stat(engine.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal survived recovery: %v", err)
	}
	if _, err := os.Stat(engine.ReceiptPath()); err != nil {
		t.Fatalf("recovery must not touch the receipt: %v", err)
	}
	if got := f.read(filepath.Join(f.target, "alpha"), "SKILL.md"); got != "alpha\n" {
		t.Fatalf("published skill changed during recovery: %q", got)
	}

	// The next sync still reconciles cleanly after a recovery.
	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync after recovery: %v", err)
	}
	if result.Count(StatusUnchanged) != 1 {
		t.Fatalf("items = %+v, want the skill to be unchanged", result.Items)
	}
}

func TestSyncSweepsStaleStagingDirectories(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))

	stage := filepath.Join(f.target, "alpha"+stageMarker+"cccccccccccc")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale staging directory survived the sync: %v", err)
	}
	if len(result.Warnings) == 0 {
		t.Fatal("the sweep was not reported")
	}
}

func TestRecoverWithoutStateDirectoryIsANoOp(t *testing.T) {
	recovery, err := Recover(filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(recovery.Journals) != 0 || len(recovery.Staging) != 0 || len(recovery.Errors) != 0 {
		t.Fatalf("recovery = %+v, want an empty report", recovery)
	}
}

func TestRecoverRequiresAStateDirectory(t *testing.T) {
	if _, err := Recover("   "); err == nil {
		t.Fatal("Recover accepted an empty state directory")
	}
}

func TestRecoverRemovesStaleStateTemps(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"))
	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	stale := engine.ReceiptPath() + tempSuffix + "dddddddddddd"
	if err := os.WriteFile(stale, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	recovery, err := Recover(f.stateDir, f.target)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(recovery.Journals) != 0 {
		t.Fatalf("recovery journals = %v, want none", recovery.Journals)
	}
	if len(recovery.Staging) != 1 {
		t.Fatalf("recovery staging = %v, want the temporary state file", recovery.Staging)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary state file survived recovery: %v", err)
	}
	if _, err := os.Stat(engine.ReceiptPath()); err != nil {
		t.Fatalf("recovery removed the receipt: %v", err)
	}
}

// TestRecoverRefusesAJournalThatNamesAForeignFolder proves the recovery never
// sweeps a folder the caller does not manage: a forged journal in the data
// directory cannot delete a staging looking directory of some other place.
func TestRecoverRefusesAJournalThatNamesAForeignFolder(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithAccountKey("codex"), WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))
	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	foreign := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(foreign, "alpha"+stageMarker+"aaaaaaaaaaaa")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	journal := Journal{Version: journalVersion, AccountKey: "codex", TargetDir: foreign, StartedAt: time.Now().UTC()}
	if err := writeJSONAtomic(engine.JournalPath(), journal); err != nil {
		t.Fatalf("write journal: %v", err)
	}

	recovery, err := Recover(f.stateDir, f.target)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(recovery.Staging) != 0 {
		t.Fatalf("recovery staging = %v, want nothing swept", recovery.Staging)
	}
	if len(recovery.Errors) == 0 {
		t.Fatal("recovery reported no error for a journal naming a foreign folder")
	}
	if _, err := os.Lstat(victim); err != nil {
		t.Fatalf("the staging directory of a foreign folder was removed: %v", err)
	}
	if _, err := os.Stat(engine.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal survived recovery: %v", err)
	}
}

func TestIsScratchNameOnlyMatchesGeneratedNames(t *testing.T) {
	cases := map[string]bool{
		"alpha" + stageMarker + "aaaaaaaaaaaa":  true,
		"alpha" + trashMarker + "0123456789ab":  true,
		"alpha" + stageMarker + "not-hex-value": false,
		"alpha" + stageMarker:                   false,
		stageMarker + "aaaaaaaaaaaa":            false,
		"alpha":                                 false,
		".git":                                  false,
	}
	for name, want := range cases {
		if got := isScratchName(name); got != want {
			t.Fatalf("isScratchName(%q) = %v, want %v", name, got, want)
		}
	}
}
