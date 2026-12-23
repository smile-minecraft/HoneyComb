package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
)

func TestCarefulModeIsOffByDefault(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	cfg := project.carefulConfig(t, newScriptedClient())
	cfg.Careful = CarefulConfig{}
	session := newSession(t, cfg)
	if session.SystemPrompt() != DefaultSystemPrompt(protocol.RoleWorker) {
		t.Fatal("the system prompt changed without careful mode")
	}
	if got, want := session.Registry().Names(), RoleTools(protocol.RoleWorker); !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
	write(t, session, "calc.txt", "2\n")
	wantRefusal(t, session, ToolSubmitRiskList, map[string]any{}, "unknown tool")
}

func TestCarefulModeLeavesAReviewerAlone(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	cfg := project.carefulConfig(t, newScriptedClient())
	cfg.Role = protocol.RoleReviewer
	session := newSession(t, cfg)
	if got, want := session.Registry().Names(), RoleTools(protocol.RoleReviewer); !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
}

// TestNothingChangesBeforeTheRiskList tries every way a worker has to change
// something before it submitted a list.
func TestNothingChangesBeforeTheRiskList(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	cfg := project.carefulConfig(t, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{newBridgedMCPClient(t, "files", false, knowledgeServer())}
	session := newSession(t, cfg)

	const how = "submitRiskList"
	wantRefusal(t, session, ToolWrite, map[string]any{"path": "calc.txt", "content": "2\n"}, how)
	wantRefusal(t, session, ToolEdit, map[string]any{"path": "calc.txt", "edits": []map[string]any{{"oldText": "1", "newText": "2"}}}, how)
	wantRefusal(t, session, ToolDelete, map[string]any{"path": "calc.txt"}, how)
	wantRefusal(t, session, ToolSyncBase, map[string]any{"commitMessage": "feat: sneak"}, how)
	wantRefusal(t, session, ToolPublishPR, publishArgs, how)
	wantRefusal(t, session, ToolRunPreset, map[string]any{"args": []string{"touch", "new.txt"}}, how)
	bridged := 0
	for _, name := range session.Registry().Names() {
		if strings.HasPrefix(name, "mcp__") {
			bridged++
			wantRefusal(t, session, name, map[string]any{}, how)
		}
	}
	if bridged == 0 {
		t.Fatal("the test bridged no MCP tool")
	}
	wantRefusal(t, session, ToolCodemode, map[string]any{"script": `tools.exec("write", {path: "calc.txt", content: "2"})`}, how)

	// Reading and read-only commands still work.
	must(t, session, ToolRead, map[string]any{"path": "calc.txt"})
	must(t, session, ToolRunPreset, map[string]any{"args": []string{"git", "status", "--short"}})
	if got := project.readFile(t, "calc.txt"); got != "1\n" {
		t.Fatalf("calc.txt = %q, want it untouched", got)
	}
	if status := project.mustGit(t, project.root, "status", "--short"); status != "" {
		t.Fatalf("the worktree changed: %s", status)
	}

	submit(t, session, project.testRisk("R1", "TestTwo"))
	write(t, session, "calc.txt", "2\n")
	must(t, session, ToolRunPreset, map[string]any{"args": project.command("-create")})
}

func TestRepositoryStateStaysOutOfReach(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	session := newSession(t, project.carefulConfig(t, newScriptedClient()))
	submit(t, session, project.testRisk("R1", "TestTwo"))
	write(t, session, "calc.txt", "5\n")
	wantRefusal(t, session, ToolRunPreset, map[string]any{"args": []string{"git", "push", "origin", "HEAD:feat/calc"}}, "publishPr")
	wantRefusal(t, session, ToolRunPreset, map[string]any{"args": []string{"git", "update-index", "--skip-worktree", "calc.txt"}}, "read-only")
	wantRefusal(t, session, ToolRunPreset, map[string]any{"args": []string{"gh", "pr", "create"}}, "publishPr")
	for _, launcher := range [][]string{
		{"uv", "run", "git", "push"}, {"npx", "--yes", "gh", "pr", "create"}, {"mise", "exec", "--", "/usr/bin/git", "commit"}, {"time", "git.exe", "push"},
		{"uv", "run", "--directory", ".", "git", "push"}, {"uv", "run", "--with", "x", "git", "push"}, {"npx", "-p", "foo", "gh", "pr", "create"},
		{"npm", "exec", "--package", "foo", "--", "gh", "pr", "create"}, {"npx", "--package=gh", "x"}, {"npx", "-c", "git push origin HEAD"},
		{"npx", "--call=true;git push"}, {"npx", "-c", "x&&'/usr/bin/git' push"}, {"uvx", "gh@2.1", "pr"}, {"UV.EXE", "run", `C:\Git\bin\GIT.CMD`, "push"},
		{"pdm", "run", "-p", ".", "git", "push"}, {"uv", "run", "pytest", "-k", "git"},
	} {
		wantRefusal(t, session, ToolRunPreset, map[string]any{"args": launcher}, "publishPr", "as an argument of "+commandName(launcher[0]))
	}
	for _, alias := range [][]string{{"git", "-c", "alias.p=!git push", "p"}, {"git", "--config-env=diff.external=HOME", "diff"}, {"git", "--exec-path=.", "status"}} {
		if text, ok := call(t, session, ToolRunPreset, map[string]any{"args": alias}); ok {
			t.Fatalf("git ran another program for %q: %s", alias, text)
		}
	}
	// A variable or an option can make a reading git command start a program.
	for _, args := range []map[string]any{
		{"args": []string{"git", "diff", "HEAD"}, "env": map[string]string{"GIT_EXTERNAL_DIFF": project.exe + " " + fakeRunnerCommand + " -create"}},
		{"args": []string{"git", "log"}, "env": map[string]string{"PAGER": "gh pr create"}},
		{"args": []string{"git", "grep", "-Ogh", "1"}},
		{"args": []string{"git", "grep", "-nOgh", "1"}},
		{"args": []string{"git", "grep", "--open=gh", "1"}},
		{"args": []string{"git", "grep", "--open-files-in-pager=gh", "1"}},
	} {
		wantRefusal(t, session, ToolRunPreset, args, "start other programs")
	}
	if project.exists("new.txt") {
		t.Fatal("a reading git command started a program that wrote a file")
	}
	must(t, session, ToolRunPreset, map[string]any{"args": []string{"git", "grep", "-n", "5"}})
	// The sandbox refuses the general launchers for every worker.
	for _, launcher := range []string{"env", "nice", "xargs", "timeout", "nohup"} {
		wantRefusal(t, session, ToolRunPreset, map[string]any{"args": []string{launcher, "git", "push"}}, "launcher")
	}
	// Only the word itself counts, and only behind a launcher.
	for _, harmless := range [][]string{{"uv", "run", "pytest", "tests/test_github.py", "-k", "gitignore"}, {"rg", "git"}} {
		if text, _ := call(t, session, ToolRunPreset, map[string]any{"args": harmless}); strings.Contains(text, "publishPr") {
			t.Fatalf("%q was taken for git: %s", harmless, text)
		}
	}
	wantRefusal(t, session, ToolWrite, map[string]any{"path": ".git/info/exclude", "content": "calc.txt\n"}, "repository settings")
	wantRefusal(t, session, ToolCodemode, map[string]any{"script": `tools.exec("publishPr", {title: "x", commitMessage: "y"})`}, "directly")
}

func TestRiskListRules(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	session := newSession(t, project.carefulConfig(t, newScriptedClient()))
	reason := func(id, risk, why string) map[string]any {
		return map[string]any{"id": id, "risk": risk, "reason": why}
	}
	const real = "an empty input makes calc panic"
	for name, testCase := range map[string]struct {
		risks []map[string]any
		want  string
	}{
		"empty list":      {nil, "at least one way"},
		"vague risk":      {[]map[string]any{reason("R1", "bugs", "covered by the type system")}, "what goes wrong"},
		"vague reason":    {[]map[string]any{reason("R1", real, "n/a")}, "concretely"},
		"no settlement":   {[]map[string]any{{"id": "R1", "risk": real}}, "either a test or a reason"},
		"both":            {[]map[string]any{{"id": "R1", "risk": real, "reason": "covered by the type system", "test": map[string]any{"command": project.command("TestTwo"), "name": "TestTwo"}}}, "either a test or a reason"},
		"bad id":          {[]map[string]any{reason("../x y", real, "covered by the type system")}, "must be 1 to 40"},
		"twice":           {[]map[string]any{project.testRisk("R1", "TestTwo"), project.testRisk("R1", "TestTwo")}, "listed twice"},
		"refused command": {[]map[string]any{{"id": "R1", "risk": real, "test": map[string]any{"command": []string{"bash", "-c", "true"}, "name": "TestTwo"}}}, "would be refused"},
		"no test name":    {[]map[string]any{{"id": "R1", "risk": real, "test": map[string]any{"command": project.command("TestTwo"), "name": ""}}}, "test.name"},
		"folder outside":  {[]map[string]any{{"id": "R1", "risk": real, "test": map[string]any{"command": project.command("TestTwo"), "name": "TestTwo", "dir": "../"}}}, "R1"},
	} {
		text, ok := call(t, session, ToolSubmitRiskList, map[string]any{"risks": testCase.risks})
		if ok || !strings.Contains(text, testCase.want) {
			t.Errorf("%s: ok = %v, text = %q, want %q", name, ok, text, testCase.want)
		}
	}
	wantRefusal(t, session, ToolWrite, map[string]any{"path": "calc.txt", "content": "2\n"}, "submitRiskList")

	submit(t, session, project.testRisk("R1", "TestTwo"))
	// Leaving an item out keeps it, and says so.
	if text := submit(t, session, reason("R2", real, "covered by the type system")); !strings.Contains(text, "2 risks") || !strings.Contains(text, "kept unchanged: R1") {
		t.Fatalf("adding a risk said %q", text)
	}
	wantRefusal(t, session, ToolSubmitRiskList, map[string]any{"risks": []map[string]any{reason("R2", "something harmless happens", "covered by the type system")}}, "can not change")
	wantRefusal(t, session, ToolSubmitRiskList, map[string]any{"risks": []map[string]any{{"id": "R1", "reason": "it was too hard to test"}}}, "changeNote")
	submit(t, session, map[string]any{"id": "R1", "reason": "the number is a constant of the format", "changeNote": "the format fixes the number"})
	session.careful.mu.Lock()
	defer session.careful.mu.Unlock()
	if history := session.careful.risks[0].History; len(history) != 1 || !strings.Contains(history[0], "TestTwo") || !strings.Contains(history[0], "the format fixes the number") {
		t.Fatalf("history = %q, want the dropped test and the reason", history)
	}
}

func TestCarefulModeNeedsAGitWorktree(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.Careful.Enabled = true
	session := newSession(t, cfg)
	wantRefusal(t, session, ToolSubmitRiskList, map[string]any{"risks": []map[string]any{{"id": "R1", "risk": "an empty input makes calc panic", "reason": "covered by the type system"}}}, "git worktree")
	wantRefusal(t, session, ToolWrite, map[string]any{"path": "a.txt", "content": "x"}, "submitRiskList")
}

// TestOnlyARecordedFailureAndPassProveATest walks through the ways to end up
// with a green test that proves nothing.
func TestOnlyARecordedFailureAndPassProveATest(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*carefulProject, *Session) {
		project := newCarefulProject(t)
		session := newSession(t, project.carefulConfig(t, newScriptedClient()))
		submit(t, session, project.testRisk("R1", "TestTwo"))
		return project, session
	}
	refused := func(t *testing.T, session *Session, fragment string) {
		t.Helper()
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", fragment)
	}

	t.Run("never run", func(t *testing.T) {
		t.Parallel()
		_, session := start(t)
		write(t, session, "calc.txt", "2\n")
		refused(t, session, "never saw it run")
	})
	t.Run("only ever green", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		write(t, session, "calc.txt", "2\n")
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "not seen it fail") {
			t.Fatalf("run said %q", text)
		}
		refused(t, session, "fail and then pass")

		// Breaking the product for a moment is the way out.
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc.txt", "2\n")
		project.runTest(t, session, "TestTwo")
		if open, err := session.careful.check(t.Context()); err != nil || len(open) != 0 {
			t.Fatalf("open = %v, %v; want the proof to hold", open, err)
		}
	})
	t.Run("the test was changed to pass", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc_test.py", "TestTwo 1\n")
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "calc_test.py") {
			t.Fatalf("run said %q, want the changed test file", text)
		}
		refused(t, session, "unchanged test files")
		// A harmless product change next to it does not help.
		write(t, session, "notes.txt", "x\n")
		project.runTest(t, session, "TestTwo")
		refused(t, session, "unchanged test files")
	})
	t.Run("the test hides in a file with another name", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		write(t, session, "checks.py", "func TestTwo expects 2\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "checks.py", "func TestTwo expects anything\n")
		write(t, session, "calc.txt", "2\n")
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "checks.py") {
			t.Fatalf("run said %q, want checks.py to count as a test file", text)
		}
		refused(t, session, "unchanged test files")
	})
	t.Run("a compile failure is no failure", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		write(t, session, "calc.txt", "syntax error\n")
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "did not compile") {
			t.Fatalf("run said %q", text)
		}
		write(t, session, "calc.txt", "2\n")
		project.runTest(t, session, "TestTwo")
		refused(t, session, "fail and then pass")
	})
	t.Run("the test does not exist", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "selected no test") {
			t.Fatalf("run said %q", text)
		}
		refused(t, session, "does not count")
	})
	t.Run("another command or environment", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		if text := project.runTest(t, session, "TestTwo", "TestOther"); strings.Contains(text, "[careful mode]") {
			t.Fatalf("another command counted: %q", text)
		}
		project.runTest(t, session, "TestTwo")
		write(t, session, "notes.txt", "x\n")
		text, _ := call(t, session, ToolRunPreset, map[string]any{"args": project.command("TestTwo"), "env": map[string]string{"ALWAYS_PASS": "1"}})
		if !strings.Contains(text, "--- PASS: TestTwo") || strings.Contains(text, "[careful mode]") {
			t.Fatalf("a run with another environment said %q", text)
		}
		refused(t, session, "fail and then pass")
	})
	t.Run("an echo of a pass", func(t *testing.T) {
		t.Parallel()
		_, session := start(t)
		echo := []string{"echo", "--- PASS: TestEcho (0.00s)"}
		submit(t, session, map[string]any{"id": "R9", "risk": "calc returns nothing at all", "test": map[string]any{"command": echo, "name": "TestEcho"}})
		write(t, session, "calc.txt", "2\n")
		call(t, session, ToolRunPreset, map[string]any{"args": echo})
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R9")
	})
	t.Run("a command that changes files", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		command := project.command("TestTwo", "-rewrite")
		submit(t, session, map[string]any{"id": "R1", "test": map[string]any{"command": command, "name": "TestTwo"}, "changeNote": "the runner also formats"})
		write(t, session, "calc_test.py", "TestTwo 2\n")
		if text, _ := call(t, session, ToolRunPreset, map[string]any{"args": command}); !strings.Contains(text, "changed files while it ran (calc.txt)") {
			t.Fatalf("run said %q", text)
		}
	})
	t.Run("a change after the last run", func(t *testing.T) {
		t.Parallel()
		project := newCarefulProject(t)
		session := newSession(t, project.carefulConfig(t, newScriptedClient()))
		project.proveTwo(t, session)
		write(t, session, "extra.txt", "x\n")
		refused(t, session, "run it again")
		// What counts is the content: undoing the change is as good as a run.
		must(t, session, ToolDelete, map[string]any{"path": "extra.txt"})
		if open, err := session.careful.check(t.Context()); err != nil || len(open) != 0 {
			t.Fatalf("open = %v, %v; want none", open, err)
		}
		// A change no tool reported counts too, with its old file time put back.
		info, err := os.Stat(filepath.Join(project.root, "calc.txt"))
		if err != nil {
			t.Fatal(err)
		}
		project.writeFile(t, "calc.txt", "9\n")
		if err := os.Chtimes(filepath.Join(project.root, "calc.txt"), info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		refused(t, session, "run it again")
	})
	t.Run("moving to another test starts over", func(t *testing.T) {
		t.Parallel()
		project := newCarefulProject(t)
		session := newSession(t, project.carefulConfig(t, newScriptedClient()))
		project.proveTwo(t, session)
		submit(t, session, map[string]any{"id": "R1", "test": map[string]any{"command": project.command("TestOld"), "name": "TestOld"}, "changeNote": "the old test covers it too"})
		refused(t, session, "never saw it run")
	})
	t.Run("the same files fail and pass", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\n")
		project.runTest(t, session, "TestTwo")
		now, err := session.careful.snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		session.careful.mu.Lock()
		text := session.careful.take(*session.careful.risks[0].Test, testPassed, "passed", now)
		session.careful.mu.Unlock()
		if !strings.Contains(text, "not stable") {
			t.Fatalf("take said %q", text)
		}
		refused(t, session, "not stable")
	})
}

// TestAProofBelongsToTheTestItWasMadeWith changes tests after their proof.
func TestAProofBelongsToTheTestItWasMadeWith(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*carefulProject, *Session) {
		project := newCarefulProject(t)
		session := newSession(t, project.carefulConfig(t, newScriptedClient()))
		project.proveTwo(t, session)
		return project, session
	}
	settled := func(t *testing.T, session *Session) {
		t.Helper()
		if open, err := session.careful.check(t.Context()); err != nil || len(open) != 0 {
			t.Fatalf("open = %v, %v; want the proof to hold", open, err)
		}
	}

	t.Run("its file changed", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\nTestMore 2\n")
		text := project.runTest(t, session, "TestTwo")
		for _, want := range []string{"calc_test.py", "Break", "restore", "Nothing else"} {
			if !strings.Contains(text, want) {
				t.Fatalf("run said %q, want it to mention %q", text, want)
			}
		}
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "calc_test.py", "since its proof")

		// The way out is short: fail once, restore, pass once.
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc.txt", "2\n")
		project.runTest(t, session, "TestTwo")
		settled(t, session)
	})
	t.Run("its file is back as it was", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc_test.py", "TestTwo 2\nTestMore 2\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc_test.py", "TestTwo 2\n")
		project.runTest(t, session, "TestTwo")
		settled(t, session)
	})
	t.Run("a second definition appeared", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "other_test.py", "TestTwo anything\n")
		project.runTest(t, session, "TestTwo")
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "other_test.py")
	})
	t.Run("a document names the test", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "docs/testing.md", "TestTwo covers calc.\n")
		write(t, session, "report.json", `{"TestTwo": "ok"}`)
		project.runTest(t, session, "TestTwo")
		settled(t, session)
	})
	t.Run("its file moved", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		// The runner reads calc_test.py, so a Go file stands beside it here.
		const source = "package calc\n\nfunc TestTwo(t *testing.T) {}\n"
		write(t, session, "two_test.go", source)
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc.txt", "2\n")
		project.runTest(t, session, "TestTwo")
		settled(t, session)
		must(t, session, ToolDelete, map[string]any{"path": "two_test.go"})
		write(t, session, "two_windows_test.go", source)
		project.runTest(t, session, "TestTwo")
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "two_test.go, two_windows_test.go")
	})
	t.Run("a file it embeds changed", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "want/deep/a.txt", "1\n")
		write(t, session, "want/b.txt", "1\n")
		write(t, session, "two_test.go", "package calc\n\n//go:embed all:want/deep \"want/b*\"\nvar want embed.FS\n\nfunc TestTwo(t *testing.T) {}\n")
		prove := func() {
			t.Helper()
			write(t, session, "calc.txt", "3\n")
			project.runTest(t, session, "TestTwo")
			write(t, session, "calc.txt", "2\n")
			project.runTest(t, session, "TestTwo")
			settled(t, session)
		}
		prove()
		for _, file := range []string{"want/deep/a.txt", "want/b.txt"} {
			write(t, session, file, "2\n")
			project.runTest(t, session, "TestTwo")
			wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "two_test.go")
			prove()
		}
		// Between the failure and the pass it counts as a change of the test too.
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc.txt", "2\n")
		write(t, session, "want/b.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "unchanged test files")
	})
	t.Run("another test file changed", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "testdata/input.txt", "x\n")
		project.runTest(t, session, "TestTwo")
		settled(t, session)
	})
	t.Run("a later failure was fixed in the test", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "calc_test.py", "TestTwo 3\n")
		if text := project.runTest(t, session, "TestTwo"); !strings.Contains(text, "calc_test.py") {
			t.Fatalf("run said %q", text)
		}
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1")
	})
	t.Run("a later failure was fixed together with a helper", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		write(t, session, "calc.txt", "3\n")
		project.runTest(t, session, "TestTwo")
		write(t, session, "testdata/input.txt", "x\n")
		write(t, session, "calc.txt", "2\n")
		project.runTest(t, session, "TestTwo")
		wantRefusal(t, session, ToolPublishPR, publishArgs, "R1", "unchanged test files")
	})
	t.Run("no file names the test", func(t *testing.T) {
		t.Parallel()
		project, session := start(t)
		test := riskTest{Command: project.command("generated"), Name: "adds 1 and 2"}
		see := func(status testStatus) string {
			t.Helper()
			now, err := session.careful.snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			session.careful.mu.Lock()
			defer session.careful.mu.Unlock()
			return session.careful.take(test, status, "", now)
		}
		write(t, session, "calc.txt", "3\n")
		see(testFailed)
		write(t, session, "calc.txt", "2\n")
		if text := see(testPassed); !strings.Contains(text, "recorded") {
			t.Fatalf("take said %q", text)
		}
		write(t, session, "notes.txt", "x\n")
		if text := see(testPassed); text != "passed on the current content." {
			t.Fatalf("take said %q after a change of no test file", text)
		}
		write(t, session, "testdata/input.txt", "x\n")
		if text := see(testPassed); !strings.Contains(text, "testdata/input.txt") {
			t.Fatalf("take said %q, want any test file to void the proof", text)
		}
	})
}
