package protocol

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// uiTestTime returns the fixed timestamp the GenUI fixtures are stamped with.
func uiTestTime() time.Time {
	return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
}

// validUIArtifact builds a complete GenUI artifact fixture.
func validUIArtifact() UIArtifact {
	stamp := uiTestTime()
	return UIArtifact{
		ID:          "art_1",
		SurfaceKind: UISurfaceInline,
		ProjectID:   "prj_1",
		SessionID:   "sess_1",
		TurnID:      "turn_1",
		WorkID:      "work_1",
		OwnerActor:  "honeycombd",
		OwnerTier:   TierLead,
		Title:       "Swarm summary",
		Revision:    3,
		Tree:        validGenUITree(),
		ResolvedActions: []UIResolvedAction{
			{ActionID: "act_refresh", Target: UIActionTargetAgentReply, Label: "Refresh"},
			{ActionID: "act_approve", Target: UIActionTargetApprovalDecision, RequiresConfirmation: true},
		},
		TTLSeconds: 600,
		CreatedAt:  stamp,
		UpdatedAt:  stamp,
	}
}

// validUIActionEvent builds a complete action event fixture.
func validUIActionEvent() UIActionEvent {
	return UIActionEvent{
		RequestID:       "req_1",
		ArtifactID:      "art_1",
		ArtifactVersion: 3,
		NodeID:          "n_button",
		ActionID:        "act_refresh",
		Target:          UIActionTargetAgentReply,
		Values:          map[string]string{"scope": "project", "note": "refresh now"},
		Actor:           "workbee",
		Timestamp:       uiTestTime(),
	}
}

// validUIActionAck builds a complete acknowledgement fixture.
func validUIActionAck() UIActionAck {
	return UIActionAck{
		RequestID:       "req_1",
		Status:          UIActionAckDelivered,
		Message:         "applied",
		UpdatedRevision: 4,
	}
}

// validIntellectDirective builds a complete directive fixture.
func validIntellectDirective() IntellectDirective {
	return IntellectDirective{
		ID:         "dir_1",
		ProjectID:  "prj_1",
		Tier:       IntellectTierSuggestion,
		RuleID:     "rule_deck_idle",
		Priority:   PriorityHigh,
		TargetArea: IntellectAreaDeck,
		Action:     "open_deck",
		Reason:     "three agents wait for a decision",
		DedupeKey:  "deck:idle:3",
		ExpiresAt:  uiTestTime().Add(time.Hour),
	}
}

// uiJSONKeys returns the sorted top level keys of the marshalled value.
func uiJSONKeys(t *testing.T, value any) []string {
	t.Helper()
	raw, err := json.Marshal(value)
	requireValid(t, err)
	var decoded map[string]any
	requireValid(t, json.Unmarshal(raw, &decoded))
	keys := make([]string, 0, len(decoded))
	for key := range decoded {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// requireJSONKeys fails the test unless value marshals to exactly want.
func requireJSONKeys(t *testing.T, value any, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := uiJSONKeys(t, value)
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for i, key := range want {
		if got[i] != key {
			t.Fatalf("keys = %v, want %v", got, want)
		}
	}
}

func TestUIArtifactValidate(t *testing.T) {
	requireValid(t, validUIArtifact().Validate())

	cases := []struct {
		name   string
		mutate func(*UIArtifact)
		field  string
	}{
		{name: "missing id", mutate: func(a *UIArtifact) { a.ID = " " }, field: "id"},
		{name: "unknown surface kind", mutate: func(a *UIArtifact) { a.SurfaceKind = "modal" }, field: "surfaceKind"},
		{name: "missing project", mutate: func(a *UIArtifact) { a.ProjectID = "" }, field: "projectId"},
		{name: "missing session", mutate: func(a *UIArtifact) { a.SessionID = "" }, field: "sessionId"},
		{name: "missing owner actor", mutate: func(a *UIArtifact) { a.OwnerActor = "" }, field: "ownerActor"},
		{name: "unknown owner tier", mutate: func(a *UIArtifact) { a.OwnerTier = "human" }, field: "ownerTier"},
		{name: "missing title", mutate: func(a *UIArtifact) { a.Title = "" }, field: "title"},
		{name: "title with markup", mutate: func(a *UIArtifact) { a.Title = "<script>x</script>" }, field: "title"},
		{name: "revision not positive", mutate: func(a *UIArtifact) { a.Revision = 0 }, field: "revision"},
		{
			name: "invalid tree",
			mutate: func(a *UIArtifact) {
				a.Tree.Children[0].Text = "<script>x</script>"
			},
			field: "tree",
		},
		{
			name:   "duplicate resolved action",
			mutate: func(a *UIArtifact) { a.ResolvedActions[1].ActionID = "act_refresh" },
			field:  "resolvedActions[1].actionId",
		},
		{
			name:   "resolved action without id",
			mutate: func(a *UIArtifact) { a.ResolvedActions[0].ActionID = "" },
			field:  "resolvedActions[0].actionId",
		},
		{
			name:   "resolved action without target",
			mutate: func(a *UIArtifact) { a.ResolvedActions[0].Target = "shell" },
			field:  "resolvedActions[0].target",
		},
		{
			name:   "resolved action label with emoji",
			mutate: func(a *UIArtifact) { a.ResolvedActions[0].Label = uiEmoji() },
			field:  "resolvedActions[0].label",
		},
		{name: "negative ttl", mutate: func(a *UIArtifact) { a.TTLSeconds = -1 }, field: "ttlSeconds"},
		{name: "missing created at", mutate: func(a *UIArtifact) { a.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updated at", mutate: func(a *UIArtifact) { a.UpdatedAt = time.Time{} }, field: "updatedAt"},
		{
			name:   "updated before created",
			mutate: func(a *UIArtifact) { a.UpdatedAt = a.CreatedAt.Add(-time.Minute) },
			field:  "updatedAt",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			artifact := validUIArtifact()
			tc.mutate(&artifact)
			requireFieldViolation(t, artifact.Validate(), tc.field)
		})
	}
}

func TestUIArtifactJSONKeys(t *testing.T) {
	requireJSONKeys(t, validUIArtifact(),
		"id", "surfaceKind", "projectId", "sessionId", "turnId", "workId",
		"ownerActor", "ownerTier", "title", "revision", "tree",
		"resolvedActions", "ttlSeconds", "createdAt", "updatedAt")

	artifact := validUIArtifact()
	artifact.TurnID = ""
	artifact.WorkID = ""
	artifact.ResolvedActions = nil
	artifact.TTLSeconds = 0
	requireJSONKeys(t, artifact,
		"id", "surfaceKind", "projectId", "sessionId",
		"ownerActor", "ownerTier", "title", "revision", "tree",
		"createdAt", "updatedAt")
}

func TestUIResolvedActionValidate(t *testing.T) {
	requireValid(t, UIResolvedAction{
		ActionID: "act_refresh",
		Target:   UIActionTargetUINavigate,
		Label:    "Refresh",
	}.Validate())
	requireFieldViolation(t, UIResolvedAction{Target: UIActionTargetUINavigate}.Validate(), "actionId")
	requireFieldViolation(t, UIResolvedAction{ActionID: "act_refresh"}.Validate(), "target")
	requireFieldViolation(t, UIResolvedAction{
		ActionID: "act_refresh",
		Target:   UIActionTargetUINavigate,
		Label:    "javascript:alert(1)",
	}.Validate(), "label")
}

func TestUIActionEventValidate(t *testing.T) {
	requireValid(t, validUIActionEvent().Validate())

	cases := []struct {
		name   string
		mutate func(*UIActionEvent)
		field  string
	}{
		{name: "missing request id", mutate: func(e *UIActionEvent) { e.RequestID = "" }, field: "requestId"},
		{name: "missing artifact id", mutate: func(e *UIActionEvent) { e.ArtifactID = "" }, field: "artifactId"},
		{name: "artifact version not positive", mutate: func(e *UIActionEvent) { e.ArtifactVersion = 0 }, field: "artifactVersion"},
		{name: "missing node id", mutate: func(e *UIActionEvent) { e.NodeID = "" }, field: "nodeId"},
		{
			name:   "node id with markup",
			mutate: func(e *UIActionEvent) { e.NodeID = "<script>x" },
			field:  "nodeId",
		},
		{
			name:   "node id too long",
			mutate: func(e *UIActionEvent) { e.NodeID = strings.Repeat("n", MaxUINodeIDBytes+1) },
			field:  "nodeId",
		},
		{
			name:   "node id with surrounding whitespace",
			mutate: func(e *UIActionEvent) { e.NodeID = " n_button " },
			field:  "nodeId",
		},
		{name: "missing action id", mutate: func(e *UIActionEvent) { e.ActionID = "" }, field: "actionId"},
		{name: "target outside whitelist", mutate: func(e *UIActionEvent) { e.Target = "run_shell" }, field: "target"},
		{name: "missing target", mutate: func(e *UIActionEvent) { e.Target = "" }, field: "target"},
		{name: "missing actor", mutate: func(e *UIActionEvent) { e.Actor = "" }, field: "actor"},
		{name: "missing timestamp", mutate: func(e *UIActionEvent) { e.Timestamp = time.Time{} }, field: "timestamp"},
		{
			name:   "value with markup",
			mutate: func(e *UIActionEvent) { e.Values["note"] = "<script>x</script>" },
			field:  "values[\"note\"]",
		},
		{
			name:   "value with emoji",
			mutate: func(e *UIActionEvent) { e.Values["note"] = uiEmoji() },
			field:  "values[\"note\"]",
		},
		{
			name: "too many values",
			mutate: func(e *UIActionEvent) {
				values := make(map[string]string, MaxUIActionValues+1)
				for i := 0; i < MaxUIActionValues+1; i++ {
					values[fmt.Sprintf("field%d", i)] = "v"
				}
				e.Values = values
			},
			field: "values",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := validUIActionEvent()
			tc.mutate(&event)
			requireFieldViolation(t, event.Validate(), tc.field)
		})
	}

	t.Run("values are optional", func(t *testing.T) {
		event := validUIActionEvent()
		event.Values = nil
		requireValid(t, event.Validate())
	})
}

func TestUIActionEventJSONKeys(t *testing.T) {
	requireJSONKeys(t, validUIActionEvent(),
		"requestId", "artifactId", "artifactVersion", "nodeId", "actionId",
		"target", "values", "actor", "timestamp")
}

func TestUIActionAckValidate(t *testing.T) {
	requireValid(t, validUIActionAck().Validate())
	for _, status := range UIActionAckStatusValues() {
		ack := UIActionAck{RequestID: "req_1", Status: status}
		if status == UIActionAckDenied || status == UIActionAckError {
			requireFieldViolation(t, ack.Validate(), "message")
			ack.Message = "explained"
		}
		requireValid(t, ack.Validate())
	}

	cases := []struct {
		name   string
		mutate func(*UIActionAck)
		field  string
	}{
		{name: "missing request id", mutate: func(a *UIActionAck) { a.RequestID = "" }, field: "requestId"},
		{name: "unknown status", mutate: func(a *UIActionAck) { a.Status = "applied" }, field: "status"},
		{name: "message with markup", mutate: func(a *UIActionAck) { a.Message = "<script>x</script>" }, field: "message"},
		{name: "negative revision", mutate: func(a *UIActionAck) { a.UpdatedRevision = -1 }, field: "updatedRevision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ack := validUIActionAck()
			tc.mutate(&ack)
			requireFieldViolation(t, ack.Validate(), tc.field)
		})
	}
}

func TestUIActionAckJSONKeys(t *testing.T) {
	requireJSONKeys(t, validUIActionAck(), "requestId", "status", "message", "updatedRevision")
	requireJSONKeys(t, UIActionAck{RequestID: "req_1", Status: UIActionAckQueued}, "requestId", "status")
}

func TestIntellectTierAccessors(t *testing.T) {
	values := IntellectTierValues()
	if len(values) != 3 {
		t.Fatalf("declared %d tiers, want 3", len(values))
	}
	for i, tier := range values {
		if int(tier) != i {
			t.Fatalf("tiers[%d] = %d, want %d", i, int(tier), i)
		}
		if !tier.IsValid() {
			t.Fatalf("tier %d should be valid", int(tier))
		}
		requireValid(t, tier.Validate())
	}
	for _, invalid := range []IntellectTier{-1, 3} {
		if invalid.IsValid() {
			t.Fatalf("tier %d should not be valid", int(invalid))
		}
		requireFieldViolation(t, invalid.Validate(), "tier")
	}
}

func TestIntellectDirectiveValidate(t *testing.T) {
	requireValid(t, validIntellectDirective().Validate())

	cases := []struct {
		name   string
		mutate func(*IntellectDirective)
		field  string
	}{
		{name: "missing id", mutate: func(d *IntellectDirective) { d.ID = "" }, field: "id"},
		{name: "missing project", mutate: func(d *IntellectDirective) { d.ProjectID = "" }, field: "projectId"},
		{name: "tier outside the domain", mutate: func(d *IntellectDirective) { d.Tier = 3 }, field: "tier"},
		{name: "missing rule id", mutate: func(d *IntellectDirective) { d.RuleID = "" }, field: "ruleId"},
		{name: "unknown priority", mutate: func(d *IntellectDirective) { d.Priority = "critical" }, field: "priority"},
		{name: "unknown target area", mutate: func(d *IntellectDirective) { d.TargetArea = "calendar" }, field: "targetArea"},
		{name: "missing action", mutate: func(d *IntellectDirective) { d.Action = "" }, field: "action"},
		{name: "action with markup", mutate: func(d *IntellectDirective) { d.Action = "<script>x</script>" }, field: "action"},
		{name: "missing reason", mutate: func(d *IntellectDirective) { d.Reason = "  " }, field: "reason"},
		{name: "reason with emoji", mutate: func(d *IntellectDirective) { d.Reason = "ready " + uiEmoji() }, field: "reason"},
		{name: "missing dedupe key", mutate: func(d *IntellectDirective) { d.DedupeKey = "" }, field: "dedupeKey"},
		{name: "missing expiry", mutate: func(d *IntellectDirective) { d.ExpiresAt = time.Time{} }, field: "expiresAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			directive := validIntellectDirective()
			tc.mutate(&directive)
			requireFieldViolation(t, directive.Validate(), tc.field)
		})
	}

	for _, tier := range IntellectTierValues() {
		t.Run(fmt.Sprintf("tier %d", int(tier)), func(t *testing.T) {
			directive := validIntellectDirective()
			directive.Tier = tier
			requireValid(t, directive.Validate())
		})
	}
}

func TestIntellectDirectiveJSONKeys(t *testing.T) {
	requireJSONKeys(t, validIntellectDirective(),
		"id", "projectId", "tier", "ruleId", "priority", "targetArea",
		"action", "reason", "dedupeKey", "expiresAt")
}
