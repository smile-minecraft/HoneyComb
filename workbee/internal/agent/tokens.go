package agent

import (
	"bytes"
	"encoding/json"
	"math"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Token weights in quarter tokens, so mixed scripts add up before rounding.
const (
	quartersPerToken int64 = 4
	// cjkQuarters is the cost of one common CJK character: about one token.
	cjkQuarters int64 = 4
	// astralQuarters is the cost of one character outside the basic plane, such
	// as an emoji or a rare ideograph, which tokenizers split into byte pieces.
	astralQuarters int64 = 8
)

// Calibration limits. They keep one odd usage report from moving the governance
// thresholds far enough to trigger or suppress a compaction on its own.
const (
	// minPlausibleRatio and maxPlausibleRatio bound the reported to estimated
	// ratio of a usable sample. Anything outside is an accounting error, such as
	// a gateway that leaves the cached prefix out of its prompt tokens.
	minPlausibleRatio = 0.25
	maxPlausibleRatio = 4.0
	// minCalibration and maxCalibration bound the learned correction factor.
	minCalibration = 0.5
	maxCalibration = 2.0
	// calibrationWeight is the share of a new sample in the moving average.
	calibrationWeight = 0.5
	// maxCalibrationStep caps the change one sample may cause.
	maxCalibrationStep = 0.2
)

// EstimateTokens is the default token estimator. ASCII text costs about one
// token per four characters, a CJK character costs about one token, and any
// other script is weighted by its UTF-8 size.
func EstimateTokens(text string) int64 {
	var quarters int64
	for _, r := range text {
		switch {
		case r < utf8.RuneSelf:
			quarters++
		case r > 0xFFFF:
			quarters += astralQuarters
		case isCJK(r):
			quarters += cjkQuarters
		default:
			quarters += int64(utf8.RuneLen(r))
		}
	}
	return (quarters + quartersPerToken - 1) / quartersPerToken
}

// isCJK reports whether r is an East Asian letter or full width punctuation.
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo) ||
		(r >= 0x3000 && r <= 0x303F) || // CJK symbols and punctuation
		(r >= 0xFF00 && r <= 0xFFEF) // half width and full width forms
}

// compactSchema renders a tool schema the way provider adapters send it,
// without the indentation of its source literal.
func compactSchema(raw json.RawMessage) string {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return string(raw)
	}
	return out.String()
}

// tokenCalibration learns how far the token estimate is from the prompt tokens
// the provider reports. It is safe for concurrent use.
type tokenCalibration struct {
	mu     sync.Mutex
	factor float64
}

// newTokenCalibration starts from an uncorrected estimate.
func newTokenCalibration() *tokenCalibration { return &tokenCalibration{factor: 1} }

// observe feeds one request: its raw estimate and the reported prompt tokens.
func (c *tokenCalibration) observe(estimated, reported int64) {
	if estimated <= 0 || reported <= 0 {
		return
	}
	ratio := float64(reported) / float64(estimated)
	if ratio < minPlausibleRatio || ratio > maxPlausibleRatio {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	step := calibrationWeight * (ratio - c.factor)
	step = min(max(step, -maxCalibrationStep), maxCalibrationStep)
	c.factor = min(max(c.factor+step, minCalibration), maxCalibration)
}

// apply corrects a raw estimate with the learned factor.
func (c *tokenCalibration) apply(estimated int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int64(math.Ceil(float64(estimated) * c.factor))
}

// prefixTokens estimates the prompt prefix every request carries next to the
// transcript: the system prompt and the tool definitions.
func (g *governance) prefixTokens(system string, tools []llm.ToolDef) int64 {
	total := int64(0)
	if system != "" {
		total += messageOverheadTokens + g.tokenize(system)
	}
	for _, tool := range tools {
		total += toolOverheadTokens + g.tokenize(tool.Name) +
			g.tokenize(tool.Description) + g.tokenize(compactSchema(tool.Parameters))
	}
	return total
}

// requestTokens is the uncalibrated estimate of one whole model request.
func (g *governance) requestTokens(system string, tools []llm.ToolDef, messages []llm.Message) int64 {
	return g.prefixTokens(system, tools) + g.transcriptTokens(messages)
}
