package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTheRPCBodyLimitIsTheServersToSet pins the request body size: a server
// given no size reads DefaultMaxBodyBytes and refuses more, and a server raised
// for the local socket reads a message that carries images and hands it to the
// method whole.
func TestTheRPCBodyLimitIsTheServersToSet(t *testing.T) {
	const raised = 16 << 20
	// A body larger than the default and well inside the raised limit.
	blob := strings.Repeat("x", 1<<20+512<<10)
	for _, testCase := range []struct {
		name     string
		config   ServerConfig
		accepted bool
	}{
		{name: "default", config: ServerConfig{}, accepted: false},
		{name: "raised", config: ServerConfig{MaxBodyBytes: raised}, accepted: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			srv, err := NewServer(testCase.config)
			if err != nil {
				t.Fatalf("NewServer: %v", err)
			}
			srv.RegisterMethod("test.measure", func(_ context.Context, params json.RawMessage) (any, error) {
				var p struct {
					Blob string `json:"blob"`
				}
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, err
				}
				return map[string]int{"bytes": len(p.Blob)}, nil
			})
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()

			status, env := postRPC(t, ts.URL+"/rpc", "test.measure", map[string]any{"blob": blob}, nil)
			if !testCase.accepted {
				if status != http.StatusBadRequest || env.Error == nil {
					t.Fatalf("status=%d env=%+v, want a refusal of a body over the default limit", status, env)
				}
				if strings.Contains(string(env.Result), "bytes") {
					t.Fatalf("result=%s, want nothing served", env.Result)
				}
				return
			}
			if status != http.StatusOK || env.Error != nil {
				t.Fatalf("status=%d env=%+v, want the raised server to serve the body", status, env)
			}
			var got map[string]int
			if err := json.Unmarshal(env.Result, &got); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if got["bytes"] != len(blob) {
				t.Fatalf("bytes=%d, want the %d that were posted", got["bytes"], len(blob))
			}
		})
	}
}

// TestTheDefaultBodyLimitStaysASmallOne pins that a server with no configured
// size keeps the conservative default: a paired device never posts more than
// DefaultMaxBodyBytes.
func TestTheDefaultBodyLimitStaysASmallOne(t *testing.T) {
	srv, err := NewServer(ServerConfig{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if srv.maxBodyBytes != DefaultMaxBodyBytes {
		t.Fatalf("maxBodyBytes = %d, want %d", srv.maxBodyBytes, DefaultMaxBodyBytes)
	}
}
