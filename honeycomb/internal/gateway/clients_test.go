package gateway

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// whoAmI reports the caller scope the gateway resolved for the request that
// reached it, which is what a handler reads instead of the request itself.
func whoAmI(t *testing.T, srv *Server) {
	t.Helper()
	err := srv.RegisterMethod("test.whoami", func(ctx context.Context, _ json.RawMessage) (any, error) {
		caller, ok := CallerFromContext(ctx)
		if !ok {
			return nil, &RPCError{Code: -32001, Message: "no caller scope"}
		}
		return map[string]string{
			"scope":     string(caller.Scope()),
			"clientId":  caller.ClientID(),
			"sessionId": caller.SessionID(),
		}, nil
	})
	if err != nil {
		t.Fatalf("register test.whoami: %v", err)
	}
}

func scopeOf(t *testing.T, result json.RawMessage) string {
	t.Helper()
	var out struct {
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		t.Fatalf("decode whoami: %v", err)
	}
	return out.Scope
}

// Four clients of one daemon are told apart by the scope they were resolved to,
// and the registry lists all of them at once instead of one at a time.
func TestClientRegistryKeepsEveryCallerScopeApart(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	reg := NewClientRegistry()
	reg.now = func() time.Time { return now }

	studio := ResolveCaller(LocalIdentity(), callerHeader("local-studio", "studio-window", "window-1"))
	cli := ResolveCaller(LocalIdentity(), callerHeader("local-cli", "hc", "term-1"))
	lead := ResolveCaller(LocalIdentity(), callerHeader("local-lead-agent", "lead", "session-7"))
	phone := ResolveCaller(DeviceIdentity("dev-1", "phone"), nil)

	for _, caller := range []Caller{studio, cli, lead, phone} {
		reg.Touch(caller, "127.0.0.1")
	}

	clients := reg.Snapshot()
	if len(clients) != 4 {
		t.Fatalf("connected clients = %d, want 4: %+v", len(clients), clients)
	}
	scopes := reg.Scopes()
	for _, scope := range []protocol.CallerScope{
		protocol.CallerScopeLocalStudio,
		protocol.CallerScopeLocalCLI,
		protocol.CallerScopeLocalLeadAgent,
		protocol.CallerScopePairedMobile,
	} {
		if scopes[scope] != 1 {
			t.Errorf("clients of scope %q = %d, want 1 (%v)", scope, scopes[scope], scopes)
		}
	}
	for _, client := range clients {
		if client.Kind != ClientKindRPC {
			t.Errorf("client %q kind = %q, want %q", client.ClientID, client.Kind, ClientKindRPC)
		}
		if client.Scope == protocol.CallerScopePairedMobile {
			if client.Transport != TransportPaired {
				t.Errorf("paired client transport = %q, want %q", client.Transport, TransportPaired)
			}
			// A paired device is named by its device id, never by a header it sent.
			if client.DeviceID != "dev-1" || client.ClientID != "dev-1" {
				t.Errorf("paired client = %+v, want device id dev-1", client)
			}
			continue
		}
		if client.Transport != TransportLocal {
			t.Errorf("local client %q transport = %q, want %q", client.ClientID, client.Transport, TransportLocal)
		}
		if client.DeviceID != "" {
			t.Errorf("local client %q device id = %q, want empty", client.ClientID, client.DeviceID)
		}
	}
}

// A caller the gateway could not resolve a scope for is never listed: the
// registry holds the clients this computer authorised and nothing else.
func TestClientRegistryIgnoresCallerWithoutScope(t *testing.T) {
	reg := NewClientRegistry()
	// A local client that declares the scope of a phone is refused, so its
	// scope stays empty and it is no client of this gateway.
	rejected := ResolveCaller(LocalIdentity(), callerHeader("paired-mobile", "spoof", "spoof"))
	reg.Touch(rejected, "127.0.0.1")
	reg.AttachStream(rejected, ClientKindEvents, "127.0.0.1")()

	if clients := reg.Snapshot(); len(clients) != 0 {
		t.Fatalf("connected clients = %+v, want none", clients)
	}
}

// A quiet client is dropped once the idle window passes, a client that holds a
// stream is not: a stream that says nothing is still a connection.
func TestClientRegistryIdleWindowAndStreams(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	reg := NewClientRegistry()
	reg.now = func() time.Time { return now }

	studio := ResolveCaller(LocalIdentity(), callerHeader("local-studio", "studio", "window-1"))
	phone := ResolveCaller(DeviceIdentity("dev-1", "phone"), nil)
	reg.Touch(studio, "127.0.0.1")
	detach := reg.AttachStream(phone, ClientKindEvents, "192.168.1.20")

	if clients := reg.Snapshot(); len(clients) != 2 {
		t.Fatalf("connected clients = %d, want 2: %+v", len(clients), clients)
	}

	now = now.Add(clientIdleTTL + time.Second)
	clients := reg.Snapshot()
	if len(clients) != 1 || clients[0].Scope != protocol.CallerScopePairedMobile {
		t.Fatalf("after the idle window = %+v, want the phone alone", clients)
	}
	if clients[0].Streams != 1 {
		t.Fatalf("phone streams = %d, want 1", clients[0].Streams)
	}

	detach()
	detach() // releasing twice must not count the stream twice
	clients = reg.Snapshot()
	if len(clients) != 1 || clients[0].Streams != 0 {
		t.Fatalf("after the stream ended = %+v, want the phone with no stream", clients)
	}

	now = now.Add(clientIdleTTL + time.Second)
	if clients := reg.Snapshot(); len(clients) != 0 {
		t.Fatalf("after the stream ended and went idle = %+v, want none", clients)
	}
}

// Two local surfaces and a paired device call one daemon in turn, and the
// gateway reports all three with the scope each of them was resolved to. The
// registry is read through gateway.clients, which the remote gateway refuses
// because a phone is held to the explicit allow-list.
func TestGatewayServesSeveralClientsAtOnce(t *testing.T) {
	local, err := NewServer(ServerConfig{})
	if err != nil {
		t.Fatalf("new local server: %v", err)
	}
	whoAmI(t, local)
	localTS := httptest.NewServer(local.Handler())
	defer localTS.Close()

	studio := map[string]string{
		HeaderCallerScope: string(protocol.CallerScopeLocalStudio),
		HeaderClientID:    "studio-window",
		HeaderSessionID:   "window-1",
	}
	cli := map[string]string{
		HeaderCallerScope: string(protocol.CallerScopeLocalCLI),
		HeaderClientID:    "hc",
		HeaderSessionID:   "term-1",
	}
	lead := map[string]string{
		HeaderCallerScope: string(protocol.CallerScopeLocalLeadAgent),
		HeaderClientID:    "lead",
		HeaderSessionID:   "session-7",
	}
	cases := []struct {
		name   string
		header map[string]string
		scope  protocol.CallerScope
	}{
		{"studio", studio, protocol.CallerScopeLocalStudio},
		{"cli", cli, protocol.CallerScopeLocalCLI},
		{"lead agent", lead, protocol.CallerScopeLocalLeadAgent},
		{"undeclared local client", nil, protocol.CallerScopeLocalStudio},
	}
	for _, tc := range cases {
		_, env := postRPC(t, localTS.URL+"/rpc", "test.whoami", map[string]any{}, tc.header)
		if env.Error != nil {
			t.Fatalf("%s: whoami error = %+v", tc.name, env.Error)
		}
		if got := scopeOf(t, env.Result); got != string(tc.scope) {
			t.Fatalf("%s: scope = %q, want %q", tc.name, got, tc.scope)
		}
	}

	_, env := postRPC(t, localTS.URL+"/rpc", "gateway.clients", map[string]any{}, nil)
	if env.Error != nil {
		t.Fatalf("gateway.clients error = %+v", env.Error)
	}
	var clients []ConnectedClient
	if err := json.Unmarshal(env.Result, &clients); err != nil {
		t.Fatalf("decode clients: %v", err)
	}
	got := map[protocol.CallerScope]int{}
	for _, client := range clients {
		got[client.Scope]++
	}
	if got[protocol.CallerScopeLocalStudio] != 2 ||
		got[protocol.CallerScopeLocalCLI] != 1 ||
		got[protocol.CallerScopeLocalLeadAgent] != 1 {
		t.Fatalf("clients by scope = %v, want studio 2, cli 1 and lead agent 1", got)
	}

	// The paired device reaches its own gateway and is paired-mobile whatever
	// it sends in the local scope header.
	pm := NewPairingManager()
	remote, err := NewServer(ServerConfig{
		Pairing:        pm,
		RequireAuth:    true,
		AllowedMethods: []string{"pairing.exchange", "gateway.ping", "test.whoami"},
	})
	if err != nil {
		t.Fatalf("new remote server: %v", err)
	}
	whoAmI(t, remote)
	remoteTS := httptest.NewServer(remote.Handler())
	defer remoteTS.Close()

	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := pm.Exchange(code, "")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	deviceHeader := map[string]string{
		"Authorization":   "Bearer " + token,
		HeaderCallerScope: string(protocol.CallerScopeLocalStudio),
		HeaderClientID:    "studio-window",
	}
	_, env = postRPC(t, remoteTS.URL+"/rpc", "test.whoami", map[string]any{}, deviceHeader)
	if env.Error != nil {
		t.Fatalf("remote whoami error = %+v", env.Error)
	}
	if got := scopeOf(t, env.Result); got != string(protocol.CallerScopePairedMobile) {
		t.Fatalf("paired device scope = %q, want %q", got, protocol.CallerScopePairedMobile)
	}
	_, env = postRPC(t, remoteTS.URL+"/rpc", "gateway.clients", map[string]any{}, deviceHeader)
	if env.Error == nil || env.Error.Code != -32601 {
		t.Fatalf("gateway.clients for a paired device = %+v, want -32601", env.Error)
	}
	if clients := remote.Clients(); len(clients) != 1 || clients[0].Scope != protocol.CallerScopePairedMobile {
		t.Fatalf("remote clients = %+v, want the one paired device", clients)
	}
}
