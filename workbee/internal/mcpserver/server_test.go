package mcpserver

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

func TestInitializeReportsTheToolsCapability(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, func(cfg *Config) {
		cfg.ServerName = "workbee-test"
		cfg.ServerVersion = "9.9.9"
		cfg.Instructions = "spawn bees carefully"
	})

	response := client.call(MethodInitialize, map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcpserver-test", "version": "1.0.0"},
	})
	if _, hasError := response["error"]; hasError {
		t.Fatalf("initialize returned an error: %v", response["error"])
	}
	result := resultOf(t, response)
	if result["protocolVersion"] != DefaultProtocolVersion {
		t.Fatalf("protocol version = %v, want %q", result["protocolVersion"], DefaultProtocolVersion)
	}
	capabilities, ok := result["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("capabilities = %v, want an object", result["capabilities"])
	}
	tools, ok := capabilities["tools"].(map[string]any)
	if !ok {
		t.Fatalf("capabilities = %v, want a tools capability", capabilities)
	}
	if tools["listChanged"] != false {
		t.Fatalf("tools capability = %v, want listChanged false", tools)
	}
	info, ok := result["serverInfo"].(map[string]any)
	if !ok {
		t.Fatalf("server info = %v, want an object", result["serverInfo"])
	}
	if info["name"] != "workbee-test" || info["version"] != "9.9.9" {
		t.Fatalf("server info = %v, want the configured identity", info)
	}
	if result["instructions"] != "spawn bees carefully" {
		t.Fatalf("instructions = %v, want the configured note", result["instructions"])
	}
}

func TestInitializeFallsBackToTheServerDefaults(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	result := resultOf(t, client.call(MethodInitialize, map[string]any{}))
	info, ok := result["serverInfo"].(map[string]any)
	if !ok {
		t.Fatalf("server info = %v, want an object", result["serverInfo"])
	}
	if info["name"] != swarm.Name || info["version"] != swarm.Version {
		t.Fatalf("server info = %v, want %q %q", info, swarm.Name, swarm.Version)
	}
}

func TestPingReturnsAnEmptyResult(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	response := client.call(MethodPing, nil)
	if _, hasError := response["error"]; hasError {
		t.Fatalf("ping returned an error: %v", response["error"])
	}
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("ping result = %v, want an object", response["result"])
	}
	if len(result) != 0 {
		t.Fatalf("ping result = %v, want an empty object", result)
	}
}

func TestUnknownMethodReportsMethodNotFound(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	response := client.call("tools/unknown", map[string]any{})
	rpcErr := errorOf(t, response)
	if code := errorCode(t, rpcErr); code != codeMethodNotFound {
		t.Fatalf("error code = %d, want %d", code, codeMethodNotFound)
	}
	if message, _ := rpcErr["message"].(string); message == "" {
		t.Fatal("the method not found error carries no message")
	}
}

func TestMalformedJSONReportsAParseError(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	client.writeLine("{ this is not json")
	message := client.waitFor(10*time.Second, func(messages []map[string]any) (map[string]any, bool) {
		for _, candidate := range messages {
			if _, ok := candidate["error"].(map[string]any); ok && candidate["id"] == nil {
				return candidate, true
			}
		}
		return nil, false
	})
	if code := errorCode(t, errorOf(t, message)); code != codeParseError {
		t.Fatalf("error code = %d, want %d", code, codeParseError)
	}

	// The server stays usable after a malformed message.
	result := resultOf(t, client.call(MethodPing, nil))
	if len(result) != 0 {
		t.Fatalf("ping result after a parse error = %v, want an empty object", result)
	}
}

func TestRequestWithoutMethodReportsInvalidRequest(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	client.writeLine(`{"jsonrpc":"2.0","id":41}`)
	message := client.response(41)
	if code := errorCode(t, errorOf(t, message)); code != codeInvalidRequest {
		t.Fatalf("error code = %d, want %d", code, codeInvalidRequest)
	}
}

func TestNotificationsProduceNoResponse(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	client.sendNotification(MethodNotificationsInitialized, map[string]any{})
	client.sendNotification(MethodNotificationsCancelled, map[string]any{"requestId": 1})

	// A ping sent after the notifications proves the stream is still in order.
	if result := resultOf(t, client.call(MethodPing, nil)); len(result) != 0 {
		t.Fatalf("ping result = %v, want an empty object", result)
	}

	client.waitFor(10*time.Second, func(messages []map[string]any) (map[string]any, bool) {
		return nil, len(messages) > 0
	})
	client.mu.Lock()
	messages := append([]map[string]any(nil), client.messages...)
	client.mu.Unlock()
	if len(messages) != 1 {
		t.Fatalf("server sent %d messages, want only the ping response", len(messages))
	}
	if _, hasMethod := messages[0]["method"]; hasMethod {
		t.Fatalf("message = %v, want a response", messages[0])
	}
}

func TestConcurrentRequestsAllReceiveTheirResponse(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	const requests = 12
	ids := make([]float64, 0, requests)
	for i := 0; i < requests; i++ {
		ids = append(ids, client.sendRequest(MethodToolsCall, map[string]any{
			"name":      ToolBeeBrokerInfo,
			"arguments": map[string]any{},
		}))
	}
	for _, id := range ids {
		response := client.response(id)
		if _, hasError := response["error"]; hasError {
			t.Fatalf("request %v returned an error: %v", id, response["error"])
		}
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	server, client := startServer(t, broker, nil)

	if result := resultOf(t, client.call(MethodPing, nil)); len(result) != 0 {
		t.Fatalf("ping result = %v, want an empty object", result)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestNewRejectsAnIncompleteConfiguration(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	reader, writer := io.Pipe()
	defer func() {
		_ = reader.Close()
		_ = writer.Close()
	}()

	if _, err := New(Config{In: reader, Out: writer}); err == nil {
		t.Fatal("New without a broker succeeded, want an error")
	}
	if _, err := New(Config{Broker: broker, Out: writer}); err == nil {
		t.Fatal("New without an input stream succeeded, want an error")
	}
	if _, err := New(Config{Broker: broker, In: reader}); err == nil {
		t.Fatal("New without an output stream succeeded, want an error")
	}
}

func TestServeStopsWhenTheInputEnds(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	reader, writer := io.Pipe()
	server, err := New(Config{Broker: broker, In: reader, Out: writer})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background()) }()

	_ = writer.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after the input ended")
	}
	if err := server.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
