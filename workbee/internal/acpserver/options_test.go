package acpserver

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// carefulChoice reads the picked value out of a result with configOptions.
func carefulChoice(t *testing.T, result map[string]any) string {
	t.Helper()
	options, _ := result["configOptions"].([]any)
	if len(options) != 1 {
		t.Fatalf("configOptions = %v, want one option", result["configOptions"])
	}
	option, _ := options[0].(map[string]any)
	choices, _ := option["options"].([]any)
	if option["id"] != OptionCarefulMode || option["type"] != "select" || option["category"] != OptionCategoryCarefulMode || len(choices) != 2 {
		t.Fatalf("option = %v", option)
	}
	value, _ := option["currentValue"].(string)
	return value
}

func carefulSpecOf(t *testing.T, client *testClient, capture *localIPCSpecCapture, sessionID string) swarm.RunSpec {
	t.Helper()
	if response := client.response(client.promptCall(sessionID, "say ok")); response["error"] != nil {
		t.Fatalf("prompt returned error: %v", response)
	}
	return capture.lastSpec(t)
}

func TestCarefulModeIsAnOptionOfTheSession(t *testing.T) {
	capture := &localIPCSpecCapture{Broker: newTestBroker(t, &stubClient{answer: "ok"})}
	_, client := startServer(t, capture, nil)
	created := resultOf(t, client.call(MethodSessionNew, map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}}))
	sessionID, _ := created["sessionId"].(string)
	if got := carefulChoice(t, created); got != CarefulModeOff {
		t.Fatalf("a new session starts with careful mode %q", got)
	}
	if carefulSpecOf(t, client, capture, sessionID).Careful {
		t.Fatal("a run is careful without being asked")
	}

	pick := func(value string) map[string]any {
		return map[string]any{"sessionId": sessionID, "configId": OptionCarefulMode, "value": value}
	}
	if got := carefulChoice(t, resultOf(t, client.call(MethodSetConfigOption, pick(CarefulModeOn)))); got != CarefulModeOn {
		t.Fatalf("picked value = %q, want on", got)
	}
	if !carefulSpecOf(t, client, capture, sessionID).Careful {
		t.Fatal("the pick did not reach the run")
	}
	if got := carefulChoice(t, resultOf(t, client.call(MethodSessionLoad, map[string]any{"sessionId": sessionID}))); got != CarefulModeOn {
		t.Fatalf("a loaded session has careful mode %q, want on", got)
	}

	for name, params := range map[string]map[string]any{
		"unknown value":   pick("maybe"),
		"unknown option":  {"sessionId": sessionID, "configId": "model", "value": "x"},
		"unknown session": {"sessionId": "nope", "configId": OptionCarefulMode, "value": CarefulModeOff},
		"no session":      {"configId": OptionCarefulMode, "value": CarefulModeOff},
	} {
		if response := client.call(MethodSetConfigOption, params); response["error"] == nil {
			t.Errorf("%s: response = %v, want an error", name, response)
		}
	}
	if !carefulSpecOf(t, client, capture, sessionID).Careful {
		t.Fatal("a refused pick changed the session")
	}
	client.call(MethodSetConfigOption, pick(CarefulModeOff))
	if carefulSpecOf(t, client, capture, sessionID).Careful {
		t.Fatal("careful mode can not be turned off again")
	}
}

func TestCarefulModeCanBeTheDefaultOfTheServer(t *testing.T) {
	capture := &localIPCSpecCapture{Broker: newTestBroker(t, &stubClient{answer: "ok"})}
	_, client := startServer(t, capture, func(cfg *Config) { cfg.Defaults.Careful = true })
	created := resultOf(t, client.call(MethodSessionNew, map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}}))
	if got := carefulChoice(t, created); got != CarefulModeOn {
		t.Fatalf("careful mode = %q, want the default of the server", got)
	}
	sessionID, _ := created["sessionId"].(string)
	if !carefulSpecOf(t, client, capture, sessionID).Careful {
		t.Fatal("the default did not reach the run")
	}
}
