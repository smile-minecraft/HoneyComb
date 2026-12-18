package usage

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is a fixed projection timestamp so expectations stay stable.
var testTime = time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)

// testResetAt is a fixed quota reset instant.
var testResetAt = time.Date(2026, 4, 6, 0, 0, 0, 0, time.UTC)

// testSnapshot returns a valid projection with two quota buckets and git state.
func testSnapshot() protocol.UsageAndContextSnapshot {
	return protocol.UsageAndContextSnapshot{
		SessionID: "session-a",
		ProjectID: "project-a",
		Context: protocol.ContextThreshold{
			UsedTokens: 42000,
			MaxTokens:  100000,
			Percent:    42,
		},
		Quotas: []protocol.QuotaBucket{
			{
				Provider:          "anthropic",
				Label:             "Claude weekly",
				Window:            protocol.QuotaWindowWeekly,
				Used:              60,
				Limit:             100,
				Percent:           60,
				ResetAt:           &testResetAt,
				PaceMarkerPercent: 45,
			},
			{
				Provider: "openai",
				Label:    "Codex daily",
				Window:   protocol.QuotaWindowDaily,
				Used:     3,
				Limit:    10,
			},
		},
		Git: &protocol.GitStatusSummary{
			Branch:           "feat/desktop-dual-sidebar",
			WorktreePath:     "/workspace/honeycomb-wt",
			Ahead:            2,
			Behind:           1,
			UncommittedFiles: 3,
			Additions:        12,
			Deletions:        5,
		},
		UpdatedAt: testTime,
	}
}

// newTestController builds a controller from the config, failing the test on
// validation errors.
func newTestController(t *testing.T, cfg Config) *Controller {
	t.Helper()
	c, err := NewController(cfg)
	if err != nil {
		t.Fatalf("NewController returned an unexpected error: %v", err)
	}
	return c
}

// expandedController returns an expanded controller holding testSnapshot.
func expandedController(t *testing.T) *Controller {
	t.Helper()
	c := newTestController(t, Config{})
	if err := c.ApplySnapshot(testSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
	}
	c.SetExpanded(true)
	return c
}

// sectionByID returns the rendered section with the given identifier.
func sectionByID(t *testing.T, sections []SectionView, id Section) SectionView {
	t.Helper()
	for _, section := range sections {
		if section.Section == id {
			return section
		}
	}
	t.Fatalf("section %q not found in %d sections", id, len(sections))
	return SectionView{}
}

// rowByID returns the rendered row with the given identifier.
func rowByID(t *testing.T, section SectionView, id string) Row {
	t.Helper()
	for _, row := range section.Rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("row %q not found in section %q (%d rows)", id, section.Section, len(section.Rows))
	return Row{}
}

// paletteTokenKeys returns the JSON field names of protocol.ThemePalette.
func paletteTokenKeys(t *testing.T) map[string]struct{} {
	t.Helper()
	typ := reflect.TypeOf(protocol.ThemePalette{})
	keys := make(map[string]struct{}, typ.NumField())
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		keys[name] = struct{}{}
	}
	return keys
}

func TestGeometryAndSectionVocabulary(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"dock width is 248", Width, 248},
		{"bar height is 28", BarHeight, 28},
		{"row height is 30", RowHeight, 30},
		{"section header height is 24", SectionHeaderHeight, 24},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got %d, want %d", tc.got, tc.want)
			}
		})
	}

	sections := SectionValues()
	wantSections := []Section{SectionTools, SectionGit, SectionMeters}
	if len(sections) != len(wantSections) {
		t.Fatalf("got %d sections, want %d", len(sections), len(wantSections))
	}
	for i, want := range wantSections {
		if sections[i] != want {
			t.Errorf("SectionValues()[%d] = %q, want %q", i, sections[i], want)
		}
	}

	titles := map[Section]string{
		SectionTools:  "Tools",
		SectionGit:    "Git",
		SectionMeters: "Meters",
	}
	for section, want := range titles {
		if got := SectionTitle(section); got != want {
			t.Errorf("SectionTitle(%q) = %q, want %q", section, got, want)
		}
	}
}

func TestNewControllerDefaultsAndValidation(t *testing.T) {
	cases := []struct {
		name       string
		cfg        Config
		wantErr    bool
		wantHost   HostKind
		wantEditor Editor
	}{
		{
			name:       "empty config uses the defaults",
			cfg:        Config{},
			wantHost:   HostLocal,
			wantEditor: DefaultEditor(),
		},
		{
			name:       "explicit host and editor",
			cfg:        Config{Host: HostRemote, Editor: Editor{ID: "cursor", Title: "Open in Cursor"}},
			wantHost:   HostRemote,
			wantEditor: Editor{ID: "cursor", Title: "Open in Cursor"},
		},
		{
			name:    "invalid host",
			cfg:     Config{Host: HostKind("cloud")},
			wantErr: true,
		},
		{
			name:    "editor without an id",
			cfg:     Config{Editor: Editor{Title: "Open in Nothing"}},
			wantErr: true,
		},
		{
			name:    "editor without a title",
			cfg:     Config{Editor: Editor{ID: "vscode"}},
			wantErr: true,
		},
		{
			name:    "script without a command",
			cfg:     Config{Scripts: []ProjectScript{{ID: "build", Name: "Build"}}},
			wantErr: true,
		},
		{
			name:    "script without a name",
			cfg:     Config{Scripts: []ProjectScript{{ID: "build", Command: "make build"}}},
			wantErr: true,
		},
		{
			name:    "duplicate script ids",
			cfg:     Config{Scripts: []ProjectScript{{ID: "build", Name: "Build", Command: "make"}, {ID: "build", Name: "Build again", Command: "make"}}},
			wantErr: true,
		},
		{
			name: "plugin action in an unknown section",
			cfg: Config{PluginActions: []protocol.PluginUsageActionContribution{
				{ID: "deploy", Section: "deploy", Title: "Deploy", Command: "deploy.run"},
			}},
			wantErr: true,
		},
		{
			name: "plugin action without a command",
			cfg: Config{PluginActions: []protocol.PluginUsageActionContribution{
				{ID: "deploy", Section: "tools", Title: "Deploy"},
			}},
			wantErr: true,
		},
		{
			name: "duplicate plugin action ids",
			cfg: Config{PluginActions: []protocol.PluginUsageActionContribution{
				{ID: "deploy", Section: "tools", Title: "Deploy", Command: "deploy.run"},
				{ID: "deploy", Section: "meters", Title: "Deploy again", Command: "deploy.run"},
			}},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewController(tc.cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewController returned an unexpected error: %v", err)
			}
			if c.Host() != tc.wantHost {
				t.Errorf("host = %q, want %q", c.Host(), tc.wantHost)
			}
			if c.Editor() != tc.wantEditor {
				t.Errorf("editor = %+v, want %+v", c.Editor(), tc.wantEditor)
			}
			if c.Expanded() {
				t.Error("the dock must start collapsed")
			}
		})
	}
	if got := DefaultEditor(); got.Title != "Open in VS Code" {
		t.Errorf("default editor title = %q, want %q", got.Title, "Open in VS Code")
	}
}

func TestBarStateTable(t *testing.T) {
	cases := []struct {
		name        string
		snapshot    *protocol.UsageAndContextSnapshot
		wantPercent float64
		wantLabel   string
		wantBranch  string
		wantContext bool
		wantGit     bool
		wantFg      string
	}{
		{
			name:   "no projection yet",
			wantFg: TokenTextMuted,
		},
		{
			name:        "projection with git",
			snapshot:    ptr(testSnapshot()),
			wantPercent: 42,
			wantLabel:   "42%",
			wantBranch:  "feat/desktop-dual-sidebar",
			wantContext: true,
			wantGit:     true,
			wantFg:      TokenTextPrimary,
		},
		{
			name: "projection without git",
			snapshot: func() *protocol.UsageAndContextSnapshot {
				snap := testSnapshot()
				snap.Git = nil
				snap.Context.Percent = 0
				return &snap
			}(),
			wantPercent: 42,
			wantLabel:   "42%",
			wantContext: true,
			wantGit:     false,
			wantFg:      TokenTextPrimary,
		},
		{
			name: "percent is clamped",
			snapshot: func() *protocol.UsageAndContextSnapshot {
				snap := testSnapshot()
				snap.Context.Percent = 140
				return &snap
			}(),
			wantPercent: 100,
			wantLabel:   "100%",
			wantBranch:  "feat/desktop-dual-sidebar",
			wantContext: true,
			wantGit:     true,
			wantFg:      TokenTextPrimary,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, Config{})
			if tc.snapshot != nil {
				if err := c.ApplySnapshot(*tc.snapshot); err != nil {
					t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
				}
			}
			bar := c.Bar()
			if bar.HasContext != tc.wantContext {
				t.Errorf("bar.HasContext = %v, want %v", bar.HasContext, tc.wantContext)
			}
			if bar.HasGit != tc.wantGit {
				t.Errorf("bar.HasGit = %v, want %v", bar.HasGit, tc.wantGit)
			}
			if bar.Percent != tc.wantPercent {
				t.Errorf("bar.Percent = %v, want %v", bar.Percent, tc.wantPercent)
			}
			if bar.PercentLabel != tc.wantLabel {
				t.Errorf("bar.PercentLabel = %q, want %q", bar.PercentLabel, tc.wantLabel)
			}
			if bar.Branch != tc.wantBranch {
				t.Errorf("bar.Branch = %q, want %q", bar.Branch, tc.wantBranch)
			}
			if bar.Foreground != tc.wantFg {
				t.Errorf("bar.Foreground = %q, want %q", bar.Foreground, tc.wantFg)
			}
			if bar.Background != TokenBgDeck || bar.Border != TokenBorderHairline {
				t.Errorf("bar tokens = %q/%q, want %q/%q", bar.Background, bar.Border, TokenBgDeck, TokenBorderHairline)
			}
			if bar.TrackToken != TokenTrackBg || bar.FillToken != TokenTrackFill {
				t.Errorf("bar meter tokens = %q/%q, want %q/%q", bar.TrackToken, bar.FillToken, TokenTrackBg, TokenTrackFill)
			}
		})
	}
}

// ptr returns a pointer to a copy of value.
func ptr[T any](value T) *T { return &value }

func TestExpansionToggle(t *testing.T) {
	c := newTestController(t, Config{})
	if sections := c.Sections(); sections != nil {
		t.Errorf("collapsed dock rendered %d sections, want none", len(sections))
	}
	if collapsedHeight := c.Height(); collapsedHeight != float64(BarHeight) {
		t.Errorf("collapsed height = %v, want %v", collapsedHeight, float64(BarHeight))
	}
	if !c.SetExpanded(true) {
		t.Fatal("SetExpanded(true) must report a change")
	}
	if c.SetExpanded(true) {
		t.Error("SetExpanded(true) twice must report no change")
	}
	sections := c.Sections()
	if len(sections) != 3 {
		t.Fatalf("expanded dock rendered %d sections, want 3", len(sections))
	}
	wantSections := []Section{SectionTools, SectionGit, SectionMeters}
	for i, want := range wantSections {
		if sections[i].Section != want {
			t.Errorf("sections[%d] = %q, want %q", i, sections[i].Section, want)
		}
		if sections[i].Background != TokenBgElevated || sections[i].Border != TokenBorderHairline {
			t.Errorf("sections[%d] tokens = %q/%q, want %q/%q",
				i, sections[i].Background, sections[i].Border, TokenBgElevated, TokenBorderHairline)
		}
	}
	if expandedHeight := c.Height(); expandedHeight <= float64(BarHeight) {
		t.Errorf("expanded height = %v, want it larger than the bar", expandedHeight)
	}
	if expanded := c.ToggleExpanded(); expanded {
		t.Error("ToggleExpanded must collapse an expanded dock")
	}
	if bar := c.Bar(); bar.Expanded {
		t.Error("bar must report the collapsed state")
	}

	// Row lookups keep working while the drawer is collapsed.
	if _, err := c.Activate(RowAddScript); err != nil {
		t.Errorf("Activate returned an unexpected error while collapsed: %v", err)
	}
}

func TestToolsRows(t *testing.T) {
	cfg := Config{
		Scripts: []ProjectScript{{ID: "build", Name: "Build desktop", Command: "make desktop"}},
		PluginActions: []protocol.PluginUsageActionContribution{
			{ID: "deploy", Section: "tools", Title: "Deploy", Command: "deploy.run", Icon: "rocket-path"},
		},
	}
	c := newTestController(t, cfg)
	c.SetExpanded(true)
	tools := sectionByID(t, c.Sections(), SectionTools)

	local := rowByID(t, tools, RowHostLocal)
	if !local.Active || local.Background != TokenBgActive || local.Foreground != TokenTextPrimary {
		t.Errorf("active host row = %+v, want active styling", local)
	}
	if local.Kind != RowKindToggle || local.Icon != IconHostLocal {
		t.Errorf("local host row = %+v, want a toggle with the laptop icon", local)
	}
	remote := rowByID(t, tools, RowHostRemote)
	if remote.Active || remote.Foreground != TokenTextSecondary || remote.Icon != IconHostRemote {
		t.Errorf("inactive host row = %+v, want resting styling with the server icon", remote)
	}

	editor := rowByID(t, tools, RowEditor)
	if editor.Title != "Open in VS Code" {
		t.Errorf("editor title = %q, want %q", editor.Title, "Open in VS Code")
	}
	if editor.Detail != "vscode" || editor.Icon != IconEditor {
		t.Errorf("editor row = %+v, want detail vscode with the editor icon", editor)
	}

	addScript := rowByID(t, tools, RowAddScript)
	if addScript.Title != "+ Add project script" {
		t.Errorf("add script title = %q, want %q", addScript.Title, "+ Add project script")
	}
	if addScript.Border != TokenBorderDefault || addScript.Icon != IconPlus {
		t.Errorf("add script row = %+v, want the default border token and plus icon", addScript)
	}

	build := rowByID(t, tools, RowScriptPrefix+"build")
	if build.Title != "Build desktop" || build.Detail != "make desktop" {
		t.Errorf("script row = %+v, want the script name and command", build)
	}
	if build.Icon != IconScript || build.DetailToken != TokenTextMuted {
		t.Errorf("script row = %+v, want the terminal icon and muted detail", build)
	}

	plugin := rowByID(t, tools, RowPluginPrefix+"tools.deploy")
	if plugin.Title != "Deploy" || plugin.Icon != "rocket-path" || plugin.Detail != "deploy.run" {
		t.Errorf("plugin row = %+v, want the contribution metadata", plugin)
	}
}

func TestContextMarkersUseNormalizedThresholds(t *testing.T) {
	cases := []struct {
		name         string
		prune        float64
		compact      float64
		wantPrune    float64
		wantCompact  float64
		wantPruneLbl string
		wantCompLbl  string
	}{
		{
			name:      "defaults resolve to 65 and 80",
			wantPrune: 65, wantCompact: 80, wantPruneLbl: "65%", wantCompLbl: "80%",
		},
		{
			name:  "explicit thresholds are kept",
			prune: 50, compact: 90, wantPrune: 50, wantCompact: 90, wantPruneLbl: "50%", wantCompLbl: "90%",
		},
		{
			name:    "only the compact threshold is set",
			compact: 75, wantPrune: 65, wantCompact: 75, wantPruneLbl: "65%", wantCompLbl: "75%",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			snap.Context.PruneThresholdPercent = tc.prune
			snap.Context.CompactThresholdPercent = tc.compact
			c := newTestController(t, Config{})
			if err := c.ApplySnapshot(snap); err != nil {
				t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
			}
			ctx, ok := c.Context()
			if !ok {
				t.Fatal("Context must be available after a snapshot")
			}
			if ctx.PruneThresholdPercent != tc.wantPrune || ctx.CompactThresholdPercent != tc.wantCompact {
				t.Errorf("normalized thresholds = %v/%v, want %v/%v",
					ctx.PruneThresholdPercent, ctx.CompactThresholdPercent, tc.wantPrune, tc.wantCompact)
			}
			meters := c.Meters()
			if len(meters) != 3 {
				t.Fatalf("got %d meters, want the context meter and two quota meters", len(meters))
			}
			contextMeter := meters[0]
			if contextMeter.ID != RowContext || contextMeter.Title != "Context" {
				t.Errorf("context meter = %+v, want the context row", contextMeter)
			}
			if contextMeter.Percent != 42 {
				t.Errorf("context percent = %v, want 42", contextMeter.Percent)
			}
			if len(contextMeter.Markers) != 2 {
				t.Fatalf("context meter has %d markers, want prune and compact", len(contextMeter.Markers))
			}
			pruneMarker, compactMarker := contextMeter.Markers[0], contextMeter.Markers[1]
			if pruneMarker.Kind != MarkerPrune || pruneMarker.Percent != tc.wantPrune || pruneMarker.Label != tc.wantPruneLbl {
				t.Errorf("prune marker = %+v, want %v/%s", pruneMarker, tc.wantPrune, tc.wantPruneLbl)
			}
			if pruneMarker.Token != TokenStatusReview {
				t.Errorf("prune marker token = %q, want %q", pruneMarker.Token, TokenStatusReview)
			}
			if compactMarker.Kind != MarkerCompact || compactMarker.Percent != tc.wantCompact || compactMarker.Label != tc.wantCompLbl {
				t.Errorf("compact marker = %+v, want %v/%s", compactMarker, tc.wantCompact, tc.wantCompLbl)
			}
			if compactMarker.Token != TokenSignalRed {
				t.Errorf("compact marker token = %q, want %q", compactMarker.Token, TokenSignalRed)
			}
			if contextMeter.TrackToken != TokenTrackBg || contextMeter.FillToken != TokenTrackFill {
				t.Errorf("context meter tokens = %q/%q, want %q/%q",
					contextMeter.TrackToken, contextMeter.FillToken, TokenTrackBg, TokenTrackFill)
			}
		})
	}
}

func TestQuotaMeterTable(t *testing.T) {
	cases := []struct {
		name        string
		bucket      protocol.QuotaBucket
		wantPercent float64
		wantID      string
		wantPace    bool
		wantPacePct float64
		wantDetail  string
	}{
		{
			name: "reported percent with a pace marker",
			bucket: protocol.QuotaBucket{
				Provider: "anthropic", Label: "Claude weekly", Window: protocol.QuotaWindowWeekly,
				Used: 60, Limit: 100, Percent: 60, PaceMarkerPercent: 45,
			},
			wantPercent: 60, wantID: RowQuotaPrefix + "anthropic.weekly",
			wantPace: true, wantPacePct: 45,
			wantDetail: "60 / 100 used (weekly)",
		},
		{
			name: "percent falls back to the used over limit ratio",
			bucket: protocol.QuotaBucket{
				Provider: "openai", Label: "Codex daily", Window: protocol.QuotaWindowDaily,
				Used: 5, Limit: 20,
			},
			wantPercent: 25, wantID: RowQuotaPrefix + "openai.daily",
			wantDetail: "5 / 20 used (daily)",
		},
		{
			name: "percent is clamped to 100",
			bucket: protocol.QuotaBucket{
				Provider: "google", Label: "Gemini task", Window: protocol.QuotaWindowTask,
				Used: 12, Limit: 10, Percent: 150,
			},
			wantPercent: 100, wantID: RowQuotaPrefix + "google.task",
			wantDetail: "12 / 10 used (task)",
		},
		{
			name: "zero usage stays at zero",
			bucket: protocol.QuotaBucket{
				Provider: "anthropic", Label: "Claude five hour", Window: protocol.QuotaWindowFiveHour,
				Used: 0, Limit: 0,
			},
			wantPercent: 0, wantID: RowQuotaPrefix + "anthropic.5h",
			wantDetail: "0 / 0 used (5h)",
		},
		{
			name: "reset instant is rendered",
			bucket: protocol.QuotaBucket{
				Provider: "anthropic", Label: "Claude weekly", Window: protocol.QuotaWindowWeekly,
				Used: 10, Limit: 100, Percent: 10, ResetAt: &testResetAt, PaceMarkerPercent: 100,
			},
			wantPercent: 10, wantID: RowQuotaPrefix + "anthropic.weekly",
			wantPace: true, wantPacePct: 100,
			wantDetail: "10 / 100 used (weekly), resets 2026-04-06T00:00:00Z",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			snap.Quotas = []protocol.QuotaBucket{tc.bucket}
			c := newTestController(t, Config{})
			if err := c.ApplySnapshot(snap); err != nil {
				t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
			}
			meters := c.Meters()
			if len(meters) != 2 {
				t.Fatalf("got %d meters, want the context meter and one quota meter", len(meters))
			}
			meter := meters[1]
			if meter.ID != tc.wantID {
				t.Errorf("quota meter id = %q, want %q", meter.ID, tc.wantID)
			}
			if meter.Percent != tc.wantPercent {
				t.Errorf("quota percent = %v, want %v", meter.Percent, tc.wantPercent)
			}
			if meter.Detail != tc.wantDetail {
				t.Errorf("quota detail = %q, want %q", meter.Detail, tc.wantDetail)
			}
			if meter.Title != tc.bucket.Label {
				t.Errorf("quota title = %q, want %q", meter.Title, tc.bucket.Label)
			}
			if meter.TrackToken != TokenTrackBg || meter.FillToken != TokenTrackFill {
				t.Errorf("quota tokens = %q/%q, want %q/%q",
					meter.TrackToken, meter.FillToken, TokenTrackBg, TokenTrackFill)
			}
			if !tc.wantPace {
				if len(meter.Markers) != 0 {
					t.Errorf("quota markers = %+v, want none without a pace marker", meter.Markers)
				}
				return
			}
			if len(meter.Markers) != 1 {
				t.Fatalf("quota markers = %+v, want one pace marker", meter.Markers)
			}
			marker := meter.Markers[0]
			if marker.Kind != MarkerPace || marker.Percent != tc.wantPacePct {
				t.Errorf("pace marker = %+v, want kind pace at %v", marker, tc.wantPacePct)
			}
			if marker.Token != TokenAccentHoney {
				t.Errorf("pace marker token = %q, want %q", marker.Token, TokenAccentHoney)
			}
			if want := percentLabel(tc.wantPacePct); marker.Label != want {
				t.Errorf("pace marker label = %q, want %q", marker.Label, want)
			}
		})
	}
}

func TestGitRowsTable(t *testing.T) {
	cases := []struct {
		name           string
		published      bool
		wantDetail     string
		wantDisabled   bool
		wantForeground string
	}{
		{name: "unpublished", published: false, wantDetail: "Not published", wantForeground: TokenTextPrimary},
		{name: "published", published: true, wantDetail: "Published", wantDisabled: true, wantForeground: TokenStatusSuccess},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			snap.Git.Published = tc.published
			c := newTestController(t, Config{})
			if err := c.ApplySnapshot(snap); err != nil {
				t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
			}
			c.SetExpanded(true)
			git := sectionByID(t, c.Sections(), SectionGit)

			branch := rowByID(t, git, RowBranch)
			if branch.Title != "Switch Branch" || branch.Detail != "feat/desktop-dual-sidebar" {
				t.Errorf("branch row = %+v, want the current branch as detail", branch)
			}
			worktree := rowByID(t, git, RowWorktree)
			if worktree.Detail != "/workspace/honeycomb-wt" || worktree.Icon != IconWorktree {
				t.Errorf("worktree row = %+v, want the worktree path detail", worktree)
			}
			publish := rowByID(t, git, RowPublish)
			if publish.Title != "Publish repository" {
				t.Errorf("publish title = %q, want %q", publish.Title, "Publish repository")
			}
			if publish.Detail != tc.wantDetail {
				t.Errorf("publish detail = %q, want %q", publish.Detail, tc.wantDetail)
			}
			if publish.Disabled != tc.wantDisabled {
				t.Errorf("publish disabled = %v, want %v", publish.Disabled, tc.wantDisabled)
			}
			if publish.Foreground != tc.wantForeground {
				t.Errorf("publish foreground = %q, want %q", publish.Foreground, tc.wantForeground)
			}
			changes := rowByID(t, git, RowChanges)
			if changes.Title != "Changes Uncommitted (+12 -5)" {
				t.Errorf("changes title = %q, want %q", changes.Title, "Changes Uncommitted (+12 -5)")
			}
			if changes.Detail != "3 files" {
				t.Errorf("changes detail = %q, want %q", changes.Detail, "3 files")
			}
			if changes.Icon != IconDiff {
				t.Errorf("changes icon = %q, want %q", changes.Icon, IconDiff)
			}
		})
	}
}

func TestGitSectionEmptyWithoutProjection(t *testing.T) {
	c := newTestController(t, Config{})
	c.SetExpanded(true)
	git := sectionByID(t, c.Sections(), SectionGit)
	if len(git.Rows) != 0 {
		t.Errorf("git rows = %+v, want none without a git projection", git.Rows)
	}
	meters := sectionByID(t, c.Sections(), SectionMeters)
	if len(meters.Rows) != 0 {
		t.Errorf("meter rows = %+v, want none without a projection", meters.Rows)
	}
	if _, err := c.OpenDiff(); err == nil {
		t.Error("expected an error for the open diff action without a git projection")
	}
	if actions, err := c.Activate(RowChanges); err == nil {
		t.Errorf("Activate(RowChanges) emitted %+v, want an error", actions)
	}
}

func TestActivateTable(t *testing.T) {
	cases := []struct {
		name        string
		cfg         Config
		rowID       string
		wantKind    ActionKind
		wantSection Section
		wantTarget  string
		wantCommand string
		wantDiff    bool
		wantErr     bool
	}{
		{
			name: "select the remote host", rowID: RowHostRemote,
			wantKind: ActionSelectHost, wantSection: SectionTools, wantTarget: string(HostRemote),
		},
		{
			name: "select the active host emits nothing", rowID: RowHostLocal, wantErr: false,
		},
		{
			name: "open the external editor", rowID: RowEditor,
			wantKind: ActionSelectEditor, wantSection: SectionTools, wantTarget: "vscode",
		},
		{
			name: "add a project script", rowID: RowAddScript,
			wantKind: ActionAddProjectScript, wantSection: SectionTools,
		},
		{
			name:     "run a project script",
			cfg:      Config{Scripts: []ProjectScript{{ID: "build", Name: "Build", Command: "make desktop"}}},
			rowID:    RowScriptPrefix + "build",
			wantKind: ActionRunProjectScript, wantSection: SectionTools, wantTarget: "build", wantCommand: "make desktop",
		},
		{
			name: "switch branch", rowID: RowBranch,
			wantKind: ActionSwitchBranch, wantSection: SectionGit, wantTarget: "feat/desktop-dual-sidebar",
		},
		{
			name: "switch worktree", rowID: RowWorktree,
			wantKind: ActionSwitchWorktree, wantSection: SectionGit, wantTarget: "/workspace/honeycomb-wt",
		},
		{
			name: "publish the repository", rowID: RowPublish,
			wantKind: ActionPublishRepository, wantSection: SectionGit, wantTarget: "feat/desktop-dual-sidebar",
		},
		{
			name: "open the uncommitted diff", rowID: RowChanges,
			wantKind: ActionOpenDiff, wantSection: SectionGit, wantDiff: true,
		},
		{
			name:     "invoke a plugin action",
			cfg:      Config{PluginActions: []protocol.PluginUsageActionContribution{{ID: "deploy", Section: "meters", Title: "Deploy", Command: "deploy.run"}}},
			rowID:    RowPluginPrefix + "meters.deploy",
			wantKind: ActionPluginCommand, wantSection: SectionMeters, wantTarget: "deploy", wantCommand: "deploy.run",
		},
		{
			name: "unknown plugin action", rowID: RowPluginPrefix + "meters.ghost", wantErr: true,
		},
		{
			name: "unknown script", rowID: RowScriptPrefix + "ghost", wantErr: true,
		},
		{
			name: "meter rows are read only", rowID: RowContext, wantErr: true,
		},
		{
			name: "unknown row", rowID: "tools.ghost", wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, tc.cfg)
			if err := c.ApplySnapshot(testSnapshot()); err != nil {
				t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
			}
			actions, err := c.Activate(tc.rowID)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Activate returned an unexpected error: %v", err)
			}
			if tc.wantKind == "" {
				if len(actions) != 0 {
					t.Fatalf("actions = %+v, want none", actions)
				}
				return
			}
			if len(actions) != 1 {
				t.Fatalf("got %d actions, want 1", len(actions))
			}
			action := actions[0]
			if action.Kind != tc.wantKind {
				t.Errorf("action kind = %q, want %q", action.Kind, tc.wantKind)
			}
			if action.Section != tc.wantSection {
				t.Errorf("action section = %q, want %q", action.Section, tc.wantSection)
			}
			if action.TargetID != tc.wantTarget {
				t.Errorf("action target = %q, want %q", action.TargetID, tc.wantTarget)
			}
			if action.Command != tc.wantCommand {
				t.Errorf("action command = %q, want %q", action.Command, tc.wantCommand)
			}
			if action.RowID != tc.rowID {
				t.Errorf("action row = %q, want %q", action.RowID, tc.rowID)
			}
			if tc.wantDiff {
				if action.Diff == nil {
					t.Fatal("open diff action must carry an OpenDiffAction payload")
				}
				diff := *action.Diff
				want := OpenDiffAction{
					SessionID:        "session-a",
					ProjectID:        "project-a",
					Branch:           "feat/desktop-dual-sidebar",
					WorktreePath:     "/workspace/honeycomb-wt",
					UncommittedFiles: 3,
					Additions:        12,
					Deletions:        5,
				}
				if diff != want {
					t.Errorf("diff payload = %+v, want %+v", diff, want)
				}
			} else if action.Diff != nil {
				t.Errorf("action diff = %+v, want nil", action.Diff)
			}
		})
	}
}

func TestActivateDisabledPublishRow(t *testing.T) {
	snap := testSnapshot()
	snap.Git.Published = true
	c := newTestController(t, Config{})
	if err := c.ApplySnapshot(snap); err != nil {
		t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
	}
	actions, err := c.Activate(RowPublish)
	if err == nil {
		t.Fatalf("Activate(RowPublish) emitted %+v, want an error for a published repository", actions)
	}
	if actions != nil {
		t.Errorf("actions = %+v, want nil", actions)
	}
}

func TestSelectHostTable(t *testing.T) {
	cases := []struct {
		name        string
		host        HostKind
		wantActions int
		wantErr     bool
		wantHost    HostKind
	}{
		{name: "switch to remote", host: HostRemote, wantActions: 1, wantHost: HostRemote},
		{name: "re-selecting local emits nothing", host: HostLocal, wantActions: 0, wantHost: HostLocal},
		{name: "unsupported host", host: HostKind("cloud"), wantErr: true, wantHost: HostLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, Config{})
			actions, err := c.SelectHost(tc.host)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if c.Host() != tc.wantHost {
					t.Errorf("host = %q, want %q after a rejected switch", c.Host(), tc.wantHost)
				}
				return
			}
			if err != nil {
				t.Fatalf("SelectHost returned an unexpected error: %v", err)
			}
			if len(actions) != tc.wantActions {
				t.Fatalf("got %d actions, want %d", len(actions), tc.wantActions)
			}
			if c.Host() != tc.wantHost {
				t.Errorf("host = %q, want %q", c.Host(), tc.wantHost)
			}
			if tc.wantActions == 1 {
				action := actions[0]
				if action.Kind != ActionSelectHost || action.Section != SectionTools {
					t.Errorf("action = %+v, want a tools host selection", action)
				}
				if action.TargetID != string(tc.host) {
					t.Errorf("action target = %q, want %q", action.TargetID, tc.host)
				}
				if action.RowID != RowHostRemote {
					t.Errorf("action row = %q, want %q", action.RowID, RowHostRemote)
				}
			}
		})
	}
}

func TestEditorAndScriptMutators(t *testing.T) {
	c := newTestController(t, Config{})
	if err := c.SetEditor(Editor{ID: "cursor", Title: "Open in Cursor"}); err != nil {
		t.Fatalf("SetEditor returned an unexpected error: %v", err)
	}
	if got := c.Editor(); got.Title != "Open in Cursor" {
		t.Errorf("editor = %+v, want the cursor action", got)
	}
	if err := c.SetEditor(Editor{ID: "cursor"}); err == nil {
		t.Error("expected an error for an editor without a title")
	}

	if err := c.AddScript(ProjectScript{ID: "test", Name: "Run tests", Command: "go test ./..."}); err != nil {
		t.Fatalf("AddScript returned an unexpected error: %v", err)
	}
	if got := c.Scripts(); len(got) != 1 || got[0].ID != "test" {
		t.Errorf("scripts = %+v, want the added script", got)
	}
	if err := c.AddScript(ProjectScript{ID: "test", Name: "Again", Command: "go test ./..."}); err == nil {
		t.Error("expected an error for a duplicate script id")
	}
	if err := c.AddScript(ProjectScript{ID: "empty"}); err == nil {
		t.Error("expected an error for an invalid script")
	}
}

func TestApplySnapshotValidation(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*protocol.UsageAndContextSnapshot)
		wantErr bool
	}{
		{name: "valid snapshot", mutate: func(*protocol.UsageAndContextSnapshot) {}},
		{name: "missing session id", mutate: func(s *protocol.UsageAndContextSnapshot) { s.SessionID = "" }, wantErr: true},
		{name: "missing project id", mutate: func(s *protocol.UsageAndContextSnapshot) { s.ProjectID = " " }, wantErr: true},
		{name: "missing max tokens", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Context.MaxTokens = 0 }, wantErr: true},
		{name: "negative used tokens", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Context.UsedTokens = -1 }, wantErr: true},
		{name: "prune above compact", mutate: func(s *protocol.UsageAndContextSnapshot) {
			s.Context.PruneThresholdPercent = 90
			s.Context.CompactThresholdPercent = 70
		}, wantErr: true},
		{name: "missing updated timestamp", mutate: func(s *protocol.UsageAndContextSnapshot) { s.UpdatedAt = time.Time{} }, wantErr: true},
		{name: "quota with an unknown window", mutate: func(s *protocol.UsageAndContextSnapshot) {
			s.Quotas[0].Window = protocol.QuotaWindow("forever")
		}, wantErr: true},
		{name: "quota without a provider", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Quotas[0].Provider = "" }, wantErr: true},
		{name: "quota pace marker above 100", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Quotas[0].PaceMarkerPercent = 120 }, wantErr: true},
		{name: "git without a branch", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Git.Branch = "" }, wantErr: true},
		{name: "git with a negative addition count", mutate: func(s *protocol.UsageAndContextSnapshot) { s.Git.Additions = -1 }, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, Config{})
			if err := c.ApplySnapshot(testSnapshot()); err != nil {
				t.Fatalf("seed ApplySnapshot returned an unexpected error: %v", err)
			}
			snap := testSnapshot()
			tc.mutate(&snap)
			err := c.ApplySnapshot(snap)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				stored, ok := c.Snapshot()
				if !ok {
					t.Fatal("a rejected snapshot must not clear the previous projection")
				}
				if stored.UpdatedAt != testTime {
					t.Errorf("stored updatedAt = %v, want the previous projection", stored.UpdatedAt)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
			}
		})
	}
}

func TestSnapshotIsDefensivelyCopied(t *testing.T) {
	c := newTestController(t, Config{})
	snap := testSnapshot()
	if err := c.ApplySnapshot(snap); err != nil {
		t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
	}
	snap.Git.Branch = "mutated-input"
	snap.Quotas[0].Percent = 99
	snap.Context.PruneThresholdPercent = 10

	stored, ok := c.Snapshot()
	if !ok {
		t.Fatal("Snapshot must report a stored projection")
	}
	if stored.Git.Branch != "feat/desktop-dual-sidebar" {
		t.Errorf("stored branch = %q, want it insulated from the caller", stored.Git.Branch)
	}
	if stored.Quotas[0].Percent != 60 {
		t.Errorf("stored quota percent = %v, want 60", stored.Quotas[0].Percent)
	}
	if stored.Context.PruneThresholdPercent != 65 {
		t.Errorf("stored prune threshold = %v, want the normalized 65", stored.Context.PruneThresholdPercent)
	}

	stored.Git.Branch = "mutated-output"
	stored.Quotas[0].Percent = 1
	again, _ := c.Snapshot()
	if again.Git.Branch != "feat/desktop-dual-sidebar" || again.Quotas[0].Percent != 60 {
		t.Errorf("returned snapshot is not a copy: %+v", again)
	}
}

func TestPluginActionMounting(t *testing.T) {
	cfg := Config{
		PluginActions: []protocol.PluginUsageActionContribution{
			{ID: "deploy", Section: "tools", Title: "Deploy", Command: "deploy.run"},
			{ID: "review", Section: "git", Title: "Open PR", Command: "pr.open", Icon: "git-pull-request"},
			{ID: "history", Section: "meters", Title: "Usage history", Command: "usage.history"},
		},
	}
	c := newTestController(t, cfg)
	if err := c.ApplySnapshot(testSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
	}
	c.SetExpanded(true)

	wantRows := map[Section][]string{
		SectionTools:  {RowHostLocal, RowHostRemote, RowEditor, RowAddScript, RowPluginPrefix + "tools.deploy"},
		SectionGit:    {RowBranch, RowWorktree, RowPublish, RowChanges, RowPluginPrefix + "git.review"},
		SectionMeters: {RowContext, RowQuotaPrefix + "anthropic.weekly", RowQuotaPrefix + "openai.daily", RowPluginPrefix + "meters.history"},
	}
	for section, want := range wantRows {
		view := sectionByID(t, c.Sections(), section)
		got := make([]string, 0, len(view.Rows))
		for _, row := range view.Rows {
			got = append(got, row.ID)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("section %q rows = %v, want %v", section, got, want)
		}
	}

	review := rowByID(t, sectionByID(t, c.Sections(), SectionGit), RowPluginPrefix+"git.review")
	if review.Icon != "git-pull-request" {
		t.Errorf("plugin icon = %q, want the contributed key", review.Icon)
	}
	history := rowByID(t, sectionByID(t, c.Sections(), SectionMeters), RowPluginPrefix+"meters.history")
	if history.Icon != IconPlugin {
		t.Errorf("plugin icon = %q, want the fallback %q", history.Icon, IconPlugin)
	}
}

func TestPluginActionOnMeterSectionKeepsMetersFirst(t *testing.T) {
	c := newTestController(t, Config{PluginActions: []protocol.PluginUsageActionContribution{
		{ID: "history", Section: "meters", Title: "Usage history", Command: "usage.history"},
	}})
	c.SetExpanded(true)
	meters := sectionByID(t, c.Sections(), SectionMeters)
	if len(meters.Rows) != 1 {
		t.Fatalf("got %d meter rows, want only the plugin action before a projection", len(meters.Rows))
	}
	if meters.Rows[0].ID != RowPluginPrefix+"meters.history" {
		t.Errorf("meter row = %q, want the plugin action", meters.Rows[0].ID)
	}
}

func TestPercentHelpers(t *testing.T) {
	cases := []struct {
		name        string
		percent     float64
		used        int64
		max         int64
		wantContext float64
	}{
		{name: "reported percent wins", percent: 42, used: 1, max: 100, wantContext: 42},
		{name: "fallback ratio", percent: 0, used: 25, max: 100, wantContext: 25},
		{name: "fallback is clamped", percent: 0, used: 200, max: 100, wantContext: 100},
		{name: "negative reported percent clamps to zero", percent: -5, used: 0, max: 100, wantContext: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := protocol.ContextThreshold{Percent: tc.percent, UsedTokens: tc.used, MaxTokens: tc.max}
			if got := contextPercent(ctx); got != tc.wantContext {
				t.Errorf("contextPercent = %v, want %v", got, tc.wantContext)
			}
		})
	}

	quotaCases := []struct {
		name   string
		bucket protocol.QuotaBucket
		want   float64
	}{
		{name: "reported percent wins", bucket: protocol.QuotaBucket{Percent: 30, Used: 9, Limit: 10}, want: 30},
		{name: "fallback ratio", bucket: protocol.QuotaBucket{Used: 4, Limit: 8}, want: 50},
		{name: "zero limit stays zero", bucket: protocol.QuotaBucket{Used: 4}, want: 0},
		{name: "percent clamps to 100", bucket: protocol.QuotaBucket{Percent: 120}, want: 100},
	}
	for _, tc := range quotaCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quotaPercent(tc.bucket); got != tc.want {
				t.Errorf("quotaPercent = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPercentLabelTable(t *testing.T) {
	cases := []struct {
		percent float64
		want    string
	}{
		{percent: 0, want: "0%"},
		{percent: 65, want: "65%"},
		{percent: 80, want: "80%"},
		{percent: 42.5, want: "42.5%"},
		{percent: 100, want: "100%"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			if got := percentLabel(tc.percent); got != tc.want {
				t.Errorf("percentLabel(%v) = %q, want %q", tc.percent, got, tc.want)
			}
		})
	}
}

func TestTokensResolveToPalette(t *testing.T) {
	palette := paletteTokenKeys(t)
	for _, token := range RequiredTokens() {
		if _, ok := palette[token]; !ok {
			t.Errorf("token %q is not a protocol.ThemePalette field", token)
		}
	}

	c := expandedController(t)
	snap := testSnapshot()
	snap.Git.Published = true
	if err := c.ApplySnapshot(snap); err != nil {
		t.Fatalf("ApplySnapshot returned an unexpected error: %v", err)
	}

	observed := make(map[string]struct{})
	collect := func(tokens []string) {
		for _, token := range tokens {
			observed[token] = struct{}{}
			if _, ok := palette[token]; !ok {
				t.Errorf("token %q is not a protocol.ThemePalette field", token)
			}
		}
	}
	collect(c.Bar().Tokens())
	for _, section := range c.Sections() {
		collect(section.Tokens())
		for _, row := range section.Rows {
			if strings.TrimSpace(row.Title) == "" {
				t.Errorf("row %q has no accessible title", row.ID)
			}
			if row.Icon == "" {
				t.Errorf("row %q has no icon key", row.ID)
			}
			if row.Icon != IconPlugin && !IsIconKey(row.Icon) {
				t.Errorf("row %q uses unknown icon key %q", row.ID, row.Icon)
			}
			collect(row.Tokens())
		}
	}
	for _, token := range RequiredTokens() {
		if _, ok := observed[token]; !ok {
			t.Errorf("RequiredTokens lists %q but no rendered row or bar references it", token)
		}
	}
}

// forbiddenRanges mirrors the repository UI guard ranges.
var forbiddenRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// forbiddenCodepoints mirrors the repository UI guard code points.
var forbiddenCodepoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {}, 0xFE0F: {},
}

// isForbiddenEmoji reports whether r is a system emoji code point.
func isForbiddenEmoji(r rune) bool {
	if _, bad := forbiddenCodepoints[r]; bad {
		return true
	}
	for _, span := range forbiddenRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

func TestSourcesUseNoColourLiteralsOrEmoji(t *testing.T) {
	colourLiteral := regexp.MustCompile(`#[0-9a-fA-F]{3,8}|rgba?[(]|hsla?[(]`)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("cannot read the package directory: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("cannot read %s: %v", entry.Name(), err)
		}
		scanned++
		for i, line := range strings.Split(string(data), "\n") {
			if literal := colourLiteral.FindString(line); literal != "" {
				t.Errorf("%s:%d: hard-coded colour literal %q", entry.Name(), i+1, literal)
			}
			for _, r := range line {
				if isForbiddenEmoji(r) {
					t.Errorf("%s:%d: forbidden system emoji U+%04X", entry.Name(), i+1, r)
				}
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no Go sources were scanned")
	}
}
