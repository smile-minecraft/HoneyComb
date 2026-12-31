package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestNewRejectsNilStore(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("New(nil) = %v, want it to wrap ErrInvalidArgument", err)
	}
}

func TestIngestTelemetryRoundTripsEveryColumn(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	rec := testTelemetry("run-1")
	summary, err := ingester.IngestTelemetry(ctx, rec)
	if err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}
	if !summary.Created || summary.Updated || summary.Unchanged {
		t.Fatalf("summary = %+v, want a created run", summary)
	}
	if summary.RunID != rec.RunID {
		t.Fatalf("summary.RunID = %q, want %q", summary.RunID, rec.RunID)
	}

	stored, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: rec.RunID})
	if err != nil {
		t.Fatalf("ListTelemetry() = %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("ListTelemetry() returned %d runs, want 1", len(stored))
	}

	normalized, err := normalizeTelemetry(rec)
	if err != nil {
		t.Fatalf("normalizeTelemetry(): %v", err)
	}
	if !reflect.DeepEqual(stored[0], normalized) {
		t.Fatalf("stored run differs from the ingested run:\n got %+v\nwant %+v", stored[0], normalized)
	}

	// The step limit is stored as an explicit zero, which the protocol reads as
	// a run without a limit.
	if got := scalarInt(t, s, "SELECT max_steps FROM run_telemetry WHERE run_id = ?", rec.RunID); got != 0 {
		t.Fatalf("max_steps = %d, want 0", got)
	}
	if got := scalarInt(t, s, "SELECT steps FROM run_telemetry WHERE run_id = ?", rec.RunID); got != int(rec.Steps) {
		t.Fatalf("steps = %d, want %d", got, rec.Steps)
	}
	if got := scalarString(t, s, "SELECT raw_json FROM run_telemetry WHERE run_id = ?", rec.RunID); got != `{"note":"run"}` {
		t.Fatalf("raw_json = %q, want the ingested payload", got)
	}
}

func TestIngestTelemetryFillsDerivedDefaults(t *testing.T) {
	ingester, _ := testIngester(t)
	ctx := testContext(t)

	tests := []struct {
		name   string
		mutate func(*protocol.RunTelemetry)
		check  func(t *testing.T, stored protocol.RunTelemetry)
	}{
		{
			name:   "a missing ingest time is stamped",
			mutate: func(rec *protocol.RunTelemetry) { rec.IngestedAt = time.Time{} },
			check: func(t *testing.T, stored protocol.RunTelemetry) {
				if stored.IngestedAt.IsZero() {
					t.Fatal("ingestedAt is still zero")
				}
			},
		},
		{
			name:   "an empty raw payload becomes an empty object",
			mutate: func(rec *protocol.RunTelemetry) { rec.RawJSON = nil },
			check: func(t *testing.T, stored protocol.RunTelemetry) {
				if string(stored.RawJSON) != emptyJSONObject {
					t.Fatalf("rawJson = %q, want %q", stored.RawJSON, emptyJSONObject)
				}
			},
		},
		{
			name:   "an unfinished run keeps no end time",
			mutate: func(rec *protocol.RunTelemetry) { rec.EndedAt = nil; rec.StopReason = "" },
			check: func(t *testing.T, stored protocol.RunTelemetry) {
				if stored.EndedAt != nil {
					t.Fatalf("endedAt = %v, want nil", stored.EndedAt)
				}
				if stored.StopReason != "" {
					t.Fatalf("stopReason = %q, want empty", stored.StopReason)
				}
			},
		},
		{
			name:   "timestamps are truncated to microseconds",
			mutate: func(rec *protocol.RunTelemetry) { rec.StartedAt = baseStarted.Add(999 * time.Nanosecond) },
			check: func(t *testing.T, stored protocol.RunTelemetry) {
				if stored.StartedAt.Nanosecond()%1000 != 0 {
					t.Fatalf("startedAt keeps sub-microsecond precision: %v", stored.StartedAt)
				}
			},
		},
		{
			name:   "a step limit is kept when the run sets one",
			mutate: func(rec *protocol.RunTelemetry) { rec.MaxSteps = 40 },
			check: func(t *testing.T, stored protocol.RunTelemetry) {
				if stored.MaxSteps != 40 {
					t.Fatalf("maxSteps = %d, want 40", stored.MaxSteps)
				}
			},
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := testTelemetry(fmt.Sprintf("run-%d", i))
			tt.mutate(&rec)
			if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
				t.Fatalf("IngestTelemetry() = %v", err)
			}
			stored, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: rec.RunID})
			if err != nil {
				t.Fatalf("ListTelemetry() = %v", err)
			}
			if len(stored) != 1 {
				t.Fatalf("ListTelemetry() returned %d runs, want 1", len(stored))
			}
			tt.check(t, stored[0])
		})
	}
}

func TestIngestTelemetryIsIdempotent(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	rec := testTelemetry("run-1")
	first, err := ingester.IngestTelemetry(ctx, rec)
	if err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}
	if !first.Created {
		t.Fatalf("first summary = %+v, want a created run", first)
	}
	if got := countEvents(t, s, EventTelemetryIngested); got != 1 {
		t.Fatalf("events after the first ingest = %d, want 1", got)
	}

	for i := 0; i < 3; i++ {
		again, err := ingester.IngestTelemetry(ctx, rec)
		if err != nil {
			t.Fatalf("IngestTelemetry() = %v", err)
		}
		if !again.Unchanged || again.Created || again.Updated || again.Applied() {
			t.Fatalf("repeat summary = %+v, want an unchanged run", again)
		}
	}

	if got := countEvents(t, s, EventTelemetryIngested); got != 1 {
		t.Fatalf("events after re-ingesting = %d, want 1", got)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 1 {
		t.Fatalf("stored runs = %d, want 1", got)
	}
}

func TestIngestTelemetryZeroIngestedAtIsIdempotent(t *testing.T) {
	tests := []struct {
		name           string
		secondMutate   func(*protocol.RunTelemetry)
		wantUpdated    bool
		wantUnchanged  bool
		wantEventCount int
	}{
		{
			name:           "identical replay stays unchanged",
			secondMutate:   func(rec *protocol.RunTelemetry) {},
			wantUnchanged:  true,
			wantEventCount: 1,
		},
		{
			name: "changed content still updates",
			secondMutate: func(rec *protocol.RunTelemetry) {
				rec.StopReason = "completed"
				rec.Steps = rec.Steps + 1
			},
			wantUpdated:    true,
			wantEventCount: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester, s := testIngester(t)
			ctx := testContext(t)

			first := testTelemetry("run-zero")
			first.IngestedAt = time.Time{}
			first.StopReason = ""
			created, err := ingester.IngestTelemetry(ctx, first)
			if err != nil {
				t.Fatalf("first IngestTelemetry() = %v", err)
			}
			if !created.Created {
				t.Fatalf("first summary = %+v, want created", created)
			}

			storedBefore, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: first.RunID})
			if err != nil || len(storedBefore) != 1 {
				t.Fatalf("ListTelemetry() = (%d, %v), want 1 record", len(storedBefore), err)
			}

			// Ensure wall clock advances past microsecond resolution before replay.
			time.Sleep(2 * time.Millisecond)

			second := first
			second.IngestedAt = time.Time{}
			tt.secondMutate(&second)
			got, err := ingester.IngestTelemetry(ctx, second)
			if err != nil {
				t.Fatalf("second IngestTelemetry() = %v", err)
			}
			if got.Updated != tt.wantUpdated || got.Unchanged != tt.wantUnchanged || got.Created {
				t.Fatalf("second summary = %+v, want updated=%v unchanged=%v", got, tt.wantUpdated, tt.wantUnchanged)
			}
			if events := countEvents(t, s, EventTelemetryIngested); events != tt.wantEventCount {
				t.Fatalf("events = %d, want %d", events, tt.wantEventCount)
			}

			storedAfter, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: first.RunID})
			if err != nil || len(storedAfter) != 1 {
				t.Fatalf("ListTelemetry() after replay = (%d, %v), want 1 record", len(storedAfter), err)
			}
			if !storedAfter[0].IngestedAt.Equal(storedBefore[0].IngestedAt) {
				t.Fatalf("ingestedAt drifted from %v to %v", storedBefore[0].IngestedAt, storedAfter[0].IngestedAt)
			}
		})
	}
}

func TestIngestTelemetryUpdatesChangedRun(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	rec := testTelemetry("run-1")
	rec.EndedAt = nil
	rec.StopReason = ""
	rec.CompletedCommit = ""
	rec.EstimatedCostUSD = 0
	if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}

	finished := testTelemetry("run-1")
	summary, err := ingester.IngestTelemetry(ctx, finished)
	if err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}
	if !summary.Updated || summary.Created || summary.Unchanged {
		t.Fatalf("summary = %+v, want an updated run", summary)
	}

	stored, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: "run-1"})
	if err != nil {
		t.Fatalf("ListTelemetry() = %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("ListTelemetry() returned %d runs, want 1", len(stored))
	}
	if stored[0].StopReason != finished.StopReason {
		t.Fatalf("stopReason = %q, want %q", stored[0].StopReason, finished.StopReason)
	}
	if stored[0].EndedAt == nil || !stored[0].EndedAt.Equal(*finished.EndedAt) {
		t.Fatalf("endedAt = %v, want %v", stored[0].EndedAt, finished.EndedAt)
	}
	if stored[0].EstimatedCostUSD != finished.EstimatedCostUSD {
		t.Fatalf("estimatedCostUsd = %g, want %g", stored[0].EstimatedCostUSD, finished.EstimatedCostUSD)
	}

	// The create and the update are both on the event stream, in order.
	if got := countEvents(t, s, EventTelemetryIngested); got != 2 {
		t.Fatalf("events = %d, want 2", got)
	}
	events, err := s.ListEventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListEventsAfter() = %v", err)
	}
	actions := make([]string, 0, len(events))
	for _, ev := range events {
		if ev.Kind != EventTelemetryIngested {
			continue
		}
		var payload struct {
			Action string `json:"action"`
			RunID  string `json:"run_id"`
		}
		if err := json.Unmarshal([]byte(ev.Payload), &payload); err != nil {
			t.Fatalf("decode event payload %q: %v", ev.Payload, err)
		}
		if payload.RunID != "run-1" {
			t.Fatalf("event payload run_id = %q, want run-1", payload.RunID)
		}
		actions = append(actions, payload.Action)
	}
	if len(actions) != 2 || actions[0] != "created" || actions[1] != "updated" {
		t.Fatalf("event actions = %v, want [created updated]", actions)
	}
}

func TestIngestTelemetryRejectsInvalidRecords(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*protocol.RunTelemetry)
	}{
		{name: "missing run id", mutate: func(rec *protocol.RunTelemetry) { rec.RunID = "  " }},
		{name: "missing session id", mutate: func(rec *protocol.RunTelemetry) { rec.SessionID = "" }},
		{name: "missing project id", mutate: func(rec *protocol.RunTelemetry) { rec.ProjectID = "" }},
		{name: "unknown role", mutate: func(rec *protocol.RunTelemetry) { rec.Role = "supervisor" }},
		{name: "missing start time", mutate: func(rec *protocol.RunTelemetry) { rec.StartedAt = time.Time{} }},
		{
			name:   "run ends before it starts",
			mutate: func(rec *protocol.RunTelemetry) { ended := rec.StartedAt.Add(-time.Second); rec.EndedAt = &ended },
		},
		{name: "negative steps", mutate: func(rec *protocol.RunTelemetry) { rec.Steps = -1 }},
		{name: "negative cost", mutate: func(rec *protocol.RunTelemetry) { rec.EstimatedCostUSD = -0.01 }},
		{name: "raw payload is not json", mutate: func(rec *protocol.RunTelemetry) { rec.RawJSON = json.RawMessage("{not json") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester, s := testIngester(t)
			ctx := testContext(t)

			rec := testTelemetry("run-1")
			tt.mutate(&rec)
			if _, err := ingester.IngestTelemetry(ctx, rec); err == nil {
				t.Fatal("IngestTelemetry() = nil, want an error")
			} else if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("IngestTelemetry() = %v, want it to wrap ErrInvalidArgument", err)
			}

			// A rejected record leaves no row and no event behind.
			if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 0 {
				t.Fatalf("stored runs = %d, want 0", got)
			}
			if got := scalarInt(t, s, "SELECT count(*) FROM event_log"); got != 0 {
				t.Fatalf("events = %d, want 0", got)
			}
		})
	}
}

func TestIngestTelemetryAcceptsEveryProtocolRole(t *testing.T) {
	tests := []struct {
		name string
		role string
	}{
		{name: "worker", role: protocol.RunRoleWorker},
		{name: "reviewer", role: protocol.RunRoleReviewer},
		{name: "lead", role: protocol.RunRoleLead},
		{name: "bot", role: protocol.RunRoleBot},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester, _ := testIngester(t)
			ctx := testContext(t)

			rec := testTelemetry(fmt.Sprintf("run-%d", i))
			rec.Role = tt.role
			summary, err := ingester.IngestTelemetry(ctx, rec)
			if err != nil {
				t.Fatalf("IngestTelemetry() = %v", err)
			}
			if !summary.Created {
				t.Fatalf("summary = %+v, want a created run", summary)
			}
			stored, err := ingester.ListTelemetry(ctx, TelemetryFilter{Role: tt.role})
			if err != nil {
				t.Fatalf("ListTelemetry() = %v", err)
			}
			if len(stored) != 1 || stored[0].Role != tt.role {
				t.Fatalf("ListTelemetry(role=%q) = %+v, want one %s run", tt.role, stored, tt.role)
			}
		})
	}
}

func TestRecordTelemetryStoresThroughTheSinkInterface(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	var sink protocol.TelemetrySink = ingester
	if err := sink.RecordTelemetry(ctx, testTelemetry("run-1")); err != nil {
		t.Fatalf("RecordTelemetry() = %v", err)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry WHERE run_id = ?", "run-1"); got != 1 {
		t.Fatalf("stored runs = %d, want 1", got)
	}
	if err := sink.RecordTelemetry(ctx, testTelemetry("run-1")); err != nil {
		t.Fatalf("RecordTelemetry() on a repeat = %v", err)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 1 {
		t.Fatalf("stored runs after a repeat = %d, want 1", got)
	}
}

func TestListTelemetryFiltersAndOrder(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	// Three runs of the same session, spread over time and different roles.
	first := testTelemetry("run-1")
	second := shiftedTelemetry(testTelemetry("run-2"), time.Hour)
	second.Role = protocol.RunRoleReviewer
	second.Model = "model-b"
	third := shiftedTelemetry(testTelemetry("run-3"), 2*time.Hour)
	third.ProjectID = "project-beta"
	third.Harness = "other-harness"

	for _, rec := range []protocol.RunTelemetry{third, first, second} {
		if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
			t.Fatalf("IngestTelemetry(%s) = %v", rec.RunID, err)
		}
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 3 {
		t.Fatalf("stored runs = %d, want 3", got)
	}

	tests := []struct {
		name   string
		filter TelemetryFilter
		want   []string
	}{
		{name: "no filter returns every run oldest first", filter: TelemetryFilter{}, want: []string{"run-1", "run-2", "run-3"}},
		{name: "by run id", filter: TelemetryFilter{RunID: "run-2"}, want: []string{"run-2"}},
		{name: "by project", filter: TelemetryFilter{ProjectID: "project-alpha"}, want: []string{"run-1", "run-2"}},
		{name: "by project with no runs", filter: TelemetryFilter{ProjectID: "project-gamma"}, want: nil},
		{name: "by session", filter: TelemetryFilter{SessionID: "session-alpha"}, want: []string{"run-1", "run-2", "run-3"}},
		{name: "unknown session", filter: TelemetryFilter{SessionID: "session-beta"}, want: nil},
		{name: "by role", filter: TelemetryFilter{Role: protocol.RunRoleReviewer}, want: []string{"run-2"}},
		{name: "by model", filter: TelemetryFilter{Model: "model-a"}, want: []string{"run-1", "run-3"}},
		{name: "by harness", filter: TelemetryFilter{Harness: "other-harness"}, want: []string{"run-3"}},
		{name: "by work id", filter: TelemetryFilter{WorkID: "work-alpha"}, want: []string{"run-1", "run-2", "run-3"}},
		{
			name:   "since an inclusive lower bound",
			filter: TelemetryFilter{Since: baseStarted.Add(time.Hour)},
			want:   []string{"run-2", "run-3"},
		},
		{
			name:   "until an exclusive upper bound",
			filter: TelemetryFilter{Until: baseStarted.Add(time.Hour)},
			want:   []string{"run-1"},
		},
		{
			name: "since and until together",
			filter: TelemetryFilter{
				Since: baseStarted.Add(30 * time.Minute),
				Until: baseStarted.Add(90 * time.Minute),
			},
			want: []string{"run-2"},
		},
		{name: "limit caps the result", filter: TelemetryFilter{Limit: 2}, want: []string{"run-1", "run-2"}},
		{name: "offset skips the first rows", filter: TelemetryFilter{Limit: 1, Offset: 1}, want: []string{"run-2"}},
		{name: "negative offset is ignored", filter: TelemetryFilter{Offset: -5}, want: []string{"run-1", "run-2", "run-3"}},
		{
			name:   "role and project together",
			filter: TelemetryFilter{Role: protocol.RunRoleWorker, ProjectID: "project-beta"},
			want:   []string{"run-3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs, err := ingester.ListTelemetry(ctx, tt.filter)
			if err != nil {
				t.Fatalf("ListTelemetry() = %v", err)
			}
			got := make([]string, 0, len(runs))
			for _, run := range runs {
				got = append(got, run.RunID)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("runs = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("runs = %v, want %v", got, tt.want)
				}
			}

			count, err := ingester.CountTelemetry(ctx, tt.filter)
			if err != nil {
				t.Fatalf("CountTelemetry() = %v", err)
			}
			if tt.filter.Limit > 0 {
				// count ignores the page window, which the limit already
				// bounds.
				if count < len(tt.want) {
					t.Fatalf("CountTelemetry() = %d, want at least %d", count, len(tt.want))
				}
				return
			}
			if count != len(tt.want) {
				t.Fatalf("CountTelemetry() = %d, want %d", count, len(tt.want))
			}
		})
	}
}

func TestIngestTelemetryIsVisibleOnTheEventStream(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := s.Subscribe(subCtx, 0)
	if err != nil {
		t.Fatalf("Subscribe() = %v", err)
	}

	rec := testTelemetry("run-1")
	if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}

	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("the event stream closed before the ingest event arrived")
		}
		if ev.Kind != EventTelemetryIngested {
			t.Fatalf("event kind = %q, want %q", ev.Kind, EventTelemetryIngested)
		}
		if ev.ProjectID != rec.ProjectID || ev.WorkID != rec.WorkID || ev.SessionID != rec.SessionID {
			t.Fatalf("event scope = %+v, want the run scope", ev)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(ev.Payload), &payload); err != nil {
			t.Fatalf("decode event payload %q: %v", ev.Payload, err)
		}
		if payload["run_id"] != "run-1" {
			t.Fatalf("event payload run_id = %v, want run-1", payload["run_id"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the ingest event")
	}
}

// TestNullOptionalColumnsStayReadable covers a run row whose optional columns
// are NULL, which is what the legacy importer writes when the source row left
// them empty. Reading such a row must not fail: NULL means "not recorded".
func TestNullOptionalColumnsStayReadable(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	if _, err := s.DB().ExecContext(ctx, `
		INSERT INTO run_telemetry (run_id, session_id, project_id, role, started_at,
			ended_at, duration_ms, ingested_at)
		VALUES ('run-null', NULL, NULL, NULL, NULL, NULL, 0, '2026-05-06T07:08:09.123456Z')`); err != nil {
		t.Fatalf("insert run with NULL columns: %v", err)
	}

	records, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: "run-null"})
	if err != nil {
		t.Fatalf("ListTelemetry(): %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("ListTelemetry() returned %d records, want 1", len(records))
	}
	rec := records[0]
	if rec.SessionID != "" || rec.ProjectID != "" || rec.Role != "" {
		t.Fatalf("NULL text columns = (%q, %q, %q), want empty strings", rec.SessionID, rec.ProjectID, rec.Role)
	}
	if rec.EndedAt != nil {
		t.Fatalf("endedAt = %v, want nil for a NULL column", *rec.EndedAt)
	}
	if !rec.StartedAt.IsZero() {
		t.Fatalf("startedAt = %v, want the zero time for a NULL column", rec.StartedAt)
	}
	if rec.IngestedAt.IsZero() {
		t.Fatal("ingestedAt is zero, want the stored timestamp")
	}

	// A row with NULL columns is still a row: ingesting the same run id updates
	// it instead of failing on the read.
	if _, err := ingester.IngestTelemetry(ctx, testTelemetry("run-null")); err != nil {
		t.Fatalf("IngestTelemetry() over a NULL row: %v", err)
	}
	if got := scalarString(t, s, "SELECT session_id FROM run_telemetry WHERE run_id = ?", "run-null"); got != "session-alpha" {
		t.Fatalf("session_id after ingest = %q, want session-alpha", got)
	}
}
