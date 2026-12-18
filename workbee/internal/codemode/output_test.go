package codemode

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunLogSpill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 50, SpillDir: dir})

	res := mustRun(t, exec, `for (let i = 0; i < 6; i++) console.log("a".repeat(9)); "done"`)

	if got := jsonValue(t, res.Value); got != "done" {
		t.Fatalf("Value = %#v, want done", got)
	}
	if !res.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if res.OutputSpillCount != 1 {
		t.Fatalf("OutputSpillCount = %d, want 1", res.OutputSpillCount)
	}
	if res.SpillPath == "" {
		t.Fatal("SpillPath is empty, want the spill file")
	}
	if filepath.Dir(res.SpillPath) != dir {
		t.Fatalf("SpillPath = %q, want it inside %q", res.SpillPath, dir)
	}
	if filepath.Ext(res.SpillPath) != ".log" {
		t.Fatalf("SpillPath = %q, want a .log file", res.SpillPath)
	}

	line := strings.Repeat("a", 9)
	if got, want := readSpill(t, res.SpillPath), strings.Repeat(line+"\n", 6); got != want {
		t.Fatalf("spill file = %q, want %q", got, want)
	}

	// Head and tail stay inside their half of the budget and the marker names
	// the spill file.
	wantLogs := []string{
		line, line, "aaaaa",
		fmt.Sprintf("[codemode] output truncated: %d bytes written to %s", 60, res.SpillPath),
		"aaaaa", line, line,
	}
	if len(res.Logs) != len(wantLogs) {
		t.Fatalf("Logs = %#v, want %d entries", res.Logs, len(wantLogs))
	}
	for i, want := range wantLogs {
		if res.Logs[i] != want {
			t.Fatalf("Logs[%d] = %q, want %q", i, res.Logs[i], want)
		}
	}
	if got := len(strings.Join(res.Logs[:3], "\n")); got > 25 {
		t.Fatalf("head summary is %d bytes, want at most 25", got)
	}
	if got := len(strings.Join(res.Logs[4:], "\n")); got > 25 {
		t.Fatalf("tail summary is %d bytes, want at most 25", got)
	}
	if names := dirEntries(t, dir); len(names) != 1 {
		t.Fatalf("spill directory holds %d files, want 1", len(names))
	}
}

func TestRunOutputBudgetBoundary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		limit  int
		lines  int
		spills bool
	}{
		{"exactly at limit", 50, 5, false},
		{"below limit", 51, 5, false},
		{"single line", 64, 1, false},
		{"one line over", 50, 6, true},
		{"well over", 20, 5, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: tc.limit, SpillDir: dir})
			script := fmt.Sprintf(`for (let i = 0; i < %d; i++) console.log("a".repeat(9)); "done"`, tc.lines)
			res := mustRun(t, exec, script)

			if res.Truncated != tc.spills {
				t.Fatalf("Truncated = %v, want %v", res.Truncated, tc.spills)
			}
			if tc.spills {
				if res.OutputSpillCount != 1 || res.SpillPath == "" {
					t.Fatalf("spill state = count %d path %q, want one spill file", res.OutputSpillCount, res.SpillPath)
				}
				want := strings.Repeat(strings.Repeat("a", 9)+"\n", tc.lines)
				if got := readSpill(t, res.SpillPath); got != want {
					t.Fatalf("spill file = %q, want %q", got, want)
				}
				if len(dirEntries(t, dir)) != 1 {
					t.Fatalf("spill directory = %#v, want one file", dirEntries(t, dir))
				}
				return
			}
			if res.SpillPath != "" || res.OutputSpillCount != 0 {
				t.Fatalf("spill state = count %d path %q, want none", res.OutputSpillCount, res.SpillPath)
			}
			if len(res.Logs) != tc.lines {
				t.Fatalf("Logs = %#v, want %d lines", res.Logs, tc.lines)
			}
			if names := dirEntries(t, dir); len(names) != 0 {
				t.Fatalf("spill directory = %#v, want it empty", names)
			}
		})
	}
}

func TestRunValueSpill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 256, SpillDir: dir})

	res := mustRun(t, exec, `"x".repeat(500)`)

	if !res.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if res.OutputSpillCount != 1 {
		t.Fatalf("OutputSpillCount = %d, want 1", res.OutputSpillCount)
	}
	if res.SpillPath == "" || filepath.Dir(res.SpillPath) != dir || filepath.Ext(res.SpillPath) != ".json" {
		t.Fatalf("SpillPath = %q, want a .json file inside %q", res.SpillPath, dir)
	}
	if len(res.Logs) != 0 {
		t.Fatalf("Logs = %#v, want none", res.Logs)
	}

	summary := jsonObject(t, res.Value)
	if summary["truncated"] != true {
		t.Fatalf("summary truncated = %#v, want true", summary["truncated"])
	}
	if summary["bytes"] != float64(502) {
		t.Fatalf("summary bytes = %#v, want 502", summary["bytes"])
	}
	if summary["spillPath"] != res.SpillPath {
		t.Fatalf("summary spillPath = %#v, want %q", summary["spillPath"], res.SpillPath)
	}
	if summary["head"] != "\""+strings.Repeat("x", 127) {
		t.Fatalf("summary head = %#v, want the first 128 bytes of the payload", summary["head"])
	}
	if summary["tail"] != strings.Repeat("x", 127)+"\"" {
		t.Fatalf("summary tail = %#v, want the last 128 bytes of the payload", summary["tail"])
	}

	wantPayload := "\"" + strings.Repeat("x", 500) + "\""
	if got := readSpill(t, res.SpillPath); got != wantPayload {
		t.Fatalf("spill file = %d bytes, want the complete %d byte payload", len(got), len(wantPayload))
	}
	if names := dirEntries(t, dir); len(names) != 1 {
		t.Fatalf("spill directory holds %d files, want 1", len(names))
	}
}

func TestRunCombinedSpill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 64, SpillDir: dir})

	res := mustRun(t, exec, `
for (let i = 0; i < 10; i++) console.log("b".repeat(9));
"y".repeat(200);
`)

	if !res.Truncated || res.OutputSpillCount != 2 {
		t.Fatalf("spill state = truncated %v count %d, want true/2", res.Truncated, res.OutputSpillCount)
	}
	if filepath.Ext(res.SpillPath) != ".log" {
		t.Fatalf("SpillPath = %q, want the log spill as the first file", res.SpillPath)
	}
	if got, want := readSpill(t, res.SpillPath), strings.Repeat(strings.Repeat("b", 9)+"\n", 10); got != want {
		t.Fatalf("log spill = %q, want %q", got, want)
	}

	summary := jsonObject(t, res.Value)
	valuePath, ok := summary["spillPath"].(string)
	if !ok || filepath.Ext(valuePath) != ".json" {
		t.Fatalf("value spillPath = %#v, want a .json path", summary["spillPath"])
	}
	if valuePath == res.SpillPath {
		t.Fatal("value spill file reused the log spill path")
	}
	if got, want := readSpill(t, valuePath), "\""+strings.Repeat("y", 200)+"\""; got != want {
		t.Fatalf("value spill = %q, want %q", got, want)
	}
	if names := dirEntries(t, dir); len(names) != 2 {
		t.Fatalf("spill directory = %#v, want two files", names)
	}
}

func TestRunSingleOversizedLogLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 20, SpillDir: dir})

	res := mustRun(t, exec, `console.log("z".repeat(100)); "ok"`)

	if !res.Truncated || res.OutputSpillCount != 1 {
		t.Fatalf("spill state = truncated %v count %d, want true/1", res.Truncated, res.OutputSpillCount)
	}
	if got, want := readSpill(t, res.SpillPath), strings.Repeat("z", 100)+"\n"; got != want {
		t.Fatalf("spill file = %q, want %q", got, want)
	}
	if len(res.Logs) != 3 {
		t.Fatalf("Logs = %#v, want three summary entries", res.Logs)
	}
	if res.Logs[0] != strings.Repeat("z", 10) || res.Logs[2] != strings.Repeat("z", 10) {
		t.Fatalf("Logs = %#v, want ten byte head and tail clips", res.Logs)
	}
	if !strings.Contains(res.Logs[1], "[codemode] output truncated") {
		t.Fatalf("Logs[1] = %q, want the truncation marker", res.Logs[1])
	}
}

func TestRunSpillCreatesMissingDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "nested", "spill")
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 20, SpillDir: dir})

	res := mustRun(t, exec, `console.log("q".repeat(50)); "ok"`)
	if filepath.Dir(res.SpillPath) != dir {
		t.Fatalf("SpillPath = %q, want it inside %q", res.SpillPath, dir)
	}
	if got, want := readSpill(t, res.SpillPath), strings.Repeat("q", 50)+"\n"; got != want {
		t.Fatalf("spill file = %q, want %q", got, want)
	}
}

func TestRunSpillFilesAreUniquePerRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second, MaxOutputBytes: 20, SpillDir: dir})

	const workers = 6
	paths := make([]string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			script := fmt.Sprintf(`console.log("%s".repeat(20)); "ok"`, strings.Repeat("w", id+1))
			res, err := exec.Run(context.Background(), script)
			if err != nil {
				t.Errorf("worker %d: %v", id, err)
				return
			}
			paths[id] = res.SpillPath
		}(i)
	}
	wg.Wait()

	seen := make(map[string]struct{}, workers)
	for i, path := range paths {
		if path == "" {
			t.Fatalf("worker %d produced no spill file", i)
		}
		if _, dup := seen[path]; dup {
			t.Fatalf("worker %d reused spill file %q", i, path)
		}
		seen[path] = struct{}{}
		want := strings.Repeat(strings.Repeat("w", i+1), 20) + "\n"
		if got := readSpill(t, path); got != want {
			t.Fatalf("worker %d spill = %q, want %q", i, got, want)
		}
	}
	if names := dirEntries(t, dir); len(names) != workers {
		t.Fatalf("spill directory holds %d files, want %d", len(names), workers)
	}
}

// TestClipByteHelpers pins the UTF-8 safe clipping used by the sink.
func TestClipByteHelpers(t *testing.T) {
	t.Parallel()
	headCases := []struct {
		in    string
		limit int
		want  string
	}{
		{"héllo", 0, ""},
		{"héllo", 1, "h"},
		{"héllo", 2, "h"},
		{"héllo", 3, "hé"},
		{"héllo", 6, "héllo"},
		{"héllo", 64, "héllo"},
	}
	for _, tc := range headCases {
		if got := clipBytesFromHead(tc.in, tc.limit); got != tc.want {
			t.Fatalf("clipBytesFromHead(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
		}
	}

	tailCases := []struct {
		in    string
		limit int
		want  string
	}{
		{"héllo", 0, ""},
		{"héllo", 1, "o"},
		{"héllo", 2, "lo"},
		{"héllo", 3, "llo"},
		{"héllo", 6, "héllo"},
		{"héllo", 64, "héllo"},
		{"aé", 1, ""},
		{"aé", 2, "é"},
	}
	for _, tc := range tailCases {
		if got := clipBytesFromTail(tc.in, tc.limit); got != tc.want {
			t.Fatalf("clipBytesFromTail(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
		}
	}

	if got := clipHeadLines(nil, 10); got != nil {
		t.Fatalf("clipHeadLines(nil) = %#v, want nil", got)
	}
	if got := clipHeadLines([]string{"a"}, 0); got != nil {
		t.Fatalf("clipHeadLines(budget 0) = %#v, want nil", got)
	}
	head := clipHeadLines([]string{"aaaaa", "bbbbb"}, 7)
	if len(head) != 2 || head[0] != "aaaaa" || head[1] != "b" {
		t.Fatalf("clipHeadLines = %#v, want [aaaaa b]", head)
	}
	tail := clipTailLines([]string{"aaaaa", "bbbbb", "cc"}, 8)
	if len(tail) != 2 || tail[0] != "bbbbb" || tail[1] != "cc" {
		t.Fatalf("clipTailLines = %#v, want [bbbbb cc]", tail)
	}
	if got := clipTailLines([]string{"aaaaa"}, 0); got != nil {
		t.Fatalf("clipTailLines(budget 0) = %#v, want nil", got)
	}
}

func TestSpillFileNameIsUnique(t *testing.T) {
	t.Parallel()
	seen := make(map[string]struct{}, 128)
	for i := 0; i < 128; i++ {
		name := spillFileName(".log")
		if _, dup := seen[name]; dup {
			t.Fatalf("spillFileName produced a duplicate: %q", name)
		}
		seen[name] = struct{}{}
		if !strings.HasSuffix(name, ".log") || !strings.HasPrefix(name, "codemode-") {
			t.Fatalf("spillFileName = %q, want a codemode-*.log name", name)
		}
	}
}
