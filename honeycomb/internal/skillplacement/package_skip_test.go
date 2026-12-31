package skillplacement

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestCopyModeLeavesOutWhatTheDigestLeavesOut pins the one rule a digest and a
// copy both follow: a dependency tree or a link is never part of a package, so a
// copy of such a package is published instead of failing on a file the digest
// never looked at, and the entries the copy leaves out are reported.
func TestCopyModeLeavesOutWhatTheDigestLeavesOut(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	pkgDir := filepath.Join(f.storeDir, "alpha")

	big := filepath.Join(pkgDir, "node_modules", "dep", "bundle.js")
	if err := os.MkdirAll(filepath.Dir(big), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), MaxFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := runtime.GOOS != "windows"
	if linked {
		if err := os.Symlink(filepath.Join(pkgDir, "SKILL.md"), filepath.Join(pkgDir, "alias.md")); err != nil {
			t.Fatal(err)
		}
	}

	engine := f.engine(WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))
	result, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if result.Count(StatusPlaced) != 1 {
		t.Fatalf("items = %+v, want the skill copied", result.Items)
	}
	joined := strings.Join(result.Warnings, "|")
	if !strings.Contains(joined, "node_modules") {
		t.Fatalf("warnings = %v, want the skipped dependency tree reported", result.Warnings)
	}
	if linked && !strings.Contains(joined, "alias.md") {
		t.Fatalf("warnings = %v, want the skipped link reported", result.Warnings)
	}
	if _, err := os.Lstat(filepath.Join(f.target, "alpha", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("the copy holds a dependency tree the digest never looked at: %v", err)
	}
	if linked {
		if _, err := os.Lstat(filepath.Join(f.target, "alpha", "alias.md")); !os.IsNotExist(err) {
			t.Fatalf("the copy holds a link the digest never looked at: %v", err)
		}
		// The digest of the copy still equals the digest the placement recorded.
		copied, digestErr := PackageDigest(filepath.Join(f.target, "alpha"))
		if digestErr != nil {
			t.Fatalf("PackageDigest of the copy: %v", digestErr)
		}
		if copied.Sum != result.Items[0].Digest {
			t.Fatalf("copy digest = %s, want %s", copied.Sum, result.Items[0].Digest)
		}
	}
}

// TestSyncRefusesAReceiptEntryOutsideTheAccountDirectory proves a receipt is not
// trusted: an entry naming a folder this engine does not manage is refused and
// the folder survives.
func TestSyncRefusesAReceiptEntryOutsideTheAccountDirectory(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))
	placed, err := engine.Sync([]string{"alpha"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if placed.Count(StatusPlaced) != 1 {
		t.Fatalf("items = %+v, want the skill copied", placed.Items)
	}

	outside := filepath.Join(f.root, "elsewhere", "alpha")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("work that is not ours\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	receipt, found, err := readReceipt(engine.ReceiptPath())
	if err != nil || !found {
		t.Fatalf("readReceipt = %v, found = %v", err, found)
	}
	receipt.Entries = []ReceiptEntry{{
		Name:      "alpha",
		Mechanism: MechanismCopy,
		Digest:    placed.Items[0].Digest,
		Target:    outside,
		PlacedAt:  time.Now().UTC(),
	}}
	if err := writeJSONAtomic(engine.ReceiptPath(), receipt); err != nil {
		t.Fatalf("write receipt: %v", err)
	}

	cleaned, err := engine.Sync(nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if _, err := os.Lstat(outside); err != nil {
		t.Fatalf("the folder the forged receipt named was removed: %v", err)
	}
	if cleaned.Count(StatusConflict) == 0 {
		t.Fatalf("items = %+v, want the forged entry reported as a conflict", cleaned.Items)
	}
}

// TestSyncIgnoresAReceiptThatNamesAnotherSkillsDirectory proves a receipt of
// another account directory is not acted on: what this engine did not place here
// is left where it is.
func TestSyncIgnoresAReceiptThatNamesAnotherSkillsDirectory(t *testing.T) {
	f := newFixture(t)
	f.writeSkill("alpha", map[string]string{"SKILL.md": "alpha\n"})
	engine := f.engine(WithMode(ModeCopyOnly), WithProtectCanonicalReadOnly(false))
	if _, err := engine.Sync([]string{"alpha"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	copied := filepath.Join(f.target, "alpha")

	receipt, found, err := readReceipt(engine.ReceiptPath())
	if err != nil || !found {
		t.Fatalf("readReceipt = %v, found = %v", err, found)
	}
	receipt.TargetDir = filepath.Join(f.root, "accounts", "other", "skills")
	if err := writeJSONAtomic(engine.ReceiptPath(), receipt); err != nil {
		t.Fatalf("write receipt: %v", err)
	}

	cleaned, err := engine.Sync(nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if _, err := os.Lstat(copied); err != nil {
		t.Fatalf("a copy of another skills directory was removed: %v", err)
	}
	if !strings.Contains(strings.Join(cleaned.Warnings, "|"), "receipt") {
		t.Fatalf("warnings = %v, want the ignored receipt reported", cleaned.Warnings)
	}
}
