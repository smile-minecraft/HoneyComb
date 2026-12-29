package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestPairedDeviceMethodsKeepFileWritesOut pins the boundary of the allow-list:
// a paired device reads the files of a project and drives a terminal of one,
// and no method that changes a file, a project or a paired device is on it.
func TestPairedDeviceMethodsKeepFileWritesOut(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}
	for _, method := range []string{MethodProjectFiles, MethodProjectFileRead, MethodPTYStart, MethodPTYClose} {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() = missing %q", method)
		}
	}
	// A write of a file is named here as the shape a paired device must never
	// reach: a method the daemon does not serve today, and never will to a
	// device.
	for _, method := range []string{
		"project.file.write", "project.file.delete", "project.file.rename",
		MethodProjectRegister, MethodSessionDelete, MethodSessionRename,
		MethodPairingRevoke, MethodPluginCommand, MethodRemoteGatewaySet,
	} {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() = %q, want no method that changes a file, a project or a pairing", method)
		}
	}
	for _, method := range PairedDeviceMethods() {
		for _, word := range []string{"write", "delete", "remove", "rename", "upload", "install", "upsert", "register"} {
			if strings.Contains(method, word) {
				t.Errorf("PairedDeviceMethods() names %q, which reaches past reading", method)
			}
		}
	}
}

// TestRemoteClientReadsProjectFilesAndFileContent proves the typed helpers of
// the read model carry what the daemon serves and name no folder of the daemon.
func TestRemoteClientReadsProjectFilesAndFileContent(t *testing.T) {
	fixture := newRemoteFixture(t, "device-token")
	var seenFiles ProjectFilesParams
	if err := fixture.gateway.server.RegisterMethod(MethodProjectFiles, func(_ context.Context, params json.RawMessage) (any, error) {
		if err := json.Unmarshal(params, &seenFiles); err != nil {
			return nil, err
		}
		return ProjectFilesResult{
			ProjectID: seenFiles.ProjectID,
			Entries: []ProjectFileEntry{
				{Path: "beds", Dir: true},
				{Path: "beds/tulips.txt", Size: 7},
			},
			Truncated: true,
		}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(project.files) error = %v", err)
	}
	var seenRead ProjectFileReadParams
	if err := fixture.gateway.server.RegisterMethod(MethodProjectFileRead, func(_ context.Context, params json.RawMessage) (any, error) {
		if err := json.Unmarshal(params, &seenRead); err != nil {
			return nil, err
		}
		return ProjectFileContent{
			ProjectID: seenRead.ProjectID,
			Path:      seenRead.Path,
			Content:   "yellow\n",
			Size:      7,
		}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(project.file.read) error = %v", err)
	}
	var closedID string
	if err := fixture.gateway.server.RegisterMethod(MethodPTYClose, func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		closedID = p.ID
		return map[string]any{"ok": true, "id": p.ID}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(pty.close) error = %v", err)
	}

	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               fixture.server.URL,
		Token:                 fixture.token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	files, err := client.ProjectFiles(ctx, ProjectFilesParams{ProjectID: "proj-1", MaxEntries: 10, MaxDepth: 3})
	if err != nil {
		t.Fatalf("ProjectFiles() error = %v", err)
	}
	if seenFiles.ProjectID != "proj-1" || seenFiles.MaxEntries != 10 || seenFiles.MaxDepth != 3 {
		t.Fatalf("project.files params = %+v", seenFiles)
	}
	if files.ProjectID != "proj-1" || len(files.Entries) != 2 || !files.Entries[0].Dir || files.Entries[1].Size != 7 || !files.Truncated {
		t.Fatalf("ProjectFiles() = %+v", files)
	}
	for _, entry := range files.Entries {
		if strings.HasPrefix(entry.Path, "/") || strings.Contains(entry.Path, "\\") {
			t.Errorf("entry %q is no relative path", entry.Path)
		}
	}

	content, err := client.ProjectFileRead(ctx, ProjectFileReadParams{ProjectID: "proj-1", Path: "beds/tulips.txt", MaxBytes: 128})
	if err != nil {
		t.Fatalf("ProjectFileRead() error = %v", err)
	}
	if seenRead.Path != "beds/tulips.txt" || seenRead.MaxBytes != 128 {
		t.Fatalf("project.file.read params = %+v", seenRead)
	}
	if content.Content != "yellow\n" || content.Size != 7 || content.Binary || content.Truncated {
		t.Fatalf("ProjectFileRead() = %+v", content)
	}

	if err := client.ClosePTY(ctx, "pty-1"); err != nil {
		t.Fatalf("ClosePTY() error = %v", err)
	}
	if closedID != "pty-1" {
		t.Fatalf("pty.close carried id %q, want pty-1", closedID)
	}
	if err := client.ClosePTY(ctx, "  "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ClosePTY() without an id error = %v, want ErrInvalidConfig", err)
	}
}

// ptyStreamServer is the /pty/{id} side of the gateway in the small: it demands
// the device token, echoes what the client types back as output, answers a
// resize with a title frame and ends the stream with an exit frame when the
// client types "exit".
type ptyStreamServer struct {
	token string

	mu      sync.Mutex
	paths   []string
	resizes []string
}

// ServeHTTP serves one terminal stream.
func (s *ptyStreamServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	s.paths = append(s.paths, r.URL.Path)
	s.mu.Unlock()
	if r.URL.Path != "/pty/pty-1" {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageBinary:
			if strings.Contains(string(data), "exit") {
				frame, _ := json.Marshal(map[string]any{"type": "exit", "exitCode": 3})
				_ = conn.Write(ctx, websocket.MessageText, frame)
				return
			}
			if err := conn.Write(ctx, websocket.MessageBinary, append([]byte("echo:"), data...)); err != nil {
				return
			}
		case websocket.MessageText:
			var frame ptyTextFrame
			if err := json.Unmarshal(data, &frame); err != nil || frame.Type != "resize" {
				continue
			}
			s.mu.Lock()
			s.resizes = append(s.resizes, fmt.Sprintf("%dx%d", frame.Cols, frame.Rows))
			s.mu.Unlock()
			title, _ := json.Marshal(map[string]string{"type": "title", "title": fmt.Sprintf("%dx%d", frame.Cols, frame.Rows)})
			if err := conn.Write(ctx, websocket.MessageText, title); err != nil {
				return
			}
		}
	}
}

// seen reports the paths the client dialled and the resizes it sent.
func (s *ptyStreamServer) seen() ([]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...), append([]string(nil), s.resizes...)
}

// newPTYStreamFixture serves one terminal stream behind a device token.
func newPTYStreamFixture(t *testing.T, token string) (*ptyStreamServer, *httptest.Server) {
	t.Helper()
	stream := &ptyStreamServer{token: token}
	server := httptest.NewServer(stream)
	t.Cleanup(server.Close)
	return stream, server
}

// readPTYFor reads output of a stream until it names want, or fails the test.
func readPTYFor(t *testing.T, stream *PTYStream, want string) string {
	t.Helper()
	var output strings.Builder
	buf := make([]byte, 512)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("the terminal wrote %q, want it to name %q", output.String(), want)
		}
		done := make(chan struct{})
		var (
			n   int
			err error
		)
		go func() {
			n, err = stream.Read(buf)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Read of the terminal stream blocked")
		}
		if err != nil {
			t.Fatalf("Read of the terminal stream error = %v", err)
		}
		output.Write(buf[:n])
	}
	return output.String()
}

// TestRemoteClientDialPTYStreamsInputOutputAndResize proves the terminal stream
// of the client: it dials /pty/{id} of the same origin it reaches the event
// stream on, sends what the user typed, sends a resize, reports the title the
// program set and ends with the exit code of the program.
func TestRemoteClientDialPTYStreamsInputOutputAndResize(t *testing.T) {
	fake, server := newPTYStreamFixture(t, "device-token")
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	stream, err := client.DialPTY(ctx, "pty-1")
	if err != nil {
		t.Fatalf("DialPTY() error = %v", err)
	}
	if stream.ID() != "pty-1" {
		t.Fatalf("ID() = %q, want pty-1", stream.ID())
	}
	if err := stream.Write([]byte("hello")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if got := readPTYFor(t, stream, "echo:hello"); !strings.Contains(got, "echo:hello") {
		t.Fatalf("output = %q, want the echo of what was typed", got)
	}

	if err := stream.Resize(120, 40); err != nil {
		t.Fatalf("Resize() error = %v", err)
	}
	select {
	case ev, ok := <-stream.Events():
		if !ok {
			t.Fatal("the terminal stream ended before the resize was answered")
		}
		if ev.Kind != PTYEventTitle || ev.Title != "120x40" {
			t.Fatalf("event = %+v, want the title of the resize", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the title of the resize")
	}

	if err := stream.Write([]byte("exit")); err != nil {
		t.Fatalf("Write() of the exit command error = %v", err)
	}
	select {
	case ev, ok := <-stream.Events():
		if !ok {
			t.Fatal("the terminal stream ended before the exit code arrived")
		}
		if ev.Kind != PTYEventExit || ev.ExitCode != 3 {
			t.Fatalf("event = %+v, want the exit code of the program", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the exit of the program")
	}
	// The program is gone: the output of the stream ends with io.EOF.
	for drained := 0; ; drained++ {
		if drained > 32 {
			t.Fatal("the output of a terminal that ended never reported io.EOF")
		}
		if _, err := stream.Read(make([]byte, 8)); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("Read() after the exit error = %v, want io.EOF", err)
			}
			break
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := stream.Write([]byte("later")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Write() on a closed stream error = %v, want ErrClosed", err)
	}

	paths, resizes := fake.seen()
	if len(paths) != 1 || paths[0] != "/pty/pty-1" {
		t.Fatalf("the terminal stream was dialled at %v, want /pty/pty-1", paths)
	}
	if len(resizes) != 1 || resizes[0] != "120x40" {
		t.Fatalf("the resizes the daemon saw = %v, want 120x40", resizes)
	}
}

// TestRemoteClientDialPTYReportsARefusedTerminal proves the two refusals of the
// terminal stream: a credential the daemon does not accept, and a terminal it
// does not serve to this device.
func TestRemoteClientDialPTYReportsARefusedTerminal(t *testing.T) {
	_, server := newPTYStreamFixture(t, "device-token")
	ctx := context.Background()

	unknown, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = unknown.Close() })
	if _, err := unknown.DialPTY(ctx, "pty-2"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("DialPTY() of a terminal the daemon does not serve = %v, want a refusal", err)
	}
	if _, err := unknown.DialPTY(ctx, " "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("DialPTY() without an id error = %v, want ErrInvalidConfig", err)
	}

	wrong, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "other-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = wrong.Close() })
	if _, err := wrong.DialPTY(ctx, "pty-1"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("DialPTY() with a refused credential error = %v, want ErrUnauthorized", err)
	}
}

// TestRemoteClientOpenPTYClosesATerminalItCannotReach proves that a terminal
// the daemon started but the client cannot stream is closed again, so no shell
// is left running that nothing can reach.
func TestRemoteClientOpenPTYClosesATerminalItCannotReach(t *testing.T) {
	fixture := newRemoteFixture(t, "device-token")
	if err := fixture.gateway.server.RegisterMethod(MethodPTYStart, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"id": "pty-1", "path": "/pty/pty-1", "cols": 80, "rows": 24}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(pty.start) error = %v", err)
	}
	// The gateway of the fixture serves no terminal stream at all, so the
	// stream of the terminal it just started can not be opened.
	closed := make(chan string, 1)
	if err := fixture.gateway.server.RegisterMethod(MethodPTYClose, func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		closed <- p.ID
		return map[string]any{"ok": true, "id": p.ID}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(pty.close) error = %v", err)
	}

	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               fixture.server.URL,
		Token:                 fixture.token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	stream, session, err := client.OpenPTY(context.Background(), PTYStart{ProjectID: "proj-1"})
	if err == nil {
		_ = stream.Close()
		t.Fatal("OpenPTY() opened a terminal stream the daemon does not serve")
	}
	if session.ID != "pty-1" {
		t.Fatalf("OpenPTY() session = %+v, want the terminal the daemon started", session)
	}
	select {
	case id := <-closed:
		if id != "pty-1" {
			t.Fatalf("pty.close carried %q, want the terminal it could not stream", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenPTY() left the terminal it could not stream running")
	}
}

// TestPTYStreamTitleBurstNeverStallsRead proves that a burst of title frames
// when nobody drains Events() drops stale titles instead of blocking output
// reads or losing the final exit event.
func TestPTYStreamTitleBurstNeverStallsRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		for i := 0; i < 32; i++ {
			raw, _ := json.Marshal(map[string]any{"type": "title", "title": fmt.Sprintf("step-%d", i)})
			if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
				return
			}
		}
		if err := conn.Write(ctx, websocket.MessageBinary, []byte("after-burst")); err != nil {
			return
		}
		raw, _ := json.Marshal(map[string]any{"type": "exit", "exitCode": 0})
		_ = conn.Write(ctx, websocket.MessageText, raw)
	}))
	t.Cleanup(server.Close)

	rc, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = rc.Close() })

	stream, err := rc.DialPTY(context.Background(), "pty-burst")
	if err != nil {
		t.Fatalf("DialPTY() error = %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() })

	buf := make([]byte, 64)
	n, err := stream.Read(buf)
	if err != nil {
		t.Fatalf("Read() after title burst error = %v", err)
	}
	if string(buf[:n]) != "after-burst" {
		t.Fatalf("Read() = %q, want %q", string(buf[:n]), "after-burst")
	}
	sawExit := false
	for ev := range stream.Events() {
		if ev.Kind == PTYEventExit && ev.ExitCode == 0 {
			sawExit = true
		}
	}
	if !sawExit {
		t.Fatal("Events() dropped PTYEventExit after title burst")
	}
}
