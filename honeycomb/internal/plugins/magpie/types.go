package magpie

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Model address prefixes of the Magpie routing conventions.
const (
	// ModelPrefixGroup marks a routing group that fans out to several models.
	ModelPrefixGroup = "group/"
	// ModelPrefixAuto marks an automatic routing alias.
	ModelPrefixAuto = "auto/"
)

// IsGroupModelID reports whether id addresses a Magpie routing group.
func IsGroupModelID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), ModelPrefixGroup)
}

// IsAutoModelID reports whether id addresses a Magpie automatic routing alias.
func IsAutoModelID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), ModelPrefixAuto)
}

// HelloInfo is the gateway greeting returned by GET /api/hello.
type HelloInfo struct {
	// Name is the gateway instance name, when reported.
	Name string `json:"name,omitempty"`
	// Version is the gateway version, when reported.
	Version string `json:"version,omitempty"`
	// Status is the gateway self reported status, when reported.
	Status string `json:"status,omitempty"`
	// KeyHeld reports that the gateway is holding its upstream gateway key.
	KeyHeld bool `json:"keyHeld,omitempty"`
	// Features lists optional gateway capabilities.
	Features []string `json:"features,omitempty"`
}

// Model is one model the gateway advertises through GET /v1/models.
type Model struct {
	ID              string   `json:"id"`
	OwnedBy         string   `json:"owned_by,omitempty"`
	DisplayName     string   `json:"display_name,omitempty"`
	Reasoning       bool     `json:"reasoning,omitempty"`
	ReasoningLevels []string `json:"reasoning_levels,omitempty"`
	ContextWindow   int64    `json:"context_window,omitempty"`
	MaxOutputTokens int64    `json:"max_output_tokens,omitempty"`
	// IsGroup marks a group/* model that fans out to several upstream models.
	IsGroup bool `json:"-"`
	// IsAuto marks an auto/* automatic routing alias.
	IsAuto bool `json:"-"`
}

// ModelList is the result of GET /v1/models.
type ModelList struct {
	Object string  `json:"object,omitempty"`
	Data   []Model `json:"data"`
}

// GroupCount returns how many models are routing groups.
func (l *ModelList) GroupCount() int {
	if l == nil {
		return 0
	}
	count := 0
	for _, model := range l.Data {
		if model.IsGroup || IsGroupModelID(model.ID) {
			count++
		}
	}
	return count
}

// QuotaReport is the result of GET /v1/magpie/quotas.
type QuotaReport struct {
	// AsOf is when the gateway assembled the report, when reported.
	AsOf Timestamp `json:"asOf"`
	// Kept reports that the gateway answered from its cache.
	Kept bool `json:"kept,omitempty"`
	// Quotas holds one entry per subscription the gateway knows.
	Quotas []QuotaEntry `json:"quotas"`
}

// QuotaEntry is the quota of one provider subscription. A non-empty Error means
// the gateway could not read the quota: the quota is unknown, not empty.
type QuotaEntry struct {
	Provider string        `json:"provider"`
	Name     string        `json:"name,omitempty"`
	User     string        `json:"user,omitempty"`
	Plan     string        `json:"plan,omitempty"`
	Kind     string        `json:"kind,omitempty"`
	Error    string        `json:"error,omitempty"`
	AsOf     Timestamp     `json:"asOf"`
	Windows  []QuotaWindow `json:"windows,omitempty"`
	Balance  *QuotaBalance `json:"balance,omitempty"`
}

// UnmarshalJSON accepts both an object and a display string for balance so the
// real Magpie gateway schema ("$12.40") and structured wallet objects decode.
func (e *QuotaEntry) UnmarshalJSON(data []byte) error {
	type alias QuotaEntry
	var raw struct {
		alias
		Balance json.RawMessage `json:"balance"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*e = QuotaEntry(raw.alias)
	trimmed := bytes.TrimSpace(raw.Balance)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		e.Balance = nil
		return nil
	}
	if trimmed[0] == '"' {
		var display string
		if err := json.Unmarshal(trimmed, &display); err != nil {
			return err
		}
		if display = strings.TrimSpace(display); display != "" {
			e.Balance = &QuotaBalance{Display: display}
		}
		return nil
	}
	var balance QuotaBalance
	if err := json.Unmarshal(trimmed, &balance); err != nil {
		return err
	}
	e.Balance = &balance
	return nil
}

// QuotaWindow is one accounting window of a subscription quota. Numeric fields
// are pointers so that an explicit zero (remaining=0 means exhausted) is
// distinguishable from an unreported value.
type QuotaWindow struct {
	// Window is the window name the gateway reported, such as 5h, "5 hours", or
	// weekly. The live Magpie API publishes this field as name.
	Window      string        `json:"window"`
	Used        *float64      `json:"used,omitempty"`
	Remaining   *float64      `json:"remaining,omitempty"`
	Limit       *float64      `json:"limit,omitempty"`
	ResetsAt    Timestamp     `json:"resetsAt"`
	Unlimited   bool          `json:"unlimited,omitempty"`
	Text        bool          `json:"text,omitempty"`
	BalanceFlag bool          `json:"-"`
	PercentMode bool          `json:"-"`
	Display     string        `json:"display,omitempty"`
	Amount      *float64      `json:"amount,omitempty"`
	Unit        string        `json:"unit,omitempty"`
	Balance     *QuotaBalance `json:"balance,omitempty"`
}

// UnmarshalJSON accepts both window and name for the window label, and both a
// boolean flag and a structured object for balance.
func (w *QuotaWindow) UnmarshalJSON(data []byte) error {
	type alias QuotaWindow
	var raw struct {
		alias
		Name    string          `json:"name"`
		Balance json.RawMessage `json:"balance"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*w = QuotaWindow(raw.alias)
	if strings.TrimSpace(w.Window) == "" && strings.TrimSpace(raw.Name) != "" {
		w.Window = strings.TrimSpace(raw.Name)
		w.PercentMode = true
	}
	trimmed := bytes.TrimSpace(raw.Balance)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		w.Balance = nil
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		w.BalanceFlag = true
		w.Balance = nil
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		w.Balance = nil
		return nil
	}
	var balance QuotaBalance
	if err := json.Unmarshal(trimmed, &balance); err != nil {
		return err
	}
	w.Balance = &balance
	return nil
}

// QuotaBalance is a wallet style credit balance.
type QuotaBalance struct {
	// Amount is the remaining credit, when reported.
	Amount    *float64  `json:"amount,omitempty"`
	Remaining *float64  `json:"remaining,omitempty"`
	Used      *float64  `json:"used,omitempty"`
	Limit     *float64  `json:"limit,omitempty"`
	Unit      string    `json:"unit,omitempty"`
	ResetsAt  Timestamp `json:"resetsAt"`
	Unlimited bool      `json:"unlimited,omitempty"`
	Display   string    `json:"display,omitempty"`
}

// RouteDecision is the routing decision returned by GET /v1/magpie/route.
type RouteDecision struct {
	// Model is the model the gateway selected.
	Model string `json:"model"`
	// Group is the group/* route the decision belongs to, when any.
	Group string `json:"group,omitempty"`
	// Provider is the upstream provider that served the decision.
	Provider string `json:"provider,omitempty"`
	// Upstream is the upstream model behind a group or auto route.
	Upstream string `json:"upstream,omitempty"`
	// Fallback reports that the decision fell back to another model.
	Fallback bool `json:"fallback,omitempty"`
	// Reasons lists why the gateway routed or fell back.
	Reasons []string `json:"reasons,omitempty"`
	// RetryAfter is the seconds the gateway asked the client to wait.
	RetryAfter int `json:"retryAfter,omitempty"`
	// Sequence is the monotonic decision number, used as the after cursor.
	Sequence int64 `json:"sequence,omitempty"`
	// Session is the session the decision was made for.
	Session string `json:"session,omitempty"`
	// DecidedAt is when the gateway made the decision, when reported.
	DecidedAt Timestamp `json:"decidedAt"`
}

// LimitInfo is the gateway rate limit snapshot returned by GET /v1/magpie/limit.
type LimitInfo struct {
	Limit      int64     `json:"limit,omitempty"`
	Remaining  int64     `json:"remaining,omitempty"`
	Window     string    `json:"window,omitempty"`
	RetryAfter int       `json:"retryAfter,omitempty"`
	ResetAt    Timestamp `json:"resetAt"`
	Allowed    bool      `json:"allowed,omitempty"`
}
