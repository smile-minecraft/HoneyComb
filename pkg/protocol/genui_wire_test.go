package protocol

import (
	"reflect"
	"strings"
	"testing"
)

// validUIArtifactPatched builds a complete artifact patch payload fixture.
func validUIArtifactPatched() UIArtifactPatched {
	return UIArtifactPatched{
		ArtifactID:   "art_1",
		SessionID:    "sess_1",
		BaseRevision: 3,
		Revision:     4,
		Patch: UIPatch{Ops: []UIPatchOperation{
			{Op: UIPatchOpSetText, NodeID: "n_button", Text: uiText("Refresh")},
			{Op: UIPatchOpSetAction, NodeID: "n_button", ActionID: uiText("act_approve")},
		}},
	}
}

// validUIActionResolved builds a complete resolved action payload fixture.
func validUIActionResolved() UIActionResolved {
	return UIActionResolved{
		RequestID:  "req_1",
		ArtifactID: "art_1",
		NodeID:     "n_button",
		ActionID:   "act_refresh",
		Status:     UIActionAckDelivered,
		Revision:   4,
	}
}

// validGenUISnapshot builds a complete snapshot result fixture carrying two
// artifacts with distinct ids.
func validGenUISnapshot() GenUISnapshot {
	second := validUIArtifact()
	second.ID = "art_2"
	second.Title = "Swarm detail"
	return GenUISnapshot{
		BootID:    "boot_1",
		LastSeq:   42,
		Artifacts: []UIArtifact{validUIArtifact(), second},
	}
}

func TestGenUIEventTypeValues(t *testing.T) {
	want := []GenUIEventType{
		GenUIEventArtifactUpserted,
		GenUIEventArtifactPatched,
		GenUIEventArtifactClosed,
		GenUIEventActionResolved,
		GenUIEventIntellectDirective,
	}
	if got := GenUIEventTypeValues(); !reflect.DeepEqual(got, want) {
		t.Fatalf("GenUIEventTypeValues() = %v, want %v", got, want)
	}
	for _, eventType := range want {
		if !eventType.IsValid() {
			t.Fatalf("%q is not valid", eventType)
		}
		requireValid(t, eventType.Validate())
	}
	if GenUIEventType("genui.artifact.deleted").IsValid() {
		t.Fatal("an undefined event type must not be valid")
	}
	requireFieldViolation(t, GenUIEventType("genui.artifact.deleted").Validate(), "eventType")
	requireFieldViolation(t, GenUIEventType("").Validate(), "eventType")
}

func TestGenUIEventTypeWireNames(t *testing.T) {
	cases := []struct {
		eventType GenUIEventType
		want      string
	}{
		{GenUIEventArtifactUpserted, "genui.artifact.upserted"},
		{GenUIEventArtifactPatched, "genui.artifact.patched"},
		{GenUIEventArtifactClosed, "genui.artifact.closed"},
		{GenUIEventActionResolved, "genui.action.resolved"},
		{GenUIEventIntellectDirective, "intellect.directive"},
	}
	for _, tc := range cases {
		if string(tc.eventType) != tc.want {
			t.Fatalf("event type = %q, want %q", string(tc.eventType), tc.want)
		}
	}
}

func TestUIArtifactPatchedValidate(t *testing.T) {
	requireValid(t, validUIArtifactPatched().Validate())

	cases := []struct {
		name   string
		mutate func(*UIArtifactPatched)
		field  string
	}{
		{name: "missing artifact id", mutate: func(p *UIArtifactPatched) { p.ArtifactID = "" }, field: "artifactId"},
		{name: "missing session id", mutate: func(p *UIArtifactPatched) { p.SessionID = "" }, field: "sessionId"},
		{name: "base revision not positive", mutate: func(p *UIArtifactPatched) { p.BaseRevision = 0 }, field: "baseRevision"},
		{name: "negative base revision", mutate: func(p *UIArtifactPatched) { p.BaseRevision = -1 }, field: "baseRevision"},
		{name: "revision not positive", mutate: func(p *UIArtifactPatched) { p.Revision = 0 }, field: "revision"},
		{
			name:   "revision skips a step",
			mutate: func(p *UIArtifactPatched) { p.Revision = p.BaseRevision + 2 },
			field:  "revision",
		},
		{
			name:   "revision does not advance",
			mutate: func(p *UIArtifactPatched) { p.Revision = p.BaseRevision },
			field:  "revision",
		},
		{name: "empty patch", mutate: func(p *UIArtifactPatched) { p.Patch = UIPatch{} }, field: "patch"},
		{
			name: "patch with unknown op",
			mutate: func(p *UIArtifactPatched) {
				p.Patch.Ops[0].Op = "delete"
			},
			field: "patch.ops[0].op",
		},
		{
			name: "patch operation without node id",
			mutate: func(p *UIArtifactPatched) {
				p.Patch.Ops[1].NodeID = ""
			},
			field: "patch.ops[1].nodeId",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patched := validUIArtifactPatched()
			tc.mutate(&patched)
			requireFieldViolation(t, patched.Validate(), tc.field)
		})
	}
}

func TestUIArtifactPatchedJSONKeys(t *testing.T) {
	requireJSONKeys(t, validUIArtifactPatched(),
		"artifactId", "sessionId", "baseRevision", "revision", "patch")
}

func TestUIArtifactClosedValidate(t *testing.T) {
	closed := UIArtifactClosed{ArtifactID: "art_1", SessionID: "sess_1"}
	requireValid(t, closed.Validate())

	withReason := closed
	withReason.Reason = "session_ended"
	requireValid(t, withReason.Validate())

	requireFieldViolation(t, UIArtifactClosed{SessionID: "sess_1"}.Validate(), "artifactId")
	requireFieldViolation(t, UIArtifactClosed{ArtifactID: "art_1"}.Validate(), "sessionId")
	badReason := closed
	badReason.Reason = "<script>alert(1)</script>"
	requireFieldViolation(t, badReason.Validate(), "reason")
	emojiReason := closed
	emojiReason.Reason = uiEmoji()
	requireFieldViolation(t, emojiReason.Validate(), "reason")
}

func TestUIArtifactClosedJSONKeys(t *testing.T) {
	requireJSONKeys(t, UIArtifactClosed{ArtifactID: "art_1", SessionID: "sess_1"},
		"artifactId", "sessionId")
	requireJSONKeys(t, UIArtifactClosed{ArtifactID: "art_1", SessionID: "sess_1", Reason: "expired"},
		"artifactId", "sessionId", "reason")
}

func TestUIActionResolvedValidate(t *testing.T) {
	requireValid(t, validUIActionResolved().Validate())

	t.Run("revision is optional", func(t *testing.T) {
		resolved := validUIActionResolved()
		resolved.Revision = 0
		requireValid(t, resolved.Validate())
	})

	for _, status := range UIActionAckStatusValues() {
		t.Run("status "+string(status), func(t *testing.T) {
			resolved := validUIActionResolved()
			resolved.Status = status
			requireValid(t, resolved.Validate())
		})
	}

	cases := []struct {
		name   string
		mutate func(*UIActionResolved)
		field  string
	}{
		{name: "missing request id", mutate: func(r *UIActionResolved) { r.RequestID = "" }, field: "requestId"},
		{name: "missing artifact id", mutate: func(r *UIActionResolved) { r.ArtifactID = "" }, field: "artifactId"},
		{name: "missing node id", mutate: func(r *UIActionResolved) { r.NodeID = "" }, field: "nodeId"},
		{
			name:   "node id with surrounding whitespace",
			mutate: func(r *UIActionResolved) { r.NodeID = " n_button " },
			field:  "nodeId",
		},
		{
			name:   "node id too long",
			mutate: func(r *UIActionResolved) { r.NodeID = strings.Repeat("n", MaxUINodeIDBytes+1) },
			field:  "nodeId",
		},
		{name: "node id with markup", mutate: func(r *UIActionResolved) { r.NodeID = "n<script>" }, field: "nodeId"},
		{name: "missing action id", mutate: func(r *UIActionResolved) { r.ActionID = "" }, field: "actionId"},
		{name: "missing status", mutate: func(r *UIActionResolved) { r.Status = "" }, field: "status"},
		{name: "status outside whitelist", mutate: func(r *UIActionResolved) { r.Status = "done" }, field: "status"},
		{name: "negative revision", mutate: func(r *UIActionResolved) { r.Revision = -1 }, field: "revision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved := validUIActionResolved()
			tc.mutate(&resolved)
			requireFieldViolation(t, resolved.Validate(), tc.field)
		})
	}
}

func TestUIActionResolvedJSONKeys(t *testing.T) {
	requireJSONKeys(t, validUIActionResolved(),
		"requestId", "artifactId", "nodeId", "actionId", "status", "revision")
	resolved := validUIActionResolved()
	resolved.Revision = 0
	requireJSONKeys(t, resolved,
		"requestId", "artifactId", "nodeId", "actionId", "status")
}

func TestGenUIMethodNames(t *testing.T) {
	cases := []struct {
		method string
		want   string
	}{
		{GenUIMethodSnapshot, "genui.snapshot"},
		{GenUIMethodDispatchAction, "genui.dispatchAction"},
		{GenUIMethodCloseSurface, "genui.closeSurface"},
	}
	for _, tc := range cases {
		if tc.method != tc.want {
			t.Fatalf("method = %q, want %q", tc.method, tc.want)
		}
	}
}

func TestGenUISnapshotRequestValidate(t *testing.T) {
	requireValid(t, GenUISnapshotRequest{}.Validate())
	requireValid(t, GenUISnapshotRequest{ProjectID: "prj_1"}.Validate())
	requireValid(t, GenUISnapshotRequest{SessionID: "sess_1"}.Validate())
	requireValid(t, GenUISnapshotRequest{ProjectID: "prj_1", SessionID: "sess_1"}.Validate())

	requireFieldViolation(t, GenUISnapshotRequest{ProjectID: "<script>x"}.Validate(), "projectId")
	requireFieldViolation(t, GenUISnapshotRequest{SessionID: uiEmoji()}.Validate(), "sessionId")
}

func TestGenUISnapshotRequestJSONKeys(t *testing.T) {
	requireJSONKeys(t, GenUISnapshotRequest{})
	requireJSONKeys(t, GenUISnapshotRequest{ProjectID: "prj_1"}, "projectId")
	requireJSONKeys(t, GenUISnapshotRequest{ProjectID: "prj_1", SessionID: "sess_1"},
		"projectId", "sessionId")
}

func TestGenUISnapshotValidate(t *testing.T) {
	requireValid(t, validGenUISnapshot().Validate())

	t.Run("artifacts are optional", func(t *testing.T) {
		requireValid(t, GenUISnapshot{BootID: "boot_1"}.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*GenUISnapshot)
		field  string
	}{
		{name: "missing boot id", mutate: func(s *GenUISnapshot) { s.BootID = " " }, field: "bootId"},
		{name: "negative last seq", mutate: func(s *GenUISnapshot) { s.LastSeq = -1 }, field: "lastSeq"},
		{
			name:   "invalid artifact",
			mutate: func(s *GenUISnapshot) { s.Artifacts[0].Title = "<script>x</script>" },
			field:  "artifacts[0].title",
		},
		{
			name:   "invalid tree",
			mutate: func(s *GenUISnapshot) { s.Artifacts[1].Tree.Children[0].Text = "<script>x</script>" },
			field:  "artifacts[1].tree",
		},
		{
			name:   "duplicate artifact id",
			mutate: func(s *GenUISnapshot) { s.Artifacts[1].ID = s.Artifacts[0].ID },
			field:  "artifacts[1].id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := validGenUISnapshot()
			tc.mutate(&snapshot)
			requireFieldViolation(t, snapshot.Validate(), tc.field)
		})
	}
}

func TestGenUISnapshotJSONKeys(t *testing.T) {
	requireJSONKeys(t, validGenUISnapshot(), "bootId", "lastSeq", "artifacts")
	requireJSONKeys(t, GenUISnapshot{BootID: "boot_1"}, "bootId", "lastSeq")
}

func TestGenUICloseSurfaceValidate(t *testing.T) {
	requireValid(t, GenUICloseSurfaceRequest{ArtifactID: "art_1"}.Validate())
	requireFieldViolation(t, GenUICloseSurfaceRequest{}.Validate(), "artifactId")
	requireFieldViolation(t, GenUICloseSurfaceRequest{ArtifactID: " "}.Validate(), "artifactId")
}

func TestGenUICloseSurfaceJSONKeys(t *testing.T) {
	requireJSONKeys(t, GenUICloseSurfaceRequest{ArtifactID: "art_1"}, "artifactId")
	requireJSONKeys(t, GenUICloseSurfaceResult{Closed: true}, "closed")
	requireJSONKeys(t, GenUICloseSurfaceResult{}, "closed")
}

func TestShouldResetEventCursor(t *testing.T) {
	cases := []struct {
		name     string
		known    string
		observed string
		want     bool
	}{
		{name: "same boot id", known: "boot_1", observed: "boot_1", want: false},
		{name: "host restarted", known: "boot_1", observed: "boot_2", want: true},
		{name: "unknown client boot id", known: "", observed: "boot_2", want: false},
		{name: "unknown host boot id", known: "boot_1", observed: "", want: false},
		{name: "both boot ids unknown", known: "", observed: "", want: false},
		{name: "boot ids differ in case", known: "boot_1", observed: "Boot_1", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldResetEventCursor(tc.known, tc.observed); got != tc.want {
				t.Fatalf("ShouldResetEventCursor(%q, %q) = %t, want %t", tc.known, tc.observed, got, tc.want)
			}
		})
	}
}
