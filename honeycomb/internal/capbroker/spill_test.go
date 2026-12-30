package capbroker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Markers that bracket the truncation notice inside a bounded result.
const (
	testNoticeStart = "\n... [tool output truncated:"
	testNoticeEnd   = "] ...\n"
)

// textHandler is a builtin handler that always answers with the same text.
func textHandler(text string) BuiltinHandler {
	return func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
		return TextResult(text), nil
	}
}

// newLimitFirewall builds a firewall with one builtin returning text and the
// configured result bound, plus a worker session allowed to call it.
func newLimitFirewall(t *testing.T, text string, maxBytes int, spillDir string) (*Firewall, SessionContext) {
	t.Helper()
	fw, err := NewFirewall(nil,
		WithBuiltin(BuiltinTool{Name: "big_output", Description: "test fixture", ReadOnly: true}, textHandler(text)),
		WithMaxToolResultBytes(maxBytes, spillDir),
	)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	sess, err := fw.IssueSession(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	return fw, sess
}

// callBigOutput runs the fixture builtin and returns its only text block.
func callBigOutput(t *testing.T, fw *Firewall, sess SessionContext) string {
	t.Helper()
	result, err := fw.CallTool(context.Background(), sess, "big_output", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("result has %d content blocks, want 1", len(result.Content))
	}
	return result.Content[0].Text
}

// splitTruncated splits a bounded result into the head, the notice, and the
// tail around the truncation marker.
func splitTruncated(t *testing.T, text string) (head, notice, tail string) {
	t.Helper()
	start := strings.Index(text, testNoticeStart)
	if start < 0 {
		t.Fatalf("result carries no truncation notice: %q", clip(text))
	}
	rest := text[start:]
	end := strings.Index(rest, testNoticeEnd)
	if end < 0 {
		t.Fatalf("truncation notice is unterminated: %q", clip(rest))
	}
	cut := start + end + len(testNoticeEnd)
	return text[:start], text[start:cut], text[cut:]
}

// spilledPath extracts the spill file path from a truncation notice.
func spilledPath(t *testing.T, notice string) string {
	t.Helper()
	const prefix = "full output saved to "
	start := strings.Index(notice, prefix)
	if start < 0 {
		t.Fatalf("notice %q names no spill file", notice)
	}
	rest := notice[start+len(prefix):]
	end := strings.Index(rest, "] ...")
	if end < 0 {
		t.Fatalf("notice %q is malformed", notice)
	}
	return rest[:end]
}

// clip shortens a string for failure messages.
func clip(s string) string {
	if len(s) <= 120 {
		return s
	}
	return s[:120] + "..."
}

func TestToolResultLimitDisabledKeepsFullOutput(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("full-output-line\n", 300)
	spillDir := filepath.Join(t.TempDir(), "spill")
	cases := []struct {
		name string
		opts []FirewallOption
	}{
		{name: "no option"},
		{name: "zero max bytes", opts: []FirewallOption{WithMaxToolResultBytes(0, spillDir)}},
		{name: "negative max bytes", opts: []FirewallOption{WithMaxToolResultBytes(-1024, spillDir)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := append([]FirewallOption{
				WithBuiltin(BuiltinTool{Name: "big_output", ReadOnly: true}, textHandler(text)),
			}, tc.opts...)
			fw, err := NewFirewall(nil, opts...)
			if err != nil {
				t.Fatalf("NewFirewall: %v", err)
			}
			sess, err := fw.IssueSession(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
			if err != nil {
				t.Fatalf("IssueSession: %v", err)
			}
			if got := callBigOutput(t, fw, sess); got != text {
				t.Fatalf("result was modified with truncation disabled: got %d bytes, want %d", len(got), len(text))
			}
			if _, err := os.Stat(spillDir); !os.IsNotExist(err) {
				t.Fatalf("spill directory %s was created while truncation was disabled (err=%v)", spillDir, err)
			}
		})
	}
}

func TestToolResultLimitKeepsHeadAndTail(t *testing.T) {
	t.Parallel()
	text := "HEAD-MARKER\n" + strings.Repeat("繁體中文輸出測試資料\n", 400) + "TAIL-MARKER"
	const maxBytes = 600
	fw, sess := newLimitFirewall(t, text, maxBytes, "")

	out := callBigOutput(t, fw, sess)
	if !utf8.ValidString(out) {
		t.Fatal("truncated result is not valid UTF-8")
	}
	head, notice, tail := splitTruncated(t, out)
	if !strings.HasPrefix(head, "HEAD-MARKER") {
		t.Fatalf("head %q lost the leading marker", clip(head))
	}
	if !strings.Contains(tail, "TAIL-MARKER") {
		t.Fatalf("tail %q lost the trailing marker", clip(tail))
	}
	if !strings.HasPrefix(text, head) {
		t.Fatal("head is not a prefix of the original output")
	}
	if !strings.HasSuffix(text, tail) {
		t.Fatal("tail is not a suffix of the original output")
	}

	headBudget := maxBytes * spillHeadPercent / 100
	tailBudget := maxBytes * spillTailPercent / 100
	if len(head) > headBudget || len(head) < headBudget-3 {
		t.Fatalf("head is %d bytes, want the %d byte budget within one rune", len(head), headBudget)
	}
	if len(tail) > tailBudget || len(tail) < tailBudget-3 {
		t.Fatalf("tail is %d bytes, want the %d byte budget within one rune", len(tail), tailBudget)
	}
	if len(out) > maxBytes+512 {
		t.Fatalf("bounded result is %d bytes, want it near the %d byte budget", len(out), maxBytes)
	}

	omitted := len(text) - len(head) - len(tail)
	if want := fmt.Sprintf("%d bytes total", len(text)); !strings.Contains(notice, want) {
		t.Fatalf("notice %q does not report %q", notice, want)
	}
	if want := fmt.Sprintf("%d bytes omitted", omitted); !strings.Contains(notice, want) {
		t.Fatalf("notice %q does not report %q", notice, want)
	}
	if strings.Contains(notice, "saved to") {
		t.Fatalf("notice %q must not name a spill file when no spill directory is set", notice)
	}
}

func TestToolResultLimitKeepsUTF8Boundaries(t *testing.T) {
	t.Parallel()
	runes := []string{"a", "é", "繁", "😀"}
	// The fixture must outgrow every budget below, otherwise a budget that
	// already covers the whole text would silently skip truncation.
	var builder strings.Builder
	for i := 0; i < 2000; i++ {
		builder.WriteString(runes[i%len(runes)])
	}
	text := builder.String()

	budgets := []int{97, 128, 333, 999, 1024, 4097}
	for _, maxBytes := range budgets {
		if maxBytes >= len(text) {
			t.Fatalf("fixture text of %d bytes must exceed the %d byte budget", len(text), maxBytes)
		}
	}
	for _, maxBytes := range budgets {
		t.Run(fmt.Sprintf("max_%d", maxBytes), func(t *testing.T) {
			t.Parallel()
			fw, sess := newLimitFirewall(t, text, maxBytes, "")
			out := callBigOutput(t, fw, sess)
			if !utf8.ValidString(out) {
				t.Fatalf("truncated result is not valid UTF-8")
			}
			if strings.ContainsRune(out, utf8.RuneError) {
				t.Fatalf("truncated result carries a replacement rune")
			}
			head, _, tail := splitTruncated(t, out)
			if head == "" || tail == "" {
				t.Fatalf("expected both a head and a tail, got %d and %d bytes", len(head), len(tail))
			}
			if !strings.HasPrefix(text, head) {
				t.Fatalf("head is not a prefix of the original output")
			}
			if !strings.HasSuffix(text, tail) {
				t.Fatalf("tail is not a suffix of the original output")
			}
			if len(head) > maxBytes*spillHeadPercent/100 {
				t.Fatalf("head is %d bytes, want at most the %d byte budget", len(head), maxBytes*spillHeadPercent/100)
			}
			if len(tail) > maxBytes*spillTailPercent/100 {
				t.Fatalf("tail is %d bytes, want at most the %d byte budget", len(tail), maxBytes*spillTailPercent/100)
			}
		})
	}
}

func TestToolResultLimitSpillsFullOutputToPrivateFile(t *testing.T) {
	t.Parallel()
	text := "SPILL-HEAD\n" + strings.Repeat("繁體中文輸出測試資料\n", 200) + "SPILL-TAIL"
	const maxBytes = 512
	dir := filepath.Join(t.TempDir(), "spill")
	fw, sess := newLimitFirewall(t, text, maxBytes, dir)

	out := callBigOutput(t, fw, sess)
	head, notice, tail := splitTruncated(t, out)
	if !strings.HasPrefix(head, "SPILL-HEAD") || !strings.Contains(tail, "SPILL-TAIL") {
		t.Fatalf("bounded result lost its markers: head %q, tail %q", clip(head), clip(tail))
	}
	if want := fmt.Sprintf("%d bytes total", len(text)); !strings.Contains(notice, want) {
		t.Fatalf("notice %q does not report %q", notice, want)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat spill directory: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := dirInfo.Mode().Perm(); perm != spillDirMode {
			t.Fatalf("spill directory mode = %o, want %o", perm, spillDirMode)
		}
	}

	path := spilledPath(t, notice)
	if filepath.Dir(path) != filepath.Clean(dir) {
		t.Fatalf("spill file %s is outside %s", path, dir)
	}
	fileInfo, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat spill file: %v", err)
	}
	if !fileInfo.Mode().IsRegular() {
		t.Fatalf("spill file mode = %v, want a regular file", fileInfo.Mode())
	}
	if runtime.GOOS != "windows" {
		if perm := fileInfo.Mode().Perm(); perm != spillFileMode {
			t.Fatalf("spill file mode = %o, want %o", perm, spillFileMode)
		}
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spill file: %v", err)
	}
	if string(stored) != text {
		t.Fatalf("spill file holds %d bytes, want the complete %d byte output", len(stored), len(text))
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read spill directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("spill directory holds %d entries, want only %s", len(entries), filepath.Base(path))
	}
}

func TestToolResultLimitPrunesExpiredSpillFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	expired := filepath.Join(dir, spillFilePrefix+"expired.log")
	fresh := filepath.Join(dir, spillFilePrefix+"fresh.log")
	staleTemp := filepath.Join(dir, spillTempPrefix+"stale.tmp")
	foreign := filepath.Join(dir, "keep-me.txt")
	for _, path := range []string{expired, fresh, staleTemp, foreign} {
		if err := os.WriteFile(path, []byte("spill"), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	link := filepath.Join(dir, spillFilePrefix+"link.log")
	if err := os.Symlink(filepath.Join(dir, "target.log"), link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	old := time.Now().Add(-25 * time.Hour)
	for _, path := range []string{expired, staleTemp, foreign} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
	}

	text := strings.Repeat("繁體中文輸出測試資料\n", 200)
	fw, sess := newLimitFirewall(t, text, 256, dir)
	_, notice, _ := splitTruncated(t, callBigOutput(t, fw, sess))
	created := spilledPath(t, notice)

	for _, path := range []string{expired, staleTemp} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("expired spill artifact %s survived the prune (err=%v)", filepath.Base(path), err)
		}
	}
	for _, path := range []string{fresh, foreign, created} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("prune removed %s: %v", filepath.Base(path), err)
		}
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("prune touched the symlink: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink", filepath.Base(link))
	}
}

func TestToolResultLimitRejectsSymlinkSpillDirectory(t *testing.T) {
	t.Parallel()
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "spill-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	text := strings.Repeat("繁體中文輸出測試資料\n", 200)
	fw, sess := newLimitFirewall(t, text, 256, linkDir)

	out := callBigOutput(t, fw, sess)
	head, notice, _ := splitTruncated(t, out)
	if !strings.HasPrefix(text, head) {
		t.Fatal("a rejected spill directory must still bound the result")
	}
	if !strings.Contains(notice, "symlink") {
		t.Fatalf("notice %q does not report the rejected symlink", notice)
	}
	entries, err := os.ReadDir(realDir)
	if err != nil {
		t.Fatalf("read spill directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("spill wrote %d files through a symlink, want none", len(entries))
	}
}

func TestToolResultLimitExemptsSkillLoader(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(DefaultBuiltinSkills()...))
	const maxBytes = 64
	fw, err := NewFirewall(nil, WithMaxToolResultBytes(maxBytes, ""))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, compiler); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	sess, err := fw.Registry().Issue(builtinSkillSession())
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	result, err := fw.CallTool(context.Background(), sess, SkillToolName, map[string]any{
		"name": GenUIAuthoringSkillName,
	})
	if err != nil {
		t.Fatalf("%s: %v", SkillToolName, err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("result has %d content blocks, want 1", len(result.Content))
	}
	loaded := result.Content[0].Text
	if len(loaded) <= maxBytes {
		t.Fatalf("skill body is %d bytes, which does not exceed the %d byte bound; the test would be vacuous", len(loaded), maxBytes)
	}
	if strings.Contains(loaded, "tool output truncated") {
		t.Fatalf("skill body was truncated: %q", clip(loaded))
	}
	if !strings.Contains(loaded, "# GenUI authoring") {
		t.Fatalf("loaded skill = %q, want the builtin body", clip(loaded))
	}
}

func TestSetMaxToolResultBytesAtRuntime(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("runtime-bound\n", 400)
	fw, sess := newLimitFirewall(t, text, 0, "")

	if got := callBigOutput(t, fw, sess); got != text {
		t.Fatalf("result was truncated before any bound was set")
	}

	fw.SetMaxToolResultBytes(512, "")
	bounded := callBigOutput(t, fw, sess)
	if _, notice, _ := splitTruncated(t, bounded); !strings.Contains(notice, "bytes omitted") {
		t.Fatalf("notice %q does not report the omitted bytes", notice)
	}

	fw.SetMaxToolResultBytes(0, "")
	if got := callBigOutput(t, fw, sess); got != text {
		t.Fatalf("result stayed truncated after the bound was cleared")
	}
}

func TestToolResultLimitAppliesToUpstreamTools(t *testing.T) {
	t.Parallel()
	text := "UPSTREAM-HEAD\n" + strings.Repeat("日誌輸出\n", 3000) + "UPSTREAM-TAIL"
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	})
	launcher.configure = func(_ int, upstream *mockUpstream) {
		upstream.handler = func(string, map[string]any) (ToolResult, error) {
			return TextResult(text), nil
		}
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	t.Cleanup(func() { _ = pool.Close() })

	const maxBytes = 512
	fw, err := NewFirewall(pool, WithMaxToolResultBytes(maxBytes, ""))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	sess, err := fw.IssueSession(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	result, err := fw.CallTool(context.Background(), sess, "github__list_issues", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	out := result.Content[0].Text
	if !utf8.ValidString(out) {
		t.Fatal("bounded upstream result is not valid UTF-8")
	}
	head, notice, tail := splitTruncated(t, out)
	if !strings.HasPrefix(head, "UPSTREAM-HEAD") || !strings.Contains(tail, "UPSTREAM-TAIL") {
		t.Fatalf("bounded upstream result lost its markers: head %q, tail %q", clip(head), clip(tail))
	}
	if want := fmt.Sprintf("%d bytes total", len(text)); !strings.Contains(notice, want) {
		t.Fatalf("notice %q does not report %q", notice, want)
	}
}

func TestToolResultLimitPreservesErrorFlagAndOtherBlocks(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("繁體中文輸出測試資料\n", 200)
	handler := func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
		return ToolResult{
			IsError: true,
			Content: []ToolContent{
				{Type: "text", Text: text},
				{Type: "image", Text: "inline-image-reference"},
				{Type: "text", Text: "second text block"},
			},
		}, nil
	}
	fw, err := NewFirewall(nil,
		WithBuiltin(BuiltinTool{Name: "mixed_output", ReadOnly: true}, handler),
		WithMaxToolResultBytes(512, ""),
	)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	sess, err := fw.IssueSession(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	result, err := fw.CallTool(context.Background(), sess, "mixed_output", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !result.IsError {
		t.Fatal("the bounded result lost its IsError flag")
	}
	if len(result.Content) != 2 {
		t.Fatalf("result has %d content blocks, want the bounded text plus the image block", len(result.Content))
	}
	if result.Content[0].Type != "text" || !utf8.ValidString(result.Content[0].Text) {
		t.Fatalf("first block = %+v, want a valid bounded text block", result.Content[0])
	}
	if result.Content[1].Type != "image" || result.Content[1].Text != "inline-image-reference" {
		t.Fatalf("second block = %+v, want the untouched image block", result.Content[1])
	}
	if !strings.Contains(result.Content[0].Text, "second text block") {
		t.Fatal("every text block must be folded into the bounded block")
	}
}

func TestToolResultLimitSpillsConcurrentCalls(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("繁體中文輸出測試資料\n", 200)
	dir := filepath.Join(t.TempDir(), "spill")
	fw, sess := newLimitFirewall(t, text, 256, dir)

	const callers = 8
	var wg sync.WaitGroup
	paths := make([]string, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			result, err := fw.CallTool(context.Background(), sess, "big_output", nil)
			if err != nil {
				errs[slot] = err
				return
			}
			block := result.Content[0].Text
			start := strings.Index(block, "full output saved to ")
			if start < 0 {
				errs[slot] = fmt.Errorf("no spill path in %q", clip(block))
				return
			}
			rest := block[start+len("full output saved to "):]
			end := strings.Index(rest, "] ...")
			if end < 0 {
				errs[slot] = fmt.Errorf("malformed notice in %q", clip(block))
				return
			}
			paths[slot] = rest[:end]
		}(i)
	}
	wg.Wait()
	for slot, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", slot, err)
		}
	}

	seen := make(map[string]struct{}, callers)
	for _, path := range paths {
		if _, dup := seen[path]; dup {
			t.Fatalf("two concurrent calls spilled to the same file %s", path)
		}
		seen[path] = struct{}{}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("stat spill file %s: %v", path, err)
		}
		if runtime.GOOS != "windows" {
			if perm := info.Mode().Perm(); perm != spillFileMode {
				t.Fatalf("spill file %s mode = %o, want %o", path, perm, spillFileMode)
			}
		}
		stored, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read spill file %s: %v", path, err)
		}
		if string(stored) != text {
			t.Fatalf("spill file %s holds %d bytes, want %d", path, len(stored), len(text))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read spill directory: %v", err)
	}
	if len(entries) != callers {
		t.Fatalf("spill directory holds %d entries, want %d", len(entries), callers)
	}
}
