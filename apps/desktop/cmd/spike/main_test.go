package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/spike"
)

func TestRunProbePrintsReport(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-probe"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-probe) = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "HoneyComb desktop technical spike probe report") {
		t.Fatalf("stdout is missing the report header:\n%s", stdout.String())
	}
}

func TestRunWithoutFlagsRunsTheProbes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("run(nil) = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "four-column-layout") {
		t.Fatalf("stdout is missing the layout probe:\n%s", stdout.String())
	}
}

func TestRunBenchmarkPrintsTable(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-benchmark"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-benchmark) = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	for _, want := range []string{"headless benchmarks", "theme-switch", "hex-hit-test", "diff-viewport"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout is missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestRunJSONReportDecodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-probe", "-json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-probe -json) = %d, want 0 (stderr: %s)", code, stderr.String())
	}

	var report spike.SpikeReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if report.HexCells != spike.DefaultHoneycombCells {
		t.Fatalf("hex cells = %d, want %d", report.HexCells, spike.DefaultHoneycombCells)
	}
	if len(report.Blocked()) != 0 {
		t.Fatalf("blocked probes = %v, want none", report.Blocked())
	}
}

func TestRunWindowWithoutTheMyGoTagExplainsTheTag(t *testing.T) {
	if windowProbe != nil {
		// The mygo-tagged variant installs a real window probe, so the
		// missing-tag branch only exists in the default build.
		return
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-window"}, &stdout, &stderr); code != 1 {
		t.Fatalf("run(-window) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "mygo") {
		t.Fatalf("stderr does not name the build tag: %q", stderr.String())
	}
}

func TestRunRejectsUnknownFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-nope"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run(-nope) = %d, want 2", code)
	}
}
