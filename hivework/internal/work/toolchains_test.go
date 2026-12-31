package work

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// treeOf builds a synthetic project tree from file contents keyed by relative
// path, so detection can be tested without touching the filesystem.
func treeOf(files map[string]string) projectTree {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return projectTree{paths: paths, files: files}
}

// renderContracts flattens suggestions into "id|dir|command" strings so a
// table can state exactly which contracts are expected.
func renderContracts(contracts []VerifyContract) []string {
	rendered := make([]string, 0, len(contracts))
	for _, contract := range contracts {
		rendered = append(rendered, contract.ID+"|"+contract.Dir+"|"+strings.Join(contract.Command, " "))
	}
	return rendered
}

func TestDetectVerifyContractsForEachProjectKind(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name:  "go module",
			files: map[string]string{"go.mod": "module example.com/demo"},
			want:  []string{"go-test||go test ./...", "go-vet||go vet ./..."},
		},
		{
			name:  "node scripts with the default package manager",
			files: map[string]string{"package.json": `{"scripts":{"test":"vitest","lint":"eslint .","build":"tsc"}}`},
			want:  []string{"node-test||npm run test", "node-lint||npm run lint"},
		},
		{
			name:  "node scripts with a pnpm lockfile",
			files: map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "pnpm-lock.yaml": "lockfileVersion: 9"},
			want:  []string{"node-test||pnpm run test"},
		},
		{
			name:  "node scripts with a yarn lockfile",
			files: map[string]string{"package.json": `{"scripts":{"test":"jest"}}`, "yarn.lock": ""},
			want:  []string{"node-test||yarn run test"},
		},
		{
			name:  "node scripts with a bun lockfile",
			files: map[string]string{"package.json": `{"scripts":{"typecheck":"tsc --noEmit"}}`, "bun.lockb": ""},
			want:  []string{"node-typecheck||bun run typecheck"},
		},
		{
			name:  "node manifest without scripts",
			files: map[string]string{"package.json": `{"name":"demo"}`},
			want:  nil,
		},
		{
			name:  "node manifest with broken json",
			files: map[string]string{"package.json": "{not json", "go.mod": "module example.com/demo"},
			want:  []string{"go-test||go test ./...", "go-vet||go vet ./..."},
		},
		{
			name:  "deno project",
			files: map[string]string{"deno.json": `{"tasks":{}}`},
			want:  []string{"deno-test||deno test", "deno-lint||deno lint"},
		},
		{
			name:  "python project with pytest configured",
			files: map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\naddopts = []\n"},
			want:  []string{"python-pytest||pytest"},
		},
		{
			name:  "python project with uv lockfile",
			files: map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\n", "uv.lock": "version = 1"},
			want:  []string{"python-pytest||uv run pytest"},
		},
		{
			name:  "python requirements naming ruff",
			files: map[string]string{"requirements.txt": "ruff==0.6.0\n"},
			want:  []string{"python-ruff||ruff check ."},
		},
		{
			name:  "python project with a dedicated mypy config",
			files: map[string]string{"setup.py": "from setuptools import setup", "mypy.ini": "[mypy]\n"},
			want:  []string{"python-mypy||mypy ."},
		},
		{
			name:  "python project without any tool in its configuration",
			files: map[string]string{"pyproject.toml": "[project]\nname = \"demo\"\n"},
			want:  nil,
		},
		{
			name:  "rust crate",
			files: map[string]string{"Cargo.toml": "[package]\nname = \"demo\"\n"},
			want:  []string{"cargo-test||cargo test", "cargo-clippy||cargo clippy --all-targets"},
		},
		{
			name:  "gradle project with a wrapper",
			files: map[string]string{"build.gradle.kts": "", "gradlew": "#!/bin/sh\n"},
			want:  []string{"gradle-test||./gradlew test"},
		},
		{
			name:  "gradle project without a wrapper",
			files: map[string]string{"build.gradle": ""},
			want:  []string{"gradle-test||gradle test"},
		},
		{
			name:  "maven project with a wrapper",
			files: map[string]string{"pom.xml": "<project/>", "mvnw": "#!/bin/sh\n"},
			want:  []string{"maven-test||./mvnw test"},
		},
		{
			name:  "maven project without a wrapper",
			files: map[string]string{"pom.xml": "<project/>"},
			want:  []string{"maven-test||mvn test"},
		},
		{
			name:  "swift package",
			files: map[string]string{"Package.swift": "// swift-tools-version: 6.0"},
			want:  []string{"swift-test||swift test"},
		},
		{
			name:  "dotnet project",
			files: map[string]string{"src/App.csproj": "<Project/>"},
			want:  []string{"src-dotnet-test|src|dotnet test"},
		},
		{
			name:  "dotnet solution",
			files: map[string]string{"App.sln": "Microsoft Visual Studio Solution File"},
			want:  []string{"dotnet-test||dotnet test"},
		},
		{
			name:  "cmake project",
			files: map[string]string{"CMakeLists.txt": "cmake_minimum_required(VERSION 3.20)"},
			want:  []string{"cmake-test||ctest --test-dir build --output-on-failure"},
		},
		{
			name:  "makefile with a test target",
			files: map[string]string{"Makefile": "build:\n\tgo build ./...\n\ntest:\n\tgo test ./...\n"},
			want:  []string{"make-test||make test"},
		},
		{
			name:  "makefile without a test target",
			files: map[string]string{"Makefile": "build:\n\tgo build ./\n\n# test: documented but absent\n"},
			want:  nil,
		},
		{
			name:  "ruby project with a rakefile",
			files: map[string]string{"Gemfile": "source 'https://rubygems.org'", "Rakefile": "task :default"},
			want:  []string{"ruby-rake||bundle exec rake"},
		},
		{
			name:  "ruby project with rspec",
			files: map[string]string{"Gemfile": "source 'https://rubygems.org'", ".rspec": "--require spec_helper"},
			want:  []string{"ruby-rspec||bundle exec rspec"},
		},
		{
			name:  "php project with a composer test script and phpunit",
			files: map[string]string{"composer.json": `{"scripts":{"test":"phpunit"}}`, "phpunit.xml.dist": "<phpunit/>"},
			want:  []string{"composer-test||composer test", "phpunit||vendor/bin/phpunit"},
		},
		{
			name:  "dart package",
			files: map[string]string{"pubspec.yaml": "name: demo\nenvironment:\n  sdk: ^3.5.0\n"},
			want:  []string{"dart-test||dart test"},
		},
		{
			name:  "flutter package",
			files: map[string]string{"pubspec.yaml": "name: demo\ndependencies:\n  flutter:\n    sdk: flutter\n"},
			want:  []string{"dart-test||flutter test"},
		},
		{
			name:  "elixir project",
			files: map[string]string{"mix.exs": "defmodule Demo.MixProject do end"},
			want:  []string{"mix-test||mix test"},
		},
		{
			name:  "sbt project",
			files: map[string]string{"build.sbt": "name := \"demo\""},
			want:  []string{"sbt-test||sbt test"},
		},
		{
			name:  "zig project",
			files: map[string]string{"build.zig": "const std = @import(\"std\");"},
			want:  []string{"zig-test||zig build test"},
		},
		{
			name:  "haskell project with stack",
			files: map[string]string{"stack.yaml": "resolver: lts-22.0"},
			want:  []string{"stack-test||stack test"},
		},
		{
			name:  "haskell project with cabal",
			files: map[string]string{"demo.cabal": "name: demo"},
			want:  []string{"cabal-test||cabal test"},
		},
		{
			name:  "blood package",
			files: map[string]string{"package.blood": "package demo"},
			want:  []string{"blood-check||blood check", "blood-test||blood test", "blood-lint||blood lint"},
		},
		{
			name:  "repository scripts",
			files: map[string]string{"scripts/check.sh": "#!/usr/bin/env bash\n", "scripts/verify.sh": "#!/usr/bin/env bash\n"},
			want:  []string{"script-check||bash scripts/check.sh", "script-verify||bash scripts/verify.sh"},
		},
		{
			name:  "makefile and package manifest in one directory",
			files: map[string]string{"Makefile": "test:\n\techo ok\n", "package.json": `{"scripts":{"test":"node --test"}}`},
			want:  []string{"node-test||npm run test", "make-test||make test"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := renderContracts(detectVerifyContracts(treeOf(test.files)))
			if strings.Join(got, "; ") != strings.Join(test.want, "; ") {
				t.Fatalf("contracts = %v, want %v", got, test.want)
			}
		})
	}
}

func TestDetectVerifyContractsInSubdirectories(t *testing.T) {
	files := map[string]string{
		"go.work":               "go 1.27.5",
		"hivework/go.mod":       "module example.com/hivework",
		"app/package.json":      `{"scripts":{"test":"vitest"}}`,
		"app/bun.lock":          "",
		"scripts/check.sh":      "#!/usr/bin/env bash\n",
		"docs/guide.md":         "# guide",
		"node_modules/a/go.mod": "module example.com/dependency",
	}
	contracts := detectVerifyContracts(treeOf(files))
	got := renderContracts(contracts)
	want := []string{
		"script-check||bash scripts/check.sh",
		"app-node-test|app|bun run test",
		"hivework-go-test|hivework|go test ./...",
		"hivework-go-vet|hivework|go vet ./...",
	}
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Fatalf("contracts = %v, want %v", got, want)
	}
	for _, contract := range contracts {
		if contract.Dir == "" {
			if contract.Paths[0] != wildcardSegment {
				t.Errorf("root contract paths = %v, want [%s]", contract.Paths, wildcardSegment)
			}
			continue
		}
		if want := contract.Dir + "/" + wildcardSegment; len(contract.Paths) != 1 || contract.Paths[0] != want {
			t.Errorf("contract %s paths = %v, want [%s]", contract.ID, contract.Paths, want)
		}
	}
}

func TestSuggestedVerifyContractsIsASaveableDocument(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	document := SuggestedVerifyContracts(dir)
	if document.Version != verifyContractDocumentVersion {
		t.Errorf("document version = %d, want %d", document.Version, verifyContractDocumentVersion)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	// The document must be readable by the loader that reads the contract
	// file, otherwise saving it would produce a file verification refuses.
	worktree := t.TempDir()
	if err := os.MkdirAll(filepath.Join(worktree, ".hivework"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".hivework", "verify-contracts.json"), encoded, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	loaded, declared, err := loadVerifyContracts(worktree)
	if err != nil {
		t.Fatalf("loadVerifyContracts(%s) error = %v", encoded, err)
	}
	if !declared {
		t.Error("declared = false, want true for a suggestion saved as the declaration")
	}
	if len(loaded) != len(document.Contracts) {
		t.Fatalf("loaded contracts = %d, want %d", len(loaded), len(document.Contracts))
	}
	for index, contract := range loaded {
		if contract.ID != document.Contracts[index].ID {
			t.Errorf("loaded id = %q, want %q", contract.ID, document.Contracts[index].ID)
		}
	}
}

func TestScanProjectTreeBoundsAndSkips(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "go.mod"), []byte("module example.com/outside\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/root\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	skipped := []string{"node_modules/pkg", "vendor/pkg", "target/debug", "build", "dist", ".git"}
	for _, dir := range skipped {
		full := filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s) error = %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(full, "go.mod"), []byte("module example.com/skipped\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", dir, err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("MkdirAll(deep) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(deep, "go.mod"), []byte("module example.com/deep\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(deep) error = %v", err)
	}

	tree := scanProjectTree(root)
	got := renderContracts(detectVerifyContracts(tree))
	want := []string{"go-test||go test ./...", "go-vet||go vet ./..."}
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Fatalf("contracts = %v, want only the root module %v", got, want)
	}
	for _, path := range tree.paths {
		if strings.HasPrefix(path, "linked/") {
			t.Errorf("walk followed the symlink: %s", path)
		}
	}
}

func TestDetectVerifyContractsToleratesOversizedFiles(t *testing.T) {
	root := t.TempDir()
	oversized := make([]byte, maxProjectFileBytes+1)
	for index := range oversized {
		oversized[index] = ' '
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), oversized, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if contracts := DetectVerifyContracts(root); len(contracts) != 0 {
		t.Errorf("contracts = %v, want none for an oversized manifest", renderContracts(contracts))
	}
	if contracts := DetectVerifyContracts(filepath.Join(root, "missing")); len(contracts) != 0 {
		t.Errorf("contracts = %v, want none for a missing directory", renderContracts(contracts))
	}
	if contracts := DetectVerifyContracts(""); len(contracts) != 0 {
		t.Errorf("contracts = %v, want none for an empty path", renderContracts(contracts))
	}
}
