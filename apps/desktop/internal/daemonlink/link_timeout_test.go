package daemonlink_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// delayServer answers one RPC after delay, slowly enough to outlast a short
// link timeout.
func delayServer(t *testing.T, delay time.Duration) app.Endpoint {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(delay)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("server listens on %v", server.Listener.Addr())
	}
	return app.Endpoint{Host: address.IP.String(), Port: address.Port}
}

// TestAnRPCOutlivesTheLinkTimeoutWhileItsContextWaits checks the timeout
// given to Dial bounds connecting and calls that set no deadline of their
// own, not a call that brought a longer deadline: a long removal is not cut
// short by the short timeout the link was made with.
func TestAnRPCOutlivesTheLinkTimeoutWhileItsContextWaits(t *testing.T) {
	endpoint := delayServer(t, 250*time.Millisecond)
	link, err := daemonlink.Dial(endpoint, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	var out struct {
		OK bool `json:"ok"`
	}
	if err := link.Call(ctx, "health", nil, &out); err != nil {
		t.Fatalf("Call with a context longer than the link timeout: %v", err)
	}
	if !out.OK {
		t.Error("the slow answer was not decoded")
	}
}

// TestAnRPCStopsWhenItsOwnContextRunsOut checks a call whose context runs out
// first fails at that deadline with context.DeadlineExceeded.
func TestAnRPCStopsWhenItsOwnContextRunsOut(t *testing.T) {
	endpoint := delayServer(t, 400*time.Millisecond)
	link, err := daemonlink.Dial(endpoint, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = link.Call(ctx, "health", nil, nil)
	if err == nil {
		t.Fatal("Call with a short deadline succeeded on a slow answer")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Errorf("Call took %v, want it to stop with its context", elapsed)
	}
}

// TestAnRPCWithoutADeadlineIsBoundedByTheLinkTimeout checks a call that sets
// no deadline of its own is still bounded by the timeout Dial was given.
func TestAnRPCWithoutADeadlineIsBoundedByTheLinkTimeout(t *testing.T) {
	endpoint := delayServer(t, 350*time.Millisecond)
	link, err := daemonlink.Dial(endpoint, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	start := time.Now()
	err = link.Call(context.Background(), "health", nil, nil)
	if err == nil {
		t.Fatal("Call without a deadline waited out the slow answer")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Errorf("Call took %v, want about the link timeout", elapsed)
	}
}
