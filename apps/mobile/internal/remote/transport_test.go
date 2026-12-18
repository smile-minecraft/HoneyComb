package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is the fixed timestamp used by the remote test fixtures.
var testTime = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

// mustParseURL parses a raw URL or fails the test.
func mustParseURL(t *testing.T, raw string) url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return *parsed
}

// testEvent builds one valid protocol event.
func testEvent(t *testing.T, seq int64, kind string) protocol.Event {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"kind": kind})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return protocol.Event{
		Seq:       seq,
		EventID:   fmt.Sprintf("evt-%d", seq),
		Kind:      kind,
		Payload:   payload,
		CreatedAt: testTime,
	}
}

func TestNewStreamRequest(t *testing.T) {
	token, err := NewAuthToken("pairing-session", "credential-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	secure, err := ValidateEndpoint("wss://broker.tailnet.ts.net/stream", Policy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint: %v", err)
	}
	loopback, err := ValidateEndpoint("http://127.0.0.1:8443/stream", Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint: %v", err)
	}
	plaintextRemote := Endpoint{URL: mustParseURL(t, "http://broker.tailnet.ts.net/stream")}

	cases := []struct {
		name     string
		req      StreamRequest
		wantURL  string
		wantAuth string
		wantErr  error
	}{
		{
			name:     "secure stream carries last seq and credential",
			req:      StreamRequest{Endpoint: secure, LastSeq: 12, Token: token},
			wantURL:  "https://broker.tailnet.ts.net/stream?last_seq=12",
			wantAuth: "Bearer credential-token",
		},
		{
			name:    "first subscription asks for no replay",
			req:     StreamRequest{Endpoint: secure},
			wantURL: "https://broker.tailnet.ts.net/stream",
		},
		{
			name:    "loopback test stream without credential",
			req:     StreamRequest{Endpoint: loopback, LastSeq: 2},
			wantURL: "http://127.0.0.1:8443/stream?last_seq=2",
		},
		{
			name:    "zero endpoint",
			req:     StreamRequest{},
			wantErr: ErrInvalidEndpoint,
		},
		{
			name:    "plaintext remote endpoint",
			req:     StreamRequest{Endpoint: plaintextRemote},
			wantErr: ErrInsecureEndpoint,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request, err := newStreamRequest(context.Background(), tc.req)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("newStreamRequest error = %v, want %v", err, tc.wantErr)
				}
				if request != nil {
					t.Fatal("newStreamRequest returned a request despite the error")
				}
				return
			}
			if err != nil {
				t.Fatalf("newStreamRequest unexpected error: %v", err)
			}
			if request.Method != "GET" {
				t.Errorf("method = %q, want GET", request.Method)
			}
			if got := request.URL.String(); got != tc.wantURL {
				t.Errorf("url = %q, want %q", got, tc.wantURL)
			}
			if got := request.Header.Get("Authorization"); got != tc.wantAuth {
				t.Errorf("Authorization = %q, want %q", got, tc.wantAuth)
			}
			if got := request.Header.Get("Accept"); got != "text/event-stream" {
				t.Errorf("Accept = %q, want text/event-stream", got)
			}
		})
	}
}

func TestDecodeEventLine(t *testing.T) {
	valid := testEvent(t, 3, "work.updated")
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	invalid, err := json.Marshal(protocol.Event{CreatedAt: testTime})
	if err != nil {
		t.Fatalf("marshal invalid event: %v", err)
	}

	cases := []struct {
		name    string
		line    string
		wantOK  bool
		wantErr bool
		wantSeq int64
		wantID  string
	}{
		{name: "blank line", line: ""},
		{name: "comment line", line: ": keepalive"},
		{name: "event field", line: "event: work.updated"},
		{name: "id field", line: "id: 3"},
		{name: "empty data field", line: "data:   "},
		{name: "malformed json", line: "data: {not json", wantErr: true},
		{name: "invalid event", line: "data: " + string(invalid), wantErr: true},
		{name: "valid event", line: "data: " + string(encoded), wantOK: true, wantSeq: 3, wantID: valid.EventID},
		{name: "carriage return", line: "data: " + string(encoded) + "\r", wantOK: true, wantSeq: 3, wantID: valid.EventID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event, ok, err := decodeEventLine(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatal("decodeEventLine accepted an invalid line")
				}
				if ok {
					t.Fatal("decodeEventLine reported a usable event for an invalid line")
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeEventLine unexpected error: %v", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("ok = %t, want %t", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if event.Seq != tc.wantSeq {
				t.Errorf("Seq = %d, want %d", event.Seq, tc.wantSeq)
			}
			if event.EventID != tc.wantID {
				t.Errorf("EventID = %q, want %q", event.EventID, tc.wantID)
			}
		})
	}
}

func TestSSEStreamNext(t *testing.T) {
	event := testEvent(t, 4, "work.updated")
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	body := ": keepalive\n\nevent: work.updated\ndata: " + string(encoded) + "\n\n: trailing comment\n"
	reader := strings.NewReader(body)
	stream := &sseStream{body: io.NopCloser(reader), scanner: newEventScanner(reader)}
	ctx := context.Background()

	got, err := stream.Next(ctx)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if got.Seq != event.Seq || got.EventID != event.EventID {
		t.Fatalf("Next returned %+v, want %+v", got, event)
	}
	if _, err := stream.Next(ctx); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("Next after the last event = %v, want %v", err, ErrStreamClosed)
	}
	for i := 0; i < 2; i++ {
		if err := stream.Close(); err != nil {
			t.Fatalf("Close call %d: %v", i+1, err)
		}
	}
}

func TestSSEStreamNextHonoursCanceledContext(t *testing.T) {
	reader := strings.NewReader("data: {}\n")
	stream := &sseStream{body: io.NopCloser(reader), scanner: newEventScanner(reader)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := stream.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Next on a canceled context = %v, want %v", err, context.Canceled)
	}
}
