package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// gitRepo makes a temporary git worktree with one commit, then changes it:
// one modified file, one untracked file and one deleted file.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(rel, text string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("main.go", "package main\n\nfunc main() {}\n")
	write("docs/README.md", "# Studio\n\nHello.\n")
	write("gone.txt", "bye\n")
	write("node_modules/dep/index.js", "skip me\n")
	run("add", "main.go", "docs/README.md", "gone.txt")
	run("commit", "-q", "-m", "init")
	write("main.go", "package main\n\nfunc main() { println(\"hi\") }\n")
	write("new.go", "package main\n")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestScanReadsTheRealTreeWithGitStatus(t *testing.T) {
	root := gitRepo(t)
	tree, err := Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !tree.Git {
		t.Fatal("Scan did not detect the git worktree")
	}
	got := map[string]deck.FileStatus{}
	for _, entry := range tree.Entries {
		got[entry.Path] = entry.Status
	}
	want := map[string]deck.FileStatus{
		"main.go":        deck.FileStatusModified,
		"new.go":         deck.FileStatusUntracked,
		"gone.txt":       deck.FileStatusDeleted,
		"docs/README.md": deck.FileStatusUnchanged,
	}
	for path, status := range want {
		if st, ok := got[path]; !ok || st != status {
			t.Errorf("entry %s = %q (present %v), want %q", path, st, ok, status)
		}
	}
	if _, ok := got["node_modules/dep/index.js"]; ok {
		t.Error("Scan descended into node_modules")
	}
	files := deck.NewDeck().Files()
	if err := files.Load(tree.Entries); err != nil {
		t.Fatalf("the deck rejected the scanned tree: %v", err)
	}
	limited, err := Scan(context.Background(), root, ScanOptions{MaxEntries: 1})
	if err != nil || !limited.Truncated {
		t.Fatalf("Scan with a limit = truncated %v, err %v", limited.Truncated, err)
	}
}

func TestResolveRefusesEscapes(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"../etc/passwd", "/etc/passwd", "a/../../b", ""} {
		if _, err := Resolve(root, rel); !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("Resolve(%q) error = %v, want ErrOutsideRoot", rel, err)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if _, err := Resolve(root, "link"); !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("Resolve through a symlink out of the root error = %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadText(root, "bin.dat"); !errors.Is(err, ErrBinaryFile) {
		t.Errorf("ReadText of a binary error = %v", err)
	}
}

func TestDiffReadsHeadAndWorkingText(t *testing.T) {
	root := gitRepo(t)
	ctx := context.Background()
	modified, err := Diff(ctx, root, "main.go")
	if err != nil {
		t.Fatalf("Diff(main.go): %v", err)
	}
	if modified.Status != deck.FileStatusModified || !strings.Contains(modified.Old, "func main() {}") || !strings.Contains(modified.New, "println") {
		t.Fatalf("Diff(main.go) = %+v", modified)
	}
	untracked, err := Diff(ctx, root, "new.go")
	if err != nil || untracked.Status != deck.FileStatusUntracked || untracked.Old != "" {
		t.Fatalf("Diff(new.go) = %+v, %v", untracked, err)
	}
	deleted, err := Diff(ctx, root, "gone.txt")
	if err != nil || deleted.Status != deck.FileStatusDeleted || deleted.Old != "bye\n" || deleted.New != "" {
		t.Fatalf("Diff(gone.txt) = %+v, %v", deleted, err)
	}
	changed, err := Changed(ctx, root)
	if err != nil || len(changed) != 3 {
		t.Fatalf("Changed = %+v, %v", changed, err)
	}
}

func TestHTMLToMarkdownKeepsStructureAndDropsScripts(t *testing.T) {
	title, md := HTMLToMarkdown(`<!doctype html><html><head><title>Studio Docs</title><style>p{}</style></head>
<body><h1>Welcome</h1><p>Plan <b>work</b> and <a href="/docs">read docs</a>.</p>
<script>alert(1)</script><ul><li>One</li><li>Two</li></ul><pre><code>go run .</code></pre>
<table><tr><th>Task</th><th>State</th></tr><tr><td>Rail</td><td>done</td></tr></table>
<a href="javascript:alert(1)">bad</a></body></html>`)
	if title != "Studio Docs" {
		t.Errorf("title = %q", title)
	}
	for _, want := range []string{"# Welcome", "Plan **work** and [read docs](/docs).", "- One", "- Two", "```\ngo run .\n```", "| Task | State |", "| Rail | done |"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown is missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "alert") || strings.Contains(md, "javascript") {
		t.Errorf("markdown kept script content:\n%s", md)
	}
}

func TestFetchLoadsLoopbackPagesAndProjectFilesOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><head><title>Local App</title></head><body><h2>Dashboard</h2><p>3 tasks</p></body></html>"))
	}))
	defer server.Close()
	preview, err := Fetch(context.Background(), server.Client(), "", server.URL+"/")
	if err != nil {
		t.Fatalf("Fetch loopback: %v", err)
	}
	if preview.Kind != PreviewHTML || preview.Title != "Local App" || !strings.Contains(preview.Markdown, "## Dashboard") || preview.Status != 200 {
		t.Fatalf("preview = %+v", preview)
	}
	for _, address := range []string{"https://example.com/", "ftp://127.0.0.1/", "http://10.0.0.1/"} {
		if _, err := Fetch(context.Background(), nil, "", address); !errors.Is(err, ErrPreviewBlocked) {
			t.Errorf("Fetch(%q) error = %v, want blocked", address, err)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("# Notes\n\n- item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := Fetch(context.Background(), nil, root, "file://"+filepath.ToSlash(filepath.Join(root, "notes.md")))
	if err != nil || file.Kind != PreviewMarkdown || file.Title != "Notes" {
		t.Fatalf("Fetch file = %+v, %v", file, err)
	}
	if _, err := Fetch(context.Background(), nil, root, "file:///etc/hosts"); !errors.Is(err, ErrPreviewBlocked) {
		t.Errorf("Fetch of a file outside the project error = %v", err)
	}
}

func TestScreenParsesTextColoursAndCursorMoves(t *testing.T) {
	var replies []string
	screen := NewScreen(20, 5, func(b []byte) { replies = append(replies, string(b)) })
	_, _ = screen.Write([]byte("hello\r\n\x1b[31mred\x1b[0m ok\r\n"))
	rows := screen.View(0)
	if RowText(rows[0]) != "hello" || RowText(rows[1]) != "red ok" {
		t.Fatalf("screen text = %q", screen.Text())
	}
	if rows[1][0].FG != 1 || rows[1][4].FG != DefaultColor {
		t.Fatalf("colours = %d / %d, want red then default", rows[1][0].FG, rows[1][4].FG)
	}
	spans := Spans(rows[1])
	if len(spans) < 2 || spans[0].Text != "red" || spans[0].FG != 1 {
		t.Fatalf("spans = %+v", spans)
	}
	_, _ = screen.Write([]byte("\x1b[1;1Hx\x1b[2;3H\x1b[K"))
	rows = screen.View(0)
	if RowText(rows[0]) != "xello" || RowText(rows[1]) != "re" {
		t.Fatalf("after cursor moves = %q", screen.Text())
	}
	_, _ = screen.Write([]byte("\x1b[6n\x1b[38;2;10;20;30mT\x1b[38;5;200mU"))
	if len(replies) != 1 || replies[0] != "\x1b[2;3R" {
		t.Fatalf("DSR replies = %q", replies)
	}
	rows = screen.View(0)
	if rows[1][2].FG != TrueColor|int32(10<<16|20<<8|30) || rows[1][3].FG != 200 {
		t.Fatalf("extended colours = %x %d", rows[1][2].FG, rows[1][3].FG)
	}
	_, _ = screen.Write([]byte("\x1b]0;build logs\x07"))
	if screen.Title() != "build logs" {
		t.Fatalf("title = %q", screen.Title())
	}
}

func TestScreenWideCharactersWrapAndScroll(t *testing.T) {
	screen := NewScreen(6, 3, nil)
	_, _ = screen.Write([]byte("中文ab"))
	rows := screen.View(0)
	if RowText(rows[0]) != "中文ab" || !rows[0][1].Continuation || !rows[0][3].Continuation {
		t.Fatalf("wide row = %q %+v", RowText(rows[0]), rows[0])
	}
	if x, y, _ := screen.Cursor(); x != 5 || y != 0 {
		t.Fatalf("cursor after a full row = %d,%d", x, y)
	}
	_, _ = screen.Write([]byte("c"))
	if RowText(screen.View(0)[1]) != "c" {
		t.Fatalf("wrap = %q", screen.Text())
	}
	_, _ = screen.Write([]byte("\r\n2\r\n3\r\n4"))
	if screen.Scrollback() != 2 {
		t.Fatalf("scrollback = %d, want 2", screen.Scrollback())
	}
	back := screen.View(2)
	if RowText(back[0]) != "中文ab" {
		t.Fatalf("scrolled back view = %q", RowText(back[0]))
	}
	if ColumnOf("中文ab", 2) != 4 {
		t.Fatalf("ColumnOf = %d", ColumnOf("中文ab", 2))
	}
}

func TestScreenAlternateScreenAndResize(t *testing.T) {
	screen := NewScreen(10, 4, nil)
	_, _ = screen.Write([]byte("shell$ "))
	_, _ = screen.Write([]byte("\x1b[?1049h\x1b[2J\x1b[Hfull screen"))
	if !screen.AltScreen() || RowText(screen.View(0)[0]) != "full scree" {
		t.Fatalf("alt screen = %v %q", screen.AltScreen(), screen.Text())
	}
	_, _ = screen.Write([]byte("\x1b[?1049l"))
	if screen.AltScreen() || RowText(screen.View(0)[0]) != "shell$" {
		t.Fatalf("after leaving the alt screen = %q", screen.Text())
	}
	screen.Resize(20, 2)
	if cols, rows := screen.Size(); cols != 20 || rows != 2 {
		t.Fatalf("size = %dx%d", cols, rows)
	}
	_, _ = screen.Write([]byte("\x1b[?25l"))
	if _, _, visible := screen.Cursor(); visible {
		t.Fatal("cursor stayed visible after ?25l")
	}
	// A split UTF-8 sequence across two writes still decodes.
	raw := []byte("é")
	_, _ = screen.Write(raw[:1])
	_, _ = screen.Write(raw[1:])
	if !strings.Contains(screen.Text(), "é") {
		t.Fatalf("split rune lost: %q", screen.Text())
	}
}

func TestKeyBytes(t *testing.T) {
	if string(KeyBytes("enter", false)) != "\r" || string(KeyBytes("up", false)) != "\x1b[A" || string(KeyBytes("c", true)) != "\x03" {
		t.Fatal("key bytes are wrong")
	}
	if KeyBytes("x", false) != nil {
		t.Fatal("a plain letter is text input, not a key")
	}
}

func TestPullRequestsUseTheLocalGHAndDegradeWithoutIt(t *testing.T) {
	var gotArgs []string
	fake := func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
		gotArgs = append([]string{name}, args...)
		return []byte(`[{"number":31,"title":"feat: studio","state":"OPEN","url":"https://github.com/o/r/pull/31","headRefName":"feat/studio","isDraft":false,"reviewDecision":"APPROVED","additions":120,"deletions":4,"author":{"login":"smile"}}]`), nil
	}
	prs, err := PullRequests(context.Background(), fake, t.TempDir(), 10)
	if err != nil || len(prs) != 1 || prs[0].Number != 31 || prs[0].Author.Login != "smile" {
		t.Fatalf("PullRequests = %+v, %v", prs, err)
	}
	if gotArgs[0] != "gh" || gotArgs[1] != "pr" || gotArgs[2] != "list" {
		t.Fatalf("command = %v", gotArgs)
	}
	if PRStatusLabel(prs[0]) != "Approved" {
		t.Fatalf("label = %q", PRStatusLabel(prs[0]))
	}
	missing := func(context.Context, string, string, ...string) ([]byte, error) { return nil, ErrGHUnavailable }
	if _, err := PullRequests(context.Background(), missing, t.TempDir(), 10); !errors.Is(err, ErrGHUnavailable) {
		t.Fatalf("missing gh error = %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := ExecRunner(context.Background(), t.TempDir(), "gh", "pr", "list"); !errors.Is(err, ErrGHUnavailable) {
		t.Fatalf("ExecRunner without gh on PATH error = %v", err)
	}
}

func TestScanNamesTheBranch(t *testing.T) {
	root := gitRepo(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("checkout", "--quiet", "-b", "feat/roses")
	tree, err := Scan(t.Context(), root, ScanOptions{})
	if err != nil || tree.Branch != "feat/roses" {
		t.Errorf("branch = %q, %v", tree.Branch, err)
	}
	git("checkout", "--quiet", "--detach")
	if got, want := GitBranch(t.Context(), root), git("rev-parse", "--short", "HEAD"); got != want {
		t.Errorf("detached HEAD = %q, want %q", got, want)
	}
	if got := GitBranch(t.Context(), t.TempDir()); got != "" {
		t.Errorf("a plain folder has branch %q", got)
	}
}

func TestFetchFollowsNoRedirectAwayFromThisComputer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, "http://192.0.2.1/", http.StatusFound)
		case "/here":
			http.Redirect(w, r, "/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			_, _ = w.Write([]byte("# Local"))
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Fetch(ctx, server.Client(), "", server.URL+"/away"); !errors.Is(err, ErrPreviewBlocked) {
		t.Errorf("redirect to another host: %v, want blocked", err)
	}
	if _, err := Fetch(ctx, nil, "", server.URL+"/here"); err != nil {
		t.Errorf("redirect on this computer: %v", err)
	}
	if _, err := Fetch(ctx, server.Client(), "", server.URL+"/loop"); err == nil || ctx.Err() != nil {
		t.Errorf("endless redirect: %v, want an error in time", err)
	}
}

// TestScreenWrapsAFullLineAcrossAColourChange proves a colour that starts at
// the edge of the screen does not make the next character replace the last one.
func TestScreenWrapsAFullLineAcrossAColourChange(t *testing.T) {
	screen := NewScreen(5, 4, func([]byte) {})
	_, _ = screen.Write([]byte("12345\x1b[7m6\x1b[?25l\x1b[0m789\x1b[31m0\x1b[6nab"))
	if got, want := screen.Text(), "12345\n67890\nab"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	// Moving the cursor ends the pending wrap.
	screen = NewScreen(5, 4, nil)
	_, _ = screen.Write([]byte("12345\x1b[1Gx"))
	if got, want := screen.Text(), "x2345"; got != want {
		t.Errorf("text after a cursor move = %q, want %q", got, want)
	}
}

func TestRuneWidth(t *testing.T) {
	for r, want := range map[rune]int{
		'a': 1, 'é': 1, '\u276f': 1, '─': 1, '…': 1, '中': 2, 'あ': 2, '한': 2, '，': 2, '\u2705': 2, '\U0001f600': 2, '\u0301': 0, '\ufe0f': 0,
	} {
		if got := RuneWidth(r); got != want {
			t.Errorf("RuneWidth(%q) = %d, want %d", r, got, want)
		}
	}
}

func TestGridRunsKeepEveryCharacterInItsCells(t *testing.T) {
	for text, want := range map[string][]GridRun{
		"":            nil,
		"ls -la":      {{"ls -la", 0, 6}},
		"中文|end":      {{"中", 0, 2}, {"文", 2, 2}, {"|end", 4, 4}},
		"a \u276f b":  {{"a ", 0, 2}, {"\u276f", 2, 1}, {" b", 3, 2}},
		"ab e\u0301x": {{"ab e\u0301x", 0, 5}},
	} {
		if got := GridRuns(text); !slices.Equal(got, want) {
			t.Errorf("GridRuns(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestPreviewKindForRecognizesImages(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		want        PreviewKind
	}{
		{"logo.png", "", PreviewImage},
		{"photo.JPG", "", PreviewImage},
		{"photo.jpeg", "", PreviewImage},
		{"anim.gif", "", PreviewImage},
		{"hero.webp", "", PreviewImage},
		{"tile.bmp", "", PreviewImage},
		{"icon.svg", "", PreviewImage},
		{"blob", "image/png", PreviewImage},
		{"blob", "image/svg+xml; charset=utf-8", PreviewImage},
		{"README.md", "", PreviewMarkdown},
		{"index.html", "", PreviewHTML},
		{"main.go", "", PreviewText},
	}
	for _, tc := range cases {
		if got := PreviewKindFor(tc.name, tc.contentType); got != tc.want {
			t.Errorf("PreviewKindFor(%q, %q) = %q, want %q", tc.name, tc.contentType, got, tc.want)
		}
	}
}

// TestScanLeavesOutTheGitPointerAndUnreadableNames proves a tree scan lists the
// files of the project and nothing that is none of them: a worktree keeps the
// pointer to its git directory in a file named .git, and a name a script wrote
// with a control character in it is no reason for the whole tree to go missing.
func TestScanLeavesOutTheGitPointerAndUnreadableNames(t *testing.T) {
	root := t.TempDir()
	// A name with a control character in it is a name a script wrote, and only
	// a platform that allows the name can hold one: Windows rejects it outright,
	// so there the guard against listing it is proved on plainPathName alone.
	const controlName = "bad\x01.txt"
	files := map[string]string{
		"README.md":   "# Studio\n",
		"src/main.go": "package main\n",
		".git":        "gitdir: /tmp/gitdir\n",
	}
	if runtime.GOOS != "windows" {
		files[controlName] = "control character in the name\n"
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
	if plainPathName(controlName) {
		t.Errorf("plainPathName(%q) = true: a control character is no name a file tree can carry", controlName)
	}
	tree, err := Scan(context.Background(), root, ScanOptions{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, entry := range tree.Entries {
		if entry.Path == ".git" {
			t.Errorf("the scan lists the git directory pointer as a file of the project: %q", tree.Entries)
		}
		if strings.ContainsRune(entry.Path, 0x01) {
			t.Errorf("the scan lists a name no file tree can carry: %q", entry.Path)
		}
	}
	if !slices.ContainsFunc(tree.Entries, func(e deck.FileEntry) bool { return e.Path == "README.md" }) {
		t.Errorf("the scan dropped the files of the project with the one it cannot list: %q", tree.Entries)
	}
}
