package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// lockedBuffer is a bytes.Buffer safe for concurrent writes and reads.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends one chunk.
func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the buffered text.
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// buildHCBinaries builds the real hc and honeycombd binaries once.
func buildHCBinaries(t *testing.T) (hcPath, daemonPath string) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the honeycomb module root: %v", err)
	}
	binDir := t.TempDir()
	build := func(name, pkg string) string {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		out := filepath.Join(binDir, name)
		cmd := exec.Command("go", "build", "-o", out, pkg)
		cmd.Dir = root
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, raw)
		}
		return out
	}
	return build("hc", "./cmd/hc"), build("honeycombd", "./cmd/honeycombd")
}

// runHC runs the built hc binary against socket and returns its output.
func runHC(t *testing.T, binary, socket string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "HONEYCOMB_SOCKET="+socket)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("hc %s timed out: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), ctx.Err(), stdout.String(), stderr.String())
	}
	if err == nil {
		return stdout.String(), stderr.String(), exitOK
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.String(), stderr.String(), exitErr.ExitCode()
	}
	t.Fatalf("run hc %s: %v", strings.Join(args, " "), err)
	return "", "", exitError
}

// telegramStandIn is a minimal Telegram Bot API stand-in that serves the
// long-polling update loop and records method requests.
type telegramStandIn struct {
	server *httptest.Server
	mu     sync.Mutex
	method []string
	answer map[string]string
	update chan string
}

// newTelegramStandIn starts the Bot API stand-in.
func newTelegramStandIn(t *testing.T) *telegramStandIn {
	t.Helper()
	standIn := &telegramStandIn{
		answer: map[string]string{},
		update: make(chan string, 4),
	}
	standIn.server = httptest.NewServer(http.HandlerFunc(standIn.handle))
	t.Cleanup(standIn.server.Close)
	return standIn
}

// enqueueCallback queues one callback query update.
func (s *telegramStandIn) enqueueCallback(id string, actorID int64, username, chatID, data string) {
	update := map[string]any{
		"update_id": 1,
		"callback_query": map[string]any{
			"id":            "callback-e2e-1",
			"from":          map[string]any{"id": actorID, "is_bot": false, "first_name": "Ann", "username": username},
			"chat_instance": "chat-instance-e2e",
			"data":          data,
			"message": map[string]any{
				"message_id": 88,
				"date":       1700000000,
				"chat":       map[string]any{"id": -1001234, "type": "supergroup"},
				"text":       "approval card",
			},
		},
	}
	raw, err := json.Marshal(update)
	if err != nil {
		panic(err)
	}
	s.update <- string(raw)
}

// waitForAnswer waits until the daemon answers the callback query with text.
func (s *telegramStandIn) waitForAnswer(t *testing.T, callbackID string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		text, ok := s.answer[callbackID]
		s.mu.Unlock()
		if ok {
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the daemon never answered callback query %q; methods seen: %v", callbackID, s.methods())
	return ""
}

// methods copies the recorded method names.
func (s *telegramStandIn) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.method...)
}

// handle serves every Bot API method of the stand-in.
func (s *telegramStandIn) handle(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "bot") {
		http.NotFound(w, r)
		return
	}
	method := parts[1]
	s.mu.Lock()
	s.method = append(s.method, method)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	switch strings.ToLower(method) {
	case "getme":
		fmt.Fprint(w, `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"HoneyComb","username":"honeycomb_e2e_bot"}}`)
	case "getupdates":
		select {
		case update := <-s.update:
			fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, update)
		case <-r.Context().Done():
		case <-time.After(50 * time.Millisecond):
			fmt.Fprint(w, `{"ok":true,"result":[]}`)
		}
	case "answercallbackquery":
		_ = r.ParseMultipartForm(1 << 20)
		id := r.FormValue("callback_query_id")
		text := r.FormValue("text")
		s.mu.Lock()
		s.answer[id] = text
		s.mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	case "sendmessage":
		_ = r.ParseMultipartForm(1 << 20)
		text := r.FormValue("text")
		body := map[string]any{
			"ok": true,
			"result": map[string]any{
				"message_id": 900,
				"date":       1700000000,
				"chat":       map[string]any{"id": -1001234, "type": "supergroup"},
				"text":       text,
			},
		}
		_ = json.NewEncoder(w).Encode(body)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"ok":false,"error_code":404,"description":"unknown method %s"}`, method)
	}
}

// startRealDaemon starts the built honeycombd binary and waits until it serves.
func startRealDaemon(t *testing.T, binary, dataDir, socketPath string, extraEnv []string) (stop func()) {
	t.Helper()
	cmd := exec.Command(binary, "-data-dir", dataDir, "-socket", socketPath)
	cmd.Env = append(os.Environ(), extraEnv...)
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start honeycombd: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	stop = func() {
		select {
		case <-done:
			return
		default:
		}
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	t.Cleanup(stop)

	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-done:
			t.Fatalf("honeycombd exited before serving\nstderr: %s", stderr.String())
		default:
		}
		if _, err := os.Stat(socketPath); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			probe, err := client.NewLocalClient(client.LocalConfig{SocketPath: socketPath, Timeout: time.Second})
			if err == nil {
				_, herr := probe.Health(ctx)
				_ = probe.Close()
				if herr == nil {
					cancel()
					return stop
				}
			}
			cancel()
		}
		if time.Now().After(deadline) {
			t.Fatalf("honeycombd did not become healthy on %s\nstderr: %s", socketPath, stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// seedHiveWork creates one domain, project and work item in the daemon database.
func seedHiveWork(t *testing.T, dbPath string) engine.Work {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	eng, err := engine.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open the HiveWork database: %v", err)
	}
	defer func() {
		if err := eng.Close(); err != nil {
			t.Fatalf("close the HiveWork database: %v", err)
		}
	}()
	domain, err := eng.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: "work", Name: "Work"})
	if err != nil {
		t.Fatalf("ensure the work domain: %v", err)
	}
	rootPath := t.TempDir()
	project, err := eng.RegisterProject(ctx, engine.RegisterProjectInput{
		DomainID:  domain.ID,
		Name:      "honeycomb",
		CommonDir: rootPath,
		RootPath:  rootPath,
	})
	if err != nil {
		t.Fatalf("register the project: %v", err)
	}
	created, err := eng.CreateWork(ctx, engine.CreateWorkInput{
		ProjectID:  project.ID,
		Title:      "Real daemon E2E work",
		Objective:  "Prove hc speaks to the real honeycombd.",
		Acceptance: []string{"hc work list reports this item"},
		Risk:       "high",
		Priority:   "high",
		Actor:      "e2e",
	})
	if err != nil {
		t.Fatalf("create the work item: %v", err)
	}
	return created
}

// installTestPlugin writes one trusted user plugin into the data directory.
func installTestPlugin(t *testing.T, dataDir string) {
	t.Helper()
	dir := filepath.Join(dataDir, "plugins", "e2e-plugin")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create the plugin directory: %v", err)
	}
	manifest := `id = "e2e-plugin"
name = "E2E Plugin"
version = "1.0.0"
runtime = "sobek"
entry = "main.js"

[permissions]
ui = ["command.register"]

[[contributes.commands]]
id = "e2e.greet"
title = "Greet E2E"
`
	source := `register({ onCommand: function (name) { return { command: name }; } });` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write plugin.toml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte(source), 0o600); err != nil {
		t.Fatalf("write the plugin entry: %v", err)
	}
}

// writeDaemonSettings writes the persisted badge, bot and default theme.
func writeDaemonSettings(t *testing.T, dataDir string) {
	t.Helper()
	state := map[string]any{
		"theme": "honeycomb-dark",
		"badge": map[string]any{
			"totalUnread": 5,
			"botDmUnread": 1,
			"byDomain":    map[string]int64{"work": 3, "ops": 2},
			"byProject":   map[string]int64{"proj-a": 4},
			"byChannel":   map[string]int64{"chan-a": 5},
			"hasAlert":    true,
			"updatedAt":   time.Now().UTC().Format(time.RFC3339),
		},
		"bot": map[string]any{
			"telegram": map[string]any{
				"enabled":    true,
				"token":      "standin-telegram-token",
				"chatId":     -1001234,
				"topics":     map[string]int{"work": 11},
				"allowUsers": []string{"555"},
			},
		},
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("encode settings: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "settings.json"), raw, 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
	// What is unread is listed, as in every directory a daemon wrote.
	var items []client.NotificationItem
	for i := 1; i <= 5; i++ {
		items = append(items, client.NotificationItem{ID: fmt.Sprintf("notification-%d", i), Title: "Unread", Level: client.NotificationInfo})
	}
	raw, err = json.Marshal(map[string]any{"items": items, "nextId": len(items)})
	if err != nil {
		t.Fatalf("encode notifications: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "notifications.json"), raw, 0o600); err != nil {
		t.Fatalf("write notifications.json: %v", err)
	}
}

// TestHCAgainstRealHoneycombd drives the built hc binary against a real
// honeycombd process over a temporary unix socket. It covers work.list, the
// notification badge and read acknowledgements, theme and plugin control, and
// the daemon event stream both from the log and from the live WebSocket feed.
func TestHCAgainstRealHoneycombd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds binaries and starts a real daemon")
	}
	hcBin, daemonBin := buildHCBinaries(t)
	dataDir := t.TempDir()
	socketDir, err := os.MkdirTemp("", "hce2e-")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "honeycombd.sock")

	created := seedHiveWork(t, filepath.Join(dataDir, "honeycomb.db"))
	installTestPlugin(t, dataDir)
	writeDaemonSettings(t, dataDir)
	standIn := newTelegramStandIn(t)
	startRealDaemon(t, daemonBin, dataDir, socketPath, []string{
		"HONEYCOMB_TELEGRAM_API_URL=" + standIn.server.URL,
	})

	t.Run("status", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "status")
		if code != exitOK {
			t.Fatalf("hc status exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		for _, want := range []string{"daemon   ok", "unread   5"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("hc status stdout = %q, want %q", stdout, want)
			}
		}
	})

	t.Run("work list", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "work", "list", "--json")
		if code != exitOK {
			t.Fatalf("hc work list exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		var items []engine.Work
		if err := json.Unmarshal([]byte(stdout), &items); err != nil {
			t.Fatalf("decode work list: %v\nstdout: %s", err, stdout)
		}
		if len(items) != 1 {
			t.Fatalf("work list returned %d items, want 1: %+v", len(items), items)
		}
		if items[0].WorkID != created.WorkID || items[0].Title != "Real daemon E2E work" {
			t.Fatalf("work list item = %+v, want the seeded work item", items[0])
		}
		if items[0].Status != "open" || items[0].ProjectID != created.ProjectID {
			t.Fatalf("work list item status/project = %q/%q, want open/%q", items[0].Status, items[0].ProjectID, created.ProjectID)
		}

		// The filter flags reach the daemon and narrow the answer.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "work", "list", "--status", "in_progress", "--json")
		if code != exitOK {
			t.Fatalf("hc work list --status exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var filtered []engine.Work
		if err := json.Unmarshal([]byte(stdout), &filtered); err != nil {
			t.Fatalf("decode filtered work list: %v", err)
		}
		if len(filtered) != 0 {
			t.Fatalf("work list --status in_progress = %+v, want none", filtered)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "work", "list")
		if code != exitOK {
			t.Fatalf("hc work list text exit = %d, want 0\nstderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, created.WorkID) || !strings.Contains(stdout, "Real daemon E2E work") {
			t.Fatalf("work list text = %q, want the seeded row", stdout)
		}
	})

	t.Run("notifications", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "notify", "--json")
		if code != exitOK {
			t.Fatalf("hc notify exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var badge protocol.NotificationBadgeState
		if err := json.Unmarshal([]byte(stdout), &badge); err != nil {
			t.Fatalf("decode badge: %v\nstdout: %s", err, stdout)
		}
		if badge.TotalUnread != 5 || badge.BotDMUnread != 1 || !badge.HasAlert {
			t.Fatalf("initial badge = %+v, want 5 unread with 1 dm and an alert", badge)
		}
		if badge.ByDomain["work"] != 3 || badge.ByProject["proj-a"] != 4 || badge.ByChannel["chan-a"] != 5 {
			t.Fatalf("initial badge buckets = %+v, want the persisted bucket counts", badge)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "notify")
		if code != exitOK {
			t.Fatalf("hc notify text exit = %d, want 0\nstderr: %s", code, stderr)
		}
		for _, want := range []string{"unread  5", "bot dm  1", "alert   true", "domain  work 3"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("notify text = %q, want %q", stdout, want)
			}
		}

		// A scoped acknowledgement decrements one domain bucket and the total.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "notify", "read", "--domain", "work", "--count", "2", "--json")
		if code != exitOK {
			t.Fatalf("hc notify read exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		badge = protocol.NotificationBadgeState{}
		if err := json.Unmarshal([]byte(stdout), &badge); err != nil {
			t.Fatalf("decode badge after scoped read: %v\nstdout: %s", err, stdout)
		}
		if badge.TotalUnread != 3 || badge.ByDomain["work"] != 1 {
			t.Fatalf("badge after scoped read = %+v, want total 3 and work 1", badge)
		}

		// An unscoped acknowledgement without a count clears the whole mailbox.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "notify", "read", "--json")
		if code != exitOK {
			t.Fatalf("hc notify read all exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		badge = protocol.NotificationBadgeState{}
		if err := json.Unmarshal([]byte(stdout), &badge); err != nil {
			t.Fatalf("decode badge after read all: %v", err)
		}
		if badge.TotalUnread != 0 || badge.BotDMUnread != 0 || len(badge.ByDomain) != 0 || badge.HasAlert {
			t.Fatalf("badge after read all = %+v, want a cleared badge", badge)
		}

		// Marking more than remains unread is refused by the daemon.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "notify", "read", "--count", "1")
		if code != exitError {
			t.Fatalf("hc notify read underflow exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitError, stdout, stderr)
		}
		if !strings.Contains(stderr, "exceeds the unread count") {
			t.Fatalf("notify read underflow stderr = %q, want the daemon refusal", stderr)
		}
	})

	t.Run("theme", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "theme", "get", "--json")
		if code != exitOK {
			t.Fatalf("hc theme get exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var answer themeAnswer
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("decode theme get: %v", err)
		}
		if answer.ID != "honeycomb-dark" {
			t.Fatalf("default theme = %q, want honeycomb-dark", answer.ID)
		}
		if len(answer.Available) == 0 || answer.Available[0] != "honeycomb-dark" {
			t.Fatalf("theme catalog = %v, want the daemon catalog", answer.Available)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "theme", "set", "--json", "honeycomb-light")
		if code != exitOK {
			t.Fatalf("hc theme set exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		answer = themeAnswer{}
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("decode theme set: %v", err)
		}
		if answer.ID != "honeycomb-light" {
			t.Fatalf("theme set answer = %+v, want honeycomb-light", answer)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "theme", "get")
		if code != exitOK {
			t.Fatalf("hc theme get text exit = %d, want 0\nstderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "honeycomb-light") {
			t.Fatalf("theme get text = %q, want honeycomb-light", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "theme", "set", "no-such-theme")
		if code != exitError {
			t.Fatalf("hc theme set unknown exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitError, stdout, stderr)
		}
		if !strings.Contains(stderr, "unknown") {
			t.Fatalf("theme set unknown stderr = %q, want the refusal", stderr)
		}
	})

	t.Run("plugins", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "plugin", "list", "--json")
		if code != exitOK {
			t.Fatalf("hc plugin list exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		var answer pluginAnswer
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("decode plugin list: %v", err)
		}
		if len(answer.Plugins) != 1 || answer.Plugins[0].ID != "e2e-plugin" {
			t.Fatalf("plugin list = %+v, want the installed e2e plugin", answer.Plugins)
		}
		if answer.Plugins[0].State != "loaded" {
			t.Fatalf("plugin state before enable = %q, want loaded", answer.Plugins[0].State)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "plugin", "enable", "--json", "e2e-plugin")
		if code != exitOK {
			t.Fatalf("hc plugin enable exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		answer = pluginAnswer{}
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("decode plugin enable: %v", err)
		}
		var enabled struct {
			Action  string          `json:"action"`
			ID      string          `json:"id"`
			Plugins []pluginSummary `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(stdout), &enabled); err != nil {
			t.Fatalf("decode plugin enable: %v", err)
		}
		if enabled.Action != "enable" || enabled.ID != "e2e-plugin" || len(enabled.Plugins) != 1 || enabled.Plugins[0].State != "enabled" {
			t.Fatalf("plugin enable answer = %+v, want e2e-plugin enabled", enabled)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "plugin", "disable", "e2e-plugin")
		if code != exitOK {
			t.Fatalf("hc plugin disable exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "disabled plugin e2e-plugin") {
			t.Fatalf("plugin disable text = %q, want the disabled notice", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "plugin", "enable", "missing-plugin")
		if code != exitError {
			t.Fatalf("hc plugin enable unknown exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitError, stdout, stderr)
		}
		if !strings.Contains(stderr, "unknown plugin") {
			t.Fatalf("plugin enable unknown stderr = %q, want the not-found refusal", stderr)
		}
	})

	t.Run("events", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "events", "--json")
		if code != exitOK {
			t.Fatalf("hc events exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		var baseline []client.Event
		if err := json.Unmarshal([]byte(stdout), &baseline); err != nil {
			t.Fatalf("decode initial events: %v\nstdout: %s", err, stdout)
		}
		// Earlier subtests made the daemon publish notifications.read,
		// theme.changed and plugin.changed events, so the log is not empty.
		// The streamed and logged checks below resume after the last one.
		baseSeq := int64(0)
		for _, event := range baseline {
			if event.Seq <= baseSeq {
				t.Fatalf("initial events are not ordered by sequence: %+v", baseline)
			}
			baseSeq = event.Seq
		}

		// Start the live event stream before the callback is pressed so the
		// event has to arrive over the WebSocket subscription.
		followCtx, followCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer followCancel()
		follow := exec.CommandContext(followCtx, hcBin, "events", "--follow", "--json", "--limit", "1", "--after", fmt.Sprintf("%d", baseSeq))
		follow.Env = append(os.Environ(), "HONEYCOMB_SOCKET="+socketPath)
		var followOut, followErr bytes.Buffer
		follow.Stdout = &followOut
		follow.Stderr = &followErr
		if err := follow.Start(); err != nil {
			t.Fatalf("start hc events --follow: %v", err)
		}
		followDone := make(chan error, 1)
		go func() { followDone <- follow.Wait() }()

		standIn.enqueueCallback("callback-e2e-1", 555, "alice", "-1001234", "hcb:escalation:approve:card-e2e")
		answer := standIn.waitForAnswer(t, "callback-e2e-1")
		if answer != "recorded approve on card-e2e" {
			t.Fatalf("callback answer = %q, want the recorded decision text", answer)
		}

		select {
		case err := <-followDone:
			if err != nil {
				t.Fatalf("hc events --follow failed: %v\nstdout: %s\nstderr: %s", err, followOut.String(), followErr.String())
			}
		case <-time.After(10 * time.Second):
			_ = follow.Process.Kill()
			t.Fatal("hc events --follow did not exit after receiving one event")
		}
		var streamed client.Event
		if err := json.Unmarshal(bytes.TrimSpace(followOut.Bytes()), &streamed); err != nil {
			t.Fatalf("decode followed event: %v\nstdout: %s", err, followOut.String())
		}
		if streamed.Type != "bot.decision" {
			t.Fatalf("followed event type = %q, want bot.decision", streamed.Type)
		}
		var decision map[string]any
		if err := json.Unmarshal(streamed.Payload, &decision); err != nil {
			t.Fatalf("decode bot.decision payload: %v", err)
		}
		if decision["action"] != "approve" || decision["cardId"] != "card-e2e" || decision["actorId"] != "555" {
			t.Fatalf("bot.decision payload = %v, want approve on card-e2e by 555", decision)
		}

		// The event log reports the same event and honours --after.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "events", "--after", fmt.Sprintf("%d", baseSeq), "--json")
		if code != exitOK {
			t.Fatalf("hc events after callback exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var logged []client.Event
		if err := json.Unmarshal([]byte(stdout), &logged); err != nil {
			t.Fatalf("decode logged events: %v", err)
		}
		if len(logged) == 0 || logged[0].Seq != streamed.Seq || logged[0].Type != "bot.decision" {
			t.Fatalf("logged events = %+v, want the streamed event first", logged)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "events", "--after", fmt.Sprintf("%d", streamed.Seq), "--json")
		if code != exitOK {
			t.Fatalf("hc events --after exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var later []client.Event
		if err := json.Unmarshal([]byte(stdout), &later); err != nil {
			t.Fatalf("decode later events: %v", err)
		}
		if len(later) != 0 {
			t.Fatalf("events --after %d = %+v, want none", streamed.Seq, later)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "events", "--limit", "1", "--after", fmt.Sprintf("%d", baseSeq))
		if code != exitOK {
			t.Fatalf("hc events text exit = %d, want 0\nstderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "bot.decision") || !strings.Contains(stdout, "card-e2e") {
			t.Fatalf("events text = %q, want the bot.decision line", stdout)
		}
	})
}
