package knowledge

import (
	"sort"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// sortedSignalIDs returns the ids of the signals, sorted.
func sortedSignalIDs(signals []protocol.Signal) []string {
	ids := make([]string, 0, len(signals))
	for _, signal := range signals {
		ids = append(ids, signal.ID)
	}
	sort.Strings(ids)
	return ids
}

func TestRecordSignalStoresEachScope(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name        string
		signal      protocol.Signal
		wantDomain  string
		wantProject string
	}{
		{
			name: "global",
			signal: protocol.Signal{
				ID:      "sig-global",
				Scope:   protocol.SignalScopeGlobal,
				Kind:    protocol.SignalKindLesson,
				Content: "Global lesson recorded",
			},
		},
		{
			name: "domain",
			signal: protocol.Signal{
				ID:       "sig-domain",
				Scope:    protocol.SignalScopeDomain,
				DomainID: f.domainID,
				Kind:     protocol.SignalKindCorrection,
				Content:  "Domain correction recorded",
			},
			wantDomain: f.domainID,
		},
		{
			name: "project",
			signal: protocol.Signal{
				ID:        "sig-project",
				Scope:     protocol.SignalScopeProject,
				ProjectID: f.projectID,
				Kind:      protocol.SignalKindFailure,
				Content:   "Project failure recorded",
				WorkID:    "task-1",
				Severity:  protocol.SignalSeverityError,
				Actor:     "reporter",
			},
			wantDomain:  f.domainID,
			wantProject: f.projectID,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored, err := f.svc.RecordSignal(f.ctx, tc.signal)
			if err != nil {
				t.Fatalf("RecordSignal(): %v", err)
			}
			if stored.DomainID != tc.wantDomain || stored.ProjectID != tc.wantProject {
				t.Fatalf("stored scope = (%q, %q), want (%q, %q)",
					stored.DomainID, stored.ProjectID, tc.wantDomain, tc.wantProject)
			}
			if stored.Status != protocol.SignalStatusOpen {
				t.Fatalf("stored status = %q, want open", stored.Status)
			}
			if tc.signal.Severity == "" && stored.Severity != protocol.SignalSeverityInfo {
				t.Fatalf("stored severity = %q, want info", stored.Severity)
			}
			if err := stored.Validate(); err != nil {
				t.Fatalf("stored signal does not validate: %v", err)
			}

			loaded, err := f.svc.GetSignal(f.ctx, stored.ID)
			if err != nil {
				t.Fatalf("GetSignal(%q): %v", stored.ID, err)
			}
			if loaded != stored {
				t.Fatalf("GetSignal() = %+v, want %+v", loaded, stored)
			}

			found := false
			for _, event := range f.events(t, EventSignalRecorded) {
				payload := eventPayload(t, event)
				if payload["signal_id"] != stored.ID {
					continue
				}
				found = true
				if payload["scope"] != string(stored.Scope) || payload["kind"] != string(stored.Kind) {
					t.Fatalf("recorded event payload = %v", payload)
				}
				if event.DomainID != stored.DomainID || event.ProjectID != stored.ProjectID {
					t.Fatalf("recorded event scope = (%q, %q), want (%q, %q)",
						event.DomainID, event.ProjectID, stored.DomainID, stored.ProjectID)
				}
			}
			if !found {
				t.Fatalf("no %s event for %q", EventSignalRecorded, stored.ID)
			}
		})
	}
}

func TestRecordSignalGeneratesIDAndDefaultsActor(t *testing.T) {
	f := newFixture(t)
	stored, err := f.svc.RecordSignal(f.ctx, protocol.Signal{
		Scope:     protocol.SignalScopeProject,
		ProjectID: f.projectID,
		Kind:      protocol.SignalKindOther,
		Content:   "No id supplied",
	})
	if err != nil {
		t.Fatalf("RecordSignal(): %v", err)
	}
	if !strings.HasPrefix(stored.ID, "sig-") {
		t.Fatalf("generated signal id = %q, want a sig- prefix", stored.ID)
	}
	if stored.Actor != DefaultActor {
		t.Fatalf("stored actor = %q, want %q", stored.Actor, DefaultActor)
	}
}

func TestRecordSignalRejectsIncoherentScope(t *testing.T) {
	f := newFixture(t)
	existing := protocol.Signal{
		ID:      "sig-taken",
		Scope:   protocol.SignalScopeGlobal,
		Kind:    protocol.SignalKindLesson,
		Content: "Already recorded",
	}
	if _, err := f.svc.RecordSignal(f.ctx, existing); err != nil {
		t.Fatalf("RecordSignal(): %v", err)
	}

	cases := []struct {
		name    string
		signal  protocol.Signal
		wantErr error
	}{
		{
			name: "global with domain id",
			signal: protocol.Signal{
				ID: "sig-bad-1", Scope: protocol.SignalScopeGlobal, DomainID: f.domainID,
				Kind: protocol.SignalKindLesson, Content: "Global with domain",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "global with project id",
			signal: protocol.Signal{
				ID: "sig-bad-2", Scope: protocol.SignalScopeGlobal, ProjectID: f.projectID,
				Kind: protocol.SignalKindLesson, Content: "Global with project",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "domain without domain id",
			signal: protocol.Signal{
				ID: "sig-bad-3", Scope: protocol.SignalScopeDomain,
				Kind: protocol.SignalKindLesson, Content: "Domain without id",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "domain with project id",
			signal: protocol.Signal{
				ID: "sig-bad-4", Scope: protocol.SignalScopeDomain, DomainID: f.domainID, ProjectID: f.projectID,
				Kind: protocol.SignalKindLesson, Content: "Domain with project",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown domain",
			signal: protocol.Signal{
				ID: "sig-bad-5", Scope: protocol.SignalScopeDomain, DomainID: "dom-missing",
				Kind: protocol.SignalKindLesson, Content: "Unknown domain",
			},
			wantErr: store.ErrNotFound,
		},
		{
			name: "project without project id",
			signal: protocol.Signal{
				ID: "sig-bad-6", Scope: protocol.SignalScopeProject,
				Kind: protocol.SignalKindLesson, Content: "Project without id",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown project",
			signal: protocol.Signal{
				ID: "sig-bad-7", Scope: protocol.SignalScopeProject, ProjectID: "proj-missing",
				Kind: protocol.SignalKindLesson, Content: "Unknown project",
			},
			wantErr: store.ErrNotFound,
		},
		{
			name: "project of another domain",
			signal: protocol.Signal{
				ID: "sig-bad-8", Scope: protocol.SignalScopeProject, ProjectID: f.projectID, DomainID: f.otherDomainID,
				Kind: protocol.SignalKindLesson, Content: "Foreign domain",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "missing scope",
			signal: protocol.Signal{
				ID: "sig-bad-9", Kind: protocol.SignalKindLesson, Content: "No scope",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown scope",
			signal: protocol.Signal{
				ID: "sig-bad-10", Scope: "session", Kind: protocol.SignalKindLesson, Content: "Bad scope",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown kind",
			signal: protocol.Signal{
				ID: "sig-bad-11", Scope: protocol.SignalScopeGlobal, Kind: "gossip", Content: "Bad kind",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown status",
			signal: protocol.Signal{
				ID: "sig-bad-12", Scope: protocol.SignalScopeGlobal, Kind: protocol.SignalKindLesson,
				Content: "Bad status", Status: "ignored",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown severity",
			signal: protocol.Signal{
				ID: "sig-bad-13", Scope: protocol.SignalScopeGlobal, Kind: protocol.SignalKindLesson,
				Content: "Bad severity", Severity: "catastrophic",
			},
			wantErr: store.ErrInvalidArgument,
		},
		{
			name:    "duplicate signal id",
			signal:  existing,
			wantErr: store.ErrConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.RecordSignal(f.ctx, tc.signal)
			if err == nil {
				t.Fatalf("RecordSignal(): got nil error, want %v", tc.wantErr)
			}
			if !errorIs(err, tc.wantErr) {
				t.Fatalf("RecordSignal(): got %v, want %v", err, tc.wantErr)
			}
		})
	}

	stored, err := f.svc.ListSignals(f.ctx, SignalQuery{Scope: protocol.SignalScopeGlobal})
	if err != nil {
		t.Fatalf("ListSignals(): %v", err)
	}
	if got := sortedSignalIDs(stored); !sameStrings(got, []string{"sig-taken"}) {
		t.Fatalf("signals after rejected writes = %v, want [sig-taken]", got)
	}
	if recorded := f.events(t, EventSignalRecorded); len(recorded) != 1 {
		t.Fatalf("recorded events = %d, want 1", len(recorded))
	}
}

func TestRecordSignalContentRules(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name        string
		content     string
		wantStored  string
		wantInvalid bool
	}{
		{name: "empty", content: "", wantInvalid: true},
		{name: "whitespace only", content: " \t\n ", wantInvalid: true},
		{name: "trimmed around content", content: "  padded signal  ", wantStored: "padded signal"},
		{name: "exactly the limit", content: strings.Repeat("a", protocol.MaxSignalContentRunes), wantStored: strings.Repeat("a", protocol.MaxSignalContentRunes)},
		{name: "one rune over the limit", content: strings.Repeat("a", protocol.MaxSignalContentRunes+1), wantInvalid: true},
		{name: "multi-byte runes count as runes", content: strings.Repeat("é", protocol.MaxSignalContentRunes), wantStored: strings.Repeat("é", protocol.MaxSignalContentRunes)},
		{name: "one multi-byte rune over the limit", content: strings.Repeat("é", protocol.MaxSignalContentRunes+1), wantInvalid: true},
		{name: "limit with padding", content: "  " + strings.Repeat("a", protocol.MaxSignalContentRunes) + "  ", wantStored: strings.Repeat("a", protocol.MaxSignalContentRunes)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored, err := f.svc.RecordSignal(f.ctx, protocol.Signal{
				Scope:   protocol.SignalScopeGlobal,
				Kind:    protocol.SignalKindLesson,
				Content: tc.content,
			})
			if tc.wantInvalid {
				requireInvalidArgument(t, err, "RecordSignal("+tc.name+")")
				return
			}
			if err != nil {
				t.Fatalf("RecordSignal(): %v", err)
			}
			if stored.Content != tc.wantStored {
				t.Fatalf("stored content = %q, want %q", stored.Content, tc.wantStored)
			}
			if len([]rune(stored.Content)) > protocol.MaxSignalContentRunes {
				t.Fatalf("stored content holds %d runes, want at most %d",
					len([]rune(stored.Content)), protocol.MaxSignalContentRunes)
			}
		})
	}
}

func TestUpdateSignalStatusLifecycle(t *testing.T) {
	f := newFixture(t)
	recorded, err := f.svc.RecordSignal(f.ctx, protocol.Signal{
		ID:        "sig-lifecycle",
		Scope:     protocol.SignalScopeProject,
		ProjectID: f.projectID,
		Kind:      protocol.SignalKindFix,
		Content:   "Triage me",
		Actor:     "reporter",
	})
	if err != nil {
		t.Fatalf("RecordSignal(): %v", err)
	}

	steps := []struct {
		status   protocol.SignalStatus
		previous protocol.SignalStatus
	}{
		{status: protocol.SignalStatusTriaged, previous: protocol.SignalStatusOpen},
		{status: protocol.SignalStatusAccepted, previous: protocol.SignalStatusTriaged},
		{status: protocol.SignalStatusDismissed, previous: protocol.SignalStatusAccepted},
	}
	for i, step := range steps {
		updated, err := f.svc.UpdateSignalStatus(f.ctx, recorded.ID, step.status, "triager")
		if err != nil {
			t.Fatalf("UpdateSignalStatus(%q): %v", step.status, err)
		}
		if updated.Status != step.status {
			t.Fatalf("status = %q, want %q", updated.Status, step.status)
		}
		if updated.Actor != "reporter" {
			t.Fatalf("stored actor = %q, want the recorder to keep reporting", updated.Actor)
		}
		if updated.Content != recorded.Content || updated.Kind != recorded.Kind {
			t.Fatalf("status change altered the signal: %+v", updated)
		}

		events := f.events(t, EventSignalStatusChanged)
		if len(events) != i+1 {
			t.Fatalf("status events = %d, want %d", len(events), i+1)
		}
		payload := eventPayload(t, events[i])
		if payload["status"] != string(step.status) || payload["previous_status"] != string(step.previous) {
			t.Fatalf("status event payload = %v, want %q from %q", payload, step.status, step.previous)
		}
		if events[i].Actor != "triager" {
			t.Fatalf("status event actor = %q, want triager", events[i].Actor)
		}
	}

	// Setting the status the signal already has is a no-op.
	same, err := f.svc.UpdateSignalStatus(f.ctx, recorded.ID, protocol.SignalStatusDismissed, "triager")
	if err != nil {
		t.Fatalf("UpdateSignalStatus(same): %v", err)
	}
	if same.Status != protocol.SignalStatusDismissed {
		t.Fatalf("status = %q, want dismissed", same.Status)
	}
	if got := len(f.events(t, EventSignalStatusChanged)); got != len(steps) {
		t.Fatalf("status events after a no-op = %d, want %d", got, len(steps))
	}

	_, err = f.svc.UpdateSignalStatus(f.ctx, recorded.ID, "archived", "triager")
	requireInvalidArgument(t, err, "UpdateSignalStatus(bad status)")

	_, err = f.svc.UpdateSignalStatus(f.ctx, "  ", protocol.SignalStatusTriaged, "triager")
	requireInvalidArgument(t, err, "UpdateSignalStatus(blank id)")

	_, err = f.svc.UpdateSignalStatus(f.ctx, "sig-missing", protocol.SignalStatusTriaged, "triager")
	requireNotFound(t, err, "UpdateSignalStatus(unknown signal)")
}

func TestListSignalsFilters(t *testing.T) {
	f := newFixture(t)
	record := func(t *testing.T, signal protocol.Signal) protocol.Signal {
		t.Helper()
		stored, err := f.svc.RecordSignal(f.ctx, signal)
		if err != nil {
			t.Fatalf("RecordSignal(%q): %v", signal.ID, err)
		}
		return stored
	}

	record(t, protocol.Signal{
		ID: "sig-global", Scope: protocol.SignalScopeGlobal,
		Kind: protocol.SignalKindLesson, Content: "Global lesson", WorkID: "task-1",
	})
	record(t, protocol.Signal{
		ID: "sig-domain", Scope: protocol.SignalScopeDomain, DomainID: f.domainID,
		Kind: protocol.SignalKindCorrection, Content: "Domain correction", Severity: protocol.SignalSeverityWarning,
	})
	alpha := record(t, protocol.Signal{
		ID: "sig-alpha", Scope: protocol.SignalScopeProject, ProjectID: f.projectID,
		Kind: protocol.SignalKindFailure, Content: "Alpha failure", WorkID: "task-1", Severity: protocol.SignalSeverityError,
	})
	record(t, protocol.Signal{
		ID: "sig-beta", Scope: protocol.SignalScopeProject, ProjectID: f.otherProjectID,
		Kind: protocol.SignalKindFailure, Content: "Beta failure",
	})
	if _, err := f.svc.UpdateSignalStatus(f.ctx, alpha.ID, protocol.SignalStatusAccepted, "triager"); err != nil {
		t.Fatalf("UpdateSignalStatus(): %v", err)
	}

	cases := []struct {
		name  string
		query SignalQuery
		want  []string
	}{
		{
			name:  "project scope alone",
			query: SignalQuery{Scope: protocol.SignalScopeProject, ProjectID: f.projectID},
			want:  []string{"sig-alpha"},
		},
		{
			name: "project scope inherits its domain and global",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
			},
			want: []string{"sig-alpha", "sig-domain", "sig-global"},
		},
		{
			name:  "global scope",
			query: SignalQuery{Scope: protocol.SignalScopeGlobal},
			want:  []string{"sig-global"},
		},
		{
			name: "kind filter",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
				Kinds: []protocol.SignalKind{protocol.SignalKindFailure},
			},
			want: []string{"sig-alpha"},
		},
		{
			name: "severity filter",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
				Severities: []protocol.SignalSeverity{protocol.SignalSeverityError},
			},
			want: []string{"sig-alpha"},
		},
		{
			name: "status filter",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
				Statuses: []protocol.SignalStatus{protocol.SignalStatusAccepted},
			},
			want: []string{"sig-alpha"},
		},
		{
			name: "work filter",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
				WorkID: "task-1",
			},
			want: []string{"sig-alpha", "sig-global"},
		},
		{
			name: "limit",
			query: SignalQuery{
				Scope: protocol.SignalScopeProject, ProjectID: f.projectID, Inherit: true,
				Limit: 1,
			},
			want: nil, // checked separately below: a limited page holds one signal
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signals, err := f.svc.ListSignals(f.ctx, tc.query)
			if err != nil {
				t.Fatalf("ListSignals(): %v", err)
			}
			if tc.want == nil {
				if len(signals) != 1 {
					t.Fatalf("ListSignals(limit 1) = %d signals, want 1", len(signals))
				}
				return
			}
			if got := sortedSignalIDs(signals); !sameStrings(got, tc.want) {
				t.Fatalf("ListSignals() = %v, want %v", got, tc.want)
			}
		})
	}

	// The most recently touched signal leads, because a triage step counts as
	// activity.
	ordered, err := f.svc.ListSignals(f.ctx, SignalQuery{
		Scope: protocol.SignalScopeProject, ProjectID: f.projectID,
	})
	if err != nil {
		t.Fatalf("ListSignals(): %v", err)
	}
	if len(ordered) != 1 || ordered[0].ID != "sig-alpha" {
		t.Fatalf("ListSignals() = %v, want [sig-alpha]", sortedSignalIDs(ordered))
	}

	_, err = f.svc.ListSignals(f.ctx, SignalQuery{Scope: protocol.SignalScopeDomain})
	requireInvalidArgument(t, err, "ListSignals(domain without domain id)")
}

func TestGetSignalReportsMissingRows(t *testing.T) {
	f := newFixture(t)

	_, err := f.svc.GetSignal(f.ctx, "sig-missing")
	requireNotFound(t, err, "GetSignal(sig-missing)")

	_, err = f.svc.GetSignal(f.ctx, "\t")
	requireInvalidArgument(t, err, "GetSignal(blank)")
}
