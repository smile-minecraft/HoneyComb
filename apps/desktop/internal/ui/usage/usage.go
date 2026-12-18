// Package usage implements the headless state model, geometry, and semantic
// style description of the bottom-left context and usage dock of HoneyComb
// Studio: the always visible context bar and the three section drawer that
// expands upward from it.
//
// The drawer has three sections: Tools (host selection, external editor, and
// project scripts), Git (branch and worktree switching, repository publishing,
// and a direct jump to the uncommitted diff), and Meters (the context meter
// with its prune and compact markers plus one meter per provider quota bucket).
// Plugin usage actions mount into the section they declare. The package depends
// only on the Go standard library and pkg/protocol and performs no I/O.
package usage

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Dock geometry in density-independent pixels. The dock sits at the bottom of
// the 248 px sidebar.
const (
	// Width is the dock width.
	Width = 248
	// BarHeight is the height of the always visible context bar.
	BarHeight = 28
	// RowHeight is the height of one drawer row.
	RowHeight = 30
	// SectionHeaderHeight is the height of one drawer section header.
	SectionHeaderHeight = 24
)

// Semantic theme token keys referenced by the dock. Every key matches a
// pkg/protocol ThemePalette JSON field name.
const (
	// TokenBgDeck is the context bar surface and the resting drawer row surface.
	TokenBgDeck = "bgDeck"
	// TokenBgElevated is the drawer surface.
	TokenBgElevated = "bgElevated"
	// TokenBgActive is the surface of an active toggle row.
	TokenBgActive = "bgActive"
	// TokenBorderHairline is the bar top border and the section separators.
	TokenBorderHairline = "borderHairline"
	// TokenBorderDefault is the outline of the add project script row.
	TokenBorderDefault = "borderDefault"
	// TokenTextPrimary is the primary label colour.
	TokenTextPrimary = "textPrimary"
	// TokenTextSecondary is the branch label colour.
	TokenTextSecondary = "textSecondary"
	// TokenTextMuted is the colour of row details and disabled labels.
	TokenTextMuted = "textMuted"
	// TokenAccentHoney is the pace marker and plugin action accent.
	TokenAccentHoney = "accentHoney"
	// TokenSignalRed is the compact marker colour.
	TokenSignalRed = "signalRed"
	// TokenStatusSuccess is the published repository colour.
	TokenStatusSuccess = "statusSuccess"
	// TokenStatusReview is the prune marker colour.
	TokenStatusReview = "statusReview"
	// TokenTrackBg is the meter track colour.
	TokenTrackBg = "trackBg"
	// TokenTrackFill is the meter fill colour.
	TokenTrackFill = "trackFill"
)

// RequiredTokens returns every theme token key the dock references, once each.
func RequiredTokens() []string {
	return []string{
		TokenBgDeck,
		TokenBgElevated,
		TokenBgActive,
		TokenBorderHairline,
		TokenBorderDefault,
		TokenTextPrimary,
		TokenTextSecondary,
		TokenTextMuted,
		TokenAccentHoney,
		TokenSignalRed,
		TokenStatusSuccess,
		TokenStatusReview,
		TokenTrackBg,
		TokenTrackFill,
	}
}

// Monochrome SVG icon keys used by the dock rows.
const (
	// IconHostLocal is the local host glyph.
	IconHostLocal = "laptop"
	// IconHostRemote is the remote host glyph.
	IconHostRemote = "server"
	// IconEditor is the external editor glyph.
	IconEditor = "external-editor"
	// IconPlus is the add project script glyph.
	IconPlus = "plus"
	// IconScript is the project script glyph.
	IconScript = "terminal"
	// IconBranch is the branch switch glyph.
	IconBranch = "git-branch"
	// IconWorktree is the worktree switch glyph.
	IconWorktree = "git-worktree"
	// IconPublish is the publish repository glyph.
	IconPublish = "cloud-upload"
	// IconDiff is the uncommitted changes glyph.
	IconDiff = "diff"
	// IconMeter is the meter glyph.
	IconMeter = "meter"
	// IconPlugin is the fallback glyph of a plugin usage action.
	IconPlugin = "plugin"
)

// IconKeys returns every SVG icon key the dock renders itself.
func IconKeys() []string {
	return []string{
		IconHostLocal, IconHostRemote, IconEditor, IconPlus, IconScript,
		IconBranch, IconWorktree, IconPublish, IconDiff, IconMeter, IconPlugin,
	}
}

// IsIconKey reports whether key is one of the built-in dock icon keys.
func IsIconKey(key string) bool {
	for _, icon := range IconKeys() {
		if key == icon {
			return true
		}
	}
	return false
}

// Row identifiers. Prefixed identifiers are stable so the shell can address a
// row without holding a reference to it.
const (
	// RowHostLocal selects the local execution host.
	RowHostLocal = "tools.host.local"
	// RowHostRemote selects the remote execution host.
	RowHostRemote = "tools.host.remote"
	// RowEditor opens the external editor action.
	RowEditor = "tools.editor"
	// RowAddScript starts the add project script flow.
	RowAddScript = "tools.add-script"
	// RowScriptPrefix prefixes the project script rows.
	RowScriptPrefix = "tools.script."
	// RowBranch switches the git branch.
	RowBranch = "git.branch"
	// RowWorktree switches the git worktree.
	RowWorktree = "git.worktree"
	// RowPublish publishes the repository.
	RowPublish = "git.publish"
	// RowChanges opens the uncommitted changes diff.
	RowChanges = "git.changes"
	// RowContext is the context meter row.
	RowContext = "meters.context"
	// RowQuotaPrefix prefixes the provider quota meter rows.
	RowQuotaPrefix = "meters.quota."
	// RowPluginPrefix prefixes the plugin usage action rows.
	RowPluginPrefix = "plugin."
)

// Section identifies one of the three drawer sections.
type Section string

const (
	// SectionTools holds the host switch, the external editor action, and the
	// project scripts.
	SectionTools Section = "tools"
	// SectionGit holds the branch and worktree actions, the publish action, and
	// the uncommitted changes jump.
	SectionGit Section = "git"
	// SectionMeters holds the context meter, the provider quota meters, and the
	// plugin usage actions that mount into the meters section.
	SectionMeters Section = "meters"
)

// SectionValues returns the drawer sections in render order.
func SectionValues() []Section {
	return []Section{SectionTools, SectionGit, SectionMeters}
}

// SectionTitle returns the header text of a drawer section.
func SectionTitle(section Section) string {
	switch section {
	case SectionTools:
		return "Tools"
	case SectionGit:
		return "Git"
	case SectionMeters:
		return "Meters"
	default:
		return string(section)
	}
}

// isSection reports whether section is one of the three drawer sections.
func isSection(section Section) bool {
	for _, candidate := range SectionValues() {
		if section == candidate {
			return true
		}
	}
	return false
}

// HostKind is the execution host the Tools section targets.
type HostKind string

const (
	// HostLocal runs commands on the local machine.
	HostLocal HostKind = "local"
	// HostRemote runs commands on the configured remote host.
	HostRemote HostKind = "remote"
)

// HostKindValues returns every supported host.
func HostKindValues() []HostKind { return []HostKind{HostLocal, HostRemote} }

// IsValid reports whether h is a supported host.
func (h HostKind) IsValid() bool {
	for _, candidate := range HostKindValues() {
		if h == candidate {
			return true
		}
	}
	return false
}

// Validate returns an error when h is not a supported host.
func (h HostKind) Validate() error {
	if h.IsValid() {
		return nil
	}
	return fmt.Errorf("usage: host must be %q or %q (got %q)", HostLocal, HostRemote, h)
}

// Editor is the external editor action row.
type Editor struct {
	ID    string
	Title string
}

// DefaultEditor returns the default external editor action, "Open in VS Code".
func DefaultEditor() Editor {
	return Editor{ID: "vscode", Title: "Open in VS Code"}
}

// Validate returns an error when the editor action cannot be rendered.
func (e Editor) Validate() error {
	if strings.TrimSpace(e.ID) == "" {
		return fmt.Errorf("usage: editor id is required")
	}
	if strings.TrimSpace(e.Title) == "" {
		return fmt.Errorf("usage: editor %q title is required", e.ID)
	}
	return nil
}

// ProjectScript is one entry of the "+ Add project script" list.
type ProjectScript struct {
	ID      string
	Name    string
	Command string
}

// Validate returns an error when the project script cannot be rendered.
func (s ProjectScript) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("usage: project script id is required")
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("usage: project script %q name is required", s.ID)
	}
	if strings.TrimSpace(s.Command) == "" {
		return fmt.Errorf("usage: project script %q command is required", s.ID)
	}
	return nil
}

// ActionKind identifies a command the dock emits to the shell.
type ActionKind string

const (
	// ActionSelectHost switches the execution host.
	ActionSelectHost ActionKind = "select_host"
	// ActionSelectEditor opens the external editor action.
	ActionSelectEditor ActionKind = "select_editor"
	// ActionAddProjectScript starts the add project script flow.
	ActionAddProjectScript ActionKind = "add_project_script"
	// ActionRunProjectScript runs one project script.
	ActionRunProjectScript ActionKind = "run_project_script"
	// ActionSwitchBranch opens the branch switcher.
	ActionSwitchBranch ActionKind = "switch_branch"
	// ActionSwitchWorktree opens the worktree switcher.
	ActionSwitchWorktree ActionKind = "switch_worktree"
	// ActionPublishRepository publishes the repository.
	ActionPublishRepository ActionKind = "publish_repository"
	// ActionOpenDiff jumps to the right-hand editor diff.
	ActionOpenDiff ActionKind = "open_diff"
	// ActionPluginCommand invokes a plugin contributed usage action.
	ActionPluginCommand ActionKind = "plugin_command"
)

// OpenDiffAction instructs the shell to open the right-hand editor diff for the
// current worktree. It is the payload of the "Changes Uncommitted" row.
type OpenDiffAction struct {
	SessionID        string
	ProjectID        string
	Branch           string
	WorktreePath     string
	UncommittedFiles int64
	Additions        int64
	Deletions        int64
}

// Action is one command emitted by the dock controller.
type Action struct {
	Kind     ActionKind
	Section  Section
	RowID    string
	TargetID string
	Command  string
	Diff     *OpenDiffAction
}

// RowKind identifies the interaction a drawer row supports.
type RowKind string

const (
	// RowKindToggle is a two state selector row.
	RowKindToggle RowKind = "toggle"
	// RowKindAction is a clickable action row.
	RowKindAction RowKind = "action"
	// RowKindMeter is a read only meter row.
	RowKindMeter RowKind = "meter"
)

// MarkerKind identifies why a meter reference line is drawn.
type MarkerKind string

const (
	// MarkerPrune marks the context usage at which old tool output is pruned.
	MarkerPrune MarkerKind = "prune"
	// MarkerCompact marks the context usage at which the transcript is compacted.
	MarkerCompact MarkerKind = "compact"
	// MarkerPace marks the expected usage at the current point of the quota
	// accounting window.
	MarkerPace MarkerKind = "pace"
)

// MeterMarker is a reference line drawn across a meter track.
type MeterMarker struct {
	Kind    MarkerKind
	Percent float64
	Label   string
	Token   string
}

// Meter is one progress meter rendered in the Meters section.
type Meter struct {
	ID         string
	Title      string
	Detail     string
	Percent    float64
	TrackToken string
	FillToken  string
	Markers    []MeterMarker
}

// Tokens returns every distinct theme token the meter references.
func (m Meter) Tokens() []string {
	candidates := []string{m.TrackToken, m.FillToken}
	for _, marker := range m.Markers {
		candidates = append(candidates, marker.Token)
	}
	return uniqueTokens(candidates)
}

// Row is one renderable drawer row.
type Row struct {
	ID          string
	Kind        RowKind
	Section     Section
	Title       string
	Detail      string
	Icon        string
	Active      bool
	Disabled    bool
	Background  string
	Foreground  string
	DetailToken string
	Border      string
	Meter       *Meter
}

// Tokens returns every distinct theme token the row references.
func (r Row) Tokens() []string {
	candidates := []string{r.Background, r.Foreground, r.DetailToken, r.Border}
	if r.Meter != nil {
		candidates = append(candidates, r.Meter.Tokens()...)
	}
	return uniqueTokens(candidates)
}

// SectionView is one rendered drawer section.
type SectionView struct {
	Section    Section
	Title      string
	Background string
	Border     string
	Rows       []Row
}

// Tokens returns every distinct theme token the section references.
func (v SectionView) Tokens() []string {
	candidates := []string{v.Background, v.Border}
	for _, row := range v.Rows {
		candidates = append(candidates, row.Tokens()...)
	}
	return uniqueTokens(candidates)
}

// Bar is the collapsed, always visible context strip at the bottom of the
// sidebar.
type Bar struct {
	Percent      float64
	PercentLabel string
	Branch       string
	HasContext   bool
	HasGit       bool
	Expanded     bool
	Background   string
	Foreground   string
	BranchToken  string
	Border       string
	TrackToken   string
	FillToken    string
}

// Tokens returns every distinct theme token the bar references.
func (b Bar) Tokens() []string {
	return uniqueTokens([]string{b.Background, b.Foreground, b.BranchToken, b.Border, b.TrackToken, b.FillToken})
}

// uniqueTokens drops empty and duplicate keys while keeping the input order.
func uniqueTokens(candidates []string) []string {
	seen := make(map[string]struct{}, len(candidates))
	tokens := make([]string, 0, len(candidates))
	for _, token := range candidates {
		if token == "" {
			continue
		}
		if _, dup := seen[token]; dup {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	return tokens
}

// percentLabel renders a percentage with the shortest exact digits.
func percentLabel(percent float64) string {
	return strconv.FormatFloat(percent, 'f', -1, 64) + "%"
}

// clampPercent clamps a percentage into the 0..100 range.
func clampPercent(percent float64) float64 {
	switch {
	case percent < 0:
		return 0
	case percent > 100:
		return 100
	default:
		return percent
	}
}

// contextPercent resolves the context usage percentage, preferring the reported
// Percent field and falling back to the token ratio.
func contextPercent(ctx protocol.ContextThreshold) float64 {
	percent := ctx.Percent
	if percent == 0 && ctx.MaxTokens > 0 {
		percent = float64(ctx.UsedTokens) / float64(ctx.MaxTokens) * 100
	}
	return clampPercent(percent)
}

// quotaPercent resolves the usage percentage of a quota bucket, preferring the
// reported Percent field and falling back to the used over limit ratio.
func quotaPercent(bucket protocol.QuotaBucket) float64 {
	percent := bucket.Percent
	if percent == 0 && bucket.Limit > 0 {
		percent = bucket.Used / bucket.Limit * 100
	}
	return clampPercent(percent)
}

// quotaDetail renders the used over limit text of a quota bucket.
func quotaDetail(bucket protocol.QuotaBucket) string {
	detail := fmt.Sprintf("%g / %g used (%s)", bucket.Used, bucket.Limit, bucket.Window)
	if bucket.ResetAt != nil {
		detail += ", resets " + bucket.ResetAt.UTC().Format(time.RFC3339)
	}
	return detail
}
