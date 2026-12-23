package sidebar

import (
	"math"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testConfig returns a sidebar config with two sessions and two bots.
func testConfig() Config {
	return Config{
		Sessions: []Session{
			{ID: "s1", Title: "Fix sidebar layout", Tier: protocol.TierLead, Running: true, Unread: 3},
			{ID: "s2", Title: "Review protocol change", Tier: protocol.TierSubagent},
		},
		Bots: []BotDM{
			{ID: "claude-ops", Title: "Claude Ops", Detail: "deploy and rollback", Online: true, Unread: 2},
			{ID: "honey", Title: "Honey", Detail: "inbox triage"},
		},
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

func TestGeometryConstants(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"min width is 180", MinWidth, 180},
		{"default width is 248", DefaultWidth, 248},
		{"max width is 420", MaxWidth, 420},
		{"expanded width is 248", Width, 248},
		{"collapsed width is 0", CollapsedWidth, 0},
		{"row height is 32", RowHeight, 32},
		{"section header height is 24", SectionHeaderHeight, 24},
		{"badge cap is 99", BadgeCap, 99},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got %d, want %d", tc.got, tc.want)
			}
		})
	}
	c := newTestController(t, testConfig())
	if c.Width() != DefaultWidth || c.ExpandedWidth() != DefaultWidth {
		t.Errorf("initial width/expanded = %v/%v, want %d", c.Width(), c.ExpandedWidth(), DefaultWidth)
	}
	c.ToggleCollapse()
	if c.Width() != CollapsedWidth {
		t.Errorf("collapsed width = %v, want %d", c.Width(), CollapsedWidth)
	}
	if c.ExpandedWidth() != DefaultWidth {
		t.Errorf("expanded width while collapsed = %v, want %d", c.ExpandedWidth(), DefaultWidth)
	}
}

func TestSidebarWidthClampAndCollapseRestore(t *testing.T) {
	c := newTestController(t, testConfig())
	for _, tc := range []struct {
		name  string
		input float64
		want  float64
	}{
		{name: "negative clamps to min", input: -50, want: MinWidth},
		{name: "zero clamps to min", input: 0, want: MinWidth},
		{name: "below min clamps to min", input: MinWidth - 1, want: MinWidth},
		{name: "min accepted", input: MinWidth, want: MinWidth},
		{name: "middle accepted", input: 312, want: 312},
		{name: "max accepted", input: MaxWidth, want: MaxWidth},
		{name: "above max clamps to max", input: MaxWidth + 80, want: MaxWidth},
		{name: "NaN falls back to default", input: math.NaN(), want: DefaultWidth},
		{name: "Inf falls back to default", input: math.Inf(1), want: DefaultWidth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.SetWidth(tc.input); got != tc.want {
				t.Fatalf("SetWidth(%v) = %v, want %v", tc.input, got, tc.want)
			}
			if got := c.ExpandedWidth(); got != tc.want {
				t.Fatalf("ExpandedWidth() = %v, want %v", got, tc.want)
			}
			if got := c.Width(); got != tc.want {
				t.Fatalf("Width() = %v, want %v", got, tc.want)
			}
		})
	}

	c.SetWidth(330)
	c.SetCollapsed(true)
	if got := c.Width(); got != CollapsedWidth {
		t.Fatalf("Width() when collapsed = %v, want 0", got)
	}
	if got := c.ExpandedWidth(); got != 330 {
		t.Fatalf("ExpandedWidth() when collapsed = %v, want 330", got)
	}
	if err := c.Reload(testConfig()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	c.SetCollapsed(false)
	if got := c.Width(); got != 330 {
		t.Fatalf("Width() after expand and reload = %v, want 330", got)
	}
}

func TestProjectModeSectionOrder(t *testing.T) {
	c := newTestController(t, testConfig())
	sections := c.Sections()
	if len(sections) != 2 {
		t.Fatalf("got %d sections, want 2 (overview and sessions)", len(sections))
	}
	if sections[0].Section != SectionOverview || sections[0].Title != OverviewTitle {
		t.Errorf("sections[0] = %q/%q, want %q/%q", sections[0].Section, sections[0].Title, SectionOverview, OverviewTitle)
	}
	if sections[1].Section != SectionSessions || sections[1].Title != SessionsTitle {
		t.Errorf("sections[1] = %q/%q, want %q/%q", sections[1].Section, sections[1].Title, SectionSessions, SessionsTitle)
	}

	overviewIDs := make([]string, 0, len(sections[0].Rows))
	for _, row := range sections[0].Rows {
		overviewIDs = append(overviewIDs, row.ID)
	}
	wantOverview := []string{ChannelHexMapID, ChannelTaskBoardID}
	if strings.Join(overviewIDs, ",") != strings.Join(wantOverview, ",") {
		t.Errorf("overview rows = %v, want %v", overviewIDs, wantOverview)
	}

	wantChannels := []struct {
		id    string
		title string
		icon  string
	}{
		{ChannelHexMapID, "Hex Map", IconHexMap},
		{ChannelTaskBoardID, "Task Board", IconKanban},
	}
	for i, want := range wantChannels {
		row := sections[0].Rows[i]
		if row.Title != want.title {
			t.Errorf("overview row %d title = %q, want %q", i, row.Title, want.title)
		}
		if row.Icon != want.icon {
			t.Errorf("overview row %d icon = %q, want %q", i, row.Icon, want.icon)
		}
		if row.Kind != RowKindChannel {
			t.Errorf("overview row %d kind = %q, want %q", i, row.Kind, RowKindChannel)
		}
		if row.Accent != TokenAccentHoney {
			t.Errorf("overview row %d accent = %q, want %q", i, row.Accent, TokenAccentHoney)
		}
	}

	sessionIDs := make([]string, 0, len(sections[1].Rows))
	for _, row := range sections[1].Rows {
		sessionIDs = append(sessionIDs, row.ID)
	}
	if strings.Join(sessionIDs, ",") != "s1,s2" {
		t.Errorf("session rows = %v, want [s1 s2] in registration order", sessionIDs)
	}

	s1 := rowByID(t, sections[1], "s1")
	wantMarkers := map[string]struct {
		marker string
		token  string
	}{
		"s1": {marker: "lead", token: TokenAccentHoney},
		"s2": {marker: "subagent", token: TokenTextSecondary},
	}
	for id, want := range wantMarkers {
		row := rowByID(t, sections[1], id)
		if row.Marker != want.marker {
			t.Errorf("session %q marker = %q, want %q", id, row.Marker, want.marker)
		}
		if row.Accent != want.token {
			t.Errorf("session %q accent = %q, want %q", id, row.Accent, want.token)
		}
	}
	if !s1.Running || s1.DotToken != TokenStatusSuccess {
		t.Errorf("running session row = %+v, want a running dot token %q", s1, TokenStatusSuccess)
	}
	if s1.Badge.Count != 3 || s1.Badge.Label != "3" || s1.Badge.Background != TokenSignalRed {
		t.Errorf("s1 badge = %+v, want a signal red badge with count 3", s1.Badge)
	}
	s2 := rowByID(t, sections[1], "s2")
	if s2.Badge.Visible {
		t.Errorf("s2 badge = %+v, want it hidden without unread items", s2.Badge)
	}
	if s2.DotToken != "" {
		t.Errorf("idle session dot token = %q, want empty", s2.DotToken)
	}
	if s1.Icon != IconSession {
		t.Errorf("session icon = %q, want the fallback %q", s1.Icon, IconSession)
	}
}

func TestSessionRowCarriesAgent(t *testing.T) {
	cfg := Config{
		Sessions: []Session{
			{ID: "s1", Title: "Claude run", Agent: "  claude  ", Tier: protocol.TierLead},
			{ID: "s2", Title: "No agent", Tier: protocol.TierSubagent},
		},
	}
	c := newTestController(t, cfg)
	sessions := sectionByID(t, c.Sections(), SectionSessions)
	if got := rowByID(t, sessions, "s1").Agent; got != "claude" {
		t.Errorf("s1.Agent = %q, want %q", got, "claude")
	}
	if got := rowByID(t, sessions, "s2").Agent; got != "" {
		t.Errorf("s2.Agent = %q, want empty", got)
	}
}

func TestPluginChannelMounting(t *testing.T) {
	cases := []struct {
		name          string
		plugins       []protocol.PluginChannelContribution
		wantErr       bool
		wantOverview  []string
		wantSections  []Section
		wantTitles    []string
		wantFirstIcon string
	}{
		{
			name:         "no plugins keeps the two built-in sections",
			wantOverview: []string{ChannelHexMapID, ChannelTaskBoardID},
			wantSections: []Section{SectionOverview, SectionSessions},
			wantTitles:   []string{OverviewTitle, SessionsTitle},
		},
		{
			name: "overview contribution joins the pinned section",
			plugins: []protocol.PluginChannelContribution{
				{ID: "deploy-status", Section: "overview", Title: "Deploy Status", Icon: "rocket-path"},
			},
			wantOverview:  []string{ChannelHexMapID, ChannelTaskBoardID, "deploy-status"},
			wantSections:  []Section{SectionOverview, SectionSessions},
			wantTitles:    []string{OverviewTitle, SessionsTitle},
			wantFirstIcon: "rocket-path",
		},
		{
			name: "custom section opens its own section",
			plugins: []protocol.PluginChannelContribution{
				{ID: "deploy-status", Section: "deploy-tools", Title: "Deploy Status"},
			},
			wantOverview: []string{ChannelHexMapID, ChannelTaskBoardID},
			wantSections: []Section{SectionOverview, Section("deploy-tools"), SectionSessions},
			wantTitles:   []string{OverviewTitle, "Deploy Tools", SessionsTitle},
		},
		{
			name: "contributions in the same custom section are grouped in order",
			plugins: []protocol.PluginChannelContribution{
				{ID: "first", Section: "deploy", Title: "First"},
				{ID: "second", Section: "overview", Title: "Second"},
				{ID: "third", Section: "deploy", Title: "Third"},
			},
			wantOverview: []string{ChannelHexMapID, ChannelTaskBoardID, "second"},
			wantSections: []Section{SectionOverview, Section("deploy"), SectionSessions},
			wantTitles:   []string{OverviewTitle, "Deploy", SessionsTitle},
		},
		{
			name: "sessions section is rejected",
			plugins: []protocol.PluginChannelContribution{
				{ID: "intruder", Section: "sessions", Title: "Intruder"},
			},
			wantErr: true,
		},
		{
			name: "a contribution without a title is rejected",
			plugins: []protocol.PluginChannelContribution{
				{ID: "empty", Section: "overview", Title: "   "},
			},
			wantErr: true,
		},
		{
			name: "a contribution without a section is rejected",
			plugins: []protocol.PluginChannelContribution{
				{ID: "empty", Title: "Empty"},
			},
			wantErr: true,
		},
		{
			name: "a contribution colliding with a built-in channel is rejected",
			plugins: []protocol.PluginChannelContribution{
				{ID: ChannelHexMapID, Section: "overview", Title: "Hex Map Clone"},
			},
			wantErr: true,
		},
		{
			name: "duplicate contributions are rejected",
			plugins: []protocol.PluginChannelContribution{
				{ID: "same", Section: "overview", Title: "One"},
				{ID: "same", Section: "other", Title: "Two"},
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.PluginChannels = tc.plugins
			c, err := NewController(cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewController returned an unexpected error: %v", err)
			}
			sections := c.Sections()
			if len(sections) != len(tc.wantSections) {
				t.Fatalf("got %d sections, want %d", len(sections), len(tc.wantSections))
			}
			for i, want := range tc.wantSections {
				if sections[i].Section != want {
					t.Errorf("sections[%d] = %q, want %q", i, sections[i].Section, want)
				}
				if sections[i].Title != tc.wantTitles[i] {
					t.Errorf("sections[%d] title = %q, want %q", i, sections[i].Title, tc.wantTitles[i])
				}
			}
			overview := sections[0]
			gotOverview := make([]string, 0, len(overview.Rows))
			for _, row := range overview.Rows {
				gotOverview = append(gotOverview, row.ID)
			}
			if strings.Join(gotOverview, ",") != strings.Join(tc.wantOverview, ",") {
				t.Errorf("overview rows = %v, want %v", gotOverview, tc.wantOverview)
			}
			if tc.wantFirstIcon != "" {
				plugin := rowByID(t, overview, "deploy-status")
				if plugin.Icon != tc.wantFirstIcon {
					t.Errorf("plugin icon = %q, want %q", plugin.Icon, tc.wantFirstIcon)
				}
			}
			for _, section := range sections {
				for _, row := range section.Rows {
					if row.Kind != RowKindPlugin {
						continue
					}
					if row.Icon == "" {
						t.Errorf("plugin row %q has no icon key", row.ID)
					}
					if strings.TrimSpace(row.Title) == "" {
						t.Errorf("plugin row %q has no title", row.ID)
					}
				}
			}
		})
	}
}

func TestPluginDefaultsIconKey(t *testing.T) {
	cfg := testConfig()
	cfg.PluginChannels = []protocol.PluginChannelContribution{
		{ID: "no-icon", Section: "overview", Title: "No Icon"},
	}
	c := newTestController(t, cfg)
	row := rowByID(t, c.Sections()[0], "no-icon")
	if row.Icon != IconPlugin {
		t.Errorf("icon = %q, want the plugin fallback %q", row.Icon, IconPlugin)
	}
}

func TestSearchFieldVisibility(t *testing.T) {
	c := newTestController(t, testConfig())
	if field := c.SearchField(); field.Visible {
		t.Errorf("search field = %+v, want it hidden in project mode", field)
	}
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	field := c.SearchField()
	if !field.Visible {
		t.Fatal("search field must be visible in bot DM mode")
	}
	if field.Foreground != TokenTextMuted || field.Placeholder != SearchPlaceholder {
		t.Errorf("empty search field = %+v, want a muted placeholder", field)
	}
	if field.Background != TokenBgElevated || field.Border != TokenBorderHairline {
		t.Errorf("search field tokens = %q/%q, want %q/%q",
			field.Background, field.Border, TokenBgElevated, TokenBorderHairline)
	}
	c.SetSearch("ops")
	if got := c.SearchField(); got.Foreground != TokenTextPrimary || got.Query != "ops" {
		t.Errorf("filled search field = %+v, want text primary with the query", got)
	}
	c.ToggleCollapse()
	if got := c.SearchField(); got.Visible {
		t.Error("search field must be hidden while the sidebar is collapsed")
	}
}

func TestBotModeSearchFilter(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		wantIDs []string
	}{
		{name: "empty query lists every bot", query: "", wantIDs: []string{"claude-ops", "honey"}},
		{name: "whitespace only query lists every bot", query: "   ", wantIDs: []string{"claude-ops", "honey"}},
		{name: "lowercase title match", query: "claude", wantIDs: []string{"claude-ops"}},
		{name: "uppercase title match", query: "CLAUDE", wantIDs: []string{"claude-ops"}},
		{name: "mixed case detail match", query: "RollBack", wantIDs: []string{"claude-ops"}},
		{name: "id match", query: "honey", wantIDs: []string{"honey"}},
		{name: "no match", query: "nomatch", wantIDs: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, testConfig())
			if _, err := c.SetMode(rail.ModeBotDM); err != nil {
				t.Fatalf("SetMode returned an unexpected error: %v", err)
			}
			c.SetSearch(tc.query)
			sections := c.Sections()
			if len(sections) != 1 {
				t.Fatalf("got %d sections, want 1 bot section", len(sections))
			}
			if sections[0].Section != SectionBots || sections[0].Title != BotSectionTitle {
				t.Errorf("bot section = %q/%q, want %q/%q",
					sections[0].Section, sections[0].Title, SectionBots, BotSectionTitle)
			}
			got := make([]string, 0, len(sections[0].Rows))
			for _, row := range sections[0].Rows {
				got = append(got, row.ID)
			}
			if strings.Join(got, ",") != strings.Join(tc.wantIDs, ",") {
				t.Errorf("rows = %v, want %v", got, tc.wantIDs)
			}
		})
	}
}

func TestBotRowsCarryUnreadAndStatus(t *testing.T) {
	c := newTestController(t, testConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	section := c.Sections()[0]
	ops := rowByID(t, section, "claude-ops")
	if ops.Kind != RowKindBot || ops.Section != SectionBots {
		t.Errorf("bot row = %+v, want a bot row in the bots section", ops)
	}
	if !ops.Online || ops.DotToken != TokenStatusSuccess {
		t.Errorf("online bot row = %+v, want an online dot token %q", ops, TokenStatusSuccess)
	}
	if ops.Marker != "bot" || ops.Accent != TokenAccentBot {
		t.Errorf("bot row marker = %q accent = %q, want bot/%q", ops.Marker, ops.Accent, TokenAccentBot)
	}
	if ops.Detail != "deploy and rollback" || ops.DetailToken != TokenTextMuted {
		t.Errorf("bot row detail = %q token = %q, want %q/%q", ops.Detail, ops.DetailToken, "deploy and rollback", TokenTextMuted)
	}
	if ops.Badge.Count != 2 || ops.Badge.Label != "2" {
		t.Errorf("bot badge = %+v, want count 2", ops.Badge)
	}
	honey := rowByID(t, section, "honey")
	if honey.Badge.Visible || honey.DotToken != "" {
		t.Errorf("idle bot row = %+v, want no badge and no dot token", honey)
	}
	c.SetSearch("claude")
	ops = rowByID(t, c.Sections()[0], "claude-ops")
	if ops.Badge.Label != "2" {
		t.Errorf("filtered bot badge = %q, want the search filter to keep badges", ops.Badge.Label)
	}
}

func TestBadgeLabelCap(t *testing.T) {
	cases := []struct {
		count int64
		want  string
	}{
		{count: 0, want: ""},
		{count: 1, want: "1"},
		{count: 99, want: "99"},
		{count: 100, want: "99+"},
		{count: 1234, want: "99+"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			if got := badgeLabel(tc.count); got != tc.want {
				t.Errorf("badgeLabel(%d) = %q, want %q", tc.count, got, tc.want)
			}
		})
	}
}

func TestSelectNavigationEvents(t *testing.T) {
	cases := []struct {
		name        string
		mode        rail.Mode
		preSelect   string
		selectID    string
		wantEvents  int
		wantKind    NavigationEventKind
		wantSection Section
		wantTitle   string
		wantErr     bool
	}{
		{
			name: "select the hex map channel", mode: rail.ModeProject, selectID: ChannelHexMapID,
			wantEvents: 1, wantKind: NavigationSelectChannel, wantSection: SectionOverview, wantTitle: "Hex Map",
		},
		{
			name: "select the task board channel", mode: rail.ModeProject, selectID: ChannelTaskBoardID,
			wantEvents: 1, wantKind: NavigationSelectChannel, wantSection: SectionOverview, wantTitle: "Task Board",
		},
		{
			name: "select a session", mode: rail.ModeProject, selectID: "s1",
			wantEvents: 1, wantKind: NavigationSelectSession, wantSection: SectionSessions, wantTitle: "Fix sidebar layout",
		},
		{
			name: "re-selecting the active row emits nothing", mode: rail.ModeProject,
			preSelect: "s1", selectID: "s1", wantEvents: 0,
		},
		{
			name: "select a bot", mode: rail.ModeBotDM, selectID: "honey",
			wantEvents: 1, wantKind: NavigationSelectBotDM, wantSection: SectionBots, wantTitle: "Honey",
		},
		{
			name: "unknown row", mode: rail.ModeProject, selectID: "ghost", wantErr: true,
		},
		{
			name: "session row requested from bot mode", mode: rail.ModeBotDM, selectID: "s1", wantErr: true,
		},
		{
			name: "bot row requested from project mode", mode: rail.ModeProject, selectID: "honey", wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t, testConfig())
			if tc.mode != rail.ModeProject {
				if _, err := c.SetMode(tc.mode); err != nil {
					t.Fatalf("SetMode returned an unexpected error: %v", err)
				}
			}
			if tc.preSelect != "" {
				if _, err := c.Select(tc.preSelect); err != nil {
					t.Fatalf("pre-selection returned an unexpected error: %v", err)
				}
			}
			events, err := c.Select(tc.selectID)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Select returned an unexpected error: %v", err)
			}
			if len(events) != tc.wantEvents {
				t.Fatalf("got %d events, want %d (%+v)", len(events), tc.wantEvents, events)
			}
			if tc.wantEvents == 0 {
				return
			}
			event := events[0]
			if event.Kind != tc.wantKind {
				t.Errorf("event kind = %q, want %q", event.Kind, tc.wantKind)
			}
			if event.ChannelID != tc.selectID {
				t.Errorf("event channel = %q, want %q", event.ChannelID, tc.selectID)
			}
			if event.Section != tc.wantSection {
				t.Errorf("event section = %q, want %q", event.Section, tc.wantSection)
			}
			if event.Title != tc.wantTitle {
				t.Errorf("event title = %q, want %q", event.Title, tc.wantTitle)
			}
			if event.Mode != tc.mode {
				t.Errorf("event mode = %q, want %q", event.Mode, tc.mode)
			}
			if c.SelectedID() != tc.selectID {
				t.Errorf("selected id = %q, want %q", c.SelectedID(), tc.selectID)
			}
		})
	}
}

func TestSelectedRowStyling(t *testing.T) {
	c := newTestController(t, testConfig())
	if _, err := c.Select("s1"); err != nil {
		t.Fatalf("Select returned an unexpected error: %v", err)
	}
	sessions := sectionByID(t, c.Sections(), SectionSessions)
	selected := rowByID(t, sessions, "s1")
	if !selected.Selected || selected.Background != TokenBgActive || selected.Foreground != TokenTextPrimary {
		t.Errorf("selected row = %+v, want active background and primary foreground", selected)
	}
	other := rowByID(t, sessions, "s2")
	if other.Selected || other.Background != TokenBgSidebar || other.Foreground != TokenTextSecondary {
		t.Errorf("unselected row = %+v, want resting background and secondary foreground", other)
	}
}

func TestCollapseAndExpand(t *testing.T) {
	c := newTestController(t, testConfig())
	if _, err := c.Select("s1"); err != nil {
		t.Fatalf("Select returned an unexpected error: %v", err)
	}

	events := c.ToggleCollapse()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if events[0].Kind != NavigationToggleCollapse || !events[0].Collapsed || events[0].ChannelID != "s1" {
		t.Errorf("collapse event = %+v, want a toggle with the active channel", events[0])
	}
	if !c.Collapsed() {
		t.Error("controller must report the collapsed state")
	}
	if sections := c.Sections(); sections != nil {
		t.Errorf("collapsed sidebar rendered %d sections, want none", len(sections))
	}
	if again := c.ToggleCollapse(); len(again) != 1 || again[0].Collapsed {
		t.Errorf("expand event = %+v, want a toggle back to expanded", again)
	}
	if sections := c.Sections(); len(sections) != 2 {
		t.Errorf("expanded sidebar rendered %d sections, want 2", len(sections))
	}
	if repeat := c.SetCollapsed(false); len(repeat) != 0 {
		t.Errorf("SetCollapsed(false) on an expanded sidebar emitted %+v, want nothing", repeat)
	}
}

func TestSetModeRestoresSelectionAndClearsSearch(t *testing.T) {
	c := newTestController(t, testConfig())
	if _, err := c.Select("s1"); err != nil {
		t.Fatalf("Select returned an unexpected error: %v", err)
	}

	events, err := c.SetMode(rail.ModeBotDM)
	if err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].Kind != NavigationModeChange || events[0].Mode != rail.ModeBotDM {
		t.Fatalf("mode change events = %+v, want one mode_change for bot DM", events)
	}
	if events[0].ChannelID != "" {
		t.Errorf("mode change channel = %q, want empty for an unvisited mode", events[0].ChannelID)
	}
	if c.SelectedID() != "" {
		t.Errorf("selected id = %q, want empty in an unvisited mode", c.SelectedID())
	}

	c.SetSearch("honey")
	if _, err := c.Select("honey"); err != nil {
		t.Fatalf("Select returned an unexpected error: %v", err)
	}

	events, err = c.SetMode(rail.ModeProject)
	if err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want a mode change and a restored selection", len(events))
	}
	if events[0].Kind != NavigationModeChange || events[0].ChannelID != "s1" {
		t.Errorf("mode change event = %+v, want it to carry the restored channel", events[0])
	}
	if events[1].Kind != NavigationSelectSession || events[1].ChannelID != "s1" {
		t.Errorf("restore event = %+v, want the restored session selection", events[1])
	}
	if c.Query() != "" {
		t.Errorf("query = %q, want it cleared on a mode change", c.Query())
	}
	if c.SelectedID() != "s1" {
		t.Errorf("selected id = %q, want the restored s1", c.SelectedID())
	}

	if repeat, err := c.SetMode(rail.ModeProject); err != nil || len(repeat) != 0 {
		t.Errorf("SetMode on the active mode = (%+v, %v), want no events and no error", repeat, err)
	}
	if _, err := c.SetMode(rail.Mode("chat")); err == nil {
		t.Error("expected an error for an unsupported mode")
	}
}

func TestUpdateUnread(t *testing.T) {
	c := newTestController(t, testConfig())
	if err := c.UpdateSessionUnread("s2", 7); err != nil {
		t.Fatalf("UpdateSessionUnread returned an unexpected error: %v", err)
	}
	sessions := sectionByID(t, c.Sections(), SectionSessions)
	if got := rowByID(t, sessions, "s2").Badge; got.Count != 7 || got.Label != "7" {
		t.Errorf("s2 badge = %+v, want count 7", got)
	}
	if err := c.UpdateSessionUnread("s2", 0); err != nil {
		t.Fatalf("UpdateSessionUnread returned an unexpected error: %v", err)
	}
	sessions = sectionByID(t, c.Sections(), SectionSessions)
	if got := rowByID(t, sessions, "s2").Badge; got.Visible {
		t.Errorf("s2 badge = %+v, want it hidden after clearing", got)
	}
	if err := c.UpdateSessionUnread("ghost", 1); err == nil {
		t.Error("expected an error for an unknown session")
	}
	if err := c.UpdateSessionUnread("s1", -1); err == nil {
		t.Error("expected an error for a negative unread count")
	}

	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if err := c.UpdateBotUnread("honey", 4); err != nil {
		t.Fatalf("UpdateBotUnread returned an unexpected error: %v", err)
	}
	bots := c.Sections()[0]
	if got := rowByID(t, bots, "honey").Badge; got.Label != "4" {
		t.Errorf("bot badge = %+v, want label 4", got)
	}
	if err := c.UpdateBotUnread("ghost", 1); err == nil {
		t.Error("expected an error for an unknown bot")
	}
	if err := c.UpdateBotUnread("honey", -1); err == nil {
		t.Error("expected an error for a negative unread count")
	}
}

func TestNewControllerValidation(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "empty config is valid", cfg: Config{}},
		{name: "valid config", cfg: testConfig()},
		{
			name:    "session without an id",
			cfg:     Config{Sessions: []Session{{Title: "No id", Tier: protocol.TierLead}}},
			wantErr: true,
		},
		{
			name:    "session without a title",
			cfg:     Config{Sessions: []Session{{ID: "s1", Tier: protocol.TierLead}}},
			wantErr: true,
		},
		{
			name:    "session with an unknown tier",
			cfg:     Config{Sessions: []Session{{ID: "s1", Title: "Bad tier", Tier: protocol.AgentTier("oracle")}}},
			wantErr: true,
		},
		{
			name:    "session with a negative unread count",
			cfg:     Config{Sessions: []Session{{ID: "s1", Title: "Negative", Tier: protocol.TierBot, Unread: -1}}},
			wantErr: true,
		},
		{
			name:    "session with an unknown icon key",
			cfg:     Config{Sessions: []Session{{ID: "s1", Title: "Bad icon", Tier: protocol.TierBot, Icon: "rocket"}}},
			wantErr: true,
		},
		{
			name:    "duplicate session ids",
			cfg:     Config{Sessions: []Session{{ID: "s1", Title: "One", Tier: protocol.TierBot}, {ID: "s1", Title: "Two", Tier: protocol.TierBot}}},
			wantErr: true,
		},
		{
			name:    "bot without a title",
			cfg:     Config{Bots: []BotDM{{ID: "b1"}}},
			wantErr: true,
		},
		{
			name:    "bot with a negative unread count",
			cfg:     Config{Bots: []BotDM{{ID: "b1", Title: "Bot", Unread: -2}}},
			wantErr: true,
		},
		{
			name: "a session and a bot sharing an id",
			cfg: Config{
				Sessions: []Session{{ID: "shared", Title: "Session", Tier: protocol.TierBot}},
				Bots:     []BotDM{{ID: "shared", Title: "Bot"}},
			},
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
			if c.Mode() != rail.ModeProject {
				t.Errorf("mode = %q, want %q", c.Mode(), rail.ModeProject)
			}
		})
	}
}

func TestAgentMarkerForTable(t *testing.T) {
	cases := []struct {
		tier      protocol.AgentTier
		wantKey   string
		wantToken string
		wantErr   bool
	}{
		{tier: protocol.TierBot, wantKey: "bot", wantToken: TokenAccentBot},
		{tier: protocol.TierLead, wantKey: "lead", wantToken: TokenAccentHoney},
		{tier: protocol.TierSubagent, wantKey: "subagent", wantToken: TokenTextSecondary},
		{tier: protocol.AgentTier("oracle"), wantErr: true},
		{tier: protocol.AgentTier(""), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(string(tc.tier), func(t *testing.T) {
			marker, err := AgentMarkerFor(tc.tier)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("AgentMarkerFor returned an unexpected error: %v", err)
			}
			if marker.Key != tc.wantKey || marker.Token != tc.wantToken || marker.Tier != tc.tier {
				t.Errorf("marker = %+v, want key %q token %q", marker, tc.wantKey, tc.wantToken)
			}
		})
	}
}

func TestDisplayTitleTable(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "deploy", want: "Deploy"},
		{in: "deploy-tools", want: "Deploy Tools"},
		{in: "release_notes", want: "Release Notes"},
		{in: "a b c", want: "A B C"},
		{in: "---", want: "---"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := displayTitle(tc.in); got != tc.want {
				t.Errorf("displayTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRowTokensResolveToPalette(t *testing.T) {
	palette := paletteTokenKeys(t)
	for _, token := range RequiredTokens() {
		if _, ok := palette[token]; !ok {
			t.Errorf("token %q is not a protocol.ThemePalette field", token)
		}
	}

	cfg := testConfig()
	cfg.PluginChannels = []protocol.PluginChannelContribution{
		{ID: "plugin-row", Section: "deploy", Title: "Deploy"},
	}
	c := newTestController(t, cfg)
	if _, err := c.Select("s1"); err != nil {
		t.Fatalf("Select returned an unexpected error: %v", err)
	}

	observed := make(map[string]struct{})
	collect := func(tokens []string) {
		for _, token := range tokens {
			observed[token] = struct{}{}
		}
	}
	for _, mode := range rail.ModeValues() {
		if _, err := c.SetMode(mode); err != nil {
			t.Fatalf("SetMode(%q) returned an unexpected error: %v", mode, err)
		}
		c.SetSearch("o")
		collect(c.SearchField().Tokens())
		for _, section := range c.Sections() {
			collect(section.Tokens())
			for _, row := range section.Rows {
				if strings.TrimSpace(row.Title) == "" {
					t.Errorf("row %q has no accessible title", row.ID)
				}
				if row.Icon == "" {
					t.Errorf("row %q has no icon key", row.ID)
				}
				for _, token := range append([]string{row.Background, row.Foreground, row.DetailToken, row.DotToken, row.Accent}, row.Tokens()...) {
					if token == "" {
						continue
					}
					if _, ok := palette[token]; !ok {
						t.Errorf("row %q references token %q outside the palette", row.ID, token)
					}
				}
				if row.Kind != RowKindPlugin && !IsIconKey(row.Icon) {
					t.Errorf("row %q uses unknown icon key %q", row.ID, row.Icon)
				}
			}
		}
	}
	for _, token := range RequiredTokens() {
		if _, ok := observed[token]; !ok {
			t.Errorf("RequiredTokens lists %q but no rendered row or field references it", token)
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
