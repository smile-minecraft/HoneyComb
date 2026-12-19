package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-version) = %d (stderr %q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "HoneyComb Studio "+Version) {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRejectsBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-view", "gallery"},
		{"-width", "320"},
		{"-scale", "0"},
		{"extra"},
		{"-nope"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}

func TestRejectsUnknownTheme(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-theme", "no-such-theme", "-render", filepath.Join(t.TempDir(), "x.png")}, &stdout, &stderr); code != 1 {
		t.Fatalf("run(unknown theme) = %d, want 1", code)
	}
}

func TestRenderWritesTheWindowFrame(t *testing.T) {
	out := filepath.Join(t.TempDir(), "studio.png")
	var stdout, stderr bytes.Buffer
	args := []string{"-render", out, "-view", "kanban", "-theme", "daylight-honeycomb", "-width", "1200", "-height", "760", "-scale", "1"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-render) = %d (stderr %q)", code, stderr.String())
	}
	file, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatalf("decode render: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 1200 || b.Dy() != 760 {
		t.Fatalf("render size = %v, want 1200x760", b)
	}
}
