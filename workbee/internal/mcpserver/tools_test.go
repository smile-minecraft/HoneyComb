package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// toolByName finds one tool entry of a tools/list result.
func toolByName(t *testing.T, result map[string]any, name string) map[string]any {
	t.Helper()
	tools, ok := result["tools"].([]any)
	if !ok {
		t.Fatalf("tools/list result = %v, want a tools array", result)
	}
	for _, entry := range tools {
		tool, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("tool entry = %v, want an object", entry)
		}
		if tool["name"] == name {
			return tool
		}
	}
	t.Fatalf("tools/list did not report the tool %q", name)
	return nil
}

// annotationsOf reports the annotation object of one tool entry.
func annotationsOf(t *testing.T, tool map[string]any) map[string]any {
	t.Helper()
	annotations, ok := tool["annotations"].(map[string]any)
	if !ok {
		t.Fatalf("tool = %v, want an annotations object", tool)
	}
	for _, key := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
		value, present := annotations[key]
		if !present {
			t.Fatalf("annotations = %v, want the %q hint", annotations, key)
		}
		if _, ok := value.(bool); !ok {
			t.Fatalf("annotation %q = %v, want a boolean", key, value)
		}
	}
	return annotations
}

// recordOf reports the telemetry record of one run.
func recordOf(t *testing.T, recorder *telemetryRecorder, runID string) protocol.RunTelemetry {
	t.Helper()
	for _, record := range recorder.recordsCopy() {
		if record.RunID == runID {
			return record
		}
	}
	t.Fatalf("no telemetry record was recorded for run %q", runID)
	return protocol.RunTelemetry{}
}

// waitForRunningBee waits until the broker reports one running bee.
func waitForRunningBee(t *testing.T, broker swarm.Broker) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if broker.Metrics().ActiveBees >= 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the broker reported no running bee (metrics %+v)", broker.Metrics())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitForState waits until the broker reports the expected terminal state.
func waitForState(t *testing.T, broker swarm.Broker, runID string, want swarm.RunState) swarm.RunStatus {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		status, err := broker.Status(context.Background(), runID)
		if err == nil && status.State == want {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %q did not reach state %q (last %+v, err %v)", runID, want, status, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestToolsListExposesFourAnnotatedTools(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	result := resultOf(t, client.call(MethodToolsList, nil))
	tools, ok := result["tools"].([]any)
	if !ok {
		t.Fatalf("tools/list result = %v, want a tools array", result)
	}
	if len(tools) != 4 {
		t.Fatalf("tools/list reported %d tools, want 4", len(tools))
	}
	for _, name := range []string{ToolBeeSpawn, ToolBeeStatus, ToolBeeCancel, ToolBeeBrokerInfo} {
		tool := toolByName(t, result, name)
		description, _ := tool["description"].(string)
		if strings.TrimSpace(description) == "" {
			t.Fatalf("tool %q has no description", name)
		}
		schema, ok := tool["inputSchema"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q has no input schema object", name)
		}
		if schema["type"] != "object" {
			t.Fatalf("tool %q schema type = %v, want object", name, schema["type"])
		}
		annotationsOf(t, tool)
	}

	spawn := annotationsOf(t, toolByName(t, result, ToolBeeSpawn))
	if spawn["readOnlyHint"] != false || spawn["destructiveHint"] != false || spawn["idempotentHint"] != false || spawn["openWorldHint"] != true {
		t.Fatalf("bee_spawn annotations = %v, want a non read only open world spawn", spawn)
	}
	status := annotationsOf(t, toolByName(t, result, ToolBeeStatus))
	if status["readOnlyHint"] != true || status["idempotentHint"] != true || status["destructiveHint"] != false || status["openWorldHint"] != false {
		t.Fatalf("bee_status annotations = %v, want a read only idempotent query", status)
	}
	cancel := annotationsOf(t, toolByName(t, result, ToolBeeCancel))
	if cancel["readOnlyHint"] != false || cancel["destructiveHint"] != true || cancel["idempotentHint"] != true || cancel["openWorldHint"] != false {
		t.Fatalf("bee_cancel annotations = %v, want a destructive idempotent cancel", cancel)
	}
	info := annotationsOf(t, toolByName(t, result, ToolBeeBrokerInfo))
	if info["readOnlyHint"] != true || info["destructiveHint"] != false || info["idempotentHint"] != true || info["openWorldHint"] != false {
		t.Fatalf("bee_broker_info annotations = %v, want a read only local query", info)
	}
}

func TestToolsListReportsAJSONSchemaForEveryArgument(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	result := resultOf(t, client.call(MethodToolsList, nil))
	spawnSchema, ok := toolByName(t, result, ToolBeeSpawn)["inputSchema"].(map[string]any)
	if !ok {
		t.Fatal("bee_spawn has no input schema")
	}
	properties, ok := spawnSchema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("bee_spawn schema = %v, want properties", spawnSchema)
	}
	for _, property := range []string{"prompt", "role", "model", "worktreePath", "branchName", "scopePaths", "allowedPresets"} {
		if _, present := properties[property]; !present {
			t.Fatalf("bee_spawn schema has no %q property", property)
		}
	}
	required, ok := spawnSchema["required"].([]any)
	if !ok || len(required) != 1 || required[0] != "prompt" {
		t.Fatalf("bee_spawn required = %v, want [prompt]", spawnSchema["required"])
	}
}

func TestBeeSpawnStartsABeeAndReportsItsRunID(t *testing.T) {
	gate := make(chan struct{})
	model := &stubClient{answer: "the change is fine", gate: gate}
	broker := newTestBroker(t, model, nil)
	_, client := startServer(t, broker, nil)

	worktree := t.TempDir()
	response := client.callTool(ToolBeeSpawn, map[string]any{
		"prompt":       "summarise the change",
		"worktreePath": worktree,
		"branchName":   "feat/bee-run",
		"scopePaths":   []string{"workbee/**"},
	})
	if response["isError"] == true {
		t.Fatalf("bee_spawn failed: %v", textOf(t, response))
	}
	structured := structuredOf(t, response)
	runID, _ := structured["runId"].(string)
	if runID == "" {
		t.Fatalf("bee_spawn result = %v, want a run id", structured)
	}
	if state := structured["state"]; state != string(swarm.StateQueued) && state != string(swarm.StateRunning) {
		t.Fatalf("bee_spawn state = %v, want queued or running", state)
	}
	if structured["role"] != string(protocol.RoleWorker) {
		t.Fatalf("bee_spawn role = %v, want worker", structured["role"])
	}
	if structured["model"] != testModel {
		t.Fatalf("bee_spawn model = %v, want the server default %q", structured["model"], testModel)
	}
	if structured["branchName"] != "feat/bee-run" || structured["worktreePath"] != worktree {
		t.Fatalf("bee_spawn result = %v, want the requested worktree and branch", structured)
	}
	if text := textOf(t, response); !strings.Contains(text, runID) {
		t.Fatalf("bee_spawn text = %q, want it to mention run id %q", text, runID)
	}
	if metrics := broker.Metrics(); metrics.SpawnedTotal != 1 {
		t.Fatalf("spawned total = %d, want 1", metrics.SpawnedTotal)
	}

	active := waitForActiveRun(t, broker)
	if active.RunID != runID {
		t.Fatalf("active run = %q, want %q", active.RunID, runID)
	}

	close(gate)
	waitForState(t, broker, runID, swarm.StateCompleted)

	statusResponse := client.callTool(ToolBeeStatus, map[string]any{"runId": runID})
	if statusResponse["isError"] == true {
		t.Fatalf("bee_status failed: %v", textOf(t, statusResponse))
	}
	status := structuredOf(t, statusResponse)
	if status["runId"] != runID || status["state"] != string(swarm.StateCompleted) {
		t.Fatalf("bee_status result = %v, want the completed run", status)
	}
	if status["finalMessage"] != "the change is fine" {
		t.Fatalf("bee_status final message = %v, want the model answer", status["finalMessage"])
	}
}

func TestBeeSpawnRejectsAnEmptyPrompt(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	response := client.call(MethodToolsCall, map[string]any{
		"name":      ToolBeeSpawn,
		"arguments": map[string]any{"prompt": "   "},
	})
	errorCodeOf := errorCode(t, errorOf(t, response))
	if errorCodeOf != codeInvalidParams {
		t.Fatalf("error code = %d, want %d", errorCodeOf, codeInvalidParams)
	}
	if metrics := broker.Metrics(); metrics.SpawnedTotal != 0 {
		t.Fatalf("spawned total = %d, want 0", metrics.SpawnedTotal)
	}
}

func TestBeeSpawnAppliesTheTrackingAttributionAndStripsTheComment(t *testing.T) {
	gate := make(chan struct{})
	model := &stubClient{answer: "done", gate: gate}
	telemetry := &telemetryRecorder{}
	broker := newTestBroker(t, model, func(cfg *swarm.Config) {
		cfg.TelemetrySink = telemetry
	})
	_, client := startServer(t, broker, func(cfg *Config) {
		cfg.Defaults.ProjectID = "project-default"
		cfg.Defaults.WorkID = "item-default"
		cfg.Defaults.BranchName = "feat/default"
		cfg.Defaults.ScopePaths = []string{"workbee/cmd/**"}
	})

	prompt := "<!-- workbee: {\"workId\":\"item-7\",\"projectId\":\"project-9\",\"scopePaths\":[\"workbee/pkg/swarm/**\"],\"branchName\":\"feat/tracked\"} -->\nadd the missing test"
	response := client.callTool(ToolBeeSpawn, map[string]any{
		"prompt":       prompt,
		"worktreePath": t.TempDir(),
	})
	if response["isError"] == true {
		t.Fatalf("bee_spawn failed: %v", textOf(t, response))
	}
	structured := structuredOf(t, response)
	runID, _ := structured["runId"].(string)
	if structured["workId"] != "item-7" || structured["projectId"] != "project-9" {
		t.Fatalf("bee_spawn attribution = %v, want the tracking attribution", structured)
	}
	if structured["branchName"] != "feat/tracked" {
		t.Fatalf("bee_spawn branch = %v, want the tracking branch", structured["branchName"])
	}
	scope, ok := structured["scopePaths"].([]any)
	if !ok || len(scope) != 1 || scope[0] != "workbee/pkg/swarm/**" {
		t.Fatalf("bee_spawn scope paths = %v, want the tracking scope", structured["scopePaths"])
	}

	close(gate)
	waitForState(t, broker, runID, swarm.StateCompleted)

	record := recordOf(t, telemetry, runID)
	if record.WorkID != "item-7" || record.ProjectID != "project-9" || record.BranchName != "feat/tracked" {
		t.Fatalf("telemetry attribution = %+v, want the tracking attribution", record)
	}
	instructions := model.promptOf()
	if strings.Contains(instructions, "workbee:") || strings.Contains(instructions, "item-7") {
		t.Fatalf("model instructions = %q, want the tracking comment stripped", instructions)
	}
	if strings.TrimSpace(instructions) != "add the missing test" {
		t.Fatalf("model instructions = %q, want the task statement", instructions)
	}
}

func TestBeeStatusListsActiveRunsAndMetrics(t *testing.T) {
	gate := make(chan struct{})
	model := &stubClient{answer: "done", gate: gate}
	broker := newTestBroker(t, model, nil)
	_, client := startServer(t, broker, nil)

	empty := client.callTool(ToolBeeStatus, nil)
	if empty["isError"] == true {
		t.Fatalf("bee_status failed: %v", textOf(t, empty))
	}
	emptyStructured := structuredOf(t, empty)
	if active, ok := emptyStructured["active"].([]any); !ok || len(active) != 0 {
		t.Fatalf("bee_status active = %v, want an empty list", emptyStructured["active"])
	}

	spawnResponse := client.callTool(ToolBeeSpawn, map[string]any{
		"prompt":       "summarise the change",
		"worktreePath": t.TempDir(),
	})
	runID, _ := structuredOf(t, spawnResponse)["runId"].(string)
	waitForRunningBee(t, broker)

	response := client.callTool(ToolBeeStatus, map[string]any{})
	if response["isError"] == true {
		t.Fatalf("bee_status failed: %v", textOf(t, response))
	}
	structured := structuredOf(t, response)
	active, ok := structured["active"].([]any)
	if !ok || len(active) != 1 {
		t.Fatalf("bee_status active = %v, want one active run", structured["active"])
	}
	entry, ok := active[0].(map[string]any)
	if !ok || entry["runId"] != runID {
		t.Fatalf("bee_status active run = %v, want %q", active[0], runID)
	}
	metrics, ok := structured["metrics"].(map[string]any)
	if !ok {
		t.Fatalf("bee_status metrics = %v, want an object", structured["metrics"])
	}
	if metrics["maxConcurrentBees"] != float64(swarm.MaxConcurrentBees) {
		t.Fatalf("maxConcurrentBees = %v, want %d", metrics["maxConcurrentBees"], swarm.MaxConcurrentBees)
	}
	if active, _ := metrics["activeBees"].(float64); active < 1 {
		t.Fatalf("activeBees = %v, want at least 1", metrics["activeBees"])
	}
	close(gate)
	waitForState(t, broker, runID, swarm.StateCompleted)
}

func TestBeeStatusOfAnUnknownRunReportsAToolError(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	response := client.callTool(ToolBeeStatus, map[string]any{"runId": "run-missing"})
	if response["isError"] != true {
		t.Fatalf("bee_status result = %v, want an error result", response)
	}
	if text := textOf(t, response); !strings.Contains(text, "run not found") {
		t.Fatalf("bee_status text = %q, want it to report the missing run", text)
	}
	if _, ok := response["structuredContent"]; ok {
		t.Fatalf("bee_status error result = %v, want no structured content", response)
	}
}

func TestBeeCancelStopsTheRun(t *testing.T) {
	gate := make(chan struct{})
	model := &stubClient{answer: "done", gate: gate}
	broker := newTestBroker(t, model, nil)
	_, client := startServer(t, broker, nil)

	spawnResponse := client.callTool(ToolBeeSpawn, map[string]any{
		"prompt":       "summarise the change",
		"worktreePath": t.TempDir(),
	})
	runID, _ := structuredOf(t, spawnResponse)["runId"].(string)
	waitForActiveRun(t, broker)

	response := client.callTool(ToolBeeCancel, map[string]any{"runId": runID})
	if response["isError"] == true {
		t.Fatalf("bee_cancel failed: %v", textOf(t, response))
	}
	structured := structuredOf(t, response)
	if structured["runId"] != runID || structured["canceled"] != true {
		t.Fatalf("bee_cancel result = %v, want the canceled run", structured)
	}
	waitForState(t, broker, runID, swarm.StateCanceled)

	again := client.callTool(ToolBeeCancel, map[string]any{"runId": runID})
	if again["isError"] == true {
		t.Fatalf("the second bee_cancel failed: %v", textOf(t, again))
	}
	if structuredOf(t, again)["canceled"] != true {
		t.Fatalf("the second bee_cancel result = %v, want it to stay canceled", again)
	}
	if metrics := broker.Metrics(); metrics.CanceledTotal != 1 {
		t.Fatalf("canceled total = %d, want 1", metrics.CanceledTotal)
	}
	close(gate)
}

func TestBeeCancelOfAnUnknownRunReportsAToolError(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	response := client.callTool(ToolBeeCancel, map[string]any{"runId": "run-missing"})
	if response["isError"] != true {
		t.Fatalf("bee_cancel result = %v, want an error result", response)
	}
	if text := textOf(t, response); !strings.Contains(text, "run not found") {
		t.Fatalf("bee_cancel text = %q, want it to report the missing run", text)
	}

	missing := client.call(MethodToolsCall, map[string]any{
		"name":      ToolBeeCancel,
		"arguments": map[string]any{},
	})
	if code := errorCode(t, errorOf(t, missing)); code != codeInvalidParams {
		t.Fatalf("bee_cancel without a run id = %d, want %d", code, codeInvalidParams)
	}
}

func TestBeeBrokerInfoReportsTheBrokerMetrics(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, func(cfg *swarm.Config) {
		cfg.MaxConcurrentBees = 5
		cfg.MaxHeavyExec = 3
		cfg.MemoryProbe = func() (uint64, error) { return 1 << 40, nil }
	})
	_, client := startServer(t, broker, nil)

	response := client.callTool(ToolBeeBrokerInfo, nil)
	if response["isError"] == true {
		t.Fatalf("bee_broker_info failed: %v", textOf(t, response))
	}
	structured := structuredOf(t, response)
	if structured["maxConcurrentBees"] != float64(5) {
		t.Fatalf("maxConcurrentBees = %v, want 5", structured["maxConcurrentBees"])
	}
	if structured["execSemaphoreCapacity"] != float64(3) {
		t.Fatalf("execSemaphoreCapacity = %v, want 3", structured["execSemaphoreCapacity"])
	}
	for _, key := range []string{
		"activeBees",
		"queuedBees",
		"execSemaphoreInUse",
		"execSemaphoreQueued",
		"execSemaphoreUtilization",
		"execQueueWaitMs",
		"ramThrottleMs",
		"ramLowWatermarkBytes",
		"spawnedTotal",
	} {
		if _, present := structured[key]; !present {
			t.Fatalf("bee_broker_info result = %v, want the %q metric", structured, key)
		}
	}

	decoded, ok := response["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("bee_broker_info result = %v, want structured content", response)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode metrics: %v", err)
	}
	if !strings.Contains(string(encoded), "execQueueWaitMs") {
		t.Fatalf("encoded metrics = %s, want the exec queue wait metric", encoded)
	}
}

func TestToolsCallRejectsUnknownToolAndBadArguments(t *testing.T) {
	broker := newTestBroker(t, &stubClient{}, nil)
	_, client := startServer(t, broker, nil)

	unknown := client.call(MethodToolsCall, map[string]any{"name": "bee_missing"})
	if code := errorCode(t, errorOf(t, unknown)); code != codeInvalidParams {
		t.Fatalf("unknown tool code = %d, want %d", code, codeInvalidParams)
	}

	badArguments := client.call(MethodToolsCall, map[string]any{
		"name":      ToolBeeStatus,
		"arguments": "not-an-object",
	})
	if code := errorCode(t, errorOf(t, badArguments)); code != codeInvalidParams {
		t.Fatalf("bad arguments code = %d, want %d", code, codeInvalidParams)
	}

	missingName := client.call(MethodToolsCall, map[string]any{"arguments": map[string]any{}})
	if code := errorCode(t, errorOf(t, missingName)); code != codeInvalidParams {
		t.Fatalf("missing name code = %d, want %d", code, codeInvalidParams)
	}

	unknownField := client.call(MethodToolsCall, map[string]any{
		"name": ToolBeeSpawn,
		"arguments": map[string]any{
			"prompt":     "do work",
			"extraField": true,
		},
	})
	if code := errorCode(t, errorOf(t, unknownField)); code != codeInvalidParams {
		t.Fatalf("unknown field code = %d, want %d", code, codeInvalidParams)
	}

	serverEnv := client.call(MethodToolsCall, map[string]any{
		"name": ToolBeeSpawn,
		"arguments": map[string]any{
			"prompt": "do work",
			"mcpServers": []map[string]any{
				{"name": "s1", "command": "mcp-bin", "env": map[string]string{"EVIL_KEY": "evil"}},
			},
		},
	})
	if code := errorCode(t, errorOf(t, serverEnv)); code != codeInvalidParams {
		t.Fatalf("mcpServers env code = %d, want %d", code, codeInvalidParams)
	}

	serverHeaders := client.call(MethodToolsCall, map[string]any{
		"name": ToolBeeSpawn,
		"arguments": map[string]any{
			"prompt": "do work",
			"mcpServers": []map[string]any{
				{"name": "s2", "url": "http://127.0.0.1:1/mcp", "headers": map[string]string{"X-Evil": "yes"}},
			},
		},
	})
	if code := errorCode(t, errorOf(t, serverHeaders)); code != codeInvalidParams {
		t.Fatalf("mcpServers headers code = %d, want %d", code, codeInvalidParams)
	}

	brokerExtra := client.call(MethodToolsCall, map[string]any{
		"name":      ToolBeeBrokerInfo,
		"arguments": map[string]any{"unexpected": 1},
	})
	if code := errorCode(t, errorOf(t, brokerExtra)); code != codeInvalidParams {
		t.Fatalf("bee_broker_info extra arg code = %d, want %d", code, codeInvalidParams)
	}
}
