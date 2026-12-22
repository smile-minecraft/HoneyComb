package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// fakePairingDaemon answers pairing.exchange over plaintext loopback.
type fakePairingDaemon struct {
	mu       sync.Mutex
	requests []recordedRequest
	answer   any
	rpcError *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	status int
}

type recordedRequest struct {
	Path   string
	Auth   string
	Method string
	Params map[string]string
}

func newFakePairingDaemon(t *testing.T, daemon *fakePairingDaemon) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		daemon.mu.Lock()
		defer daemon.mu.Unlock()
		recorded := recordedRequest{Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
		var envelope struct {
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&envelope)
		recorded.Method = envelope.Method
		recorded.Params = envelope.Params
		daemon.requests = append(daemon.requests, recorded)
		if daemon.status != 0 {
			w.WriteHeader(daemon.status)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": 1}
		switch {
		case daemon.rpcError != nil:
			response["error"] = daemon.rpcError
		case daemon.answer != nil:
			response["result"] = daemon.answer
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestPairTradesCodeOverTheValidatedOrigin(t *testing.T) {
	daemon := &fakePairingDaemon{answer: map[string]any{
		"token":      "device-token-secret",
		"deviceId":   "device-1",
		"deviceName": "phone",
	}}
	server := newFakePairingDaemon(t, daemon)
	endpoint, err := ValidateEndpoint(server.URL+"/ignored/path?leak=1#frag", Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	token, result, err := Pair(context.Background(), PairOptions{
		Endpoint:   endpoint,
		Code:       " 123456 ",
		DeviceName: "phone",
	})
	if err != nil {
		t.Fatalf("Pair() error = %v", err)
	}
	if token.IsZero() {
		t.Fatal("Pair() returned the zero token")
	}
	header, err := token.AuthorizationHeader()
	if err != nil {
		t.Fatalf("AuthorizationHeader() error = %v", err)
	}
	if header != "Bearer device-token-secret" {
		t.Errorf("AuthorizationHeader() = %q", header)
	}
	if result.DeviceID != "device-1" || result.DeviceName != "phone" {
		t.Errorf("Pair() result = %+v", result)
	}
	daemon.mu.Lock()
	defer daemon.mu.Unlock()
	if len(daemon.requests) != 1 {
		t.Fatalf("daemon received %d requests, want 1", len(daemon.requests))
	}
	recorded := daemon.requests[0]
	if recorded.Path != "/rpc" {
		t.Errorf("request path = %q, want /rpc on the endpoint origin", recorded.Path)
	}
	if recorded.Auth != "" {
		t.Errorf("pairing sent Authorization = %q, want none", recorded.Auth)
	}
	if recorded.Method != "pairing.exchange" {
		t.Errorf("method = %q, want pairing.exchange", recorded.Method)
	}
	if recorded.Params["code"] != "123456" || recorded.Params["deviceName"] != "phone" {
		t.Errorf("params = %v", recorded.Params)
	}
}

func TestPairRefusesAnInsecureEndpointWithoutThePolicy(t *testing.T) {
	daemon := &fakePairingDaemon{answer: map[string]any{"token": "device-token-secret"}}
	server := newFakePairingDaemon(t, daemon)
	endpoint, err := ValidateEndpoint(server.URL, Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	unchecked := Endpoint{URL: endpoint.URL}
	if _, _, err := Pair(context.Background(), PairOptions{Endpoint: unchecked, Code: "123456"}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrInsecureEndpoint)
	}
	if len(daemon.requests) != 0 {
		t.Fatalf("refused Pair() sent %d requests", len(daemon.requests))
	}
}

func TestPairRequiresAnEndpointAndACode(t *testing.T) {
	if _, _, err := Pair(context.Background(), PairOptions{Code: "123456"}); !errors.Is(err, ErrInvalidEndpoint) {
		t.Errorf("Pair() without endpoint error = %v, want %v", err, ErrInvalidEndpoint)
	}
	endpoint, err := ValidateEndpoint("http://127.0.0.1:7788", Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	if _, _, err := Pair(context.Background(), PairOptions{Endpoint: endpoint, Code: "   "}); !errors.Is(err, ErrMissingToken) {
		t.Errorf("Pair() without code error = %v, want %v", err, ErrMissingToken)
	}
}

func TestPairReportsADaemonRefusal(t *testing.T) {
	daemon := &fakePairingDaemon{rpcError: &struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: -32001, Message: "pairing code expired"}}
	server := newFakePairingDaemon(t, daemon)
	endpoint, err := ValidateEndpoint(server.URL, Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	_, _, err = Pair(context.Background(), PairOptions{Endpoint: endpoint, Code: "123456"})
	if !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("Pair() error = %v, want %v", err, client.ErrUnauthorized)
	}
	if !strings.Contains(err.Error(), "pairing code expired") {
		t.Errorf("Pair() error = %v, want the daemon message", err)
	}
}

func TestPairMapsTheGatewayLockout(t *testing.T) {
	daemon := &fakePairingDaemon{rpcError: &struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: -32001, Message: "gateway: too many wrong pairing codes"}}
	server := newFakePairingDaemon(t, daemon)
	endpoint, err := ValidateEndpoint(server.URL, Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	_, _, err = Pair(context.Background(), PairOptions{Endpoint: endpoint, Code: "123456"})
	if !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrTooManyAttempts)
	}
}

func TestPairReportsAnEmptyTokenAnswer(t *testing.T) {
	daemon := &fakePairingDaemon{answer: map[string]any{"deviceId": "device-1"}}
	server := newFakePairingDaemon(t, daemon)
	endpoint, err := ValidateEndpoint(server.URL, Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	if _, _, err := Pair(context.Background(), PairOptions{Endpoint: endpoint, Code: "123456"}); err == nil {
		t.Fatal("Pair() error = nil, want a refusal of the empty token")
	}
}

func TestNewClientRefusesAnEndpointOutsideThePolicy(t *testing.T) {
	if _, err := NewClient(DialOptions{}); !errors.Is(err, ErrInvalidEndpoint) {
		t.Errorf("NewClient() without endpoint error = %v, want %v", err, ErrInvalidEndpoint)
	}
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	plainRemote := Endpoint{URL: mustParseURL(t, "http://hive.example:7788")}
	if _, err := NewClient(DialOptions{Endpoint: plainRemote, Token: token}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Errorf("NewClient(plaintext remote) error = %v, want %v", err, ErrInsecureEndpoint)
	}
	loopback, err := ValidateEndpoint("http://127.0.0.1:7788", Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	if _, err := NewClient(DialOptions{Endpoint: loopback}); !errors.Is(err, ErrMissingToken) {
		t.Errorf("NewClient() without token error = %v, want %v", err, ErrMissingToken)
	}
	if _, err := NewClient(DialOptions{Endpoint: loopback, Token: token}); err != nil {
		t.Fatalf("NewClient(loopback) error = %v", err)
	}
	remoteEndpoint, err := ValidateEndpoint("https://hive.example:7788", Policy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint(https) error = %v", err)
	}
	if _, err := NewClient(DialOptions{Endpoint: remoteEndpoint, Token: token}); err != nil {
		t.Fatalf("NewClient(https) error = %v", err)
	}
}

func mustParseURL(t *testing.T, raw string) url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v", raw, err)
	}
	return *parsed
}

func TestNewHTTPClientRequiresTLS12(t *testing.T) {
	client := newHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport = %T, want *http.Transport", client.Transport)
	}
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLSClientConfig = %+v, want min version TLS 1.2", transport.TLSClientConfig)
	}
	if transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("the companion client skips certificate verification")
	}
}

func TestRemoteErrorsRenderWithoutASecret(t *testing.T) {
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	rendered := fmt.Sprintf("token=%v header=<%v>", token, token.GoString())
	if strings.Contains(rendered, "device-token-secret") {
		t.Errorf("rendering leaked the device token: %s", rendered)
	}
}
