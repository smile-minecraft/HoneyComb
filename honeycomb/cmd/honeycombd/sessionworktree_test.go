package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// requireGitForTest names what these tests need: a real git, because a working
// copy is a thing git makes.
func requireGitForTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("these tests drive a real git: %v", err)
	}
}

// gitIn runs git in a folder for a test, without the GIT_* variables of the
// machine and without the hooks of a repository.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	requireGitForTest(t)
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	argv := append([]string{"-c", "core.hooksPath=" + filepath.Join(os.TempDir(), "honeycombd-test-no-hooks")}, args...)
	cmd := exec.Command("git", argv...)
	cmd.Dir = dir
	cmd.Env = env
	var out, complaint bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaint
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, complaint.String())
	}
	return strings.TrimSpace(out.String())
}

// commitIn commits everything a test wrote in a repository, with a fixed author.
func commitIn(t *testing.T, dir, message string) {
	t.Helper()
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "-c", "user.name=HoneyComb", "-c", "user.email=honeycomb@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
}

// gardenRepo makes the project folder of a test into a git repository with one
// commit, so its sessions can be given working copies.
func gardenRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "symbolic-ref", "HEAD", "refs/heads/main")
	// Windows writes CRLF into a working folder by default, which would make a
	// test read a letter no commit holds.
	gitIn(t, root, "config", "core.autocrlf", "false")
	if len(files) == 0 {
		files = map[string]string{"roses.txt": "red\n"}
	}
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitIn(t, root, "first")
	return root
}

// startCopiedDaemon starts a daemon over a data directory a test names, so the
// test can quit the daemon and open it again.
func startCopiedDaemon(t *testing.T, dir string, mutate func(*Config)) *testDaemon {
	t.Helper()
	cfg := Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = daemon.Close(context.Background()) })
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })
	return &testDaemon{daemon: daemon, socket: daemon.SocketPath(), dir: dir, client: local}
}

// startGardenDaemon starts a daemon whose project is a git repository.
func startGardenDaemon(t *testing.T, files map[string]string) *agentDaemon {
	t.Helper()
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
	declareTestAgent(t, d.daemon)
	d.root = gardenRepo(t, files)
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	return d
}

// reopen quits the daemon of a test and opens another one over the same data
// directory, the way a user who quits the app and opens it again does.
func reopen(t *testing.T, d *agentDaemon) *agentDaemon {
	t.Helper()
	if err := d.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	again := &agentDaemon{t: t, testDaemon: startCopiedDaemon(t, d.dir, useTestAgent(t))}
	declareTestAgent(t, again.daemon)
	again.root, again.project = d.root, d.project
	return again
}

// createCopy opens a session that owns a working copy.
func createCopy(t *testing.T, d *agentDaemon, title string, params map[string]any) client.Session {
	t.Helper()
	payload := map[string]any{"projectId": d.project.ID, "title": title, "worktree": true}
	for name, value := range params {
		payload[name] = value
	}
	var session client.Session
	d.call(client.MethodSessionCreate, payload, &session)
	if session.Worktree == nil {
		t.Fatalf("session %q was opened without a working copy", title)
	}
	return session
}

// waitForFile waits for a file a command of this test writes.
func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if raw, err := os.ReadFile(path); err == nil {
			return string(raw)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitForLine waits for the line a command of this test writes to a file. A
// shell makes the file before it writes to it, so a file that is there may
// still be empty.
func waitForLine(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		text := waitForFile(t, path)
		if strings.HasSuffix(text, "\n") {
			return strings.TrimSpace(text)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never held a whole line, only %q", path, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// sameFolder compares two folders the way the platform does.
func sameFolder(a, b string) bool {
	left, right := filepath.Clean(a), filepath.Clean(b)
	if goruntime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

// TestTwoConversationsOfWorkInTwoCopies proves the point of the feature: two
// sessions of one project edit the same file and never meet, and the project
// folder itself stays as it was.
func TestTwoConversationsOfWorkInTwoCopies(t *testing.T) {
	d := startGardenDaemon(t, nil)
	head := gitIn(t, d.root, "rev-parse", "HEAD")
	first := createCopy(t, d, "Roses", nil)
	second := createCopy(t, d, "Tulips", nil)

	for _, session := range []client.Session{first, second} {
		want := filepath.Join(d.dir, worktreesDirName, sessionsWorktreeDirName, session.ID)
		if !sameFolder(session.Worktree.Root, want) {
			t.Errorf("root of %s = %q, want %q", session.ID, session.Worktree.Root, want)
		}
		if !strings.HasPrefix(session.Worktree.Branch, "honeycomb/") {
			t.Errorf("branch of %s = %q", session.ID, session.Worktree.Branch)
		}
		if session.Worktree.BaseCommit != head {
			t.Errorf("base commit of %s = %q, want %q", session.ID, session.Worktree.BaseCommit, head)
		}
	}
	if sameFolder(first.Worktree.Path, second.Worktree.Path) {
		t.Fatalf("two sessions share the folder %q", first.Worktree.Path)
	}

	d.call(client.MethodSessionSend, map[string]string{"sessionId": first.ID, "text": "write roses.txt white"}, nil)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": second.ID, "text": "write roses.txt yellow"}, nil)
	d.rest(first.ID)
	d.rest(second.ID)

	for _, want := range []struct {
		path string
		text string
	}{
		{filepath.Join(first.Worktree.Path, "roses.txt"), "white\n"},
		{filepath.Join(second.Worktree.Path, "roses.txt"), "yellow\n"},
	} {
		if raw, err := os.ReadFile(want.path); err != nil || string(raw) != want.text {
			t.Errorf("%s = %q, %v, want %q", want.path, raw, err, want.text)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(d.root, "roses.txt")); err != nil || string(raw) != "red\n" {
		t.Errorf("the project folder = %q, %v, want its own content", raw, err)
	}
	if got := gitIn(t, d.root, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
	if got := gitIn(t, d.root, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("the project branch = %q", got)
	}
}

// TestACopyIsTheSameFolderAfterARestart proves a session resumes in the copy it
// was opened with, not in the project folder.
func TestACopyIsTheSameFolderAfterARestart(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	copyPath := session.Worktree.Path

	again := reopen(t, d)
	var sessions []client.Session
	again.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 1 || sessions[0].Worktree == nil || !sameFolder(sessions[0].Worktree.Path, copyPath) {
		t.Fatalf("sessions after the restart = %+v", sessions)
	}
	again.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, &client.SessionMessage{})
	again.rest(session.ID)

	if raw, err := os.ReadFile(filepath.Join(copyPath, "roses.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the copy after the restart = %q, %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(d.root, "roses.txt")); err != nil || string(raw) != "red\n" {
		t.Errorf("the project folder after the restart = %q, %v", raw, err)
	}
	if got := gitIn(t, d.root, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
}

// TestACopyOfAProjectInASubdirectory proves the agent of a copy works in the
// matching subdirectory, not in the root of the copy.
func TestACopyOfAProjectInASubdirectory(t *testing.T) {
	root := gardenRepo(t, map[string]string{"roses.txt": "red\n", "sub/deep/garden.txt": "green\n"})
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
	declareTestAgent(t, d.daemon)
	d.root = filepath.Join(root, "sub", "deep")
	d.call(client.MethodProjectRegister, map[string]string{"name": "deep", "rootPath": d.root}, &d.project)

	session := createCopy(t, d, "Roses", nil)
	wantRoot := filepath.Join(d.dir, worktreesDirName, sessionsWorktreeDirName, session.ID)
	if !sameFolder(session.Worktree.Root, wantRoot) {
		t.Errorf("root = %q, want the root of the copy %q", session.Worktree.Root, wantRoot)
	}
	wantPath := filepath.Join(wantRoot, "sub", "deep")
	if !sameFolder(session.Worktree.Path, wantPath) {
		t.Errorf("path = %q, want the project folder inside the copy %q", session.Worktree.Path, wantPath)
	}

	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write garden.txt white"}, nil)
	d.rest(session.ID)
	if raw, err := os.ReadFile(filepath.Join(wantPath, "garden.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the copy = %q, %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(d.root, "garden.txt")); err != nil || string(raw) != "green\n" {
		t.Errorf("the project folder = %q, %v", raw, err)
	}
}

// TestATitleGitCannotReadStillGetsABranch proves a Chinese title gives a branch
// name git and two file systems accept.
func TestATitleGitCannotReadStillGetsABranch(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "修正玫瑰的顏色", nil)
	branch := session.Worktree.Branch
	if !strings.HasPrefix(branch, "honeycomb/") {
		t.Fatalf("branch = %q", branch)
	}
	if got := gitIn(t, d.root, "check-ref-format", "--branch", branch); got != branch {
		t.Errorf("git reads the branch as %q", got)
	}
	if got := gitIn(t, d.root, "branch", "--list", branch); !strings.Contains(got, branch) {
		t.Errorf("the branch of the copy is not in the repository: %q", got)
	}
}

// TestACopyIsRefusedWithAClearSentence covers every reason a project cannot give
// a session a working copy, and checks that no session is left behind.
func TestACopyIsRefusedWithAClearSentence(t *testing.T) {
	t.Run("no git", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		d.daemon.worktreeGit.Binary = filepath.Join(t.TempDir(), "no-such-git")
		assertCopyRefused(t, d, "git is not installed")
	})

	t.Run("not a repository", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		plain := filepath.Join(t.TempDir(), "plain")
		if err := os.MkdirAll(plain, 0o755); err != nil {
			t.Fatal(err)
		}
		var project client.Project
		d.call(client.MethodProjectRegister, map[string]string{"name": "plain", "rootPath": plain}, &project)
		err := d.try(client.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "Roses", "worktree": true}, nil)
		if err == nil || !strings.Contains(err.Error(), "is not a git repository") {
			t.Fatalf("session.create error = %v, want a sentence about the folder", err)
		}
		assertNoSessions(t, d)
	})

	t.Run("bare repository", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		bare := filepath.Join(t.TempDir(), "bare.git")
		gitIn(t, t.TempDir(), "init", "-q", "--bare", bare)
		var project client.Project
		d.call(client.MethodProjectRegister, map[string]string{"name": "bare", "rootPath": bare}, &project)
		err := d.try(client.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "Roses", "worktree": true}, nil)
		if err == nil || !strings.Contains(err.Error(), "bare repository") {
			t.Fatalf("session.create error = %v, want a sentence about a bare repository", err)
		}
		assertNoSessions(t, d)
	})

	t.Run("no commit yet", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		fresh := filepath.Join(t.TempDir(), "fresh")
		if err := os.MkdirAll(fresh, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, fresh, "init", "-q")
		var project client.Project
		d.call(client.MethodProjectRegister, map[string]string{"name": "fresh", "rootPath": fresh}, &project)
		err := d.try(client.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "Roses", "worktree": true}, nil)
		if err == nil || !strings.Contains(err.Error(), "no commits yet") {
			t.Fatalf("session.create error = %v, want a sentence about an empty history", err)
		}
		assertNoSessions(t, d)
	})
}

// assertCopyRefused checks that a session with a copy was refused with a
// sentence and that nothing was left behind.
func assertCopyRefused(t *testing.T, d *agentDaemon, sentence string) {
	t.Helper()
	err := d.try(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "worktree": true}, nil)
	if err == nil || !strings.Contains(err.Error(), sentence) {
		t.Fatalf("session.create error = %v, want a sentence with %q", err, sentence)
	}
	assertNoSessions(t, d)
}

// assertNoSessions checks that a daemon holds no session and no copy.
func assertNoSessions(t *testing.T, d *agentDaemon) {
	t.Helper()
	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 0 {
		t.Errorf("a refused session was kept: %+v", sessions)
	}
	entries, err := os.ReadDir(filepath.Join(d.dir, worktreesDirName, sessionsWorktreeDirName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read the folder of the copies: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("a refused session left a folder: %v", entries)
	}
	if branches := gitIn(t, d.root, "branch", "--list", "honeycomb/*"); branches != "" {
		t.Errorf("a refused session left a branch: %q", branches)
	}
}

// TestAFailedCopyTakesTheSessionBack proves a copy that cannot be made leaves no
// session, no folder and no branch.
func TestAFailedCopyTakesTheSessionBack(t *testing.T) {
	d := startGardenDaemon(t, nil)
	err := d.try(client.MethodSessionCreate, map[string]any{
		"projectId": d.project.ID, "title": "Roses", "worktree": true, "baseRef": "no-such-branch",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("session.create error = %v, want a sentence about the base", err)
	}
	assertNoSessions(t, d)
}

// TestDeletingASessionAndItsCopy covers what happens to a copy that holds
// nothing, and to one a user confirms away.
func TestDeletingASessionAndItsCopy(t *testing.T) {
	d := startGardenDaemon(t, nil)

	clean := createCopy(t, d, "Clean", nil)
	var result client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: clean.ID}, &result)
	if !result.OK || result.Worktree == nil || result.Worktree.Action != client.SessionWorktreeRemoved {
		t.Fatalf("session.delete of a clean copy = %+v", result)
	}
	if _, err := os.Lstat(clean.Worktree.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy of a clean session is still there: %v", err)
	}
	if branches := gitIn(t, d.root, "branch", "--list", clean.Worktree.Branch); branches != "" {
		t.Errorf("the branch of a clean session is still there: %q", branches)
	}

	dirty := createCopy(t, d, "Dirty", nil)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": dirty.ID, "text": "write roses.txt white"}, nil)
	d.rest(dirty.ID)

	var asked client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: dirty.ID}, &asked)
	if asked.OK || asked.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("session.delete of a copy that holds work = %+v", asked)
	}
	if asked.Worktree == nil || asked.Worktree.Action != client.SessionWorktreeKept || asked.Worktree.Reason == "" {
		t.Fatalf("the copy of a kept session = %+v", asked.Worktree)
	}
	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 1 || sessions[0].ID != dirty.ID {
		t.Fatalf("sessions after an unanswered delete = %+v", sessions)
	}
	if raw, err := os.ReadFile(filepath.Join(dirty.Worktree.Path, "roses.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the copy was touched: %q, %v", raw, err)
	}

	var discarded client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: dirty.ID, Worktree: client.SessionWorktreeDiscard}, &discarded)
	if !discarded.OK || discarded.Worktree == nil || discarded.Worktree.Action != client.SessionWorktreeRemoved {
		t.Fatalf("session.delete with a confirmed copy = %+v", discarded)
	}
	if _, err := os.Lstat(dirty.Worktree.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the confirmed copy is still there: %v", err)
	}
	if branches := gitIn(t, d.root, "branch", "--list", dirty.Worktree.Branch); branches != "" {
		t.Errorf("the branch of a confirmed copy is still there: %q", branches)
	}

	kept := createCopy(t, d, "Kept", nil)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": kept.ID, "text": "write roses.txt white"}, nil)
	d.rest(kept.ID)
	var keptResult client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: kept.ID, Worktree: client.SessionWorktreeKeep}, &keptResult)
	if !keptResult.OK || keptResult.Worktree == nil || keptResult.Worktree.Action != client.SessionWorktreeKept {
		t.Fatalf("session.delete that keeps a copy = %+v", keptResult)
	}
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 0 {
		t.Errorf("sessions after deleting them all = %+v", sessions)
	}
	if raw, err := os.ReadFile(filepath.Join(kept.Worktree.Path, "roses.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the kept copy = %q, %v", raw, err)
	}
}

// TestDeletingASessionKeepsCommitsNoRemoteHolds proves a commit of a copy keeps
// it until a remote branch holds the work.
func TestDeletingASessionKeepsCommitsNoRemoteHolds(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	if err := os.WriteFile(filepath.Join(session.Worktree.Path, "roses.txt"), []byte("white\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitIn(t, session.Worktree.Path, "white roses")

	var asked client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &asked)
	if asked.OK || asked.Worktree == nil || asked.Worktree.Action != client.SessionWorktreeKept ||
		!strings.Contains(asked.Worktree.Reason, "no remote branch holds") {
		t.Fatalf("session.delete of an unpushed commit = %+v", asked)
	}

	remote := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, t.TempDir(), "init", "-q", "--bare", remote)
	gitIn(t, session.Worktree.Path, "remote", "add", "origin", remote)
	gitIn(t, session.Worktree.Path, "push", "-q", "origin", session.Worktree.Branch)
	gitIn(t, session.Worktree.Path, "fetch", "-q", "origin")

	var report client.SessionWorktreeReport
	d.call(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{SessionID: session.ID}, &report)
	if report.Session == nil || !report.Session.Removable || report.Session.NeedsConfirmation {
		t.Fatalf("the report of a pushed copy = %+v", report.Session)
	}

	var removed client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &removed)
	if !removed.OK || removed.Worktree == nil || removed.Worktree.Action != client.SessionWorktreeRemoved {
		t.Fatalf("session.delete of a pushed copy = %+v", removed)
	}
}

// TestASessionWhoseCopyIsGone proves a session never falls back to the project
// folder when its copy disappeared, and that deleting it still works.
func TestASessionWhoseCopyIsGone(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	if err := os.RemoveAll(session.Worktree.Root); err != nil {
		t.Fatal(err)
	}

	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, nil)
	state := d.rest(session.ID)
	if state.Status != agentsession.StatusFailed || !strings.Contains(state.Error, "working copy of this session is gone") {
		t.Fatalf("the turn of a session without its copy = %+v", state)
	}
	if raw, readErr := os.ReadFile(filepath.Join(d.root, "roses.txt")); readErr != nil || string(raw) != "red\n" {
		t.Errorf("the agent worked in the project folder: %q, %v", raw, readErr)
	}

	var result client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &result)
	if !result.OK || result.Worktree == nil || result.Worktree.Action != client.SessionWorktreeGone {
		t.Fatalf("session.delete of a session whose copy is gone = %+v", result)
	}
	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 0 {
		t.Errorf("the session was kept = %+v", sessions)
	}
}

// TestACopyThatLeadsSomewhereElseIsNeverDeleted proves the daemon deletes only
// the folder it gave a session: a link, or a record that names another folder,
// is never followed and never removed.
func TestACopyThatLeadsSomewhereElseIsNeverDeleted(t *testing.T) {
	t.Run("link", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		session := createCopy(t, d, "Roses", nil)
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.MkdirAll(elsewhere, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(elsewhere, "notes.txt"), []byte("keep me"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(session.Worktree.Root); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, session.Worktree.Root); err != nil {
			t.Skipf("this machine cannot make a link: %v", err)
		}
		defer func() { _ = os.Remove(session.Worktree.Root) }()

		err := d.try(client.MethodSessionDelete, client.SessionDeleteRequest{
			SessionID: session.ID, Worktree: client.SessionWorktreeDiscard,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("session.delete through a link error = %v", err)
		}
		if raw, readErr := os.ReadFile(filepath.Join(elsewhere, "notes.txt")); readErr != nil || string(raw) != "keep me" {
			t.Errorf("the folder behind the link = %q, %v", raw, readErr)
		}
		var sessions []client.Session
		d.call(client.MethodSessionList, nil, &sessions)
		if len(sessions) != 1 {
			t.Errorf("the session of a refused delete = %+v", sessions)
		}
	})

	t.Run("record that names another folder", func(t *testing.T) {
		d := startGardenDaemon(t, nil)
		session := createCopy(t, d, "Roses", nil)
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.MkdirAll(elsewhere, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(elsewhere, "notes.txt"), []byte("keep me"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := d.daemon.sessions.update(session.ID, func(record *sessionRecord) {
			record.Session.Worktree = &client.SessionWorktree{Path: elsewhere, Root: elsewhere, Branch: "main"}
		}); err != nil {
			t.Fatal(err)
		}

		err := d.try(client.MethodSessionDelete, client.SessionDeleteRequest{
			SessionID: session.ID, Worktree: client.SessionWorktreeDiscard,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "not the folder this daemon gives a session") {
			t.Fatalf("session.delete of a copy recorded elsewhere error = %v", err)
		}
		if raw, readErr := os.ReadFile(filepath.Join(elsewhere, "notes.txt")); readErr != nil || string(raw) != "keep me" {
			t.Errorf("the folder the record named = %q, %v", raw, readErr)
		}
	})
}

// TestTheWorkingCopyReportArrivesBeforeAnythingHappens proves the read that lets
// a shell ask first, and the sentences of the reasons.
func TestTheWorkingCopyReportArrivesBeforeAnythingHappens(t *testing.T) {
	d := startGardenDaemon(t, nil)
	var report client.SessionWorktreeReport
	d.call(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{ProjectID: d.project.ID}, &report)
	if report.Project == nil || !report.Project.CanCreate || report.Project.Root == "" || report.Project.Relative != "." {
		t.Fatalf("report of a repository = %+v", report.Project)
	}

	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	var project client.Project
	d.call(client.MethodProjectRegister, map[string]string{"name": "plain", "rootPath": plain}, &project)
	report = client.SessionWorktreeReport{}
	d.call(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{ProjectID: project.ID}, &report)
	if report.Project == nil || report.Project.CanCreate || !strings.Contains(report.Project.Reason, "is not a git repository") {
		t.Fatalf("report of a plain folder = %+v", report.Project)
	}

	session := createCopy(t, d, "Roses", nil)
	report = client.SessionWorktreeReport{}
	d.call(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{SessionID: session.ID}, &report)
	if report.Session == nil || !report.Session.Exists || !report.Session.Removable || report.Session.NeedsConfirmation {
		t.Fatalf("report of a fresh copy = %+v", report.Session)
	}
	if !sameFolder(report.Session.Path, session.Worktree.Path) || report.Session.Branch != session.Worktree.Branch {
		t.Errorf("report = %+v, session = %+v", report.Session, session.Worktree)
	}

	if err := os.WriteFile(filepath.Join(session.Worktree.Path, "roses.txt"), []byte("white\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report = client.SessionWorktreeReport{}
	d.call(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{SessionID: session.ID}, &report)
	if report.Session == nil || report.Session.Removable || !report.Session.NeedsConfirmation || !report.Session.Uncommitted {
		t.Fatalf("report of a changed copy = %+v", report.Session)
	}

	if err := d.try(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{}, nil); err == nil {
		t.Error("a report without a project or a session was answered")
	}
	if err := d.try(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{ProjectID: "ghost"}, nil); err == nil {
		t.Error("a report of an unknown project was answered")
	}
	if err := d.try(client.MethodSessionWorktreeCheck, client.SessionWorktreeCheck{SessionID: "ghost"}, nil); err == nil {
		t.Error("a report of an unknown session was answered")
	}
}

// TestASessionTerminalKnowsItsCopy proves where a terminal of a session opens,
// without starting a shell: the copy the session owns, or the project folder.
func TestASessionTerminalKnowsItsCopy(t *testing.T) {
	d := startGardenDaemon(t, nil)
	var plain client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Plain"}, &plain)
	dir, err := d.daemon.sessionTerminalDir(plain.ID)
	if err != nil || !sameFolder(dir, d.root) {
		t.Fatalf("terminal of a session without a copy = %q, %v, want %q", dir, err, d.root)
	}

	session := createCopy(t, d, "Roses", nil)
	dir, err = d.daemon.sessionTerminalDir(session.ID)
	if err != nil || !sameFolder(dir, session.Worktree.Path) {
		t.Fatalf("terminal of a session with a copy = %q, %v, want %q", dir, err, session.Worktree.Path)
	}
	if _, err := d.daemon.sessionTerminalDir("ghost"); err == nil {
		t.Error("a terminal opened for an unknown session")
	}
	if err := os.RemoveAll(session.Worktree.Root); err != nil {
		t.Fatal(err)
	}
	if _, err := d.daemon.sessionTerminalDir(session.ID); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("a terminal of a session whose copy is gone = %v", err)
	}
}

// TestTheTerminalOfASessionOpensInItsCopy proves a shell of a session starts in
// the working copy the session owns.
func TestTheTerminalOfASessionOpensInItsCopy(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	// The shell writes the folder it was opened in and then waits for a line of
	// its own, so nothing but the shell itself stands in the copy: closing the
	// terminal ends the one process that holds it, and the copy is free for the
	// cleanup of the test to remove, which Windows needs.
	command, args := "cmd.exe", []string{"/c", "cd > where.txt & pause"}
	if goruntime.GOOS != "windows" {
		command, args = "/bin/sh", []string{"-c", "pwd > where.txt; read line"}
	}
	var term client.PTYSession
	d.call(client.MethodPTYStart, client.PTYStart{SessionID: session.ID, Command: command, Args: args, Cols: 100, Rows: 30}, &term)
	t.Cleanup(func() {
		_ = d.try(client.MethodPTYClose, map[string]string{"id": term.ID}, nil)
	})
	where := waitForLine(t, filepath.Join(session.Worktree.Path, "where.txt"))
	// The shell writes the folder the way the machine spells it, so on macOS a
	// folder under /var comes back as /private/var: SamePath tells the two
	// apart from two different folders.
	if !sessionworktree.SamePath(where, session.Worktree.Path) {
		t.Errorf("the terminal opened in %q, want %q", where, session.Worktree.Path)
	}
	// The daemon remembers which session a running terminal belongs to, so
	// deleting the session closes it before the copy it stands in goes away.
	if owner := d.daemon.terminalOwner(term.ID); owner != session.ID {
		t.Errorf("the terminal belongs to %q, want %q", owner, session.ID)
	}
	// Closing the terminal drops its ownership record.
	d.call(client.MethodPTYClose, map[string]string{"id": term.ID}, nil)
	if owner := d.daemon.terminalOwner(term.ID); owner != "" {
		t.Errorf("after pty.close the terminal still belongs to %q, want empty", owner)
	}
}

// TestASessionTerminalRefusesWhatItCannotOpen proves pty.start answers a
// sessionId it cannot open before any shell is started.
func TestASessionTerminalRefusesWhatItCannotOpen(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	if err := d.try(client.MethodPTYStart, client.PTYStart{SessionID: session.ID, Dir: t.TempDir()}, nil); err == nil {
		t.Error("pty.start took both a session and a folder")
	}
	if err := d.try(client.MethodPTYStart, client.PTYStart{SessionID: "ghost"}, nil); err == nil {
		t.Error("pty.start of an unknown session was answered")
	}
	if err := os.RemoveAll(session.Worktree.Root); err != nil {
		t.Fatal(err)
	}
	err := d.try(client.MethodPTYStart, client.PTYStart{SessionID: session.ID}, nil)
	if err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("pty.start of a session whose copy is gone = %v", err)
	}
}

// awaitPermission waits until the agent of a session asks for the answer of the
// user, the way a turn that has to be answered does.
func awaitPermission(t *testing.T, d *agentDaemon, id string) agentsession.State {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": id}, &state)
		if state.Status == agentsession.StatusAwaitingPermission {
			return state
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent never asked for an answer: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestADeleteThatAsksForConfirmationLeavesTheSessionAnswering proves a question
// about a copy costs a session nothing: the session that was asked about still
// answers, and the agent of it still works.
func TestADeleteThatAsksForConfirmationLeavesTheSessionAnswering(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, nil)
	d.rest(session.ID)

	var asked client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &asked)
	if asked.OK || asked.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("session.delete of a copy that holds work = %+v", asked)
	}

	// The session is not lost: its state answers and the next message is
	// answered by the agent, in the very copy that was kept.
	if state := d.rest(session.ID); state.Status != agentsession.StatusIdle {
		t.Fatalf("the state of a session that was only asked about = %+v", state)
	}
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt yellow"}, nil)
	if rested := d.rest(session.ID); rested.Status != agentsession.StatusIdle {
		t.Fatalf("the turn of a session that was only asked about = %+v", rested)
	}
	if raw, err := os.ReadFile(filepath.Join(session.Worktree.Path, "roses.txt")); err != nil || string(raw) != "yellow\n" {
		t.Errorf("the copy after a message = %q, %v", raw, err)
	}
}

// TestADeleteThatAsksForConfirmationDoesNotStopARunningTurn proves the look that
// asks the question only reads: a turn that waits for an answer of the user is
// still waiting afterwards, and it ends when the user answers.
func TestADeleteThatAsksForConfirmationDoesNotStopARunningTurn(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, nil)
	d.rest(session.ID)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "ask"}, nil)
	held := awaitPermission(t, d, session.ID)

	var asked client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &asked)
	if asked.OK || asked.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("session.delete of a copy that holds work = %+v", asked)
	}

	var state agentsession.State
	d.call(client.MethodSessionState, map[string]string{"sessionId": session.ID}, &state)
	if state.Status != agentsession.StatusAwaitingPermission || len(state.Permissions) == 0 {
		t.Fatalf("the turn of a session that was only asked about = %+v", state)
	}
	if state.Permissions[0].ID != held.Permissions[0].ID {
		t.Errorf("the question of the turn = %q, want %q", state.Permissions[0].ID, held.Permissions[0].ID)
	}
	// The turn is still there to answer.
	d.call(client.MethodSessionPermissionRespond, map[string]string{
		"sessionId": session.ID, "permissionId": state.Permissions[0].ID, "choiceId": "once",
	}, nil)
	if rested := d.rest(session.ID); rested.Status != agentsession.StatusIdle {
		t.Fatalf("the answered turn = %+v", rested)
	}
}

// TestTheWorktreesFolderItselfIsNeverAWayOut proves the folder the copies live
// in is looked at too: a link in its place is not a way out of the data
// directory, and a copy reached through one is never deleted.
func TestTheWorktreesFolderItselfIsNeverAWayOut(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(d.dir, worktreesDirName)
	real := filepath.Join(d.dir, worktreesDirName+"-real")
	if err := os.Rename(root, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, root); err != nil {
		t.Skipf("this machine cannot make a link: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(root)
		_ = os.Rename(real, root)
	})

	err := d.try(client.MethodSessionDelete, client.SessionDeleteRequest{
		SessionID: session.ID, Worktree: client.SessionWorktreeDiscard,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("session.delete through a link over the worktrees error = %v", err)
	}
	// The copy is where it was, and the session is still listed.
	if raw, readErr := os.ReadFile(filepath.Join(real, sessionsWorktreeDirName, session.ID, "roses.txt")); readErr != nil || string(raw) != "red\n" {
		t.Errorf("the copy = %q, %v", raw, readErr)
	}
	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 1 {
		t.Errorf("the session of a refused delete = %+v", sessions)
	}
}

// TestATerminalOfASessionIsClosedBeforeItsCopyGoes proves the daemon remembers
// which session a terminal of pty.start belongs to: only the terminals of the
// session that goes away are closed, and the folder a shell stands in is free
// again before the copy is removed.
func TestATerminalOfASessionIsClosedBeforeItsCopyGoes(t *testing.T) {
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	other := createCopy(t, d, "Tulips", nil)
	// The terminals of a test stand in for the shells of pty.start, which this
	// machine cannot open: what is proved is which of them a deletion closes.
	d.daemon.rememberTerminal("pty-one", session.ID)
	d.daemon.rememberTerminal("pty-two", other.ID)

	if err := d.daemon.closeSessionTerminals(testContext(t), session.ID); err != nil {
		t.Fatalf("closeSessionTerminals() error = %v", err)
	}
	if owner := d.daemon.terminalOwner("pty-one"); owner != "" {
		t.Errorf("the terminal of the session that went away belongs to %q", owner)
	}
	if owner := d.daemon.terminalOwner("pty-two"); owner != other.ID {
		t.Errorf("the terminal of another session belongs to %q, want %q", owner, other.ID)
	}
}

// TestARemovalThatStartedIsFinishedAndWakesNoAgent holds git in the middle
// of a removal, while it drops the branch of the copy: the caller hangs up, a message arrives, and still the copy and
// the session are gone and no agent was started for them.
func TestARemovalThatStartedIsFinishedAndWakesNoAgent(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the git that waits is a shell script")
	}
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	started, release := holdGit(t, d, "update-ref -d")

	params, err := json.Marshal(client.SessionDeleteRequest{SessionID: session.ID})
	if err != nil {
		t.Fatal(err)
	}
	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	done := make(chan error, 1)
	go func() {
		_, err := d.daemon.handleSessionDelete(ctx, params)
		done <- err
	}()
	waitForFile(t, started)
	hangUp()
	late := orchestrator.SessionMessage{SessionID: session.ID, Text: "write roses.txt late"}
	if _, err := d.daemon.agents.Deliver(context.Background(), late); !errors.Is(err, orchestrator.ErrSessionInactive) {
		t.Errorf("a message during the removal = %v, want it refused", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("a removal the caller hung up on = %v", err)
	}
	if _, err := os.Lstat(session.Worktree.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if _, ok := d.daemon.sessions.Find(session.ID); ok {
		t.Error("the session is still stored")
	}
}

// holdGit gives a daemon a git that waits before the command that has these
// words: it writes the first file it returns when it is asked, and goes on once
// the second one is there.
func holdGit(t *testing.T, d *agentDaemon, words string) (started, release string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	started, release = filepath.Join(dir, "started"), filepath.Join(dir, "release")
	script := "#!/bin/sh\ncase \"$*\" in *'" + words + "'*)\n\ttouch '" + started + "'\n\twhile [ ! -e '" + release +
		"' ]; do sleep 0.05; done;;\nesac\nexec '" + real + "' \"$@\"\n"
	slow := filepath.Join(dir, "git")
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d.daemon.worktreeGit.Binary = slow
	return started, release
}

// TestNobodyFindsASessionBeforeItsCopyStands proves a session with a copy never
// works in the project folder: while git still makes the copy, the session is
// not listed, takes no message and opens no terminal.
func TestNobodyFindsASessionBeforeItsCopyStands(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the git that waits is a shell script")
	}
	d := startGardenDaemon(t, nil)
	started, release := holdGit(t, d, "worktree add")
	params, err := json.Marshal(client.SessionCreate{ID: "roses", ProjectID: d.project.ID, Title: "Roses", Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.daemon.handleSessionCreate(context.Background(), params)
		done <- err
	}()
	waitForFile(t, started)

	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 0 {
		t.Errorf("a session without its copy is listed: %+v", sessions)
	}
	if err := d.try(client.MethodSessionSend, map[string]string{"sessionId": "roses", "text": "write roses.txt early"}, nil); err == nil {
		t.Error("a session without its copy took a message")
	}
	if err := d.try(client.MethodPTYStart, client.PTYStart{SessionID: "roses"}, nil); err == nil {
		t.Error("a session without its copy opened a terminal")
	}
	for _, copied := range []bool{true, false} {
		again := map[string]any{"id": "roses", "projectId": d.project.ID, "title": "Roses", "worktree": copied}
		if err := d.try(client.MethodSessionCreate, again, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("a second session of that id (copy %v) = %v", copied, err)
		}
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("session.create = %v", err)
	}

	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 1 || sessions[0].Worktree == nil {
		t.Fatalf("the finished session = %+v, want one with its copy", sessions)
	}
	d.call(client.MethodSessionSend, map[string]string{"sessionId": "roses", "text": "write roses.txt white"}, nil)
	d.rest("roses")
	if raw, err := os.ReadFile(filepath.Join(sessions[0].Worktree.Path, "roses.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the copy = %q, %v", raw, err)
	}
	if got := gitIn(t, d.root, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
}

// TestACopyIsTakenBackWhenItsSessionCannotBeStored proves a copy never stays
// behind without a session, and that the id is free again afterwards.
func TestACopyIsTakenBackWhenItsSessionCannotBeStored(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the git that waits is a shell script")
	}
	d := startGardenDaemon(t, nil)
	started, release := holdGit(t, d, "worktree add")
	in := client.SessionCreate{ID: "roses", ProjectID: d.project.ID, Title: "Roses", Worktree: true}
	done := make(chan error, 1)
	go func() {
		opening, err := d.daemon.prepareSessionInCopy(context.Background(), in)
		if err == nil {
			_, _, err = d.daemon.addSession(context.Background(), opening, nil)
		}
		done <- err
	}()
	waitForFile(t, started)
	store := d.daemon.sessions
	store.mu.Lock()
	path := store.path
	store.path = filepath.Join(d.root, "roses.txt", "sessions.json")
	store.mu.Unlock()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("a session that could not be stored was opened")
	}
	store.mu.Lock()
	store.path = path
	store.mu.Unlock()
	assertNoSessions(t, d)
	createCopy(t, d, "Roses", map[string]any{"id": "roses"})
}

// TestASessionNeverWorksBehindALink proves neither an agent nor a terminal opens
// in the folder behind a link that took the place of a copy, of the project
// folder inside the copy, or of a folder on the way to it.
func TestASessionNeverWorksBehindALink(t *testing.T) {
	for name, swapped := range map[string]string{"copy": "", "folder on the way": "sub", "project folder": "sub/deep"} {
		t.Run(name, func(t *testing.T) {
			root := gardenRepo(t, map[string]string{"sub/deep/roses.txt": "red\n"})
			d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
			declareTestAgent(t, d.daemon)
			d.root = filepath.Join(root, "sub", "deep")
			d.call(client.MethodProjectRegister, map[string]string{"name": "deep", "rootPath": d.root}, &d.project)
			session := createCopy(t, d, "Roses", nil)

			// The link leads into the project of the user, so the folder behind
			// it is there and holds the same files.
			link := filepath.Join(session.Worktree.Root, filepath.FromSlash(swapped))
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, filepath.FromSlash(swapped)), link); err != nil {
				t.Skipf("this machine cannot make a link: %v", err)
			}
			t.Cleanup(func() { _ = os.Remove(link) })

			if err := d.try(client.MethodPTYStart, client.PTYStart{SessionID: session.ID}, nil); err == nil ||
				!strings.Contains(err.Error(), "not the folder it was made in") {
				t.Errorf("pty.start behind a link = %v", err)
			}
			d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, nil)
			if state := d.rest(session.ID); state.Status != agentsession.StatusFailed {
				t.Errorf("the turn behind a link = %+v", state)
			}
			if raw, err := os.ReadFile(filepath.Join(d.root, "roses.txt")); err != nil || string(raw) != "red\n" {
				t.Errorf("the project folder = %q, %v", raw, err)
			}
		})
	}
}

// TestWhatATerminalWroteWhileItEndedIsAskedAbout proves a copy that held nothing
// when a delete began is kept, and asked about, when a file appears in it while
// the terminal of the session ends.
func TestWhatATerminalWroteWhileItEndedIsAskedAbout(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the git and the terminal of this test are shell scripts")
	}
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	dir := t.TempDir()
	shell, late := filepath.Join(dir, "shell"), filepath.Join(session.Worktree.Path, "late.txt")
	d.call(client.MethodPTYStart, client.PTYStart{
		SessionID: session.ID, Command: "/bin/sh", Args: []string{"-c", "echo $$ > '" + shell + ".new' && mv '" + shell + ".new' '" + shell + "'; read line"},
		Cols: 80, Rows: 24,
	}, nil)
	waitForFile(t, shell)
	// This git writes the file on the first look after the shell has ended.
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nkill -0 \"$(cat '" + shell + "')\" 2>/dev/null || echo late > '" + late + "'\nexec '" + real + "' \"$@\"\n"
	watching := filepath.Join(dir, "git")
	if err := os.WriteFile(watching, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d.daemon.worktreeGit.Binary = watching

	var result client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: session.ID}, &result)
	if result.OK || result.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("session.delete = %+v, want a question", result)
	}
	if raw, err := os.ReadFile(late); err != nil || string(raw) != "late\n" {
		t.Errorf("the file of the terminal = %q, %v", raw, err)
	}
	if _, ok := d.daemon.sessions.Find(session.ID); !ok {
		t.Error("the session is gone")
	}
}

// TestAConversationOfAnAccountWorksInItsCopy proves the two go together: the
// agent runs in the copy of its session with the settings of its account, and
// the project folder stays as it was.
func TestAConversationOfAnAccountWorksInItsCopy(t *testing.T) {
	d := startGardenDaemon(t, nil)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := createCopy(t, d, "Roses", map[string]any{"agent": "tester", "account": account.ID})
	if session.Account != account.ID {
		t.Fatalf("account = %q, want %q", session.Account, account.ID)
	}
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID: session.ID, ProjectRoot: d.root, Agent: "tester", Account: account.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sameFolder(launch.WorkingDir, session.Worktree.Path) || launch.Env[testAccountConfigEnv] != d.accountFolder(account.ID) {
		t.Errorf("launch = %+v, want the copy and the settings of the account", launch)
	}
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, nil)
	d.rest(session.ID)
	if raw, err := os.ReadFile(filepath.Join(session.Worktree.Path, "roses.txt")); err != nil || string(raw) != "white\n" {
		t.Errorf("the copy = %q, %v", raw, err)
	}
	if got := gitIn(t, d.root, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
}

// TestASessionIsNotMadeForAnAccountRemovedWhileItsCopyWasMade proves a copy
// made for a conversation whose account left the list in the meantime is taken
// back: no session points at the removed account and no copy or branch stays.
func TestASessionIsNotMadeForAnAccountRemovedWhileItsCopyWasMade(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the git that waits is a shell script")
	}
	d := startGardenDaemon(t, nil)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	started, release := holdGit(t, d, "worktree add")

	params, err := json.Marshal(client.SessionCreate{
		ID: "roses", ProjectID: d.project.ID, Title: "Roses", Worktree: true,
		Agent: "tester", Account: account.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		session client.Session
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		answer, err := d.daemon.handleSessionCreate(context.Background(), params)
		if err != nil {
			done <- outcome{err: err}
			return
		}
		session, _ := answer.(client.Session)
		done <- outcome{session: session}
	}()
	waitForFile(t, started)

	removal, err := json.Marshal(map[string]any{"id": account.ID, "confirm": true, "deleteFolder": true})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := d.daemon.handleAccountRemove(context.Background(), removal)
	if err != nil {
		t.Fatalf("account.remove() error = %v", err)
	}
	if result := answer.(client.AccountRemoveResult); !result.Removed || !result.FolderRemoved {
		t.Fatalf("account.remove() = %+v, want the account and its folder gone", result)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var got outcome
	select {
	case got = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("session.create never finished")
	}
	var rpcErr *gateway.RPCError
	if !errors.As(got.err, &rpcErr) || rpcErr.Code != codeRefused || !strings.Contains(rpcErr.Message, "account") {
		t.Fatalf("session.create of an account removed while its copy was made error = %v, want refused", got.err)
	}
	if _, ok := d.daemon.sessions.Find("roses"); ok {
		t.Error("the session of the removed account was stored")
	}
	if _, err := os.Lstat(d.daemon.sessionWorktreeFolder("roses")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the working copy of the refused session is still there: %v", err)
	}
	if listed := gitIn(t, d.root, "worktree", "list", "--porcelain"); strings.Contains(listed, d.daemon.sessionWorktreeFolder("roses")) {
		t.Errorf("git still knows the refused working copy: %q", listed)
	}
}

// TestDeletingASessionWhoseCopyIsRemovedWhileATerminalEnds removes the copy of
// a session from outside while the terminal of that session is still being
// closed, and proves the conversation is deleted all the same.
func TestDeletingASessionWhoseCopyIsRemovedWhileATerminalEnds(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the shell of this test is a shell script")
	}
	d := startGardenDaemon(t, nil)
	session := createCopy(t, d, "Roses", nil)
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	ready := filepath.Join(dir, "ready")
	child := filepath.Join(dir, "child")
	script := filepath.Join(dir, "shell")
	childBody := "#!/bin/sh\ntrap '' HUP TERM\nwhile [ ! -e " + strconv.Quote(release) + " ]; do sleep 0.05; done\n"
	if err := os.WriteFile(child, []byte(childBody), 0o755); err != nil {
		t.Fatal(err)
	}
	scriptBody := "#!/bin/sh\n" + strconv.Quote(child) + " &\necho ready > " + strconv.Quote(ready) + "\nwait\n"
	if err := os.WriteFile(script, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	var term client.PTYSession
	d.call(client.MethodPTYStart, client.PTYStart{SessionID: session.ID, Command: "/bin/sh", Args: []string{script}, Cols: 80, Rows: 24}, &term)
	waitForFile(t, ready)

	params, err := json.Marshal(client.SessionDeleteRequest{SessionID: session.ID, Worktree: client.SessionWorktreeDiscard})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.daemon.handleSessionDelete(context.Background(), params)
		done <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, live := d.daemon.pty.Session(term.ID); !live {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the deletion never closed the terminal of the session")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Rename(session.Worktree.Root, filepath.Join(dir, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("session.delete of a copy removed while its terminal ended = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("session.delete never finished")
	}
	if _, ok := d.daemon.sessions.Find(session.ID); ok {
		t.Error("the session is still stored")
	}
}
