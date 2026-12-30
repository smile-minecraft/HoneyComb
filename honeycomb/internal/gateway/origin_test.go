package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rpcBody is one well-formed call of a method the gateway serves without a
// credential, so a request that passes the origin and content-type checks is
// answered instead of refused.
const rpcBody = `{"jsonrpc":"2.0","id":1,"method":"gateway.ping","params":{}}`

// postRaw sends one RPC body with the given headers and reports the status the
// gateway answered with. It is the raw form of postRPC: the header under test
// decides the answer, so nothing is filled in for it.
func postRaw(t *testing.T, url, body string, headers map[string]string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func TestRPCRefusesACrossOriginRequest(t *testing.T) {
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource()})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	self := strings.TrimPrefix(ts.URL, "http://")

	cases := []struct {
		name   string
		origin string
		want   int
	}{
		{"no origin, which is not a page in a browser", "", http.StatusOK},
		{"the origin of the gateway itself", ts.URL, http.StatusOK},
		{"the host of the gateway, written in capitals", "http://" + strings.ToUpper(self), http.StatusOK},
		{"a page on another host", "https://evil.example", http.StatusForbidden},
		{"the same host over another port", "http://" + hostOnly(self), http.StatusForbidden},
		{"the opaque origin of a sandboxed frame", "null", http.StatusForbidden},
		{"a value that is no origin at all", "not an origin", http.StatusForbidden},
		{"a scheme that is not http", "file://" + self, http.StatusForbidden},
	}
	for _, tc := range cases {
		headers := map[string]string{"Content-Type": "application/json"}
		if tc.origin != "" {
			headers["Origin"] = tc.origin
		}
		if got := postRaw(t, ts.URL+"/rpc", rpcBody, headers); got != tc.want {
			t.Fatalf("%s (Origin %q): status = %d, want %d", tc.name, tc.origin, got, tc.want)
		}
	}
}

// hostOnly drops the port of a host:port, so a case can name the same host over
// the port a browser assumes.
func hostOnly(hostport string) string {
	if index := strings.LastIndex(hostport, ":"); index > 0 {
		return hostport[:index]
	}
	return hostport
}

func TestRPCRequiresAJSONBody(t *testing.T) {
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource()})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	calls := 0
	if err := srv.RegisterMethod("test.count", func(ctx context.Context, params json.RawMessage) (any, error) {
		calls++
		return map[string]bool{"ok": true}, nil
	}); err != nil {
		t.Fatalf("register the counting method: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	body := `{"jsonrpc":"2.0","id":1,"method":"test.count","params":{}}`

	cases := []struct {
		name        string
		contentType string
		extra       map[string]string
		want        int
	}{
		{"the JSON the RPC route reads", "application/json", nil, http.StatusOK},
		{"JSON with the charset a client adds", "application/json; charset=utf-8", nil, http.StatusOK},
		{"the text/plain a simple cross-site fetch sends", "text/plain;charset=UTF-8", nil, http.StatusUnsupportedMediaType},
		{"the form a cross-site post carries", "application/x-www-form-urlencoded", nil, http.StatusUnsupportedMediaType},
		{"a multipart form", "multipart/form-data; boundary=honeycomb", nil, http.StatusUnsupportedMediaType},
		{"a content type that does not parse", "application/", nil, http.StatusUnsupportedMediaType},
		{"no content type from a browser", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusUnsupportedMediaType},
		{"no content type from a local tool", "", nil, http.StatusOK},
	}
	for _, tc := range cases {
		headers := map[string]string{}
		if tc.contentType != "" {
			headers["Content-Type"] = tc.contentType
		}
		for name, value := range tc.extra {
			headers[name] = value
		}
		if got := postRaw(t, ts.URL+"/rpc", body, headers); got != tc.want {
			t.Fatalf("%s (Content-Type %q): status = %d, want %d", tc.name, tc.contentType, got, tc.want)
		}
	}
	// Only the calls that may carry a JSON body reached the method: a refused
	// request is never dispatched, whatever it carries.
	if calls != 3 {
		t.Fatalf("the method ran %d times, want the 3 allowed calls only", calls)
	}
}

func TestEventsRefusesACrossOriginRequest(t *testing.T) {
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource()})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	cases := []struct {
		name   string
		origin string
		want   int
	}{
		{"no origin", "", http.StatusOK},
		{"the origin of the gateway itself", ts.URL, http.StatusOK},
		{"a page on another host", "https://evil.example", http.StatusForbidden},
		{"the opaque origin of a sandboxed frame", "null", http.StatusForbidden},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/events", nil)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("get %s: %v", tc.name, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", tc.name, err)
		}
		if resp.StatusCode != tc.want {
			t.Fatalf("%s (Origin %q): status = %d, want %d", tc.name, tc.origin, resp.StatusCode, tc.want)
		}
		if tc.want == http.StatusForbidden && strings.Contains(string(body), `"seq"`) {
			t.Fatalf("%s: the refused answer carries events: %q", tc.name, body)
		}
	}
}

func TestServeBoundsHowLongARequestMayTakeToAnnounceItself(t *testing.T) {
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource()})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	httpSrv := srv.httpServer()
	if httpSrv.Handler == nil {
		t.Fatal("the server Serve runs has no handler")
	}
	if httpSrv.ReadHeaderTimeout != defaultReadHeaderTimeout {
		t.Fatalf("ReadHeaderTimeout = %v, want %v", httpSrv.ReadHeaderTimeout, defaultReadHeaderTimeout)
	}
	if httpSrv.ReadHeaderTimeout <= 0 {
		t.Fatal("a request that never sends its headers would hold the connection for ever")
	}
}
