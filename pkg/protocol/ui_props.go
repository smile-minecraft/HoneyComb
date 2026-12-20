package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Limits shared by every GenUI producer and consumer. The Host, the desktop
// client and the mobile client all validate against these numbers so a tree
// accepted by one side is accepted by every other side.
const (
	// MaxUITreeDepth is the deepest declarative tree accepted by
	// ValidateUITree. The root node counts as depth 1.
	MaxUITreeDepth = MaxDeclarativeUIDepth
	// MaxUITreeNodes caps how many nodes one tree may contain.
	MaxUITreeNodes = 4096
	// MaxUITreeBytes caps the summed size of every node text and props blob.
	MaxUITreeBytes = 1 << 20
	// MaxUITextBytes caps the visible text of a single node.
	MaxUITextBytes = 4096
	// MaxUIPropsBytes caps the props of a single node.
	MaxUIPropsBytes = 64 << 10
	// MaxUILiteralTextBytes caps one literal code or diff string. Literal
	// sections skip the markup screen but keep the size, UTF-8, control
	// character and emoji rules.
	MaxUILiteralTextBytes = 32 << 10
	// MaxUIMarkdownBytes caps the whole content of one markdown node. The cap
	// applies to the document as a whole, whatever its fence segmentation, so
	// a producer can never grow a document by spreading it over many small
	// fences.
	MaxUIMarkdownBytes = 32 << 10
	// MaxUIFenceInfoBytes caps the text that follows the backticks of a fence
	// line: the info string of an opening fence and the residual text of a
	// closing one.
	MaxUIFenceInfoBytes = 64
	// MaxUIReportedViolations caps how many violations one ValidateUITree call
	// reports, so a hostile tree cannot amplify into an unbounded error.
	MaxUIReportedViolations = 64
	// MaxUINodeIDBytes caps the length of one node id. Ids are the handles a
	// UIPatch and a UIActionEvent address a node by, so they stay short, plain
	// text.
	MaxUINodeIDBytes = 128
)

// UITone names the semantic colour of a node that can be toned.
type UITone string

const (
	// UIToneInfo marks neutral informational emphasis.
	UIToneInfo UITone = "info"
	// UIToneAccent marks brand emphasis.
	UIToneAccent UITone = "accent"
	// UIToneSuccess marks a confirmed or healthy state.
	UIToneSuccess UITone = "success"
	// UIToneWarning marks a state that needs attention but is not blocking.
	UIToneWarning UITone = "warning"
	// UIToneDanger marks a failing or destructive state.
	UIToneDanger UITone = "danger"
	// UIToneNeutral marks the absence of emphasis.
	UIToneNeutral UITone = "neutral"
)

var uiTones = newEnumSet("tone",
	UIToneInfo, UIToneAccent, UIToneSuccess, UIToneWarning, UIToneDanger, UIToneNeutral)

// calloutTones is the narrower tone domain a callout accepts. A callout always
// carries an opinion, so neutral is not a callout tone.
var calloutTones = newEnumSet("tone",
	UIToneInfo, UIToneAccent, UIToneSuccess, UIToneWarning, UIToneDanger)

// UIToneValues returns every tone a node may carry.
func UIToneValues() []UITone { return uiTones.Values() }

// IsValid reports whether t is a defined tone.
func (t UITone) IsValid() bool { return uiTones.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined tone.
func (t UITone) Validate() error { return uiTones.Validate(t) }

// UIMetricTrend names the direction a metric moved since the previous sample.
type UIMetricTrend string

const (
	// UIMetricTrendUp marks a metric that grew.
	UIMetricTrendUp UIMetricTrend = "up"
	// UIMetricTrendDown marks a metric that shrank.
	UIMetricTrendDown UIMetricTrend = "down"
	// UIMetricTrendNeutral marks a metric that did not move.
	UIMetricTrendNeutral UIMetricTrend = "neutral"
)

var uiMetricTrends = newEnumSet("trend",
	UIMetricTrendUp, UIMetricTrendDown, UIMetricTrendNeutral)

// UIMetricTrendValues returns every defined metric trend.
func UIMetricTrendValues() []UIMetricTrend { return uiMetricTrends.Values() }

// IsValid reports whether t is a defined metric trend.
func (t UIMetricTrend) IsValid() bool { return uiMetricTrends.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined metric trend.
func (t UIMetricTrend) Validate() error { return uiMetricTrends.Validate(t) }

// UIDiffLayout names how a diffView lays its two revisions out.
type UIDiffLayout string

const (
	// UIDiffLayoutUnified renders both revisions in one column.
	UIDiffLayoutUnified UIDiffLayout = "unified"
	// UIDiffLayoutSplit renders the revisions in two columns.
	UIDiffLayoutSplit UIDiffLayout = "split"
)

var uiDiffLayouts = newEnumSet("layout", UIDiffLayoutUnified, UIDiffLayoutSplit)

// UIDiffLayoutValues returns every defined diff layout.
func UIDiffLayoutValues() []UIDiffLayout { return uiDiffLayouts.Values() }

// IsValid reports whether l is a defined diff layout.
func (l UIDiffLayout) IsValid() bool { return uiDiffLayouts.IsValid(l) }

// Validate returns a *ValidationError when l is not a defined diff layout.
func (l UIDiffLayout) Validate() error { return uiDiffLayouts.Validate(l) }

// ApprovalRisk grades how dangerous the action an approval node guards is.
type ApprovalRisk string

const (
	// ApprovalRiskLow marks an action that is easy to undo.
	ApprovalRiskLow ApprovalRisk = "low"
	// ApprovalRiskMedium marks an action that touches shared state.
	ApprovalRiskMedium ApprovalRisk = "medium"
	// ApprovalRiskHigh marks an action that is destructive or irreversible.
	ApprovalRiskHigh ApprovalRisk = "high"
)

var approvalRisks = newEnumSet("risk", ApprovalRiskLow, ApprovalRiskMedium, ApprovalRiskHigh)

// ApprovalRiskValues returns every defined approval risk.
func ApprovalRiskValues() []ApprovalRisk { return approvalRisks.Values() }

// IsValid reports whether r is a defined approval risk.
func (r ApprovalRisk) IsValid() bool { return approvalRisks.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined approval risk.
func (r ApprovalRisk) Validate() error { return approvalRisks.Validate(r) }

// MarkdownProps is the props contract of a markdown node. Content is markdown
// prose: fenced code blocks keep their literal content, the text after the
// backticks of every fence line and everything outside a fence are screened by
// the strict text rules.
type MarkdownProps struct {
	Content string `json:"content"`
}

// Validate returns a *ValidationError describing every invalid field.
func (p MarkdownProps) Validate() error {
	var v ValidationError
	requireField(&v, "content", p.Content)
	return v.err()
}

// CalloutProps is the props contract of a callout node. Title is optional; an
// untitled callout renders its children only.
type CalloutProps struct {
	Tone  UITone `json:"tone"`
	Title string `json:"title,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (p CalloutProps) Validate() error {
	var v ValidationError
	calloutTones.collect(&v, "tone", p.Tone)
	return v.err()
}

// MetricProps is the props contract of a metric node. Value, Unit and Delta are
// preformatted text so a client renders them verbatim; Trend and Tone carry the
// semantics.
type MetricProps struct {
	Label string        `json:"label"`
	Value string        `json:"value"`
	Unit  string        `json:"unit,omitempty"`
	Delta string        `json:"delta,omitempty"`
	Trend UIMetricTrend `json:"trend,omitempty"`
	Tone  UITone        `json:"tone,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (p MetricProps) Validate() error {
	var v ValidationError
	requireField(&v, "label", p.Label)
	requireField(&v, "value", p.Value)
	if p.Trend != "" {
		uiMetricTrends.collect(&v, "trend", p.Trend)
	}
	if p.Tone != "" {
		uiTones.collect(&v, "tone", p.Tone)
	}
	return v.err()
}

// ProgressProps is the props contract of a progress node. Percent and every
// marker are percentages in the closed range 0 to 100.
type ProgressProps struct {
	Label   string    `json:"label"`
	Percent float64   `json:"percent"`
	Markers []float64 `json:"markers,omitempty"`
	Tone    UITone    `json:"tone,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field. Zero is a
// meaningful percentage, so ValidateUITree additionally requires the percent key
// to be present in the props object.
func (p ProgressProps) Validate() error {
	var v ValidationError
	requireField(&v, "label", p.Label)
	requireRange(&v, "percent", p.Percent, 0, 100)
	for i, marker := range p.Markers {
		requireRange(&v, fmt.Sprintf("markers[%d]", i), marker, 0, 100)
	}
	if p.Tone != "" {
		uiTones.collect(&v, "tone", p.Tone)
	}
	return v.err()
}

// DiffViewProps is the props contract of a diffView node. OldText and NewText
// are literal revisions: they are displayed verbatim and never screened for
// markup. Path names the file the diff belongs to and follows the same relative
// path rule as a plugin asset path, so it can neither be absolute nor escape
// its root.
type DiffViewProps struct {
	Path     string       `json:"path"`
	OldText  string       `json:"oldText"`
	NewText  string       `json:"newText"`
	Layout   UIDiffLayout `json:"layout,omitempty"`
	Language string       `json:"language,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field. Empty
// revisions are legal, so ValidateUITree additionally requires the oldText and
// newText keys to be present in the props object.
func (p DiffViewProps) Validate() error {
	var v ValidationError
	requireField(&v, "path", p.Path)
	if strings.TrimSpace(p.Path) != "" {
		if err := relativePathError(p.Path); err != nil {
			v.add("path", err.Error())
		}
	}
	if p.Layout != "" {
		uiDiffLayouts.collect(&v, "layout", p.Layout)
	}
	return v.err()
}

// ApprovalProps is the props contract of an approval node. Status reuses the
// ApprovalStatus domain of an ApprovalCard, so one approval keeps the same
// lifecycle wording everywhere. A pending approval must name both the action id
// that approves it and the action id that rejects it, so the client can always
// offer both controls.
type ApprovalProps struct {
	ApprovalID      string         `json:"approvalId"`
	Title           string         `json:"title"`
	Risk            ApprovalRisk   `json:"risk"`
	Status          ApprovalStatus `json:"status"`
	Summary         string         `json:"summary,omitempty"`
	ApproveActionID string         `json:"approveActionId,omitempty"`
	RejectActionID  string         `json:"rejectActionId,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (p ApprovalProps) Validate() error {
	var v ValidationError
	requireField(&v, "approvalId", p.ApprovalID)
	requireField(&v, "title", p.Title)
	approvalRisks.collect(&v, "risk", p.Risk)
	approvalStatuses.collect(&v, "status", p.Status)
	if p.Status == ApprovalStatusPending {
		requireField(&v, "approveActionId", p.ApproveActionID)
		requireField(&v, "rejectActionId", p.RejectActionID)
	}
	return v.err()
}

// TabsProps is the props contract of a tabs node. Labels carries one label per
// child, in child order, and ActiveIndex selects the visible child.
type TabsProps struct {
	ActiveIndex int      `json:"activeIndex"`
	Labels      []string `json:"labels"`
}

// Validate returns a *ValidationError describing every invalid field. Zero is a
// meaningful index, so ValidateUITree additionally requires the activeIndex key
// to be present in the props object and checked against the child count.
func (p TabsProps) Validate() error {
	var v ValidationError
	requireEntries(&v, "labels", p.Labels, true)
	if len(p.Labels) > 0 && (p.ActiveIndex < 0 || p.ActiveIndex >= len(p.Labels)) {
		v.add("activeIndex", fmt.Sprintf("must be between 0 and %d (got %d)", len(p.Labels)-1, p.ActiveIndex))
	}
	return v.err()
}

// decodeUIProps decodes raw props into dst and reports whether dst was filled.
// Absent or empty props keep the zero value of dst and report true.
func decodeUIProps(raw json.RawMessage, dst any) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isJSONNull(trimmed) {
		return true, nil
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return false, fmt.Errorf("must match the props contract (%v)", err)
	}
	return true, nil
}
