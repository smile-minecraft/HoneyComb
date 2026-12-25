package magpie

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// ProviderFallback names a quota entry that carried no provider.
	ProviderFallback = "magpie"
	// surfaceRootID is the id of the declarative surface root node.
	surfaceRootID = "magpie-surface"
	// unlimitedSuffix marks a bucket whose quota is unlimited.
	unlimitedSuffix = " (unlimited)"
	// maxSnapshotRows bounds the rows one snapshot list renders.
	maxSnapshotRows = 16
	// maxSnapshotFallbackRows bounds the fallback rows one snapshot renders.
	maxSnapshotFallbackRows = 5
	// maxSnapshotTextBytes bounds one scrubbed UI string.
	maxSnapshotTextBytes = 512
)

// GatewayState is the connection state rendered on the Magpie surface.
type GatewayState string

// The gateway connection states the surface renders.
const (
	// GatewayOnline means the gateway answered normally.
	GatewayOnline GatewayState = "online"
	// GatewayKeyHeld means the gateway refused with gateway_key_held.
	GatewayKeyHeld GatewayState = "key_held"
	// GatewayOffline means the gateway could not be reached.
	GatewayOffline GatewayState = "offline"
	// GatewayUnknown is the zero state before any probe.
	GatewayUnknown GatewayState = "unknown"
)

// ConvertQuotasToBuckets converts Magpie quota entries into protocol quota
// buckets.
//
// The conversion keeps unknown apart from empty:
//   - An entry with a non-empty Error is unknown, not empty, and produces no
//     bucket, so a gateway failure is never rendered as zero usage.
//   - An explicit remaining=0 is exhausted: used equals limit and percent 100.
//   - A window reporting neither a limit nor both used and remaining is unknown
//     and produces no bucket.
//   - An unlimited window keeps zero usage with an "(unlimited)" label.
//   - A window balance or an entry balance becomes a wallet bucket labelled
//     with its amount and unit. protocol.QuotaWindow has no wallet member, so a
//     balance without a window is reported under protocol.QuotaWindowTask.
//   - A window name outside the protocol windows is skipped unless it carries
//     a balance.
func ConvertQuotasToBuckets(entries []QuotaEntry) []protocol.QuotaBucket {
	buckets := make([]protocol.QuotaBucket, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Error) != "" {
			continue
		}
		buckets = append(buckets, entryBuckets(entry)...)
	}
	return buckets
}

// entryBuckets converts one error free quota entry.
func entryBuckets(entry QuotaEntry) []protocol.QuotaBucket {
	provider := strings.TrimSpace(entry.Provider)
	if provider == "" {
		provider = ProviderFallback
	}
	base := baseLabel(entry)
	out := make([]protocol.QuotaBucket, 0, len(entry.Windows)+1)
	for _, window := range entry.Windows {
		if bucket, ok := bucketFromWindow(provider, base, window); ok {
			out = append(out, bucket)
		}
	}
	if entry.Balance != nil {
		if bucket, ok := bucketFromBalance(provider, base, protocol.QuotaWindowTask, *entry.Balance, nil); ok {
			out = append(out, bucket)
		}
	}
	return out
}

// baseLabel builds the human readable subscription label of one entry.
func baseLabel(entry QuotaEntry) string {
	name := strings.TrimSpace(entry.Name)
	plan := strings.TrimSpace(entry.Plan)
	provider := strings.TrimSpace(entry.Provider)
	switch {
	case name != "" && plan != "" && !strings.EqualFold(name, plan):
		return name + " (" + plan + ")"
	case name != "":
		return name
	case plan != "":
		return plan
	case provider != "":
		return provider
	}
	return ProviderFallback
}

// bucketFromWindow converts one accounting window. It reports false when the
// window carries no usable usage meter.
func bucketFromWindow(provider, base string, window QuotaWindow) (protocol.QuotaBucket, bool) {
	protocolWindow, mapped := mapWindow(window.Window)
	balance := windowBalance(window)
	if !mapped {
		if balance == nil {
			return protocol.QuotaBucket{}, false
		}
		protocolWindow = protocol.QuotaWindowTask
	}
	resetAt := window.ResetsAt.Pointer()
	if window.Unlimited {
		return protocol.QuotaBucket{
			Provider: provider,
			Label:    base + " " + string(protocolWindow) + unlimitedSuffix,
			Window:   protocolWindow,
			ResetAt:  resetAt,
		}, true
	}
	if window.Text {
		return protocol.QuotaBucket{}, false
	}
	if balance != nil {
		return bucketFromBalance(provider, base, protocolWindow, *balance, resetAt)
	}
	limit, used, ok := usageNumbers(window.Used, window.Remaining, window.Limit, window.PercentMode && !window.BalanceFlag)
	if !ok {
		return protocol.QuotaBucket{}, false
	}
	label := base + " " + string(protocolWindow)
	if display := strings.TrimSpace(window.Display); display != "" {
		label += " (" + display + ")"
	}
	return protocol.QuotaBucket{
		Provider: provider,
		Label:    label,
		Window:   protocolWindow,
		Used:     used,
		Limit:    limit,
		Percent:  percentOf(used, limit),
		ResetAt:  resetAt,
	}, true
}

// mapWindow maps a Magpie window name to a protocol quota window.
func mapWindow(name string) (protocol.QuotaWindow, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "5h", "5-hour", "5 hour", "5 hours", "five_hour", "fivehour", "five-hour", "five hour", "five hours", "session", "rolling_5h":
		return protocol.QuotaWindowFiveHour, true
	case "daily", "day", "24h", "1d":
		return protocol.QuotaWindowDaily, true
	case "weekly", "week", "7d", "1w":
		return protocol.QuotaWindowWeekly, true
	case "monthly", "month", "30d", "1m", "billing_cycle", "billing-cycle":
		return protocol.QuotaWindowMonthly, true
	case "task", "run", "per_task":
		return protocol.QuotaWindowTask, true
	}
	return "", false
}

// windowBalance returns the wallet balance a window carries, preferring the
// explicit balance object and falling back to the amount/unit fields.
func windowBalance(window QuotaWindow) *QuotaBalance {
	if window.Balance != nil {
		merged := *window.Balance
		if !merged.ResetsAt.IsSet() {
			merged.ResetsAt = window.ResetsAt
		}
		if !merged.Unlimited {
			merged.Unlimited = window.Unlimited
		}
		return &merged
	}
	if window.Amount == nil && strings.TrimSpace(window.Unit) == "" {
		return nil
	}
	return &QuotaBalance{
		Amount:    window.Amount,
		Unit:      window.Unit,
		ResetsAt:  window.ResetsAt,
		Unlimited: window.Unlimited,
		Display:   window.Display,
	}
}

// usageNumbers resolves the used and limit pair of a window. When allowPercent
// is true and the gateway reported percentage readings without a total limit
// (as the live Magpie API does for 0-100 windows), limit defaults to 100.
func usageNumbers(used, remaining, limit *float64, allowPercent bool) (float64, float64, bool) {
	switch {
	case limit != nil && *limit > 0:
		cap := *limit
		if used != nil {
			return cap, nonNegative(*used), true
		}
		if remaining != nil {
			return cap, nonNegative(cap - *remaining), true
		}
		return 0, 0, false
	case used != nil && remaining != nil:
		cap := nonNegative(*used) + nonNegative(*remaining)
		if cap <= 0 {
			return 0, 0, false
		}
		return cap, nonNegative(*used), true
	case allowPercent && remaining != nil && *remaining >= 0 && *remaining <= 100:
		return 100, nonNegative(100 - *remaining), true
	case allowPercent && used != nil && *used >= 0 && *used <= 100:
		return 100, nonNegative(*used), true
	}
	return 0, 0, false
}

// bucketFromBalance converts a wallet balance into a bucket.
func bucketFromBalance(provider, base string, window protocol.QuotaWindow, balance QuotaBalance, fallbackReset *time.Time) (protocol.QuotaBucket, bool) {
	resetAt := balance.ResetsAt.Pointer()
	if resetAt == nil {
		resetAt = fallbackReset
	}
	if balance.Unlimited {
		return protocol.QuotaBucket{
			Provider: provider,
			Label:    base + " balance" + unlimitedSuffix,
			Window:   window,
			ResetAt:  resetAt,
		}, true
	}
	amount, haveAmount := balanceAmount(balance)
	limit := 0.0
	haveLimit := false
	if balance.Limit != nil && *balance.Limit > 0 {
		limit = *balance.Limit
		haveLimit = true
	}
	used := 0.0
	haveUsed := false
	if balance.Used != nil {
		used = nonNegative(*balance.Used)
		haveUsed = true
	}
	display := strings.TrimSpace(balance.Display)
	if !haveAmount && !haveUsed && !haveLimit && display == "" {
		return protocol.QuotaBucket{}, false
	}
	if !haveLimit && haveAmount {
		limit = amount
	}
	if !haveUsed && haveAmount {
		used = nonNegative(limit - amount)
	}
	label := base + " balance"
	if haveAmount {
		label += " " + formatAmount(amount, balance.Unit)
	} else if unit := strings.TrimSpace(balance.Unit); unit != "" {
		label += " " + unit
	}
	if display != "" {
		label += " (" + display + ")"
	}
	return protocol.QuotaBucket{
		Provider: provider,
		Label:    label,
		Window:   window,
		Used:     used,
		Limit:    limit,
		Percent:  percentOf(used, limit),
		ResetAt:  resetAt,
	}, true
}

// balanceAmount picks the remaining credit of a balance.
func balanceAmount(balance QuotaBalance) (float64, bool) {
	if balance.Amount != nil {
		return nonNegative(*balance.Amount), true
	}
	if balance.Remaining != nil {
		return nonNegative(*balance.Remaining), true
	}
	return 0, false
}

// nonNegative clamps a negative gateway value to zero.
func nonNegative(value float64) float64 {
	if value < 0 || math.IsNaN(value) {
		return 0
	}
	return value
}

// percentOf returns the clamped usage percentage rounded to two decimals.
func percentOf(used, limit float64) float64 {
	if limit <= 0 {
		return 0
	}
	percent := used / limit * 100
	if percent < 0 || math.IsNaN(percent) {
		return 0
	}
	if percent > 100 {
		percent = 100
	}
	return math.Round(percent*100) / 100
}

// formatAmount renders an amount with its optional unit.
func formatAmount(amount float64, unit string) string {
	text := strconv.FormatFloat(amount, 'f', -1, 64)
	if trimmed := strings.TrimSpace(unit); trimmed != "" {
		return text + " " + trimmed
	}
	return text
}

// SurfaceInput is everything BuildSurfaceSnapshot renders. It never carries the
// gateway API key.
type SurfaceInput struct {
	// State is the gateway connection state.
	State GatewayState
	// GatewayURL is the configured gateway base URL. Credentials, query and
	// fragment are stripped before it is shown.
	GatewayURL string
	// Hello is the last GET /api/hello reply, when one succeeded.
	Hello *HelloInfo
	// Models is the last GET /v1/models result.
	Models []Model
	// Quotas is the last GET /v1/magpie/quotas result.
	Quotas []QuotaEntry
	// Routes are the recent routing decisions, oldest first.
	Routes []RouteDecision
	// UpdatedAt is when the snapshot was assembled.
	UpdatedAt time.Time
	// Secrets are opaque values, such as the gateway API key, that are
	// redacted from every rendered text before the snapshot is returned.
	Secrets []string
}

// BuildSurfaceSnapshot builds the declarative status snapshot of the Magpie
// gateway: the connection state, the endpoint, the model and route group
// counts, every subscription quota percentage with its reset time, and the most
// recent fallback routes. Every dynamic string is scrubbed to printable ASCII,
// so the snapshot can carry neither system emoji nor control characters, and it
// never includes an API key.
func BuildSurfaceSnapshot(input SurfaceInput) protocol.DeclarativeUINode {
	state := normalizeState(input.State)
	children := make([]protocol.DeclarativeUINode, 0, 8+maxSnapshotRows+maxSnapshotFallbackRows)
	children = append(children,
		badgeNode("magpie-gateway-status", "Gateway: "+stateText(state), stateTone(state)),
		badgeNode("magpie-gateway-url", "Endpoint: "+displayGatewayURL(input.GatewayURL), "neutral"),
		versionNode(input.Hello),
		badgeNode("magpie-model-summary", modelSummary(input.Models), "neutral"),
	)
	children = append(children, quotaListNodes(input.Quotas)...)
	children = append(children, fallbackListNodes(input.Routes)...)
	children = append(children, badgeNode("magpie-updated-at", "Updated: "+snapshotTime(input.UpdatedAt), "neutral"))
	node := protocol.DeclarativeUINode{
		ID:       surfaceRootID,
		Type:     protocol.UINodeStack,
		Props:    json.RawMessage(`{"gap":8,"orientation":"vertical"}`),
		Children: children,
	}
	return redactNode(node, input.Secrets)
}

// redactNode replaces every configured secret in the rendered text of a node
// tree, so a gateway that echoes the API key can never leak it to the UI.
func redactNode(node protocol.DeclarativeUINode, secrets []string) protocol.DeclarativeUINode {
	cleaned := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return node
	}
	return redactNodeText(node, cleaned)
}

// redactNodeText walks the tree and rewrites secret bearing text.
func redactNodeText(node protocol.DeclarativeUINode, secrets []string) protocol.DeclarativeUINode {
	for _, secret := range secrets {
		node.Text = strings.ReplaceAll(node.Text, secret, "[redacted]")
	}
	node.Text = scrubText(node.Text)
	if len(node.Children) > 0 {
		children := make([]protocol.DeclarativeUINode, len(node.Children))
		for index, child := range node.Children {
			children[index] = redactNodeText(child, secrets)
		}
		node.Children = children
	}
	return node
}

// versionNode renders the gateway version reported by /api/hello.
func versionNode(hello *HelloInfo) protocol.DeclarativeUINode {
	version := ""
	if hello != nil {
		version = scrubText(hello.Version)
	}
	if version == "" {
		version = "not reported"
	}
	return badgeNode("magpie-gateway-version", "Gateway version: "+version, "neutral")
}

// quotaListNodes renders one row per quota bucket plus one row per errored
// entry. An errored entry is reported as unavailable, never as zero usage.
func quotaListNodes(entries []QuotaEntry) []protocol.DeclarativeUINode {
	rows := make([]protocol.DeclarativeUINode, 0, maxSnapshotRows)
	if latest := latestQuotaAsOf(entries); !latest.IsZero() {
		rows = append(rows, badgeNode("magpie-quota-as-of", "Quotas as of: "+latest.UTC().Format(time.RFC3339), "neutral"))
	}
	for index, bucket := range ConvertQuotasToBuckets(entries) {
		if len(rows) >= maxSnapshotRows {
			break
		}
		rows = append(rows, badgeNode(fmt.Sprintf("magpie-quota-%d", index), quotaRowText(bucket), quotaTone(bucket)))
	}
	for index, entry := range entries {
		if strings.TrimSpace(entry.Error) == "" {
			continue
		}
		if len(rows) >= maxSnapshotRows {
			break
		}
		provider := scrubText(entry.Provider)
		if provider == "" {
			provider = ProviderFallback
		}
		rows = append(rows, badgeNode(fmt.Sprintf("magpie-quota-error-%d", index), "Quota unavailable for "+provider, "warn"))
	}
	if len(rows) == 0 {
		rows = append(rows, badgeNode("magpie-quota-empty", "No quota data reported", "muted"))
	}
	return []protocol.DeclarativeUINode{{
		ID:       "magpie-quota-list",
		Type:     protocol.UINodeList,
		Props:    json.RawMessage(`{"kind":"quota-list"}`),
		Children: rows,
	}}
}

// latestQuotaAsOf returns the newest asOf any entry reported.
func latestQuotaAsOf(entries []QuotaEntry) time.Time {
	var latest time.Time
	for _, entry := range entries {
		if at := entry.AsOf.Pointer(); at != nil && at.After(latest) {
			latest = *at
		}
	}
	return latest
}

// quotaRowText renders the percentage and reset time of one bucket.
func quotaRowText(bucket protocol.QuotaBucket) string {
	provider := scrubText(bucket.Provider)
	label := scrubText(bucket.Label)
	head := label
	if provider != "" && !strings.EqualFold(provider, label) {
		head = provider + " - " + label
	}
	if strings.HasSuffix(bucket.Label, unlimitedSuffix) {
		return head + ": unlimited"
	}
	text := head + ": " + formatPercent(bucket.Percent) + "% used"
	if bucket.ResetAt != nil {
		text += ", resets " + bucket.ResetAt.UTC().Format(time.RFC3339)
	}
	return text
}

// quotaTone picks the tone of a quota row.
func quotaTone(bucket protocol.QuotaBucket) string {
	if strings.HasSuffix(bucket.Label, unlimitedSuffix) {
		return "ok"
	}
	switch {
	case bucket.Percent >= 100:
		return "danger"
	case bucket.Percent >= 80:
		return "warn"
	}
	return "ok"
}

// formatPercent renders a percentage with the shortest exact digits.
func formatPercent(percent float64) string {
	rounded := math.Round(percent*100) / 100
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

// fallbackListNodes renders the most recent fallback routes, oldest first.
func fallbackListNodes(routes []RouteDecision) []protocol.DeclarativeUINode {
	rows := make([]protocol.DeclarativeUINode, 0, maxSnapshotFallbackRows)
	for index := len(routes) - 1; index >= 0 && len(rows) < maxSnapshotFallbackRows; index-- {
		if !routes[index].Fallback {
			continue
		}
		rows = append(rows, badgeNode(fmt.Sprintf("magpie-fallback-%d", len(rows)), fallbackText(routes[index]), "warn"))
	}
	reverseNodes(rows)
	if len(rows) == 0 {
		rows = append(rows, badgeNode("magpie-fallback-empty", "No fallback routes recorded", "muted"))
	}
	return []protocol.DeclarativeUINode{{
		ID:       "magpie-fallback-list",
		Type:     protocol.UINodeList,
		Props:    json.RawMessage(`{"kind":"fallback-list"}`),
		Children: rows,
	}}
}

// fallbackText renders one fallback decision.
func fallbackText(decision RouteDecision) string {
	model := scrubText(decision.Model)
	if model == "" {
		model = scrubText(decision.Group)
	}
	if model == "" {
		model = "unknown model"
	}
	text := "Fallback: " + model
	if upstream := scrubText(decision.Upstream); upstream != "" && upstream != model {
		text += " -> " + upstream
	}
	if provider := scrubText(decision.Provider); provider != "" {
		text += " via " + provider
	}
	reasons := make([]string, 0, len(decision.Reasons))
	for _, reason := range decision.Reasons {
		if trimmed := scrubText(reason); trimmed != "" {
			reasons = append(reasons, trimmed)
		}
	}
	if len(reasons) > 0 {
		text += " (" + strings.Join(reasons, ", ") + ")"
	}
	if decision.Sequence > 0 {
		text += " #" + strconv.FormatInt(decision.Sequence, 10)
	}
	return text
}

// reverseNodes reverses a row slice in place.
func reverseNodes(nodes []protocol.DeclarativeUINode) {
	for left, right := 0, len(nodes)-1; left < right; left, right = left+1, right-1 {
		nodes[left], nodes[right] = nodes[right], nodes[left]
	}
}

// modelSummary counts the models, route groups and auto aliases.
func modelSummary(models []Model) string {
	groups := 0
	aliases := 0
	for _, model := range models {
		if model.IsGroup || IsGroupModelID(model.ID) {
			groups++
		}
		if model.IsAuto || IsAutoModelID(model.ID) {
			aliases++
		}
	}
	return fmt.Sprintf("Models: %d total, %d route groups, %d auto aliases", len(models), groups, aliases)
}

// normalizeState folds an unknown state into GatewayUnknown.
func normalizeState(state GatewayState) GatewayState {
	switch state {
	case GatewayOnline, GatewayKeyHeld, GatewayOffline, GatewayUnknown:
		return state
	}
	return GatewayUnknown
}

// stateText renders the connection state as ASCII text.
func stateText(state GatewayState) string {
	switch state {
	case GatewayOnline:
		return "online"
	case GatewayKeyHeld:
		return "key held"
	case GatewayOffline:
		return "offline"
	}
	return "unknown"
}

// stateTone picks the badge tone of a connection state.
func stateTone(state GatewayState) string {
	switch state {
	case GatewayOnline:
		return "ok"
	case GatewayKeyHeld:
		return "danger"
	case GatewayOffline:
		return "warn"
	}
	return "muted"
}

// displayGatewayURL renders the gateway URL without credentials, query or
// fragment.
func displayGatewayURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "not configured"
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "configured gateway"
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		if scrubbed := scrubText(parsed.Host); scrubbed != "" {
			return scrubbed
		}
		return "configured gateway"
	}
	sanitized := scheme + "://" + parsed.Host + strings.TrimRight(parsed.Path, "/")
	if scrubbed := scrubText(sanitized); scrubbed != "" {
		return scrubbed
	}
	return "configured gateway"
}

// snapshotTime renders a snapshot timestamp.
func snapshotTime(at time.Time) string {
	if at.IsZero() {
		return "not reported"
	}
	return at.UTC().Format(time.RFC3339)
}

// badgeNode builds one badge node with scrubbed text.
func badgeNode(id, text, tone string) protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID:    id,
		Type:  protocol.UINodeBadge,
		Text:  scrubText(text),
		Props: toneProps(tone),
	}
}

// toneProps encodes the badge tone prop.
func toneProps(tone string) json.RawMessage {
	encoded, err := json.Marshal(map[string]string{"tone": tone})
	if err != nil {
		return nil
	}
	return encoded
}

// scrubText keeps printable ASCII, replaces everything else (including system
// emoji and control characters) with a space, and caps the length.
func scrubText(value string) string {
	if value == "" {
		return ""
	}
	var builder strings.Builder
	for _, r := range value {
		if builder.Len() >= maxSnapshotTextBytes {
			break
		}
		if r >= 0x20 && r <= 0x7e {
			builder.WriteRune(r)
			continue
		}
		builder.WriteByte(' ')
	}
	return strings.TrimSpace(builder.String())
}
