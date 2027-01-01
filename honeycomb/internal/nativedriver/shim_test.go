package nativedriver

import (
	"errors"
	"os"
	"path/filepath"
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

func TestResolveExecutableFollowsNpmShim(t *testing.T) {
	dir := t.TempDir()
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
	dir := t.TempDir()
	shim := filepath.Join(dir, "codex")
	script := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
	native := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex")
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
