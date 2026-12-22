package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestSubscribersLearnAboutAGap asks every client for events that are gone.
func TestSubscribersLearnAboutAGap(t *testing.T) {
	source := gateway.NewBoundedEventSource(gateway.EventLogLimits{MaxEvents: 5})
	server, err := gateway.NewServer(gateway.ServerConfig{Events: source})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		source.Append(gateway.GatewayEvent{Type: "tick", Payload: json.RawMessage(`{}`)})
	}
	inProcess, err := NewInProcessClient(InProcessConfig{Server: server, Events: source})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	t.Cleanup(web.Close)
	remote, err := NewRemoteClient(RemoteConfig{BaseURL: web.URL, Token: "device-token", AllowInsecureLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, subject := range map[string]HoneyCombClient{"in process": inProcess, "remote": remote} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { _ = subject.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			stream, err := subject.Subscribe(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if first := <-stream; first.Type != protocol.EventLogTruncatedType {
				t.Fatalf("first event = %+v", first)
			}
			for want := int64(16); want <= 20; want++ {
				if event := <-stream; event.Seq != want || event.Type != "tick" {
					t.Fatalf("event = %+v, want %d", event, want)
				}
			}
		})
	}
}

// TestAnInProcessSubscriberComesBack falls behind and still sees everything.
func TestAnInProcessSubscriberComesBack(t *testing.T) {
	source := gateway.NewMemoryEventSource()
	server, err := gateway.NewServer(gateway.ServerConfig{Events: source})
	if err != nil {
		t.Fatal(err)
	}
	subject, err := NewInProcessClient(InProcessConfig{Server: server, Events: source})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subject.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := subject.Subscribe(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	const total = 9000
	for i := 0; i < total; i++ {
		source.Append(gateway.GatewayEvent{Type: "tick"})
	}
	for want := int64(1); want <= total; want++ {
		if event := <-stream; event.Seq != want {
			t.Fatalf("event = %+v, want %d", event, want)
		}
	}
}

// TestAWorkingConnectionForgivesEarlierFailures cuts every connection after one
// event. Each of them worked, so the retries never add up to giving up.
func TestAWorkingConnectionForgivesEarlierFailures(t *testing.T) {
	const total = 6
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last, err := strconv.ParseInt(r.URL.Query().Get("last_seq"), 10, 64)
		if err != nil {
			http.Error(w, "no cursor", http.StatusBadRequest)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if last < total {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"seq":%d,"type":"tick"}`, last+1)))
		}
	}))
	t.Cleanup(web.Close)
	remote, err := NewRemoteClient(RemoteConfig{
		BaseURL: web.URL, Token: "device-token", AllowInsecureLoopback: true,
		Reconnect: ReconnectPolicy{MinDelay: time.Millisecond, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for want := int64(1); want <= total; want++ {
		if event, ok := <-stream; !ok || event.Seq != want {
			t.Fatalf("event = %+v (open: %v), want %d", event, ok, want)
		}
	}
	if event, ok := <-stream; ok {
		t.Fatalf("event = %+v, want the end after three empty connections", event)
	}
}
