package agent

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// TestNoProgramWritesBeforeTheRiskList runs a program nobody knows to change
// files in the real sandbox, before and after the list.
func TestNoProgramWritesBeforeTheRiskList(t *testing.T) {
	t.Parallel()
	project := newCarefulProject(t)
	cfg := project.carefulConfig(t, newScriptedClient())
	runner, err := sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
		Role: sandbox.RoleWorker, WorktreeRoot: project.root, ScopePaths: []string{"**"}, SpillDir: project.spill,
		AllowedPresets: []string{project.exe + " *"}, DefaultTimeout: 20 * time.Second,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	cfg.Sandbox = runner
	session := newSession(t, cfg)
	t.Cleanup(func() { _ = session.Close() })
	create := map[string]any{"args": project.command("-create")}

	wantRefusal(t, session, ToolRunPreset, create, "not permitted", "submitRiskList")
	if project.exists("new.txt") {
		t.Fatal("a program changed the worktree before the risk list")
	}
	submit(t, session, project.testRisk("R1", "TestTwo"))
	must(t, session, ToolRunPreset, create)
	if !project.exists("new.txt") {
		t.Fatal("the risk list did not open the worktree")
	}
}
