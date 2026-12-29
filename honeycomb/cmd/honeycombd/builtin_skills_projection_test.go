package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// builtinSkillFixtureName is the builtin a test materialises.
const builtinSkillFixtureName = "fixture-authoring"

// builtinSkillFixtureBody is the body of the builtin of a test.
const builtinSkillFixtureBody = "# Fixture authoring\n\nA builtin a test materialises and projects.\n"

// builtinSkillFixture is a builtin skill that declares something in every field
// a builtin may carry, so a test reads back what it put in.
func builtinSkillFixture(name string) capbroker.BuiltinSkill {
	return capbroker.BuiltinSkill{
		Name:        name,
		Description: "A builtin of a test: it carries a colon, a comma, and a full stop.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"fixture", "builtin"},
		StackTags:   []string{"go"},
		Roles:       []string{protocol.RunRoleWorker},
		Content:     builtinSkillFixtureBody,
	}
}

// builtinSkillDocumentPath is the document a materialised builtin lands in.
func builtinSkillDocumentPath(dataDir, name string) string {
	return filepath.Join(builtinSkillsDir(dataDir), name, builtinSkillFileName)
}

// readBuiltinSkillDocument reads back the document of one materialised builtin.
func readBuiltinSkillDocument(t *testing.T, dataDir, name string) string {
	t.Helper()
	data, err := os.ReadFile(builtinSkillDocumentPath(dataDir, name))
	if err != nil {
		t.Fatalf("read the document of the builtin %q: %v", name, err)
	}
	return string(data)
}

// TestMaterializeBuiltinSkillsWritesAReadOnlyDocument is the point of the
// materialisation: a builtin becomes a document an agent can read, it carries
// the frontmatter of a skill and the body of the builtin, it is read-only, and
// it never lands in the canonical store of the person at this computer.
func TestMaterializeBuiltinSkillsWritesAReadOnlyDocument(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	names, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{builtinSkillFixture(builtinSkillFixtureName)}, nil)
	if err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}
	if !slices.Equal(names, []string{builtinSkillFixtureName}) {
		t.Fatalf("materializeBuiltinSkills() names = %v, want [%s]", names, builtinSkillFixtureName)
	}

	path := builtinSkillDocumentPath(dataDir, builtinSkillFixtureName)
	if want := filepath.Join(dataDir, "state", "builtin-skills", builtinSkillFixtureName, "SKILL.md"); path != want {
		t.Fatalf("document path = %q, want %q", path, want)
	}
	document := readBuiltinSkillDocument(t, dataDir, builtinSkillFixtureName)
	for _, want := range []string{
		"---\n",
		"name: " + builtinSkillFixtureName + "\n",
		"description: \"A builtin of a test: it carries a colon, a comma, and a full stop.\"\n",
		"triggers:\n  - \"fixture\"\n  - \"builtin\"\n",
		"stack_tags:\n  - \"go\"\n",
		"roles:\n  - \"worker\"\n",
		"---\n\n" + strings.TrimSpace(builtinSkillFixtureBody) + "\n",
	} {
		if !strings.Contains(document, want) {
			t.Fatalf("document %q is missing %q", document, want)
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the document of the builtin: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o222 != 0 {
		t.Fatalf("document mode = %v, want a read-only mode", perm)
	}

	// The canonical store holds the skills of the person at this computer and
	// nothing of this daemon ever writes there.
	canonical := filepath.Join(dataDir, canonicalSkillsDirName)
	if _, err := os.Stat(canonical); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canonical store %q = %v, want no store written by a materialisation", canonical, err)
	}
	if entries := directoryNames(t, dataDir); !slices.Equal(entries, []string{"state"}) {
		t.Fatalf("data directory = %v, want only the state folder", entries)
	}
}

// TestMaterializeBuiltinSkillsIsIdempotent proves a repeat of the
// materialisation costs no write at all: a document whose content did not change
// keeps the timestamp it had, so a watcher of the folder sees nothing happen.
func TestMaterializeBuiltinSkillsIsIdempotent(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	builtins := []capbroker.BuiltinSkill{builtinSkillFixture(builtinSkillFixtureName)}
	if _, err := materializeBuiltinSkills(dataDir, builtins, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}

	path := builtinSkillDocumentPath(dataDir, builtinSkillFixtureName)
	stamped := time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, stamped, stamped); err != nil {
		t.Fatalf("stamp the document of the builtin: %v", err)
	}
	names, err := materializeBuiltinSkills(dataDir, builtins, nil)
	if err != nil {
		t.Fatalf("materializeBuiltinSkills() on a repeat error = %v", err)
	}
	if !slices.Equal(names, []string{builtinSkillFixtureName}) {
		t.Fatalf("materializeBuiltinSkills() on a repeat names = %v, want [%s]", names, builtinSkillFixtureName)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the document of the builtin: %v", err)
	}
	if !info.ModTime().Equal(stamped) {
		t.Fatalf("document was rewritten on a repeat: mtime = %v, want %v", info.ModTime(), stamped)
	}
	if entries := directoryNames(t, filepath.Dir(path)); !slices.Equal(entries, []string{builtinSkillFileName}) {
		t.Fatalf("folder of the builtin = %v, want only %s", entries, builtinSkillFileName)
	}
}

// TestMaterializeBuiltinSkillsReplacesAReadOnlyDocument proves a changed builtin
// replaces the read-only document of the previous run, and that the replacement
// is read-only again and leaves no staging document behind.
func TestMaterializeBuiltinSkillsReplacesAReadOnlyDocument(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	builtin := builtinSkillFixture(builtinSkillFixtureName)
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{builtin}, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}

	updated := builtin
	updated.Content = "# Fixture authoring\n\nA builtin whose body changed.\n"
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{updated}, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() with changed content error = %v", err)
	}

	document := readBuiltinSkillDocument(t, dataDir, builtinSkillFixtureName)
	if !strings.HasSuffix(document, strings.TrimSpace(updated.Content)+"\n") {
		t.Fatalf("document = %q, want the changed body", document)
	}
	if strings.Contains(document, strings.TrimSpace(builtinSkillFixtureBody)) {
		t.Fatalf("document = %q, want no trace of the body it replaced", document)
	}
	info, err := os.Stat(builtinSkillDocumentPath(dataDir, builtinSkillFixtureName))
	if err != nil {
		t.Fatalf("stat the document of the builtin: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o222 != 0 {
		t.Fatalf("document mode after an update = %v, want a read-only mode", perm)
	}
	if entries := directoryNames(t, filepath.Dir(builtinSkillDocumentPath(dataDir, builtinSkillFixtureName))); !slices.Equal(entries, []string{builtinSkillFileName}) {
		t.Fatalf("folder of the builtin after an update = %v, want only %s", entries, builtinSkillFileName)
	}
}

// TestMaterializeBuiltinSkillsYieldsToADiskSkill proves the rule of the catalog
// reaches the disk: a skill of the same name on disk replaces the builtin, the
// builtin is not materialised beside it, and a document an earlier run wrote for
// that name is swept.
func TestMaterializeBuiltinSkillsYieldsToADiskSkill(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	builtin := builtinSkillFixture(builtinSkillFixtureName)
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{builtin}, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(builtinSkillsDir(dataDir), builtinSkillFixtureName)); err != nil {
		t.Fatalf("the builtin was not materialised before the disk skill appeared: %v", err)
	}

	diskSkill := filepath.Join(dataDir, canonicalSkillsDirName, builtinSkillFixtureName, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(diskSkill), 0o755); err != nil {
		t.Fatalf("create the canonical skill: %v", err)
	}
	const diskBody = "---\nname: " + builtinSkillFixtureName + "\n---\n\nA skill the person wrote.\n"
	if err := os.WriteFile(diskSkill, []byte(diskBody), 0o644); err != nil {
		t.Fatalf("write the canonical skill: %v", err)
	}

	names, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{builtin}, map[string]bool{builtinSkillFixtureName: true})
	if err != nil {
		t.Fatalf("materializeBuiltinSkills() with a disk skill error = %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("materializeBuiltinSkills() names = %v, want none for a name disk answers", names)
	}
	if _, err := os.Stat(filepath.Join(builtinSkillsDir(dataDir), builtinSkillFixtureName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the builtin copy of a disk skill = %v, want it swept", err)
	}
	data, err := os.ReadFile(diskSkill)
	if err != nil {
		t.Fatalf("read the canonical skill: %v", err)
	}
	if string(data) != diskBody {
		t.Fatalf("canonical skill = %q, want the skill of the person untouched", data)
	}
}

// TestMaterializeBuiltinSkillsSweepsABuiltinThatLeft proves a builtin that is no
// longer part of the list leaves nothing behind an agent could still load.
func TestMaterializeBuiltinSkillsSweepsABuiltinThatLeft(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	kept := builtinSkillFixture("kept-authoring")
	retired := builtinSkillFixture("retired-authoring")
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{kept, retired}, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}

	names, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{kept}, nil)
	if err != nil {
		t.Fatalf("materializeBuiltinSkills() with a retired builtin error = %v", err)
	}
	if !slices.Equal(names, []string{"kept-authoring"}) {
		t.Fatalf("materializeBuiltinSkills() names = %v, want [kept-authoring]", names)
	}
	if _, err := os.Stat(filepath.Join(builtinSkillsDir(dataDir), "kept-authoring")); err != nil {
		t.Fatalf("the kept builtin was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(builtinSkillsDir(dataDir), "retired-authoring")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the retired builtin = %v, want it swept", err)
	}

	if names, err = materializeBuiltinSkills(dataDir, nil, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() with no builtin error = %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("materializeBuiltinSkills() names = %v, want none", names)
	}
	if entries := directoryNames(t, builtinSkillsDir(dataDir)); len(entries) != 0 {
		t.Fatalf("builtin folder = %v, want it empty", entries)
	}
}

// TestMaterializeBuiltinSkillsRefusesAnUnsafeName proves a name that could leave
// the folder this daemon owns is refused before anything is written.
func TestMaterializeBuiltinSkillsRefusesAnUnsafeName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"../escape", "nested/escape", "..", ".", ".hidden", "", "bad name!"} {
		t.Run("name "+name, func(t *testing.T) {
			t.Parallel()
			dataDir := t.TempDir()
			names, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{
				builtinSkillFixture(name),
				builtinSkillFixture(builtinSkillFixtureName),
			}, nil)
			if err == nil {
				t.Fatalf("materializeBuiltinSkills() with the name %q error = nil, want a refusal", name)
			}
			if len(names) != 0 {
				t.Fatalf("materializeBuiltinSkills() with the name %q names = %v, want none", name, names)
			}
			if entries := directoryNames(t, dataDir); len(entries) != 0 {
				t.Fatalf("data directory after a refusal = %v, want nothing written", entries)
			}
		})
	}
}

// TestMaterializeBuiltinSkillsRefusesAnEmptyBody proves a builtin without a body
// never becomes an empty document an agent would read as a skill.
func TestMaterializeBuiltinSkillsRefusesAnEmptyBody(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	empty := builtinSkillFixture("empty-authoring")
	empty.Content = "   \n"
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{empty}, nil); err == nil {
		t.Fatal("materializeBuiltinSkills() with an empty body error = nil, want a refusal")
	}
	if entries := directoryNames(t, dataDir); len(entries) != 0 {
		t.Fatalf("data directory after a refusal = %v, want nothing written", entries)
	}
}

// TestMaterializeBuiltinSkillsServesAReadOnlyPlacementSource proves the point of
// the helper: the materialised builtins are a read-only source an isolated
// account is projected from, and the account sees the builtin while the copy the
// daemon owns is never touched by the projection.
func TestMaterializeBuiltinSkillsServesAReadOnlyPlacementSource(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	builtins := capbroker.DefaultBuiltinSkills()
	if _, err := materializeBuiltinSkills(dataDir, builtins, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}

	source, err := builtinSkillSource(dataDir)
	if err != nil {
		t.Fatalf("builtinSkillSource() error = %v", err)
	}
	if source.Managed() {
		t.Fatal("builtinSkillSource() = a managed store, want a read-only source")
	}
	packages, err := source.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(packages) != len(builtins) {
		t.Fatalf("List() = %+v, want %d builtins", packages, len(builtins))
	}
	foundGenUI := false
	for _, pkg := range packages {
		if pkg.Name == capbroker.GenUIAuthoringSkillName {
			foundGenUI = true
			break
		}
	}
	if !foundGenUI {
		t.Fatalf("List() = %+v, missing builtin %q", packages, capbroker.GenUIAuthoringSkillName)
	}
	before, err := os.Stat(builtinSkillDocumentPath(dataDir, capbroker.GenUIAuthoringSkillName))
	if err != nil {
		t.Fatalf("stat the document of the builtin: %v", err)
	}

	accountSkills := filepath.Join(t.TempDir(), "account", "skills")
	engine, err := skillplacement.NewEngine(source, accountSkills, filepath.Join(dataDir, "state", "skill-placement"),
		skillplacement.WithAccountKey("account-of-a-test"))
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	result, err := engine.Sync([]string{capbroker.GenUIAuthoringSkillName})
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if result.Count(skillplacement.StatusPlaced) != 1 {
		t.Fatalf("Sync() = %+v, want the builtin placed", result.Items)
	}
	if _, err := os.Stat(filepath.Join(accountSkills, capbroker.GenUIAuthoringSkillName, "SKILL.md")); err != nil {
		t.Fatalf("the account can not read the builtin: %v", err)
	}

	after, err := os.Stat(builtinSkillDocumentPath(dataDir, capbroker.GenUIAuthoringSkillName))
	if err != nil {
		t.Fatalf("stat the document of the builtin after a projection: %v", err)
	}
	if after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("the projection touched the builtin copy: mode %v -> %v, mtime %v -> %v",
			before.Mode(), after.Mode(), before.ModTime(), after.ModTime())
	}
}

// TestMaterializeBuiltinSkillsIsReadableByASkillScan proves the document is not
// merely text this daemon understands: the same scan that indexes the skills of
// a source folder finds the materialised builtin, under its name, its
// description and its role.
func TestMaterializeBuiltinSkillsIsReadableByASkillScan(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	if _, err := materializeBuiltinSkills(dataDir, []capbroker.BuiltinSkill{builtinSkillFixture(builtinSkillFixtureName)}, nil); err != nil {
		t.Fatalf("materializeBuiltinSkills() error = %v", err)
	}
	compiler := capbroker.NewSkillCompiler([]capbroker.SkillSource{{
		Root:  builtinSkillsDir(dataDir),
		Layer: protocol.KnowledgeLayerGlobal,
	}})
	scan, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	if scan.Indexed != 1 || len(scan.Skipped) != 0 {
		t.Fatalf("Scan() = %+v, want the materialised builtin indexed and nothing skipped", scan)
	}
	index := compiler.CompileIndex(capbroker.SessionContext{Role: protocol.RunRoleWorker})
	if len(index) != 1 {
		t.Fatalf("CompileIndex() = %+v, want one skill", index)
	}
	if index[0].Name != builtinSkillFixtureName {
		t.Fatalf("indexed name = %q, want %q", index[0].Name, builtinSkillFixtureName)
	}
	if want := strings.TrimSpace(builtinSkillFixture(builtinSkillFixtureName).Description); index[0].Description != want {
		t.Fatalf("indexed description = %q, want %q", index[0].Description, want)
	}
	if !slices.Equal(index[0].Triggers, []string{"fixture", "builtin"}) {
		t.Fatalf("indexed triggers = %v, want [fixture builtin]", index[0].Triggers)
	}
}

// directoryNames lists the entries of a directory, sorted, so a test can say
// exactly what a call left behind.
func directoryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the folder %q: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
