package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// projectFilesFixture is a paired device looking at one registered project.
type projectFilesFixture struct {
	harness   *remoteHarness
	remote    *client.RemoteClient
	root      string
	projectID string
}

// newProjectFilesFixture registers a project folder with a folder inside it, a
// text file, a binary file, a file larger than the default read limit and the
// folders a device never sees, and pairs one device with the daemon.
func newProjectFilesFixture(t *testing.T) *projectFilesFixture {
	t.Helper()
	h := newRemoteHarness(t, t.TempDir())
	root := projectFolder(t, "garden")
	write := func(name string, data []byte) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("beds/tulips.txt", []byte("yellow\n"))
	write("binary.bin", []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01, 0x02})
	write("long.txt", bytes.Repeat([]byte("x"), 600<<10))
	write("utf8.txt", []byte("héllo\n"))
	write(".git/config", []byte("[core]\n"))
	write("node_modules/thing/index.js", []byte("module.exports = 1;\n"))
	projectID := registerRemoteProject(t, h, "garden", root)
	_, remote := h.pair("phone")
	return &projectFilesFixture{harness: h, remote: remote, root: root, projectID: projectID}
}

// registerRemoteProject registers one folder as a project over the trusted
// socket and returns the id the daemon minted.
func registerRemoteProject(t *testing.T, h *remoteHarness, name, root string) string {
	t.Helper()
	raw, err := h.local.Call(testContext(t), client.MethodProjectRegister, map[string]string{"name": name, "rootPath": root})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	var project struct {
		ID string `json:"id"`
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	if project.ID == "" {
		t.Fatalf("project.register = %s, want an id", raw)
	}
	return project.ID
}

// newProjectSession opens one session of a project over the trusted socket.
func newProjectSession(t *testing.T, h *remoteHarness, projectID, title string) client.Session {
	t.Helper()
	raw, err := h.local.Call(testContext(t), client.MethodSessionCreate, map[string]string{
		"projectId": projectID, "title": title, "agent": "tester",
	})
	if err != nil {
		t.Fatalf("session.create error = %v", err)
	}
	var session client.Session
	if err := callUnmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	return session
}

// TestPairedDeviceListsTheFilesOfAProjectRelativeToIt proves project.files over
// the authenticated listener: the tree of a registered project comes back with
// relative paths only, folders before the files of the same level, the folders
// a device never sees left out and no folder of this computer named anywhere.
func TestPairedDeviceListsTheFilesOfAProjectRelativeToIt(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)
	raw, err := f.remote.Call(ctx, client.MethodProjectFiles, client.ProjectFilesParams{ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("project.files error = %v", err)
	}
	if strings.Contains(string(raw), f.root) {
		t.Fatalf("project.files answer names the folder of this computer: %s", raw)
	}
	var result client.ProjectFilesResult
	if err := callUnmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != f.projectID || result.SessionID != "" {
		t.Fatalf("project.files answer = %+v, want the project it asked for", result)
	}
	if result.Truncated {
		t.Error("Truncated = true, want the whole project")
	}
	var paths []string
	for _, entry := range result.Entries {
		paths = append(paths, entry.Path)
		if strings.HasPrefix(entry.Path, "/") || strings.Contains(entry.Path, "\\") || filepath.IsAbs(entry.Path) {
			t.Errorf("entry %q is not a relative path", entry.Path)
		}
	}
	want := []string{"beds", "beds/tulips.txt", "binary.bin", "long.txt", "roses.txt", "utf8.txt"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("entries = %v, want %v", paths, want)
	}
	if !result.Entries[0].Dir {
		t.Errorf("the first entry %+v is no folder, want the folders of a level first", result.Entries[0])
	}
	for _, entry := range result.Entries {
		switch entry.Path {
		case "roses.txt":
			if entry.Size != 4 || entry.Dir {
				t.Errorf("roses.txt = %+v, want a file of four bytes", entry)
			}
		case "beds":
			if !entry.Dir {
				t.Errorf("beds = %+v, want a folder", entry)
			}
		}
	}
}

// TestPairedDeviceListsAndReadsTheFilesOfASession proves the same read model
// answers for a session: the daemon resolves the folder of the session itself
// and names the project the session belongs to.
func TestPairedDeviceListsAndReadsTheFilesOfASession(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)
	session := newProjectSession(t, f.harness, f.projectID, "Beds")

	listing, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{SessionID: session.ID})
	if err != nil {
		t.Fatalf("project.files of a session error = %v", err)
	}
	if listing.SessionID != session.ID || listing.ProjectID != f.projectID {
		t.Fatalf("project.files of a session = %+v", listing)
	}
	found := false
	for _, entry := range listing.Entries {
		if entry.Path == "beds/tulips.txt" {
			found = true
		}
		if strings.Contains(entry.Path, f.root) {
			t.Errorf("entry %q names the folder of this computer", entry.Path)
		}
	}
	if !found {
		t.Fatalf("entries = %+v, want the files of the project the session works in", listing.Entries)
	}

	content, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{SessionID: session.ID, Path: "beds/tulips.txt"})
	if err != nil {
		t.Fatalf("project.file.read of a session error = %v", err)
	}
	if content.Content != "yellow\n" || content.SessionID != session.ID || content.ProjectID != f.projectID {
		t.Fatalf("project.file.read of a session = %+v", content)
	}
}

// TestPairedDeviceReadsProjectFileContent proves project.file.read answers the
// text of a file, takes a path of the caller as a path below the project and
// never names the folder of this computer in either direction.
func TestPairedDeviceReadsProjectFileContent(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)

	content, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "beds/tulips.txt"})
	if err != nil {
		t.Fatalf("project.file.read error = %v", err)
	}
	if content.Content != "yellow\n" || content.Size != 7 || content.Truncated || content.Binary {
		t.Fatalf("project.file.read = %+v", content)
	}
	if content.ProjectID != f.projectID || content.Path != "beds/tulips.txt" {
		t.Fatalf("project.file.read answer = %+v", content)
	}

	// A leading "./" names the same file.
	roses, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "./roses.txt"})
	if err != nil {
		t.Fatalf("project.file.read with ./ error = %v", err)
	}
	if roses.Content != "red\n" || roses.Path != "roses.txt" {
		t.Fatalf("project.file.read with ./ = %+v", roses)
	}

	raw, err := f.remote.Call(ctx, client.MethodProjectFileRead, map[string]any{"projectId": f.projectID, "path": "roses.txt"})
	if err != nil {
		t.Fatalf("project.file.read over the wire error = %v", err)
	}
	if strings.Contains(string(raw), f.root) {
		t.Fatalf("project.file.read answer names the folder of this computer: %s", raw)
	}
}

// TestProjectFileReadRefusesEveryWayOutOfTheProject proves the path rules of a
// read: no absolute path, no drive, no "..", no NUL byte, no folder a device
// never enters and no folder in place of a file.
func TestProjectFileReadRefusesEveryWayOutOfTheProject(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"", ".", "..", "../secret.txt", "beds/../../secret.txt", "beds/../roses.txt",
		"/etc/passwd", outside, `C:\Windows\win.ini`, "beds\\tulips.txt",
		".git/config", ".git", ".honeycomb/settings.json", "beds",
		"roses.txt\u0000.txt",
	} {
		_, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: path})
		if rpcCode(err) != codeInvalidParams {
			t.Errorf("project.file.read of %q error = %v, want invalid params", path, err)
		}
	}
	for _, path := range []string{"missing.txt", "beds/nothing.txt", "node_modules"} {
		_, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: path})
		if rpcCode(err) != codeNotFound && rpcCode(err) != codeInvalidParams {
			t.Errorf("project.file.read of %q error = %v, want not found or invalid params", path, err)
		}
	}
}

// TestProjectFileReadNeverFollowsALinkOutOfTheProject proves a link inside the
// project can not hand out a file outside it, and that the listing names no
// link at all: a link points somewhere the daemon did not resolve.
func TestProjectFileReadNeverFollowsALinkOutOfTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege this test does not ask for")
	}
	f := newProjectFilesFixture(t)
	ctx := testContext(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(f.root, "link.txt")); err != nil {
		t.Skipf("symbolic links are not available here: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(f.root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.root, "roses.txt"), filepath.Join(f.root, "rose-link.txt")); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"link.txt", "linked/secret.txt"} {
		_, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: path})
		if rpcCode(err) != codeInvalidParams {
			t.Errorf("project.file.read of the link %q error = %v, want invalid params", path, err)
		}
	}

	listing, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("project.files error = %v", err)
	}
	for _, entry := range listing.Entries {
		if entry.Path == "link.txt" || entry.Path == "linked" || strings.HasPrefix(entry.Path, "linked/") {
			t.Errorf("the listing names the link %q", entry.Path)
		}
	}

	// A link that stays inside the project is no way out: the read it serves
	// lands in the project and answers its content.
	content, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "rose-link.txt"})
	if err != nil {
		t.Fatalf("project.file.read of a link inside the project error = %v", err)
	}
	if content.Content != "red\n" {
		t.Fatalf("project.file.read of a link inside the project = %+v", content)
	}
}

// TestProjectFileReadDetectsBinaryAndCutsLongFiles proves a read answers the
// text of a text file and no garbled bytes of anything else, and that the byte
// limit cuts a long file at a character boundary.
func TestProjectFileReadDetectsBinaryAndCutsLongFiles(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)

	binary, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "binary.bin"})
	if err != nil {
		t.Fatalf("project.file.read of a binary file error = %v", err)
	}
	if !binary.Binary || binary.Content != "" || binary.Size != 7 {
		t.Fatalf("project.file.read of a binary file = %+v", binary)
	}

	long, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "long.txt"})
	if err != nil {
		t.Fatalf("project.file.read of a long file error = %v", err)
	}
	if !long.Truncated || len(long.Content) != 256<<10 || long.Size != 600<<10 {
		t.Fatalf("project.file.read of a long file = %d bytes, size %d, truncated %v", len(long.Content), long.Size, long.Truncated)
	}
	// The ceiling of the byte limit holds even when the call asks for more.
	huge, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "long.txt", MaxBytes: 1 << 30})
	if err != nil {
		t.Fatalf("project.file.read with a huge limit error = %v", err)
	}
	if !huge.Truncated || len(huge.Content) != 512<<10 {
		t.Fatalf("project.file.read with a huge limit = %d bytes, truncated %v", len(huge.Content), huge.Truncated)
	}

	cut, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "roses.txt", MaxBytes: 3})
	if err != nil {
		t.Fatalf("project.file.read with a byte limit error = %v", err)
	}
	if cut.Content != "red" || !cut.Truncated || cut.Binary {
		t.Fatalf("project.file.read with a byte limit = %+v", cut)
	}

	// A limit that lands inside a character leaves neither half a character nor
	// a binary answer behind.
	runeCut, err := f.remote.ProjectFileRead(ctx, client.ProjectFileReadParams{ProjectID: f.projectID, Path: "utf8.txt", MaxBytes: 2})
	if err != nil {
		t.Fatalf("project.file.read inside a character error = %v", err)
	}
	if runeCut.Content != "h" || !runeCut.Truncated || runeCut.Binary {
		t.Fatalf("project.file.read inside a character = %+v", runeCut)
	}
}

// TestProjectFilesRefusesARootItDoesNotKnow proves a read names a project or a
// session of this computer and nothing else: a path or an id that names no
// project of this daemon is refused.
func TestProjectFilesRefusesARootItDoesNotKnow(t *testing.T) {
	f := newProjectFilesFixture(t)
	ctx := testContext(t)
	session := newProjectSession(t, f.harness, f.projectID, "Beds")

	for _, params := range []client.ProjectFilesParams{
		{},
		{ProjectID: f.projectID, SessionID: session.ID},
		{MaxEntries: 10},
	} {
		if _, err := f.remote.ProjectFiles(ctx, params); rpcCode(err) != codeInvalidParams {
			t.Errorf("project.files with %+v error = %v, want invalid params", params, err)
		}
	}
	if _, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{ProjectID: "proj-nope"}); rpcCode(err) != codeNotFound {
		t.Errorf("project.files of an unregistered project error = %v, want not found", err)
	}
	if _, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{SessionID: "sess-nope"}); rpcCode(err) != codeNotFound {
		t.Errorf("project.files of an unknown session error = %v, want not found", err)
	}
	// A path of the caller never stands in for the project it names.
	raw, err := f.remote.Call(ctx, client.MethodProjectFiles, map[string]any{"path": f.root, "rootPath": f.root})
	if rpcCode(err) != codeInvalidParams {
		t.Errorf("project.files with a path instead of a project error = %v, want invalid params (%s)", err, raw)
	}

	// The cap of a listing stops it early and says so.
	small, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{ProjectID: f.projectID, MaxEntries: 2})
	if err != nil {
		t.Fatalf("project.files with a small entry cap error = %v", err)
	}
	if !small.Truncated || len(small.Entries) != 2 {
		t.Fatalf("project.files with an entry cap of two = %d entries, truncated %v", len(small.Entries), small.Truncated)
	}
	shallow, err := f.remote.ProjectFiles(ctx, client.ProjectFilesParams{ProjectID: f.projectID, MaxDepth: 1})
	if err != nil {
		t.Fatalf("project.files with a depth of one error = %v", err)
	}
	for _, entry := range shallow.Entries {
		if strings.Contains(entry.Path, "/") {
			t.Errorf("a listing of depth one names %q", entry.Path)
		}
	}
}
