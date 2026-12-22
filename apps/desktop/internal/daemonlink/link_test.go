package daemonlink_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// seed fills a fresh daemon with one project, a plan with three tasks, a
// session with a message and a notification.
func seed(t *testing.T, link *daemonlink.Link, root string) (daemonlink.Project, daemonlink.Session) {
	t.Helper()
	ctx := daemontest.Context(t)
	var project daemonlink.Project
	if err := link.Call(ctx, daemonlink.MethodProjectRegister, map[string]string{"name": "HoneyComb", "rootPath": root}, &project); err != nil {
		t.Fatalf("project.register: %v", err)
	}
	var plan daemonlink.Work
	if err := link.Call(ctx, daemonlink.MethodWorkCreate, map[string]any{"projectId": project.ID, "kind": "plan", "title": "Studio M6"}, &plan); err != nil {
		t.Fatalf("work.create plan: %v", err)
	}
	for _, title := range []string{"Real file tree", "Native terminal", "Theme import"} {
		var task daemonlink.Work
		if err := link.Call(ctx, daemonlink.MethodWorkCreate, map[string]any{"projectId": project.ID, "parentId": plan.WorkID, "title": title}, &task); err != nil {
			t.Fatalf("work.create %s: %v", title, err)
		}
		if title == "Native terminal" {
			status, owner := "in_progress", "claude-code"
			if err := link.Call(ctx, daemonlink.MethodWorkUpdate, map[string]any{"workId": task.WorkID, "expectedVersion": task.Version, "status": status, "owner": owner}, nil); err != nil {
				t.Fatalf("work.update: %v", err)
			}
		}
	}
	var session daemonlink.Session
	if err := link.Call(ctx, daemonlink.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "studio-m6", "running": true}, &session); err != nil {
		t.Fatalf("session.create: %v", err)
	}
	if _, err := link.Send(ctx, session.ID, "第一則訊息"); err != nil {
		t.Fatalf("session.send: %v", err)
	}
	if err := link.Call(ctx, daemonlink.MethodNotificationsPush, map[string]any{"title": "Review ready", "projectId": project.ID, "level": "warning"}, nil); err != nil {
		t.Fatalf("notifications.push: %v", err)
	}
	return project, session
}

func dial(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: socket}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// TestLinkLoadsTheRealDaemonAndFollowsItsEvents runs a real honeycombd on a
// temporary data dir and unix socket, seeds it through JSON-RPC, and checks
// the snapshot, the pane conversions and the live event stream.
func TestLinkLoadsTheRealDaemonAndFollowsItsEvents(t *testing.T) {
	daemon := daemontest.Start(t)
	link := dial(t, daemon.Socket)
	project, session := seed(t, link, t.TempDir())

	snap, err := link.Load(daemontest.Context(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !snap.Health.OK || len(snap.Missing) != 0 {
		t.Fatalf("health = %+v missing = %v", snap.Health, snap.Missing)
	}
	if len(snap.Projects) != 1 || len(snap.Work) != 4 || len(snap.Sessions) != 1 || len(snap.Bots) != 0 || len(snap.Notifications) != 1 {
		t.Fatalf("snapshot sizes: projects %d work %d sessions %d bots %d notifications %d",
			len(snap.Projects), len(snap.Work), len(snap.Sessions), len(snap.Bots), len(snap.Notifications))
	}
	if snap.Badge.TotalUnread != 1 || snap.Badge.ByProject[project.ID] != 1 {
		t.Fatalf("badge = %+v", snap.Badge)
	}

	ws := snap.Workspace()
	if len(ws.Projects) != 1 || ws.Projects[0].Name != "HoneyComb" || len(ws.Sessions) != 1 || ws.Sessions[0].Tier != protocol.TierLead {
		t.Fatalf("workspace = %+v", ws)
	}
	items := daemonlink.WorkItems(snap.Work, project.ID)
	if len(items) != 3 || items[0].PlanID == "" {
		t.Fatalf("work items = %+v", items)
	}
	hex, ok := daemonlink.HexMap(snap.Work, project.ID, time.Now())
	if !ok || hex.PlanTitle != "Studio M6" || len(hex.Tiles) != 3 {
		t.Fatalf("hex map = %+v", hex)
	}
	if err := hex.Validate(); err != nil {
		t.Fatalf("hex map is invalid: %v", err)
	}
	var withBee int
	for _, tile := range hex.Tiles {
		if tile.Bee != nil {
			withBee++
		}
	}
	if withBee != 1 {
		t.Fatalf("tiles with a bee = %d, want the one in progress", withBee)
	}
	messages, err := link.Messages(daemontest.Context(t), session.ID)
	if err != nil || len(messages) != 1 || daemonlink.Message(messages[0]).Text != "第一則訊息" {
		t.Fatalf("messages = %+v, %v", messages, err)
	}

	last, err := link.LastSeq(daemontest.Context(t))
	if err != nil || last == 0 {
		t.Fatalf("LastSeq = %d, %v", last, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events := link.Subscribe(ctx, last)
	if _, err := link.Send(daemontest.Context(t), session.ID, "live"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case ev := <-events:
		if ev.Type != "session.message" || ev.Seq <= last {
			t.Fatalf("first live event = %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("no live event arrived")
	}
}

// TestLinkReconnectsAfterADaemonRestart stops the daemon and starts a new one
// on the same data dir and socket; the event stream resumes by itself.
func TestLinkReconnectsAfterADaemonRestart(t *testing.T) {
	first := daemontest.Start(t)
	link := dial(t, first.Socket)
	_, session := seed(t, link, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	events := link.Subscribe(ctx, 1<<40)
	first.Stop()
	second := daemontest.StartIn(t, daemontest.Binary(t), first.DataDir, first.Socket)
	_ = second
	// The new daemon numbers its events from one again, so a stream resumed
	// past the old sequence reads nothing until it is asked from zero.
	health, err := link.Health(daemontest.Context(t))
	if err != nil || !health.OK {
		t.Fatalf("health after restart = %+v, %v", health, err)
	}
	messages, err := link.Messages(daemontest.Context(t), session.ID)
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages after restart = %d, %v", len(messages), err)
	}
	fresh := link.Subscribe(ctx, 0)
	if _, err := link.Send(daemontest.Context(t), session.ID, "after restart"); err != nil {
		t.Fatalf("send after restart: %v", err)
	}
	for {
		select {
		case ev := <-fresh:
			if ev.Type == "session.message" {
				return
			}
		case <-events:
		case <-ctx.Done():
			t.Fatal("the resumed stream delivered nothing after the restart")
		}
	}
}

// TestPTYRoundTripOnTheRealDaemon opens a shell through pty.start and the
// gateway /pty socket, types into it, resizes it and reads it back through
// the terminal screen model.
func TestPTYRoundTripOnTheRealDaemon(t *testing.T) {
	daemon := daemontest.Start(t)
	link := dial(t, daemon.Socket)
	var mu sync.Mutex
	var out strings.Builder
	exited := make(chan int, 1)
	pty, session, err := link.StartPTY(daemontest.Context(t), daemonlink.PTYStart{Command: "/bin/sh", Dir: t.TempDir(), Cols: 80, Rows: 24}, daemonlink.PTYHandlers{
		Output: func(b []byte) {
			mu.Lock()
			out.Write(b)
			mu.Unlock()
		},
		Exit: func(code int) { exited <- code },
	})
	if err != nil {
		t.Fatalf("StartPTY: %v", err)
	}
	defer pty.Close()
	if session.Cols != 80 || pty.ID() != session.ID {
		t.Fatalf("session = %+v", session)
	}
	if err := pty.Resize(132, 43); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if err := pty.Write([]byte("stty size; printf 'pty-%s\\n' ok\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		text := out.String()
		mu.Unlock()
		if strings.Contains(text, "43 132") && strings.Contains(text, "pty-ok") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal output = %q", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := pty.Write([]byte("exit 3\n")); err != nil {
		t.Fatalf("Write exit: %v", err)
	}
	select {
	case code := <-exited:
		if code != 3 {
			t.Fatalf("exit code = %d, want 3", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the shell never reported its exit")
	}
}

// TestPTYProtocolAgainstAFakeGateway pins the wire format: binary input,
// text resize frames, binary output, and the exit control frame.
func TestPTYProtocolAgainstAFakeGateway(t *testing.T) {
	resized := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rpc" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"id":"pty-9","path":"/pty/pty-9","cols":80,"rows":24}}`))
			return
		}
		if r.URL.Path != "/pty/pty-9" {
			http.NotFound(w, r)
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
			if typ == websocket.MessageText {
				resized <- string(data)
				continue
			}
			_ = conn.Write(ctx, websocket.MessageBinary, append([]byte("echo:"), data...))
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"title","title":"sh"}`))
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"exit","exitCode":0}`))
			return
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	hostname, port, _ := strings.Cut(host, ":")
	var portNumber int
	for _, c := range port {
		portNumber = portNumber*10 + int(c-'0')
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: hostname, Port: portNumber}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	output := make(chan string, 1)
	titles := make(chan string, 1)
	exit := make(chan int, 1)
	pty, _, err := link.StartPTY(context.Background(), daemonlink.PTYStart{}, daemonlink.PTYHandlers{
		Output: func(b []byte) { output <- string(b) },
		Title:  func(s string) { titles <- s },
		Exit:   func(code int) { exit <- code },
	})
	if err != nil {
		t.Fatalf("StartPTY: %v", err)
	}
	if err := pty.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	if got := <-resized; got != `{"cols":100,"rows":30,"type":"resize"}` {
		t.Fatalf("resize frame = %s", got)
	}
	if err := pty.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if got := <-output; got != "echo:ls\r" {
		t.Fatalf("output = %q", got)
	}
	if got := <-titles; got != "sh" {
		t.Fatalf("title = %q", got)
	}
	if got := <-exit; got != 0 {
		t.Fatalf("exit = %d", got)
	}
	if err := pty.Resize(0, 10); err == nil {
		t.Fatal("a zero-column resize was accepted")
	}
}

// TestACallMayOutliveTheDefaultTimeout pins that a caller who grants more time
// gets it, and one who names none is still bounded.
func TestACallMayOutliveTheDefaultTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(server.Close)
	hostname, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: hostname, Port: number}, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	if err := link.Call(context.Background(), "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call without a deadline = %v, want the timeout of the link", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := link.Call(ctx, "slow", nil, nil); err != nil {
		t.Errorf("a call with time left = %v", err)
	}
}
