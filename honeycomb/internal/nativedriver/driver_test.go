package nativedriver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func helperEnv(extra ...string) []string {
	return append(os.Environ(), extra...)
}

func TestParseClaudeLine(t *testing.T) {
	events := parseClaudeLine(`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Bash"}]}}`)
	if len(events) != 2 || events[0].Kind != EventText || events[0].Text != "hi" || events[1].Kind != EventToolUse || events[1].ToolName != "Bash" {
		t.Fatalf("events = %+v", events)
	}
	result := parseClaudeLine(`{"type":"result","subtype":"success","result":"done"}`)
	if len(result) != 1 || result[0].Kind != EventResult || result[0].Text != "done" {
		t.Fatalf("result = %+v", result)
	}
}

func TestClaudeHelper(t *testing.T) {
	if os.Getenv("NATIVEDRIVER_FAKE") != "claude" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var user struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &user) != nil {
			continue
		}
		text := ""
		if len(user.Message.Content) > 0 {
			text = user.Message.Content[0].Text
		}
		enc.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "sess_1"})
		enc.Encode(map[string]any{"type": "assistant", "session_id": "sess_1", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "echo: " + text}}}})
		enc.Encode(map[string]any{"type": "result", "subtype": "success", "result": "echo: " + text})
	}
	os.Exit(0)
}

func TestClaudeDriverPrompt(t *testing.T) {
	driver := NewClaude(ClaudeOptions{
		Executable: Executable{Path: os.Args[0], Args: []string{"-test.run=TestClaudeHelper", "--"}},
		Env:        helperEnv("NATIVEDRIVER_FAKE=claude"),
	})
	defer driver.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events, err := driver.Prompt(ctx, "hello")
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	text := ""
	for _, event := range events {
		if event.Kind == EventText {
			text += event.Text
		}
	}
	if text != "echo: hello" {
		t.Errorf("text = %q, want echo: hello", text)
	}
	if driver.SessionID() != "sess_1" {
		t.Errorf("SessionID() = %q, want sess_1", driver.SessionID())
	}
}

func TestCodexHelper(t *testing.T) {
	if os.Getenv("NATIVEDRIVER_FAKE") != "codex" {
		return
	}
	exitAfterTurn := os.Getenv("NATIVEDRIVER_FAKE_EXIT") == "1"
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.Contains(line, []byte(`"jsonrpc"`)) {
			os.Exit(9)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &msg) != nil || msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "initialize":
			enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"userAgent": "fake"}})
		case "initialized":
		case "thread/start", "thread/resume":
			enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_1"}}})
		case "turn/start":
			enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"turn": map[string]any{"id": "turn_1"}}})
			enc.Encode(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"delta": "hello "}})
			enc.Encode(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"delta": "world"}})
			enc.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"turn": map[string]any{"status": "completed"}}})
			if exitAfterTurn {
				os.Exit(0)
			}
		case "account/rateLimits/read":
			enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"rateLimits": map[string]any{"primary": map[string]any{"usedPercent": 25.0, "windowDurationMins": 300, "resetsAt": 1800000000}, "planType": "plus"}}})
		}
	}
	os.Exit(0)
}

func codexForTest(t *testing.T, extra ...string) *CodexDriver {
	t.Helper()
	env := helperEnv(append([]string{"NATIVEDRIVER_FAKE=codex"}, extra...)...)
	return NewCodex(CodexOptions{
		Executable: Executable{Path: os.Args[0], Args: []string{"-test.run=TestCodexHelper", "--"}},
		Env:        env,
	})
}

func TestCodexDriverPromptAndRateLimits(t *testing.T) {
	driver := codexForTest(t)
	defer driver.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events, err := driver.Prompt(ctx, "hi")
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	text := ""
	for _, event := range events {
		if event.Kind == EventText {
			text += event.Text
		}
	}
	if text != "hello world" {
		t.Errorf("text = %q, want hello world", text)
	}
	if driver.Generations() != 1 {
		t.Errorf("Generations() = %d, want 1", driver.Generations())
	}
	limits, err := driver.RateLimits(ctx)
	if err != nil {
		t.Fatalf("RateLimits() error = %v", err)
	}
	if limits.Primary == nil || limits.Primary.UsedPercent == nil || *limits.Primary.UsedPercent != 25 {
		t.Fatalf("limits = %+v", limits)
	}
	buckets := QuotaBucketsFromRateLimits("codex", "Codex", limits)
	if len(buckets) != 1 || buckets[0].Window != protocol.QuotaWindowFiveHour || buckets[0].Percent != 25 {
		t.Fatalf("buckets = %+v", buckets)
	}
}

func TestCodexDriverReconnectRebuildsProcess(t *testing.T) {
	driver := codexForTest(t, "NATIVEDRIVER_FAKE_EXIT=1")
	defer driver.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := driver.Prompt(ctx, "one"); err != nil {
		t.Fatalf("first Prompt() error = %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	events, err := driver.Prompt(ctx, "two")
	if err != nil {
		t.Fatalf("second Prompt() error = %v", err)
	}
	if len(events) == 0 {
		t.Fatal("second Prompt() returned no events")
	}
	if driver.Generations() < 2 {
		t.Errorf("Generations() = %d, want at least 2 after reconnect", driver.Generations())
	}
	if driver.ThreadID() != "thr_1" {
		t.Errorf("ThreadID() = %q, want thr_1", driver.ThreadID())
	}
}

func TestRuntimeCapabilitiesAndOverrides(t *testing.T) {
	rt, err := NewRuntime(Options{ProviderID: ProviderClaude, LookPath: func(string) (string, error) { return "", errors.New("missing") }, Now: func() time.Time { return time.Unix(10, 0) }, Overrides: protocol.CapabilityOverrides{protocol.CapabilitySessionLoad: false, protocol.CapabilityDynamicMCP: true}})
	if err != nil {
		t.Fatal(err)
	}
	report, err := rt.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Supports(protocol.CapabilitySessionLoad) {
		t.Error("override false must win over the negotiated true")
	}
	if !report.Supports(protocol.CapabilityDynamicMCP) {
		t.Error("override true must win over the unsupported answer")
	}
	load, ok := report.Resolve(protocol.CapabilitySessionLoad)
	if !ok || load.Source != protocol.CapabilitySourceOverride {
		t.Errorf("load = %+v ok=%v, want override source", load, ok)
	}
	if report.Supports(protocol.CapabilityQuotaProbe) {
		t.Error("claude native driver must not claim quota.probe")
	}
	desc := rt.Descriptor()
	if desc.ActiveTransport() != protocol.ProviderTransportNative {
		t.Errorf("ActiveTransport() = %q, want native", desc.ActiveTransport())
	}
}

func TestRuntimeAuthStatus(t *testing.T) {
	home := t.TempDir()
	lookPath := func(string) (string, error) { return os.Args[0], nil }
	now := time.Unix(100, 0).UTC()
	rt, err := NewRuntime(Options{ProviderID: ProviderClaude, LookPath: lookPath, HomeDir: home, Env: []string{"HOME=" + home}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	status, err := rt.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != protocol.ProviderAuthUnauthenticated {
		t.Fatalf("state = %q, want unauthenticated", status.State)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err = rt.AuthStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != protocol.ProviderAuthAuthenticated {
		t.Fatalf("state = %q, want authenticated", status.State)
	}
	challenge, err := rt.BeginAuth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if challenge.Kind != protocol.ProviderAuthChallengeCLILogin {
		t.Errorf("kind = %q, want cli-login", challenge.Kind)
	}
}

func TestRuntimeQuotaUnavailableForClaude(t *testing.T) {
	rt, err := NewRuntime(Options{ProviderID: ProviderClaude, LookPath: func(string) (string, error) { return os.Args[0], nil }, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	report, err := rt.QuotaReport(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Availability != protocol.QuotaAvailabilityUnavailable || report.UnavailableReason != protocol.QuotaUnavailableUnsupported {
		t.Fatalf("report = %+v", report)
	}
	if err := report.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func floatPtr(v float64) *float64 { return &v }

func TestQuotaBucketsFromRateLimits(t *testing.T) {
	if buckets := QuotaBucketsFromRateLimits("codex", "Codex", nil); len(buckets) != 0 {
		t.Fatalf("nil limits = %+v, want no buckets", buckets)
	}
	limits := &CodexRateLimits{Primary: &CodexRateWindow{UsedPercent: floatPtr(140)}, Secondary: &CodexRateWindow{UsedPercent: floatPtr(40)}}
	buckets := QuotaBucketsFromRateLimits("codex", "Codex", limits)
	if len(buckets) != 2 {
		t.Fatalf("buckets = %+v, want 2", buckets)
	}
	if buckets[0].Percent != 100 || buckets[1].Window != protocol.QuotaWindowWeekly {
		t.Fatalf("buckets = %+v", buckets)
	}
}
