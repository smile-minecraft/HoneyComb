package gateway

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// wireTime is the fixed clock of the wire tests, so two encodings of the same
// value are byte for byte comparable.
var wireTime = time.Date(2026, time.May, 6, 7, 8, 9, 123456789, time.UTC)

// TestGatewayEventIsTheClientWireEvent pins the event contract: the daemon
// serves GatewayEvent, the SDK decodes client.Event, and a field that exists on
// one side only would show up here as a changed JSON document.
func TestGatewayEventIsTheClientWireEvent(t *testing.T) {
	served := GatewayEvent{
		Seq:       42,
		BootID:    "boot_wire",
		Type:      "session.message",
		Payload:   json.RawMessage(`{"sessionId":"sess-1"}`),
		Timestamp: wireTime,
	}
	decoded, err := json.Marshal(served)
	if err != nil {
		t.Fatalf("marshal the served event: %v", err)
	}
	var wire client.Event
	if err := json.Unmarshal(decoded, &wire); err != nil {
		t.Fatalf("decode the served event into client.Event: %v", err)
	}
	if wire.Seq != served.Seq || wire.BootID != served.BootID || wire.Type != served.Type || !wire.Timestamp.Equal(served.Timestamp) {
		t.Fatalf("client.Event = %+v, want the served event", wire)
	}
	if string(wire.Payload) != string(served.Payload) {
		t.Fatalf("client.Event payload = %s, want %s", wire.Payload, served.Payload)
	}
	reencoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal client.Event: %v", err)
	}
	if string(reencoded) != string(decoded) {
		t.Fatalf("client.Event encodes to\n%s\nwant\n%s", reencoded, decoded)
	}
}

// TestGatewayRPCErrorIsTheClientWireError pins the error contract both ways: a
// JSON-RPC error the daemon writes decodes into the SDK's error type without
// losing a field, and both types name the same JSON members.
func TestGatewayRPCErrorIsTheClientWireError(t *testing.T) {
	served := RPCError{Code: codeNotFound, Message: "no session sess-1"}
	encoded, err := json.Marshal(served)
	if err != nil {
		t.Fatalf("marshal the served error: %v", err)
	}
	var wire client.RPCError
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatalf("decode the served error into client.RPCError: %v", err)
	}
	if wire.Code != served.Code || wire.Message != served.Message {
		t.Fatalf("client.RPCError = %+v, want the served error", wire)
	}
	reencoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal client.RPCError: %v", err)
	}
	if string(reencoded) != string(encoded) {
		t.Fatalf("client.RPCError encodes to\n%s\nwant\n%s", reencoded, encoded)
	}

	// The daemon decodes no error the SDK builds, but the two documents still
	// have to name the same members: a member only the SDK knows would be a
	// field the daemon can never send.
	bothFields := map[string]any{}
	if err := json.Unmarshal(encoded, &bothFields); err != nil {
		t.Fatalf("decode the served error document: %v", err)
	}
	code, hasCode := bothFields["code"]
	if !hasCode || code != float64(codeNotFound) {
		t.Fatalf("served error document = %v, want the code member", bothFields)
	}
	if _, hasMessage := bothFields["message"]; !hasMessage {
		t.Fatalf("served error document = %v, want the message member", bothFields)
	}
}
