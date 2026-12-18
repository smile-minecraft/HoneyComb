package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
)

// execCall records one tools.exec callback.
type execCall struct {
	Name string
	Args any
}

// fakeHost is a test double that records every host callback it receives.
type fakeHost struct {
	mu           sync.Mutex
	searches     []string
	execs        []execCall
	hasDeadlines []bool

	searchFn func(ctx context.Context, query string) (any, error)
	execFn   func(ctx context.Context, name string, args any) (any, error)
}

// Search records the query and answers with an echo payload by default.
func (h *fakeHost) Search(ctx context.Context, query string) (any, error) {
	_, hasDeadline := ctx.Deadline()
	h.mu.Lock()
	h.searches = append(h.searches, query)
	h.hasDeadlines = append(h.hasDeadlines, hasDeadline)
	h.mu.Unlock()
	if h.searchFn != nil {
		return h.searchFn(ctx, query)
	}
	return map[string]any{"query": query, "total": len(query)}, nil
}

// Exec records the call and echoes its arguments by default.
func (h *fakeHost) Exec(ctx context.Context, name string, args any) (any, error) {
	_, hasDeadline := ctx.Deadline()
	h.mu.Lock()
	h.execs = append(h.execs, execCall{Name: name, Args: args})
	h.hasDeadlines = append(h.hasDeadlines, hasDeadline)
	h.mu.Unlock()
	if h.execFn != nil {
		return h.execFn(ctx, name, args)
	}
	return map[string]any{"name": name, "args": args}, nil
}

// recordedSearches returns a copy of the search queries seen so far.
func (h *fakeHost) recordedSearches() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.searches...)
}

// recordedExecs returns a copy of the exec calls seen so far.
func (h *fakeHost) recordedExecs() []execCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]execCall(nil), h.execs...)
}

// recordedDeadlines reports whether each callback received a bounded context.
func (h *fakeHost) recordedDeadlines() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.hasDeadlines...)
}

// newExecutor builds an Executor or fails the test.
func newExecutor(t *testing.T, host Host, cfg Config) *Executor {
	t.Helper()
	exec, err := New(host, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return exec
}

// mustRun runs script and fails the test when the run reports an error.
func mustRun(t *testing.T, exec *Executor, script string) *Result {
	t.Helper()
	res, err := exec.Run(context.Background(), script)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res == nil {
		t.Fatal("Run returned a nil Result without an error")
	}
	return res
}

// jsonValue normalises an exported value through JSON so tests compare plain
// Go types without depending on sobek's numeric export representation.
func jsonValue(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal value %#v: %v", value, err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal value %s: %v", raw, err)
	}
	return out
}

// jsonObject renders value through JSON and asserts that it is an object.
func jsonObject(t *testing.T, value any) map[string]any {
	t.Helper()
	out, ok := jsonValue(t, value).(map[string]any)
	if !ok {
		t.Fatalf("value %#v is not an object", value)
	}
	return out
}

// jsonArray renders value through JSON and asserts that it is an array.
func jsonArray(t *testing.T, value any) []any {
	t.Helper()
	out, ok := jsonValue(t, value).([]any)
	if !ok {
		t.Fatalf("value %#v is not an array", value)
	}
	return out
}

// scriptError asserts that err is a *ScriptError and returns it.
func scriptError(t *testing.T, err error) *ScriptError {
	t.Helper()
	if err == nil {
		t.Fatal("expected a script error, got nil")
	}
	var scriptErr *ScriptError
	if !errors.As(err, &scriptErr) {
		t.Fatalf("expected *ScriptError, got %T: %v", err, err)
	}
	return scriptErr
}

// readSpill reads a spill file or fails the test.
func readSpill(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spill file %q: %v", path, err)
	}
	return string(raw)
}

// dirEntries lists a directory or fails the test.
func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %q: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// waitForGoroutines waits until the goroutine count drops to max and returns
// the last observed count.
func waitForGoroutines(t *testing.T, max int) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		count := runtime.NumGoroutine()
		if count <= max || time.Now().After(deadline) {
			return count
		}
		time.Sleep(5 * time.Millisecond)
	}
}
