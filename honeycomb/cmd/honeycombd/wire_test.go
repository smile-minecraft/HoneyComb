package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// wireTime is the fixed clock of the wire tests, so two encodings of the same
// timestamp are byte for byte comparable.
var wireTime = time.Date(2026, time.May, 6, 7, 8, 9, 123456789, time.UTC)

// seededWork is a work item with every field of the engine type set, including
// the optional ones: a field the SDK wire type does not know changes the JSON
// and fails the comparison below.
func seededWork() engine.Work {
	lease := wireTime.Add(time.Hour)
	attempts := 3
	return engine.Work{
		WorkID:            "work_wire",
		ProjectID:         "project-core",
		Kind:              "task",
		WorkType:          "feature",
		Title:             "Pin the wire shape",
		Status:            "in_progress",
		Resolution:        "completed",
		Owner:             "pi",
		Priority:          "high",
		ParentID:          "work_parent",
		Objective:         "One wire type per read model.",
		NonGoals:          []string{"no new method"},
		ContextRefs:       []string{"docs/wire.md"},
		ScopePaths:        []string{"honeycomb/pkg/client/**"},
		Acceptance:        []string{"the JSON round-trips"},
		AcceptanceFrozen:  true,
		Risk:              "low",
		RequireRepro:      true,
		WorktreePath:      "/tmp/worktree",
		BranchName:        "feat/wire",
		BaseCommit:        "0123456789abcdef",
		CompletedCommit:   "fedcba9876543210",
		WorkerSessionID:   "worker-1",
		LeaseExpiresAt:    &lease,
		MaxVerifyAttempts: &attempts,
		VerifyAttempts:    2,
		LastErrorSig:      "ERR_TESTS",
		SameErrorStreak:   1,
		ReviewVerdict:     "approve",
		ReviewedBy:        "opencode",
		ReviewedVersion:   4,
		AcceptanceResults: []engine.AcceptanceResult{{
			Item:       "the JSON round-trips",
			Status:     "pass",
			EvidenceID: "ev_1",
			Note:       "checked",
		}},
		Version:   5,
		CreatedAt: wireTime,
		UpdatedAt: wireTime,
		CreatedBy: "pi",
		UpdatedBy: "openCode",
		DependsOn: []string{"work_other"},
	}
}

// seededProject is a project with every field of the engine type set.
func seededProject() engine.Project {
	return engine.Project{
		ID:          "project-core",
		DomainID:    "domain-work",
		CommonDir:   "/tmp/repo/.git",
		RootPath:    "/tmp/repo",
		Name:        "core",
		LeadProfile: "lead",
		CreatedAt:   wireTime,
		UpdatedAt:   wireTime,
		LastSeenAt:  wireTime,
	}
}

// encodeJSON marshals v and fails the test when it does not encode.
func encodeJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return string(raw)
}

// TestClientWorkCarriesTheEngineShape proves the wire type of the SDK and the
// work item honeycombd serves are the same JSON document in both directions:
// the daemon's encoding decodes into the SDK type without a loss, and the SDK
// encoding is read back by the engine without a loss. A field added to either
// side therefore fails this test instead of reaching a phone.
func TestClientWorkCarriesTheEngineShape(t *testing.T) {
	served := encodeJSON(t, seededWork())

	var wire client.Work
	if err := json.Unmarshal([]byte(served), &wire); err != nil {
		t.Fatalf("client.Work does not decode the work list of the daemon: %v", err)
	}
	if reencoded := encodeJSON(t, wire); reencoded != served {
		t.Fatalf("client.Work re-encodes to\n%s\nwant\n%s", reencoded, served)
	}

	var back engine.Work
	if err := json.Unmarshal([]byte(encodeJSON(t, wire)), &back); err != nil {
		t.Fatalf("the engine does not decode a work item built by the SDK: %v", err)
	}
	if reencoded := encodeJSON(t, back); reencoded != served {
		t.Fatalf("the engine re-encodes\nthe SDK work item to\n%s\nwant\n%s", reencoded, served)
	}
}

// TestClientProjectCarriesTheEngineShape pins the project read model the same
// way.
func TestClientProjectCarriesTheEngineShape(t *testing.T) {
	served := encodeJSON(t, seededProject())

	var wire client.Project
	if err := json.Unmarshal([]byte(served), &wire); err != nil {
		t.Fatalf("client.Project does not decode the project list of the daemon: %v", err)
	}
	if reencoded := encodeJSON(t, wire); reencoded != served {
		t.Fatalf("client.Project re-encodes to\n%s\nwant\n%s", reencoded, served)
	}

	var back engine.Project
	if err := json.Unmarshal([]byte(encodeJSON(t, wire)), &back); err != nil {
		t.Fatalf("the engine does not decode a project built by the SDK: %v", err)
	}
	if reencoded := encodeJSON(t, back); reencoded != served {
		t.Fatalf("the engine re-encodes the SDK project to\n%s\nwant\n%s", reencoded, served)
	}
}
