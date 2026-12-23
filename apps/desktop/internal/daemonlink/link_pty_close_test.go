package daemonlink_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestPTYCloseReturnsBeforeTheDaemonAnswers checks closing a terminal does
// not hold the caller while the daemon is still being told to end its
// process, and that waiting for the close reports only once it is done.
func TestPTYCloseReturnsBeforeTheDaemonAnswers(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pty/pty-1" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			ctx := r.Context()
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
			}
		}
		if r.URL.Path != "/rpc" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case daemonlink.MethodPTYStart:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"id":"pty-1","path":"/pty/pty-1","cols":80,"rows":24}}`))
		case daemonlink.MethodPTYClose:
			arrived <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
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
	t.Cleanup(func() { _ = link.Close() })
	pty, _, err := link.StartPTY(context.Background(), daemonlink.PTYStart{}, daemonlink.PTYHandlers{})
	if err != nil {
		t.Fatalf("StartPTY: %v", err)
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		close(release)
	}()
	start := time.Now()
	if err := pty.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("Close took %v, want it to return without waiting for the daemon to answer pty.close", elapsed)
	}
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon was never told to close the terminal")
	}
	short, shortCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer shortCancel()
	if pty.WaitClosed(short) {
		t.Error("WaitClosed said the close finished before the daemon answered pty.close")
	}
	shortLink, shortLinkCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer shortLinkCancel()
	if link.WaitPTYCloses(shortLink) {
		t.Error("WaitPTYCloses said the closes finished before the daemon answered pty.close")
	}
	done, doneCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer doneCancel()
	if !pty.WaitClosed(done) {
		t.Error("WaitClosed did not finish after the daemon answered pty.close")
	}
	if !link.WaitPTYCloses(done) {
		t.Error("WaitPTYCloses did not finish after the daemon answered pty.close")
	}
}
