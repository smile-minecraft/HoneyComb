package nativedriver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// realTempDir is a temp directory with symlinks resolved: the resolver follows
// the symlink of a path found on PATH (on macOS /var is a link to
// /private/var), so the expectations have to name the same real directory.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", dir, err)
	}
	return real
}

func TestResolveExecutableFollowsNpmShim(t *testing.T) {
	dir := realTempDir(t)
	shim := filepath.Join(dir, "claude")
	script := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	node := filepath.Join(dir, "node")
	writeExecutable(t, script, "#!/usr/bin/env node")
	writeExecutable(t, node, "")
	writeExecutable(t, shim, "#!/bin/sh\nbasedir=$(dirname $0)\nexec node $basedir/node_modules/@anthropic-ai/claude-code/cli.js $@\n")
	lookPath := func(name string) (string, error) {
		switch name {
		case "claude":
			return shim, nil
		case "node":
			return node, nil
		}
		return "", errors.New("not found")
	}
	exe, err := ResolveExecutable("claude", lookPath)
	if err != nil {
		t.Fatalf("ResolveExecutable() error = %v", err)
	}
	if exe.Path != node {
		t.Errorf("Path = %q, want the node interpreter %q", exe.Path, node)
	}
	if len(exe.Args) != 1 || exe.Args[0] != script {
		t.Errorf("Args = %v, want [%s]", exe.Args, script)
	}
	if exe.Shim != shim {
		t.Errorf("Shim = %q, want %q", exe.Shim, shim)
	}
}

func TestResolveExecutablePrefersNativeBinaryBesideScript(t *testing.T) {
	dir := realTempDir(t)
	shim := filepath.Join(dir, "codex")
	script := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
	native := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex")
	if runtime.GOOS == "windows" {
		// Windows starts a program by its extension: the native binary beside
		// the entry point is codex.exe there, not an extensionless file.
		shim += ".cmd"
		native += ".exe"
	}
	writeExecutable(t, script, "#!/usr/bin/env node")
	writeExecutable(t, native, "")
	writeExecutable(t, shim, "#!/bin/sh\nbasedir=$(dirname $0)\nexec node $basedir/node_modules/@openai/codex/bin/codex.js $@\n")
	lookPath := func(name string) (string, error) {
		if name == "codex" {
			return shim, nil
		}
		return "", errors.New("not found")
	}
	exe, err := ResolveExecutable("codex", lookPath)
	if err != nil {
		t.Fatalf("ResolveExecutable() error = %v", err)
	}
	if exe.Path != native {
		t.Errorf("Path = %q, want the native binary %q", exe.Path, native)
	}
}

func TestResolveExecutableNotFound(t *testing.T) {
	_, err := ResolveExecutable("missing", func(string) (string, error) { return "", errors.New("nope") })
	if !errors.Is(err, ErrExecutableNotFound) {
		t.Fatalf("error = %v, want ErrExecutableNotFound", err)
	}
}
