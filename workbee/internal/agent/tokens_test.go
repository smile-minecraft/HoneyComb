package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

const chineseSentence = "請先確認上下文壓縮門檻是否正確，再繼續處理後續的長對話內容。"

func TestEstimateTokensWeighsScripts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		text string
		want int64
	}{
		{"empty", "", 0},
		{"ascii rounds up", "abcde", 2},
		{"ascii", strings.Repeat("a", 4000), 1000},
		{"traditional chinese", "繁體中文", 4},
		{"full width punctuation", "，。「」！", 5},
		{"kana, hangul and bopomofo", "あア한ㄅ", 4},
		{"mixed chinese and english", "修正 loop.go 的 budget", 7},
		{"accented latin", "éé", 1},
		{"emoji and rare ideograph", "\U0001F600\U00020000", 4},
		{"invalid utf-8", "\xff\xfe", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := EstimateTokens(tc.text); got != tc.want {
				t.Fatalf("EstimateTokens(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
}

func TestChineseConversationReachesThePruneThreshold(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 50)
	var (
		messages []llm.Message
		bytes    int
	)
	for i := 0; i < 24; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		text := strings.Repeat(chineseSentence, 9)
		bytes += len(text)
		messages = append(messages, llm.TextMessage(role, text))
	}
	if legacy := int64(bytes / 4); g.decide(legacy).Action != actionNone {
		t.Fatalf("the byte heuristic (%d tokens) no longer misses this conversation", legacy)
	}
	used := g.requestTokens("", nil, messages)
	if got := g.decide(used).Action; got != actionPrune {
		t.Fatalf("action at %d tokens = %v, want prune", used, got)
	}
}

func TestToolSchemasAndSystemPromptCountTowardsTheBudget(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.InitialMessages = []llm.Message{
		llm.TextMessage(llm.RoleUser, strings.Repeat("old ", 1000)),
		llm.TextMessage(llm.RoleAssistant, "the newest answer "+strings.Repeat("x", 1200)),
	}
	cfg.Instructions = ""
	cfg.Context = ContextConfig{MaxTailTokens: 300}
	cfg.Context.MaxTokens = windowFor(t, cfg, 1400, 40)
	session := newSession(t, cfg)

	if err := session.applyGovernance(context.Background()); err != nil {
		t.Fatalf("applyGovernance: %v", err)
	}
	if got := session.Counters().Compactions; got != 0 {
		t.Fatalf("compactions before the tools = %d, want 0", got)
	}

	before := session.ContextThreshold().UsedTokens
	schema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"` +
		strings.Repeat("describes the argument ", 40) + `"}}}`)
	want := int64(0)
	for i := 0; want < cfg.Context.MaxTokens/2; i++ {
		tool := &Tool{
			Name:        fmt.Sprintf("mcp_tool_%03d", i),
			Description: "a bridged tool",
			Parameters:  schema,
			handler:     func(context.Context, Call) (Result, error) { return Result{}, nil },
		}
		if err := session.registry.register(tool); err != nil {
			t.Fatalf("register: %v", err)
		}
		want += toolOverheadTokens + EstimateTokens(tool.Name) +
			EstimateTokens(tool.Description) + EstimateTokens(string(schema))
	}
	if got := session.ContextThreshold().UsedTokens - before; got != want {
		t.Fatalf("the tools added %d tokens, want %d", got, want)
	}

	if err := session.applyGovernance(context.Background()); err != nil {
		t.Fatalf("applyGovernance: %v", err)
	}
	if got := session.Counters().Compactions; got != 1 {
		t.Fatalf("compactions with the tools = %d, want 1", got)
	}

	before = session.ContextThreshold().UsedTokens
	prompt := session.SystemPrompt()
	session.SetSystemPrompt(prompt + strings.Repeat("rule", 500))
	if got := session.ContextThreshold().UsedTokens - before; got != 500 {
		t.Fatalf("the longer system prompt added %d tokens, want 500", got)
	}
}

func TestSchemaIndentationIsNotCounted(t *testing.T) {
	t.Parallel()
	g := testGovernance(1000, 100, 50)
	tokens := func(schema string) int64 {
		return g.prefixTokens("", []llm.ToolDef{{Name: "t", Parameters: json.RawMessage(schema)}})
	}
	if indented, flat := tokens("{\n        \"type\":        \"object\"\n}"), tokens(`{"type":"object"}`); indented != flat {
		t.Fatalf("indented schema = %d tokens, flat schema = %d", indented, flat)
	}
}

func TestCompactionIsSkippedWhenItWouldGrowTheRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.InitialMessages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "goal"),
		llm.TextMessage(llm.RoleAssistant, strings.Repeat("x", 800)),
	}
	cfg.Instructions = ""
	cfg.Context = ContextConfig{MaxTailTokens: 100}
	cfg.Context.MaxTokens = windowFor(t, cfg, 200, 95)
	session := newSession(t, cfg)
	if err := session.applyGovernance(context.Background()); err != nil {
		t.Fatalf("applyGovernance: %v", err)
	}
	if got := session.Counters().Compactions; got != 0 {
		t.Fatalf("compactions = %d, want 0 when the summary is longer than the dropped head", got)
	}
}

func TestTokenCalibrationConvergesWithinBounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		reported int64
		want     float64
	}{
		{"accurate", 1000, 1},
		{"under-estimated", 1500, 1.5},
		{"over-estimated", 700, 0.7},
		{"upper bound", 3500, maxCalibration},
		{"lower bound", 300, minCalibration},
		{"missing usage", 0, 1},
		{"negative usage", -5, 1},
		{"cached prefix left out", 12, 1},
		{"implausibly large", 90000, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newTokenCalibration()
			for i := 0; i < 20; i++ {
				previous := c.factor
				c.observe(1000, tc.reported)
				if math.Abs(c.factor-previous) > maxCalibrationStep+1e-9 {
					t.Fatalf("one sample moved the factor from %f to %f", previous, c.factor)
				}
			}
			if math.Abs(c.factor-tc.want) > 0.01 {
				t.Fatalf("factor = %f, want %f", c.factor, tc.want)
			}
		})
	}
}

func TestTokenCalibrationAbsorbsASingleOutlier(t *testing.T) {
	t.Parallel()
	c := newTokenCalibration()
	c.observe(1000, 3900)
	if c.factor > 1+maxCalibrationStep {
		t.Fatalf("factor after one outlier = %f", c.factor)
	}
	for i := 0; i < 5; i++ {
		c.observe(1000, 1000)
	}
	if math.Abs(c.factor-1) > 0.01 {
		t.Fatalf("factor = %f, want it back at 1", c.factor)
	}
}

func TestTokenCalibrationIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	c := newTokenCalibration()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.observe(1000, 1200)
			_ = c.apply(1000)
		}()
	}
	wg.Wait()
}

// meteredClient reports factor times the estimate of each request as its
// prompt tokens, like a provider whose tokenizer differs from the estimator.
type meteredClient struct {
	*scriptedClient
	factor float64
}

func (c *meteredClient) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	estimate := newGovernance(ContextConfig{}).requestTokens(request.System, request.Tools, request.Messages)
	c.mu.Lock()
	if c.index < len(c.turns) {
		c.turns[c.index].usage.InputTokens = int(float64(estimate) * c.factor)
	}
	c.mu.Unlock()
	return c.scriptedClient.Stream(ctx, request)
}

func TestProviderUsageCalibratesTheGovernanceThresholds(t *testing.T) {
	t.Parallel()
	// The transcript of the last request is estimated at about 55 percent of
	// the window. Only the reported usage can move it across a threshold.
	cases := []struct {
		name        string
		factor      float64
		prunes      int64
		compactions int64
	}{
		{"accurate estimate stays untouched", 1, 0, 0},
		{"moderate under-estimate prunes", 1.28, 1, 0},
		{"large under-estimate compacts", 1.6, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			var turns []scriptedTurn
			for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
				env.writeFile(t, name, name+strings.Repeat(chineseSentence, 100)+"\n")
				turns = append(turns, scriptedTurn{
					calls:      []llm.ToolCall{toolCall(t, name, ToolRead, map[string]any{"path": name})},
					stopReason: llm.StopToolUse,
				})
			}
			turns = append(turns, scriptedTurn{text: "完成", stopReason: llm.StopEndTurn})
			client := &meteredClient{scriptedClient: newScriptedClient(turns...), factor: tc.factor}
			cfg := env.config(t, protocol.RoleWorker, client)
			cfg.Context = ContextConfig{MaxTailTokens: 300, MinPruneReclaimTokens: 100}
			cfg.Context.MaxTokens = windowFor(t, cfg, 3*EstimateTokens(strings.Repeat(chineseSentence, 100)), 55)
			session := newSession(t, cfg)

			outcome, err := session.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if outcome.StopReason != StopCompleted {
				t.Fatalf("StopReason = %q (%s)", outcome.StopReason, outcome.StopDetail)
			}
			counters := session.Counters()
			if counters.Prunes != tc.prunes || counters.Compactions != tc.compactions {
				t.Fatalf("prunes = %d, compactions = %d, want %d and %d",
					counters.Prunes, counters.Compactions, tc.prunes, tc.compactions)
			}
		})
	}
}
