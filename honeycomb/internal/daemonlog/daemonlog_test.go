package daemonlog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestTheLogStartsOverWhenItIsFull(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, "daemon.log")
	log, closer, err := Open(path, Options{MaxBytes: 1000, Files: 3})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		log.Info("tick", "number", i)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("files = %v, want 3", entries)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() == 0 || info.Size() > 1000 {
			t.Errorf("%s holds %d bytes", entry.Name(), info.Size())
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", entry.Name(), info.Mode().Perm())
		}
	}
	newest, _ := os.ReadFile(path)
	older, _ := os.ReadFile(path + ".1")
	if !strings.Contains(string(newest), "number=199") || strings.Contains(string(older), "number=199") {
		t.Errorf("the newest record is not in the current file")
	}
}

// TestARotationThatCanNotMoveAnOldFileSaysSo proves a rotation that could not
// move the old log aside is reported instead of passing silently: the history
// the rotation should have kept is gone, and the log says so while it keeps
// taking records.
func TestARotationThatCanNotMoveAnOldFileSaysSo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, "daemon.log")
	var fallback strings.Builder
	log, closer, err := Open(path, Options{MaxBytes: 200, Files: 2, Fallback: &fallback})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()

	// A directory under the name of the older log can neither be removed nor be
	// replaced by the current file, so the rotation cannot complete.
	blocked := path + ".1"
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "kept"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 100; i++ {
		log.Info("tick", "number", i)
	}

	if fallback.Len() != 0 {
		t.Errorf("records went to the fallback writer: %s", fallback.String())
	}
	file, ok := closer.(*rotatingFile)
	if !ok {
		t.Fatalf("Open returned a %T, want the log file", closer)
	}
	if file.Healthy() {
		t.Error("the log reports a healthy file after a rotation it could not complete")
	}
	problem := file.Problem()
	if problem == nil {
		t.Fatal("the log reports no problem after a rotation it could not complete")
	}
	if !errors.Is(problem, fs.ErrExist) && !strings.Contains(problem.Error(), "directory") &&
		!strings.Contains(problem.Error(), "not a directory") && !strings.Contains(problem.Error(), "not empty") {
		t.Errorf("problem = %v, want the refused rename", problem)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	newest, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(newest), "number=99") {
		t.Errorf("the current log lost the newest record: %s", newest)
	}
}

func TestARotationThatCanNotStartANewFileKeepsRecording(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, "daemon.log")
	var fallback strings.Builder
	log, closer, err := Open(path, Options{MaxBytes: 200, Files: 2, Fallback: &fallback})
	if err != nil {
		t.Fatal(err)
	}
	file, ok := closer.(*rotatingFile)
	if !ok {
		t.Fatalf("the closer is %T, want *rotatingFile", closer)
	}
	if !file.Healthy() {
		t.Fatal("a log that was just opened is not healthy")
	}

	// From here on the log can not start a new file.
	file.openFile = func(string, int, os.FileMode) (*os.File, error) {
		return nil, errors.New("no space left on device")
	}
	for i := 0; i < 50; i++ {
		log.Info("tick", "number", i)
	}
	if file.Healthy() {
		t.Error("a log on its fallback writer still says it is healthy")
	}
	if err := file.Problem(); err == nil {
		t.Error("a lost log file has no problem to report")
	}
	// No record went missing: the log files hold the records of the turns
	// that worked and the fallback writer holds the rest.
	kept := fallback.String()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		kept += string(raw)
	}
	for i := 0; i < 50; i++ {
		if !strings.Contains(kept, "number="+strconv.Itoa(i)+"\n") {
			t.Errorf("record %d is neither in the log files nor in the fallback: %q", i, fallback.String())
		}
	}
	if !strings.Contains(fallback.String(), "number=49") {
		t.Errorf("the fallback writer holds %q, want the last record", fallback.String())
	}

	// A record written after the failed rotation is not answered with
	// os.ErrClosed, which the caller never sees.
	before := fallback.Len()
	if _, err := file.Write([]byte("after the failure\n")); err != nil {
		t.Errorf("Write() after a failed rotation = %v, want the fallback to take it", err)
	}
	if !strings.HasSuffix(fallback.String(), "after the failure\n") || fallback.Len() == before {
		t.Errorf("the record after the failure went missing: %q", fallback.String())
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("after the close\n")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Write() after Close() = %v, want os.ErrClosed", err)
	}
}

func TestALostLogWithoutAFallbackWriterGoesToStderr(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	_, closer, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()
	file := closer.(*rotatingFile)
	if got := file.fallbackWriter(); got != io.Writer(os.Stderr) {
		t.Errorf("fallbackWriter() = %v, want os.Stderr", got)
	}
}

func TestTheLogGoesOnAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "daemon.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log, closer, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	log.Info("after")
	_ = closer.Close()
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), "before\n") || !strings.Contains(string(raw), "after") {
		t.Errorf("log = %q", raw)
	}
	if runtime.GOOS == "windows" {
		// Windows has no POSIX permission bits; the log is a private file in
		// the user's data directory whose ACL carries the protection.
		t.Skip("Windows has no POSIX permission bits; the user directory ACL protects the log")
	}
	for name, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v (%v)", name, info.Mode().Perm(), want, err)
		}
	}
}

func TestErrorsLoseTheirCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	log, closer, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{
		"sk-ant-abc123DEF456", "ghp_0123456789abcdef", "AIzaSyA1234567890abc",
		"hunter2", "eyJhbGciOiJIUzI1NiJ9", "0123456789abcdef0123456789abcdef",
		"plainkey1", "signed2", "clientsecret3",
		"pass4", "pwd5", "words6", "phrase7", "cookie8", "cookie9", "user10", "pass11",
	}
	for _, text := range []string{
		"401: key sk-ant-abc123DEF456 is not valid",
		"push failed for ghp_0123456789abcdef",
		"GET https://example.com/v1?key=AIzaSyA1234567890abc",
		`{"password":"hunter2"}`,
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9",
		"GET https://example.com/v1?key=plainkey1&sig=signed2 failed",
		`{"clientSecret":"clientsecret3"}`,
		"no session 0123456789abcdef0123456789abcdef",
		"dial db: user=app pass=pass4 host=db",
		"open share: PWD=pwd5",
		`{"password": "two words6", "user": "app"}`,
		"ssh: passphrase: phrase7",
		"Cookie: theme=dark; session=cookie8",
		"Set-Cookie: session=cookie9; Path=/",
		"clone https://user10:pass11@example.com/repo.git: repository not found",
	} {
		log.Error("call failed", ErrorKey, errors.New(text))
	}
	log.Error("call failed", ErrorKey, errors.New(strings.Repeat("long ", 1000)))
	_ = closer.Close()
	raw, _ := os.ReadFile(path)
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
	for _, reason := range []string{"is not valid", "host=db", "example.com/repo.git: repository not found"} {
		if !strings.Contains(string(raw), reason) {
			t.Errorf("the log lost %q: %s", reason, raw)
		}
	}
	if len(raw) > 4000 {
		t.Errorf("a long error was written in full: %d bytes", len(raw))
	}
}

func TestALogThatCanNotBeOpenedSaysSo(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "logs")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open(filepath.Join(blocked, "daemon.log"), Options{}); err == nil {
		t.Fatal("a file in the place of the directory was accepted")
	}
}

func TestCleanKeepsOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"open /Users/me/project//notes.md: no such file",
		"3 tests passed, 1 bypassed: none",
		"mail to me@example.com failed",
	} {
		if got := Clean(text); got != text {
			t.Errorf("Clean(%q) = %q", text, got)
		}
	}
}
