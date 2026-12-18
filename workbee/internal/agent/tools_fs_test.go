package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// callTool invokes a registry tool and returns its result.
func callTool(t *testing.T, session *Session, name string, args any) (Result, error) {
	t.Helper()
	var raw []byte
	if args != nil {
		raw = toolCallJSON(t, args)
	}
	return session.Registry().Call(context.Background(), name, raw)
}

func TestReadToolReturnsNumberedLines(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\nbeta\ngamma\n")
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	result, err := callTool(t, session, ToolRead, map[string]any{"path": "notes.md"})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if result.IsError {
		t.Fatalf("read reported a tool error: %s", result.Text)
	}
	for _, want := range []string{"1\talpha", "2\tbeta", "3\tgamma"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("read output %q is missing %q", result.Text, want)
		}
	}

	paged, err := callTool(t, session, ToolRead, map[string]any{"path": "notes.md", "startLine": 2, "endLine": 2})
	if err != nil {
		t.Fatalf("paged read: %v", err)
	}
	if !strings.Contains(paged.Text, "2\tbeta") || strings.Contains(paged.Text, "1\talpha") {
		t.Fatalf("paged read output = %q, want only line 2", paged.Text)
	}
	if !strings.Contains(paged.Text, "continue from startLine 3") {
		t.Fatalf("paged read output %q does not point at the next page", paged.Text)
	}
}

func TestReadToolReportsMissingFileAsToolError(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	result, err := callTool(t, session, ToolRead, map[string]any{"path": "missing.md"})
	if err != nil {
		t.Fatalf("read error = %v, want a tool level failure", err)
	}
	if !result.IsError {
		t.Fatalf("missing file result = %+v, want IsError", result)
	}
}

func TestReadToolDeniesPathsOutsideTheWorktree(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))
	outside := env.writeOutside(t, "secret.txt", "nope")

	for _, path := range []string{outside, "../escape.txt", "nested/../../escape.txt"} {
		_, err := callTool(t, session, ToolRead, map[string]any{"path": path})
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("read %q error = %v, want ErrPolicyDenied", path, err)
		}
		var denied *PolicyDenyError
		if !errors.As(err, &denied) || denied.Tool != ToolRead {
			t.Fatalf("deny error = %+v, want the read tool", err)
		}
		if !strings.Contains(denied.Reason, sandbox.ErrPathOutsideRoot.Error()) {
			t.Fatalf("deny reason = %q, want the sandbox root violation", denied.Reason)
		}
	}
}

func TestWriteEditDeleteRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	written, err := callTool(t, session, ToolWrite, map[string]any{"path": "src/main.go", "content": "package main\n\nfunc main() {}\n"})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if written.IsError {
		t.Fatalf("write failed: %s", written.Text)
	}
	if got := env.readFile(t, "src/main.go"); got != "package main\n\nfunc main() {}\n" {
		t.Fatalf("written content = %q", got)
	}
	if len(written.ModifiedFiles) != 1 || written.ModifiedFiles[0] != "src/main.go" {
		t.Fatalf("ModifiedFiles = %v, want [src/main.go]", written.ModifiedFiles)
	}

	edited, err := callTool(t, session, ToolEdit, map[string]any{
		"path":  "src/main.go",
		"edits": []map[string]any{{"oldText": "func main() {}", "newText": "func main() { println(1) }"}},
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if edited.IsError {
		t.Fatalf("edit failed: %s", edited.Text)
	}
	if got := env.readFile(t, "src/main.go"); !strings.Contains(got, "println(1)") {
		t.Fatalf("edited content = %q", got)
	}

	deleted, err := callTool(t, session, ToolDelete, map[string]any{"path": "src/main.go"})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deleted.IsError {
		t.Fatalf("delete failed: %s", deleted.Text)
	}
	if env.exists("src/main.go") {
		t.Fatal("delete left the file behind")
	}
}

func TestWriteOutsideScopeIsDenied(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.ScopePaths = []string{"docs/**"}
	cfg.Sandbox = env.runner(t, protocol.RoleWorker, []string{"echo *"}, []string{"docs/**"})
	session := newSession(t, cfg)

	_, err := callTool(t, session, ToolWrite, map[string]any{"path": "src/main.go", "content": "x"})
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("write error = %v, want ErrPolicyDenied", err)
	}
	var denied *PolicyDenyError
	if !errors.As(err, &denied) || !strings.Contains(denied.Reason, sandbox.ErrScopeViolation.Error()) {
		t.Fatalf("deny = %+v, want a scope violation", err)
	}
	if env.exists("src/main.go") {
		t.Fatal("a denied write still touched the worktree")
	}

	allowed, err := callTool(t, session, ToolWrite, map[string]any{"path": "docs/guide.md", "content": "x"})
	if err != nil || allowed.IsError {
		t.Fatalf("scoped write result = %+v, error %v", allowed, err)
	}
	if !env.exists("docs/guide.md") {
		t.Fatal("the in-scope write did not land")
	}
}

func TestEditRequiresAUniqueMatch(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "dup.txt", "dup\ndup\n")
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	result, err := callTool(t, session, ToolEdit, map[string]any{
		"path":  "dup.txt",
		"edits": []map[string]any{{"oldText": "dup", "newText": "once"}},
	})
	if err != nil {
		t.Fatalf("edit error = %v, want a tool level failure", err)
	}
	if !result.IsError || !strings.Contains(result.Text, "matches 2 times") {
		t.Fatalf("ambiguous edit result = %+v", result)
	}
	if got := env.readFile(t, "dup.txt"); got != "dup\ndup\n" {
		t.Fatalf("an ambiguous edit still changed the file: %q", got)
	}

	all, err := callTool(t, session, ToolEdit, map[string]any{
		"path":  "dup.txt",
		"edits": []map[string]any{{"oldText": "dup", "newText": "once", "replaceAll": true}},
	})
	if err != nil || all.IsError {
		t.Fatalf("replaceAll edit result = %+v, error %v", all, err)
	}
	if got := env.readFile(t, "dup.txt"); got != "once\nonce\n" {
		t.Fatalf("replaceAll content = %q", got)
	}
}

func TestDeleteRefusesTheWorktreeRoot(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	_, err := callTool(t, session, ToolDelete, map[string]any{"path": "."})
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("delete root error = %v, want ErrPolicyDenied", err)
	}
	if !env.exists(".") {
		t.Fatal("the worktree root was removed")
	}
}

func TestGrepAndGlobSearchTheWorktree(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "web/app.ts", "export function main() {}\n")
	env.writeFile(t, "web/app_test.ts", "// TODO: cover main\n")
	env.writeFile(t, "docs/readme.md", "nothing to see\n")
	env.writeFile(t, ".git/hooks/pre-commit", "func main() {}\n")
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	grep, err := callTool(t, session, ToolGrep, map[string]any{"query": "export function", "glob": "*.ts"})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if grep.IsError || !strings.Contains(grep.Text, "web/app.ts:1: export function main() {}") {
		t.Fatalf("grep output = %q", grep.Text)
	}
	if strings.Contains(grep.Text, "readme.md") {
		t.Fatalf("grep ignored its glob filter: %q", grep.Text)
	}

	caseInsensitive, err := callTool(t, session, ToolGrep, map[string]any{"query": "todo"})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(caseInsensitive.Text, "web/app_test.ts:1:") {
		t.Fatalf("grep is not case insensitive by default: %q", caseInsensitive.Text)
	}
	if strings.Contains(caseInsensitive.Text, "pre-commit") {
		t.Fatalf("grep descended into .git: %q", caseInsensitive.Text)
	}

	none, err := callTool(t, session, ToolGrep, map[string]any{"query": "nothing-matches-this"})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if none.Text != "no matches" {
		t.Fatalf("empty grep output = %q", none.Text)
	}

	recursive, err := callTool(t, session, ToolGlob, map[string]any{"pattern": "web/**/*.ts"})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	lines := strings.Fields(recursive.Text)
	if len(lines) != 2 || lines[0] != "web/app.ts" && lines[1] != "web/app_test.ts" {
		t.Fatalf("recursive glob output = %q, want both TypeScript files sorted", recursive.Text)
	}

	base, err := callTool(t, session, ToolGlob, map[string]any{"pattern": "*.md"})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if strings.TrimSpace(base.Text) != "docs/readme.md" {
		t.Fatalf("base name glob output = %q, want docs/readme.md", base.Text)
	}
}

func TestReviewerKeepsReadOnlyTools(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\n")
	session := newSession(t, env.config(t, protocol.RoleReviewer, newScriptedClient()))

	result, err := callTool(t, session, ToolRead, map[string]any{"path": "notes.md"})
	if err != nil || result.IsError {
		t.Fatalf("reviewer read result = %+v, error %v", result, err)
	}
	if !strings.Contains(result.Text, "alpha") {
		t.Fatalf("reviewer read output = %q", result.Text)
	}
	if got := session.Sandbox().Policy().Role; got != sandbox.RoleReviewer {
		t.Fatalf("reviewer sandbox role = %q, want %q", got, sandbox.RoleReviewer)
	}
	if !session.Sandbox().Policy().ReadOnly {
		t.Fatal("the reviewer sandbox is not read-only")
	}
}
