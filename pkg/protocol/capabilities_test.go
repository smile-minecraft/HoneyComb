package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validMCPServerSpec() MCPServerSpec {
	return MCPServerSpec{
		Name:     "hivework",
		Command:  "hivework",
		Args:     []string{"mcp", "--stdio"},
		URL:      "https://example.test/mcp",
		Env:      map[string]string{"HONEYCOMB_HOME": ".honeycomb"},
		Scopes:   []string{"work.read", "work.write"},
		ReadOnly: false,
		Headers:  map[string]string{"X-Trace": "on"},
	}
}

func validSkillManifest() SkillManifest {
	return SkillManifest{
		Name:        "smile-mode",
		Description: "Interaction mode rules",
		Triggers:    []string{"start a task"},
		StackTags:   []string{"go"},
		Roles:       []string{RunRoleWorker, RunRoleReviewer},
		Path:        "/skills/smile-mode/SKILL.md",
		Layer:       KnowledgeLayerDomain,
		BodyTokens:  1200,
		LazyLoad:    true,
	}
}

func validNotificationBadgeState() NotificationBadgeState {
	return NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 2,
		ByDomain:    map[string]int64{"dom_work": 5},
		ByProject:   map[string]int64{"prj_honeycomb": 4},
		ByChannel:   map[string]int64{"ch_reviews": 3},
		HasAlert:    true,
		UpdatedAt:   refTime(),
	}
}

func validContextThreshold() ContextThreshold {
	return ContextThreshold{
		UsedTokens:              42000,
		MaxTokens:               200000,
		Percent:                 21,
		PruneThresholdPercent:   DefaultPruneThresholdPercent,
		CompactThresholdPercent: DefaultCompactThresholdPercent,
		PromptPrefixHash:        "blake3:prefix",
		PrefixDriftCount:        1,
		CompactionCount:         1,
	}
}

func validQuotaBucket() QuotaBucket {
	return QuotaBucket{
		Provider:          "anthropic",
		Label:             "Claude 5h",
		Window:            QuotaWindowFiveHour,
		Used:              12.5,
		Limit:             50,
		Percent:           25,
		ResetAt:           refTimePtr(),
		PaceMarkerPercent: 40,
	}
}

func validGitStatusSummary() GitStatusSummary {
	return GitStatusSummary{
		Branch:           "feat/protocol-contracts",
		WorktreePath:     "/worktrees/honeycomb-1",
		Ahead:            2,
		Behind:           0,
		UncommittedFiles: 3,
		Additions:        420,
		Deletions:        12,
		Published:        true,
	}
}

func validUsageSnapshot() UsageAndContextSnapshot {
	git := validGitStatusSummary()
	return UsageAndContextSnapshot{
		SessionID: "session-1",
		ProjectID: "prj_honeycomb",
		Context:   validContextThreshold(),
		Quotas:    []QuotaBucket{validQuotaBucket()},
		Git:       &git,
		UpdatedAt: refTime(),
	}
}

func validWorkBeeInstance() WorkBeeInstance {
	return WorkBeeInstance{
		RunID:       "run_1",
		Name:        "bee-1",
		Role:        RunRoleWorker,
		Variant:     BeeVisualWorkerAmber,
		Model:       "example-model",
		TaskID:      "wrk_item",
		CurrentStep: "running go test",
		Status:      WorkBeeStatusRunning,
		ElapsedMs:   61000,
		BranchName:  "feat/protocol-contracts",
		PRURL:       "https://example.test/pr/1",
	}
}

func validHexTile() HexTile {
	bee := validWorkBeeInstance()
	return HexTile{
		Coord:      AxialCoord{Q: 1, R: -1},
		WorkID:     "wrk_item",
		ShortTitle: "Protocol contracts",
		State:      HexTileInProgress,
		Bee:        &bee,
	}
}

func validPlanHexMapSnapshot() PlanHexMapSnapshot {
	second := validHexTile()
	second.Coord = AxialCoord{Q: 2, R: -1}
	second.WorkID = "wrk_item_2"
	second.State = HexTileDone
	second.Bee = nil
	return PlanHexMapSnapshot{
		ProjectID:  "prj_honeycomb",
		PlanID:     "wrk_plan",
		PlanTitle:  "Core protocol contracts",
		Tiles:      []HexTile{validHexTile(), second},
		ActiveBees: []WorkBeeInstance{validWorkBeeInstance()},
		UpdatedAt:  refTime(),
	}
}

func TestMCPServerSpecValidate(t *testing.T) {
	t.Run("valid spec round trips", func(t *testing.T) {
		spec := validMCPServerSpec()
		requireValid(t, spec.Validate())
		out := assertJSONRoundTrip(t, spec)
		requireValid(t, out.Validate())
		if out.Name != spec.Name || out.Env["HONEYCOMB_HOME"] != spec.Env["HONEYCOMB_HOME"] {
			t.Fatalf("round trip = %+v, want %+v", out, spec)
		}
	})

	t.Run("command only and url only are both valid", func(t *testing.T) {
		commandOnly := validMCPServerSpec()
		commandOnly.URL = ""
		requireValid(t, commandOnly.Validate())

		urlOnly := validMCPServerSpec()
		urlOnly.Command = ""
		urlOnly.Args = nil
		requireValid(t, urlOnly.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*MCPServerSpec)
		field  string
	}{
		{name: "missing name", mutate: func(s *MCPServerSpec) { s.Name = "" }, field: "name"},
		{name: "missing transport", mutate: func(s *MCPServerSpec) { s.Command = ""; s.URL = " " }, field: "command"},
		{name: "empty arg", mutate: func(s *MCPServerSpec) { s.Args = []string{"mcp", ""} }, field: "args"},
		{name: "empty scope", mutate: func(s *MCPServerSpec) { s.Scopes = []string{""} }, field: "scopes"},
		{name: "empty env value", mutate: func(s *MCPServerSpec) { s.Env = map[string]string{"HONEYCOMB_HOME": ""} }, field: "env"},
		{name: "empty header key", mutate: func(s *MCPServerSpec) { s.Headers = map[string]string{"": "on"} }, field: "headers"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validMCPServerSpec()
			tc.mutate(&spec)
			requireFieldViolation(t, spec.Validate(), tc.field)
		})
	}
}

// TestMCPServerSpecExposure pins the optional tool exposure mode: an unset
// field stays valid and off the wire, every declared mode round trips, and an
// unknown mode is refused instead of silently behaving like the default.
func TestMCPServerSpecExposure(t *testing.T) {
	t.Run("an unset exposure is valid and off the wire", func(t *testing.T) {
		spec := validMCPServerSpec()
		spec.Exposure = ""
		requireValid(t, spec.Validate())
		body, err := json.Marshal(spec)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(body), "exposure") {
			t.Fatalf("an unset exposure was serialised: %s", body)
		}
	})

	for _, mode := range MCPExposureValues() {
		t.Run("accepts "+mode, func(t *testing.T) {
			spec := validMCPServerSpec()
			spec.Exposure = mode
			requireValid(t, spec.Validate())
			out := assertJSONRoundTrip(t, spec)
			if out.Exposure != mode {
				t.Fatalf("round trip exposure = %q, want %q", out.Exposure, mode)
			}
		})
	}

	t.Run("rejects an unknown exposure", func(t *testing.T) {
		spec := validMCPServerSpec()
		spec.Exposure = "lazy"
		ve := requireFieldViolation(t, spec.Validate(), "exposure")
		if len(ve.Fields) != 1 {
			t.Fatalf("violations = %v, want only the exposure violation", ve.Fields)
		}
		for _, mode := range MCPExposureValues() {
			if !strings.Contains(ve.Fields[0].Message, mode) {
				t.Fatalf("message = %q, want it to name %q", ve.Fields[0].Message, mode)
			}
		}
	})
}

func TestSkillManifestValidate(t *testing.T) {
	t.Run("valid manifest round trips", func(t *testing.T) {
		manifest := validSkillManifest()
		requireValid(t, manifest.Validate())
		out := assertJSONRoundTrip(t, manifest)
		requireValid(t, out.Validate())
		if out.Name != manifest.Name || out.Layer != KnowledgeLayerDomain {
			t.Fatalf("round trip = %+v, want %+v", out, manifest)
		}
	})

	t.Run("empty role list is valid", func(t *testing.T) {
		manifest := validSkillManifest()
		manifest.Roles = nil
		requireValid(t, manifest.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*SkillManifest)
		field  string
	}{
		{name: "missing name", mutate: func(s *SkillManifest) { s.Name = "" }, field: "name"},
		{name: "missing path", mutate: func(s *SkillManifest) { s.Path = "" }, field: "path"},
		{name: "invalid layer", mutate: func(s *SkillManifest) { s.Layer = "workspace" }, field: "layer"},
		{name: "empty trigger", mutate: func(s *SkillManifest) { s.Triggers = []string{" "} }, field: "triggers"},
		{name: "empty stack tag", mutate: func(s *SkillManifest) { s.StackTags = []string{""} }, field: "stackTags"},
		{name: "unknown role", mutate: func(s *SkillManifest) { s.Roles = []string{RunRoleWorker, "intern"} }, field: "roles[1]"},
		{name: "negative bodyTokens", mutate: func(s *SkillManifest) { s.BodyTokens = -1 }, field: "bodyTokens"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := validSkillManifest()
			tc.mutate(&manifest)
			requireFieldViolation(t, manifest.Validate(), tc.field)
		})
	}
}

func TestNotificationBadgeStateValidate(t *testing.T) {
	t.Run("valid state round trips", func(t *testing.T) {
		state := validNotificationBadgeState()
		requireValid(t, state.Validate())
		out := assertJSONRoundTrip(t, state)
		requireValid(t, out.Validate())
		if out.TotalUnread != state.TotalUnread || out.ByDomain["dom_work"] != 5 {
			t.Fatalf("round trip = %+v, want %+v", out, state)
		}
	})

	cases := []struct {
		name   string
		mutate func(*NotificationBadgeState)
		field  string
	}{
		{name: "negative total unread", mutate: func(n *NotificationBadgeState) { n.TotalUnread = -1 }, field: "totalUnread"},
		{name: "negative bot dm unread", mutate: func(n *NotificationBadgeState) { n.BotDMUnread = -1 }, field: "botDmUnread"},
		{name: "negative domain counter", mutate: func(n *NotificationBadgeState) {
			n.ByDomain = map[string]int64{"dom_work": -1}
		}, field: "byDomain"},
		{name: "negative project counter", mutate: func(n *NotificationBadgeState) {
			n.ByProject = map[string]int64{"prj_honeycomb": -2}
		}, field: "byProject"},
		{name: "negative channel counter", mutate: func(n *NotificationBadgeState) {
			n.ByChannel = map[string]int64{"ch_reviews": -3}
		}, field: "byChannel"},
		{name: "empty map key", mutate: func(n *NotificationBadgeState) {
			n.ByDomain = map[string]int64{"": 1}
		}, field: "byDomain"},
		{name: "missing updatedAt", mutate: func(n *NotificationBadgeState) { n.UpdatedAt = time.Time{} }, field: "updatedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := validNotificationBadgeState()
			tc.mutate(&state)
			requireFieldViolation(t, state.Validate(), tc.field)
		})
	}
}

func TestContextThresholdValidate(t *testing.T) {
	t.Run("valid threshold round trips", func(t *testing.T) {
		threshold := validContextThreshold()
		requireValid(t, threshold.Validate())
		out := assertJSONRoundTrip(t, threshold)
		requireValid(t, out.Validate())
		if out.MaxTokens != threshold.MaxTokens {
			t.Fatalf("round trip = %+v, want %+v", out, threshold)
		}
	})

	t.Run("zero thresholds resolve to the defaults", func(t *testing.T) {
		threshold := validContextThreshold()
		threshold.PruneThresholdPercent = 0
		threshold.CompactThresholdPercent = 0
		requireValid(t, threshold.Validate())
		normalized := threshold.Normalize()
		if normalized.PruneThresholdPercent != DefaultPruneThresholdPercent {
			t.Fatalf("prune threshold = %g, want %g",
				normalized.PruneThresholdPercent, DefaultPruneThresholdPercent)
		}
		if normalized.CompactThresholdPercent != DefaultCompactThresholdPercent {
			t.Fatalf("compact threshold = %g, want %g",
				normalized.CompactThresholdPercent, DefaultCompactThresholdPercent)
		}
	})

	t.Run("normalize leaves explicit values alone", func(t *testing.T) {
		threshold := validContextThreshold()
		threshold.PruneThresholdPercent = 50
		threshold.CompactThresholdPercent = 70
		normalized := threshold.Normalize()
		if normalized.PruneThresholdPercent != 50 || normalized.CompactThresholdPercent != 70 {
			t.Fatalf("normalize changed explicit thresholds: %+v", normalized)
		}
	})

	cases := []struct {
		name   string
		mutate func(*ContextThreshold)
		field  string
	}{
		{name: "negative usedTokens", mutate: func(c *ContextThreshold) { c.UsedTokens = -1 }, field: "usedTokens"},
		{name: "zero maxTokens", mutate: func(c *ContextThreshold) { c.MaxTokens = 0 }, field: "maxTokens"},
		{name: "negative percent", mutate: func(c *ContextThreshold) { c.Percent = -0.1 }, field: "percent"},
		{name: "prune above 100", mutate: func(c *ContextThreshold) { c.PruneThresholdPercent = 120 }, field: "pruneThresholdPercent"},
		{name: "negative prune", mutate: func(c *ContextThreshold) { c.PruneThresholdPercent = -5 }, field: "pruneThresholdPercent"},
		{name: "compact above 100", mutate: func(c *ContextThreshold) { c.CompactThresholdPercent = 140 }, field: "compactThresholdPercent"},
		{name: "prune above compact", mutate: func(c *ContextThreshold) {
			c.PruneThresholdPercent = 90
			c.CompactThresholdPercent = 80
		}, field: "pruneThresholdPercent"},
		{name: "prune above default compact", mutate: func(c *ContextThreshold) {
			c.PruneThresholdPercent = 95
			c.CompactThresholdPercent = 0
		}, field: "pruneThresholdPercent"},
		{name: "negative prefix drift", mutate: func(c *ContextThreshold) { c.PrefixDriftCount = -1 }, field: "prefixDriftCount"},
		{name: "negative compaction count", mutate: func(c *ContextThreshold) { c.CompactionCount = -1 }, field: "compactionCount"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			threshold := validContextThreshold()
			tc.mutate(&threshold)
			requireFieldViolation(t, threshold.Validate(), tc.field)
		})
	}
}

func TestQuotaBucketValidate(t *testing.T) {
	t.Run("valid bucket round trips", func(t *testing.T) {
		bucket := validQuotaBucket()
		requireValid(t, bucket.Validate())
		out := assertJSONRoundTrip(t, bucket)
		requireValid(t, out.Validate())
		if out.Window != QuotaWindowFiveHour || out.ResetAt == nil {
			t.Fatalf("round trip = %+v, want %+v", out, bucket)
		}
	})

	t.Run("every window is accepted", func(t *testing.T) {
		for _, window := range QuotaWindowValues() {
			t.Run(string(window), func(t *testing.T) {
				bucket := validQuotaBucket()
				bucket.Window = window
				requireValid(t, bucket.Validate())
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*QuotaBucket)
		field  string
	}{
		{name: "missing provider", mutate: func(q *QuotaBucket) { q.Provider = "" }, field: "provider"},
		{name: "missing label", mutate: func(q *QuotaBucket) { q.Label = "" }, field: "label"},
		{name: "invalid window", mutate: func(q *QuotaBucket) { q.Window = "fortnight" }, field: "window"},
		{name: "negative used", mutate: func(q *QuotaBucket) { q.Used = -1 }, field: "used"},
		{name: "negative limit", mutate: func(q *QuotaBucket) { q.Limit = -1 }, field: "limit"},
		{name: "negative percent", mutate: func(q *QuotaBucket) { q.Percent = -1 }, field: "percent"},
		{name: "pace marker above 100", mutate: func(q *QuotaBucket) { q.PaceMarkerPercent = 101 }, field: "paceMarkerPercent"},
		{name: "negative pace marker", mutate: func(q *QuotaBucket) { q.PaceMarkerPercent = -1 }, field: "paceMarkerPercent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bucket := validQuotaBucket()
			tc.mutate(&bucket)
			requireFieldViolation(t, bucket.Validate(), tc.field)
		})
	}
}

func TestGitStatusSummaryValidate(t *testing.T) {
	t.Run("valid summary round trips", func(t *testing.T) {
		summary := validGitStatusSummary()
		requireValid(t, summary.Validate())
		out := assertJSONRoundTrip(t, summary)
		requireValid(t, out.Validate())
		if out.Branch != summary.Branch || out.Additions != summary.Additions {
			t.Fatalf("round trip = %+v, want %+v", out, summary)
		}
	})

	cases := []struct {
		name   string
		mutate func(*GitStatusSummary)
		field  string
	}{
		{name: "missing branch", mutate: func(g *GitStatusSummary) { g.Branch = "" }, field: "branch"},
		{name: "negative ahead", mutate: func(g *GitStatusSummary) { g.Ahead = -1 }, field: "ahead"},
		{name: "negative behind", mutate: func(g *GitStatusSummary) { g.Behind = -1 }, field: "behind"},
		{name: "negative uncommitted", mutate: func(g *GitStatusSummary) { g.UncommittedFiles = -1 }, field: "uncommittedFiles"},
		{name: "negative additions", mutate: func(g *GitStatusSummary) { g.Additions = -1 }, field: "additions"},
		{name: "negative deletions", mutate: func(g *GitStatusSummary) { g.Deletions = -1 }, field: "deletions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summary := validGitStatusSummary()
			tc.mutate(&summary)
			requireFieldViolation(t, summary.Validate(), tc.field)
		})
	}
}

func TestUsageAndContextSnapshotValidate(t *testing.T) {
	t.Run("valid snapshot round trips", func(t *testing.T) {
		snapshot := validUsageSnapshot()
		requireValid(t, snapshot.Validate())
		out := assertJSONRoundTrip(t, snapshot)
		requireValid(t, out.Validate())
		if out.SessionID != snapshot.SessionID || out.Git == nil || len(out.Quotas) != 1 {
			t.Fatalf("round trip = %+v, want %+v", out, snapshot)
		}
	})

	t.Run("snapshot without git is valid", func(t *testing.T) {
		snapshot := validUsageSnapshot()
		snapshot.Git = nil
		snapshot.Quotas = nil
		requireValid(t, snapshot.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*UsageAndContextSnapshot)
		field  string
	}{
		{name: "missing sessionId", mutate: func(s *UsageAndContextSnapshot) { s.SessionID = "" }, field: "sessionId"},
		{name: "missing projectId", mutate: func(s *UsageAndContextSnapshot) { s.ProjectID = "" }, field: "projectId"},
		{name: "invalid context", mutate: func(s *UsageAndContextSnapshot) { s.Context.MaxTokens = 0 }, field: "context.maxTokens"},
		{name: "invalid quota", mutate: func(s *UsageAndContextSnapshot) { s.Quotas[0].Window = "fortnight" }, field: "quotas[0].window"},
		{name: "invalid git", mutate: func(s *UsageAndContextSnapshot) { s.Git.Branch = "" }, field: "git.branch"},
		{name: "missing updatedAt", mutate: func(s *UsageAndContextSnapshot) { s.UpdatedAt = time.Time{} }, field: "updatedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := validUsageSnapshot()
			tc.mutate(&snapshot)
			requireFieldViolation(t, snapshot.Validate(), tc.field)
		})
	}
}

func TestWorkBeeInstanceValidate(t *testing.T) {
	t.Run("valid instance round trips", func(t *testing.T) {
		instance := validWorkBeeInstance()
		requireValid(t, instance.Validate())
		out := assertJSONRoundTrip(t, instance)
		requireValid(t, out.Validate())
		if out.Variant != BeeVisualWorkerAmber || out.Status != WorkBeeStatusRunning {
			t.Fatalf("round trip = %+v, want %+v", out, instance)
		}
	})

	t.Run("every variant and status is accepted", func(t *testing.T) {
		for _, variant := range BeeVisualVariantValues() {
			t.Run("variant "+string(variant), func(t *testing.T) {
				instance := validWorkBeeInstance()
				instance.Variant = variant
				requireValid(t, instance.Validate())
			})
		}
		for _, status := range WorkBeeStatusValues() {
			t.Run("status "+string(status), func(t *testing.T) {
				instance := validWorkBeeInstance()
				instance.Status = status
				requireValid(t, instance.Validate())
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*WorkBeeInstance)
		field  string
	}{
		{name: "missing runId", mutate: func(b *WorkBeeInstance) { b.RunID = "" }, field: "runId"},
		{name: "missing name", mutate: func(b *WorkBeeInstance) { b.Name = "" }, field: "name"},
		{name: "invalid role", mutate: func(b *WorkBeeInstance) { b.Role = "intern" }, field: "role"},
		{name: "invalid variant", mutate: func(b *WorkBeeInstance) { b.Variant = "bee_purple" }, field: "variant"},
		{name: "invalid status", mutate: func(b *WorkBeeInstance) { b.Status = "sleeping" }, field: "status"},
		{name: "negative elapsedMs", mutate: func(b *WorkBeeInstance) { b.ElapsedMs = -1 }, field: "elapsedMs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			instance := validWorkBeeInstance()
			tc.mutate(&instance)
			requireFieldViolation(t, instance.Validate(), tc.field)
		})
	}
}

func TestHexTileValidate(t *testing.T) {
	t.Run("valid tile round trips", func(t *testing.T) {
		tile := validHexTile()
		requireValid(t, tile.Validate())
		out := assertJSONRoundTrip(t, tile)
		requireValid(t, out.Validate())
		if out.Coord != tile.Coord || out.Bee == nil {
			t.Fatalf("round trip = %+v, want %+v", out, tile)
		}
	})

	t.Run("tile without bee is valid", func(t *testing.T) {
		tile := validHexTile()
		tile.Bee = nil
		requireValid(t, tile.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*HexTile)
		field  string
	}{
		{name: "missing workId", mutate: func(t *HexTile) { t.WorkID = "" }, field: "workId"},
		{name: "missing shortTitle", mutate: func(t *HexTile) { t.ShortTitle = "" }, field: "shortTitle"},
		{name: "invalid state", mutate: func(t *HexTile) { t.State = "merged" }, field: "state"},
		{name: "invalid bee", mutate: func(t *HexTile) { t.Bee.Status = "sleeping" }, field: "bee.status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tile := validHexTile()
			tc.mutate(&tile)
			requireFieldViolation(t, tile.Validate(), tc.field)
		})
	}
}

func TestPlanHexMapSnapshotValidate(t *testing.T) {
	t.Run("valid snapshot round trips", func(t *testing.T) {
		snapshot := validPlanHexMapSnapshot()
		requireValid(t, snapshot.Validate())
		out := assertJSONRoundTrip(t, snapshot)
		requireValid(t, out.Validate())
		if len(out.Tiles) != 2 || out.Tiles[1].Coord != snapshot.Tiles[1].Coord {
			t.Fatalf("round trip = %+v, want %+v", out, snapshot)
		}
	})

	t.Run("negative axial coordinates are valid", func(t *testing.T) {
		snapshot := validPlanHexMapSnapshot()
		snapshot.Tiles[0].Coord = AxialCoord{Q: -3, R: 2}
		requireValid(t, snapshot.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*PlanHexMapSnapshot)
		field  string
	}{
		{name: "missing projectId", mutate: func(p *PlanHexMapSnapshot) { p.ProjectID = "" }, field: "projectId"},
		{name: "missing planId", mutate: func(p *PlanHexMapSnapshot) { p.PlanID = "" }, field: "planId"},
		{name: "missing planTitle", mutate: func(p *PlanHexMapSnapshot) { p.PlanTitle = "" }, field: "planTitle"},
		{name: "missing updatedAt", mutate: func(p *PlanHexMapSnapshot) { p.UpdatedAt = time.Time{} }, field: "updatedAt"},
		{name: "invalid tile", mutate: func(p *PlanHexMapSnapshot) { p.Tiles[0].State = "merged" }, field: "tiles[0].state"},
		{name: "duplicate tile coordinate", mutate: func(p *PlanHexMapSnapshot) {
			p.Tiles[1].Coord = p.Tiles[0].Coord
		}, field: "tiles[1].coord"},
		{name: "duplicate tile work id", mutate: func(p *PlanHexMapSnapshot) {
			p.Tiles[1].WorkID = p.Tiles[0].WorkID
		}, field: "tiles[1].workId"},
		{name: "invalid active bee", mutate: func(p *PlanHexMapSnapshot) {
			p.ActiveBees[0].RunID = ""
		}, field: "activeBees[0].runId"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := validPlanHexMapSnapshot()
			tc.mutate(&snapshot)
			requireFieldViolation(t, snapshot.Validate(), tc.field)
		})
	}
}

func TestCapabilityEnums(t *testing.T) {
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "QuotaWindow", check: func(t *testing.T) {
			assertEnumAccessors(t, quotaWindows, QuotaWindowValues, QuotaWindow.IsValid, QuotaWindow.Validate)
		}},
		{name: "BeeVisualVariant", check: func(t *testing.T) {
			assertEnumAccessors(t, beeVisualVariants, BeeVisualVariantValues,
				BeeVisualVariant.IsValid, BeeVisualVariant.Validate)
		}},
		{name: "WorkBeeStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, workBeeStatuses, WorkBeeStatusValues,
				WorkBeeStatus.IsValid, WorkBeeStatus.Validate)
		}},
		{name: "HexTileState", check: func(t *testing.T) {
			assertEnumAccessors(t, hexTileStates, HexTileStateValues, HexTileState.IsValid, HexTileState.Validate)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}

	t.Run("AxialCoord round trips", func(t *testing.T) {
		coord := AxialCoord{Q: -2, R: 5}
		out := assertJSONRoundTrip(t, coord)
		if out != coord {
			t.Fatalf("round trip = %+v, want %+v", out, coord)
		}
	})
}
