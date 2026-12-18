package knowledge

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestCreateEntryStoresEachLayer(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name        string
		entry       protocol.KnowledgeEntry
		wantDomain  string
		wantProject string
	}{
		{
			name:  "global carries no scope ids",
			entry: globalEntry("kn-global", "Global rule"),
		},
		{
			name:       "domain carries its domain id",
			entry:      f.domainEntry("kn-domain", "Domain rule"),
			wantDomain: f.domainID,
		},
		{
			name:        "project inherits the domain of its project",
			entry:       f.projectEntry("kn-project", "Project rule"),
			wantDomain:  f.domainID,
			wantProject: f.projectID,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored, err := f.svc.Create(f.ctx, tc.entry)
			if err != nil {
				t.Fatalf("Create(): %v", err)
			}
			if stored.ID <= 0 {
				t.Fatalf("stored ID = %d, want a positive row id", stored.ID)
			}
			if stored.DomainID != tc.wantDomain || stored.ProjectID != tc.wantProject {
				t.Fatalf("stored scope = (%q, %q), want (%q, %q)",
					stored.DomainID, stored.ProjectID, tc.wantDomain, tc.wantProject)
			}
			if stored.Status != protocol.KnowledgeStatusActive {
				t.Fatalf("stored status = %q, want active", stored.Status)
			}
			if stored.CurrentVersion != 1 {
				t.Fatalf("stored current version = %d, want 1", stored.CurrentVersion)
			}
			if stored.CreatedBy != "tester" || stored.UpdatedBy != "tester" {
				t.Fatalf("stored actors = (%q, %q), want tester", stored.CreatedBy, stored.UpdatedBy)
			}
			if stored.CreatedAt.IsZero() || stored.UpdatedAt.IsZero() {
				t.Fatalf("stored timestamps are zero: %v / %v", stored.CreatedAt, stored.UpdatedAt)
			}

			loaded, err := f.svc.Get(f.ctx, stored.KnowledgeID)
			if err != nil {
				t.Fatalf("Get(%q): %v", stored.KnowledgeID, err)
			}
			if !reflect.DeepEqual(loaded, stored) {
				t.Fatalf("Get() = %+v, want %+v", loaded, stored)
			}

			found := false
			for _, event := range f.events(t, EventKnowledgeCreated) {
				payload := eventPayload(t, event)
				if payload["knowledge_id"] != stored.KnowledgeID {
					continue
				}
				found = true
				if payload["layer"] != string(stored.Layer) {
					t.Fatalf("created event layer = %v, want %q", payload["layer"], stored.Layer)
				}
				if event.Actor != "tester" {
					t.Fatalf("created event actor = %q, want tester", event.Actor)
				}
				if event.DomainID != stored.DomainID || event.ProjectID != stored.ProjectID {
					t.Fatalf("created event scope = (%q, %q), want (%q, %q)",
						event.DomainID, event.ProjectID, stored.DomainID, stored.ProjectID)
				}
			}
			if !found {
				t.Fatalf("no %s event for %q", EventKnowledgeCreated, stored.KnowledgeID)
			}
		})
	}
}

func TestCreateEntryGeneratesKnowledgeIDAndDefaultsActor(t *testing.T) {
	f := newFixture(t)

	entry := f.projectEntry("", "Generated id")
	entry.CreatedBy = ""
	stored, err := f.svc.Create(f.ctx, entry)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	if !strings.HasPrefix(stored.KnowledgeID, "kn-") {
		t.Fatalf("generated knowledge_id = %q, want a kn- prefix", stored.KnowledgeID)
	}
	if stored.CreatedBy != DefaultActor || stored.UpdatedBy != DefaultActor {
		t.Fatalf("actors = (%q, %q), want %q", stored.CreatedBy, stored.UpdatedBy, DefaultActor)
	}
	if stored.ScopePaths == nil || stored.Tags == nil {
		t.Fatalf("stored lists = (%v, %v), want empty non-nil slices", stored.ScopePaths, stored.Tags)
	}
}

func TestCreateEntryRejectsIncoherentScope(t *testing.T) {
	f := newFixture(t)
	f.createEntry(t, f.projectEntry("kn-existing", "Existing"))

	cases := []struct {
		name    string
		entry   protocol.KnowledgeEntry
		wantErr error
	}{
		{
			name: "global with domain id",
			entry: func() protocol.KnowledgeEntry {
				entry := globalEntry("kn-bad-1", "Global with domain")
				entry.DomainID = f.domainID
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "global with project id",
			entry: func() protocol.KnowledgeEntry {
				entry := globalEntry("kn-bad-2", "Global with project")
				entry.ProjectID = f.projectID
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "domain without domain id",
			entry: func() protocol.KnowledgeEntry {
				entry := f.domainEntry("kn-bad-3", "Domain without id")
				entry.DomainID = ""
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "domain with project id",
			entry: func() protocol.KnowledgeEntry {
				entry := f.domainEntry("kn-bad-4", "Domain with project")
				entry.ProjectID = f.projectID
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "domain that is not registered",
			entry: func() protocol.KnowledgeEntry {
				entry := f.domainEntry("kn-bad-5", "Unknown domain")
				entry.DomainID = "dom-missing"
				return entry
			}(),
			wantErr: store.ErrNotFound,
		},
		{
			name: "project without project id",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-6", "Project without id")
				entry.ProjectID = ""
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "project that is not registered",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-7", "Unknown project")
				entry.ProjectID = "proj-missing"
				return entry
			}(),
			wantErr: store.ErrNotFound,
		},
		{
			name: "project of another domain",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-8", "Foreign domain")
				entry.DomainID = f.otherDomainID
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "missing layer",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-9", "No layer")
				entry.Layer = ""
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown kind",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-10", "Bad kind")
				entry.Kind = "rumour"
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown type",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-11", "Bad type")
				entry.Type = "gossip"
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "unknown status",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-12", "Bad status")
				entry.Status = "archived"
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "blank title",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-13", "   ")
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name: "blank tag",
			entry: func() protocol.KnowledgeEntry {
				entry := f.projectEntry("kn-bad-14", "Blank tag")
				entry.Tags = []string{"sqlite", "  "}
				return entry
			}(),
			wantErr: store.ErrInvalidArgument,
		},
		{
			name:    "duplicate knowledge id",
			entry:   f.projectEntry("kn-existing", "Duplicate id"),
			wantErr: store.ErrConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.Create(f.ctx, tc.entry)
			if err == nil {
				t.Fatalf("Create(): got nil error, want %v", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Create(): got %v, want %v", err, tc.wantErr)
			}
		})
	}

	// A rejected write must not leave a row or an event behind.
	entries, err := f.svc.List(f.ctx, ListQuery{Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}}})
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(entries) != 1 || entries[0].KnowledgeID != "kn-existing" {
		t.Fatalf("entries after rejected writes = %v, want [kn-existing]", entryIDs(entries))
	}
	if created := f.events(t, EventKnowledgeCreated); len(created) != 1 {
		t.Fatalf("created events = %d, want 1", len(created))
	}
}

func TestGetEntryNotFound(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Get(f.ctx, "kn-missing")
	requireNotFound(t, err, "Get(kn-missing)")

	_, err = f.svc.Get(f.ctx, "  ")
	requireInvalidArgument(t, err, "Get(blank)")
}

func TestUpdateEntryRecordsSnapshotAndEvent(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-update", "First title"))

	updated, err := f.svc.Update(f.ctx, protocol.KnowledgeEntry{
		KnowledgeID: created.KnowledgeID,
		Kind:        protocol.KnowledgeKindSkill,
		Type:        protocol.KnowledgePitfall,
		Title:       "Second title",
		Description: "",
		Body:        "second body",
		ScopePaths:  []string{"hivework/internal/knowledge"},
		Tags:        []string{"sqlite", "hybrid"},
		Pinned:      true,
		UpdatedBy:   "reviewer",
	})
	if err != nil {
		t.Fatalf("Update(): %v", err)
	}
	if updated.CurrentVersion != created.CurrentVersion+1 {
		t.Fatalf("version = %d, want %d", updated.CurrentVersion, created.CurrentVersion+1)
	}
	if updated.Title != "Second title" || updated.Body != "second body" || updated.Description != "" {
		t.Fatalf("updated content = %+v", updated)
	}
	if updated.Kind != protocol.KnowledgeKindSkill || updated.Type != protocol.KnowledgePitfall {
		t.Fatalf("updated kind/type = (%q, %q)", updated.Kind, updated.Type)
	}
	if !updated.Pinned {
		t.Fatal("updated pinned = false, want true")
	}
	if updated.UpdatedBy != "reviewer" || updated.CreatedBy != created.CreatedBy {
		t.Fatalf("actors = (%q, %q), want (reviewer, %q)", updated.CreatedBy, updated.UpdatedBy, created.CreatedBy)
	}
	if updated.CreatedAt != created.CreatedAt {
		t.Fatalf("created_at = %v, want it preserved at %v", updated.CreatedAt, created.CreatedAt)
	}
	if !sameStrings(updated.Tags, []string{"sqlite", "hybrid"}) {
		t.Fatalf("updated tags = %v, want [sqlite hybrid]", updated.Tags)
	}

	loaded, err := f.svc.Get(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("Get(): %v", err)
	}
	if !reflect.DeepEqual(loaded, updated) {
		t.Fatalf("Get() = %+v, want %+v", loaded, updated)
	}

	events := f.events(t, EventKnowledgeUpdated)
	if len(events) != 1 {
		t.Fatalf("updated events = %d, want 1", len(events))
	}
	if payload := eventPayload(t, events[0]); payload["version"] != float64(2) {
		t.Fatalf("updated event version = %v, want 2", payload["version"])
	}
}

func TestUpdateEntryRejectsScopeAndStatusChanges(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-immutable", "Immutable"))

	cases := []struct {
		name string
		edit protocol.KnowledgeEntry
	}{
		{
			name: "layer change",
			edit: protocol.KnowledgeEntry{
				KnowledgeID: created.KnowledgeID,
				Layer:       protocol.KnowledgeLayerGlobal,
				Kind:        created.Kind,
				Type:        created.Type,
				Title:       "Moved to global",
			},
		},
		{
			name: "project change",
			edit: protocol.KnowledgeEntry{
				KnowledgeID: created.KnowledgeID,
				ProjectID:   f.otherProjectID,
				Kind:        created.Kind,
				Type:        created.Type,
				Title:       "Moved to another project",
			},
		},
		{
			name: "domain change",
			edit: protocol.KnowledgeEntry{
				KnowledgeID: created.KnowledgeID,
				DomainID:    f.otherDomainID,
				Kind:        created.Kind,
				Type:        created.Type,
				Title:       "Moved to another domain",
			},
		},
		{
			name: "status change",
			edit: protocol.KnowledgeEntry{
				KnowledgeID: created.KnowledgeID,
				Kind:        created.Kind,
				Type:        created.Type,
				Title:       "Retired in passing",
				Status:      protocol.KnowledgeStatusRetired,
			},
		},
		{
			name: "missing knowledge id",
			edit: protocol.KnowledgeEntry{
				Kind:  created.Kind,
				Type:  created.Type,
				Title: "No id",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.Update(f.ctx, tc.edit)
			requireInvalidArgument(t, err, "Update("+tc.name+")")
		})
	}

	loaded, err := f.svc.Get(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("Get(): %v", err)
	}
	if !reflect.DeepEqual(loaded, created) {
		t.Fatalf("entry changed after rejected updates: got %+v, want %+v", loaded, created)
	}
	if updated := f.events(t, EventKnowledgeUpdated); len(updated) != 0 {
		t.Fatalf("updated events = %d, want 0", len(updated))
	}
}

func TestUpdateUnknownEntry(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Update(f.ctx, protocol.KnowledgeEntry{
		KnowledgeID: "kn-missing",
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeDecision,
		Title:       "Nothing to update",
	})
	requireNotFound(t, err, "Update(kn-missing)")
}

func TestRetireAndReactivateEntry(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-retire", "Retirable"))

	retired, err := f.svc.Retire(f.ctx, created.KnowledgeID, "operator", "superseded")
	if err != nil {
		t.Fatalf("Retire(): %v", err)
	}
	if retired.Status != protocol.KnowledgeStatusRetired {
		t.Fatalf("status = %q, want retired", retired.Status)
	}
	if retired.CurrentVersion != created.CurrentVersion {
		t.Fatalf("version = %d, want it unchanged at %d", retired.CurrentVersion, created.CurrentVersion)
	}

	// Soft retirement keeps the row and its content.
	loaded, err := f.svc.Get(f.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("Get() after retire: %v", err)
	}
	if loaded.Body != created.Body || loaded.Status != protocol.KnowledgeStatusRetired {
		t.Fatalf("retired entry = %+v, want the original body with status retired", loaded)
	}

	retireEvents := f.events(t, EventKnowledgeRetired)
	if len(retireEvents) != 1 {
		t.Fatalf("retired events = %d, want 1", len(retireEvents))
	}
	payload := eventPayload(t, retireEvents[0])
	if payload["previous_status"] != string(protocol.KnowledgeStatusActive) || payload["reason"] != "superseded" {
		t.Fatalf("retired event payload = %v", payload)
	}

	// Retiring twice is a no-op.
	again, err := f.svc.Retire(f.ctx, created.KnowledgeID, "operator", "")
	if err != nil {
		t.Fatalf("second Retire(): %v", err)
	}
	if again.Status != protocol.KnowledgeStatusRetired {
		t.Fatalf("status after second retire = %q, want retired", again.Status)
	}
	if got := len(f.events(t, EventKnowledgeRetired)); got != 1 {
		t.Fatalf("retired events after second retire = %d, want 1", got)
	}

	// A retired entry stays out of listings unless asked for.
	active, err := f.svc.List(f.ctx, ListQuery{Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}}})
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active entries = %v, want none", entryIDs(active))
	}
	withRetired, err := f.svc.List(f.ctx, ListQuery{Filter: Filter{
		Scope:          Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
		IncludeRetired: true,
	}})
	if err != nil {
		t.Fatalf("List(IncludeRetired): %v", err)
	}
	if len(withRetired) != 1 || withRetired[0].KnowledgeID != created.KnowledgeID {
		t.Fatalf("entries with retired = %v, want [%s]", entryIDs(withRetired), created.KnowledgeID)
	}

	reactivated, err := f.svc.SetStatus(f.ctx, created.KnowledgeID, protocol.KnowledgeStatusActive, "operator", "restored")
	if err != nil {
		t.Fatalf("SetStatus(active): %v", err)
	}
	if reactivated.Status != protocol.KnowledgeStatusActive {
		t.Fatalf("status = %q, want active", reactivated.Status)
	}
	activatedEvents := f.events(t, EventKnowledgeActivated)
	if len(activatedEvents) != 1 {
		t.Fatalf("activated events = %d, want 1", len(activatedEvents))
	}
	if payload := eventPayload(t, activatedEvents[0]); payload["previous_status"] != string(protocol.KnowledgeStatusRetired) {
		t.Fatalf("activated event payload = %v", payload)
	}
}

func TestSetStatusValidatesInput(t *testing.T) {
	f := newFixture(t)

	_, err := f.svc.SetStatus(f.ctx, "kn-anything", "archived", "operator", "")
	requireInvalidArgument(t, err, "SetStatus(bad status)")

	_, err = f.svc.SetStatus(f.ctx, "  ", protocol.KnowledgeStatusRetired, "operator", "")
	requireInvalidArgument(t, err, "SetStatus(blank id)")

	_, err = f.svc.SetStatus(f.ctx, "kn-missing", protocol.KnowledgeStatusRetired, "operator", "")
	requireNotFound(t, err, "SetStatus(unknown entry)")
}

func TestPinEntryEmitsOneEventPerTransition(t *testing.T) {
	f := newFixture(t)
	created := f.createEntry(t, f.projectEntry("kn-pin", "Pinnable"))

	pinned, err := f.svc.Pin(f.ctx, created.KnowledgeID, true, "operator")
	if err != nil {
		t.Fatalf("Pin(true): %v", err)
	}
	if !pinned.Pinned {
		t.Fatal("pinned = false, want true")
	}
	if got := len(f.events(t, EventKnowledgePinned)); got != 1 {
		t.Fatalf("pinned events = %d, want 1", got)
	}

	if _, err := f.svc.Pin(f.ctx, created.KnowledgeID, true, "operator"); err != nil {
		t.Fatalf("Pin(true) twice: %v", err)
	}
	if got := len(f.events(t, EventKnowledgePinned)); got != 1 {
		t.Fatalf("pinned events after repeat = %d, want 1", got)
	}

	unpinned, err := f.svc.Pin(f.ctx, created.KnowledgeID, false, "operator")
	if err != nil {
		t.Fatalf("Pin(false): %v", err)
	}
	if unpinned.Pinned {
		t.Fatal("pinned = true, want false")
	}
	if got := len(f.events(t, EventKnowledgeUnpinned)); got != 1 {
		t.Fatalf("unpinned events = %d, want 1", got)
	}

	_, err = f.svc.Pin(f.ctx, "kn-missing", true, "operator")
	requireNotFound(t, err, "Pin(unknown entry)")
}

func TestListEntriesFilters(t *testing.T) {
	f := newFixture(t)
	f.createEntry(t, globalEntry("kn-global", "Global lesson"))
	f.createEntry(t, f.domainEntry("kn-domain", "Domain reference"))
	projectDecision := f.projectEntry("kn-project-decision", "Project decision")
	projectDecision.Tags = []string{"sqlite", "hybrid"}
	f.createEntry(t, projectDecision)
	projectPitfall := f.projectEntry("kn-project-pitfall", "Project pitfall")
	projectPitfall.Type = protocol.KnowledgePitfall
	projectPitfall.Tags = []string{"sqlite"}
	f.createEntry(t, projectPitfall)
	otherProject := f.projectEntry("kn-other-project", "Other project entry")
	otherProject.ProjectID = f.otherProjectID
	f.createEntry(t, otherProject)
	retired := f.projectEntry("kn-retired", "Retired decision")
	f.createEntry(t, retired)
	if _, err := f.svc.Retire(f.ctx, retired.KnowledgeID, "operator", "obsolete"); err != nil {
		t.Fatalf("Retire(): %v", err)
	}
	if _, err := f.svc.Pin(f.ctx, projectPitfall.KnowledgeID, true, "operator"); err != nil {
		t.Fatalf("Pin(): %v", err)
	}

	cases := []struct {
		name  string
		query ListQuery
		want  []string
	}{
		{
			name: "project scope without inheritance",
			query: ListQuery{Filter: Filter{Scope: Scope{
				Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID,
			}}},
			want: []string{"kn-project-pitfall", "kn-project-decision"},
		},
		{
			name: "project scope inherits domain and global",
			query: ListQuery{Filter: Filter{Scope: Scope{
				Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID, Inherit: true,
			}}},
			want: []string{"kn-project-pitfall", "kn-project-decision", "kn-domain", "kn-global"},
		},
		{
			name: "global scope",
			query: ListQuery{Filter: Filter{Scope: Scope{
				Layer: protocol.KnowledgeLayerGlobal,
			}}},
			want: []string{"kn-global"},
		},
		{
			name: "domain scope inherits global",
			query: ListQuery{Filter: Filter{Scope: Scope{
				Layer: protocol.KnowledgeLayerDomain, DomainID: f.domainID, Inherit: true,
			}}},
			want: []string{"kn-domain", "kn-global"},
		},
		{
			name: "kind filter",
			query: ListQuery{Filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Kinds: []protocol.KnowledgeKind{protocol.KnowledgeKindSkill},
			}},
			want: []string{},
		},
		{
			name: "type filter",
			query: ListQuery{Filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Types: []protocol.KnowledgeType{protocol.KnowledgePitfall},
			}},
			want: []string{"kn-project-pitfall"},
		},
		{
			name: "tag filter",
			query: ListQuery{Filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Tags:  []string{"sqlite", "hybrid"},
			}},
			want: []string{"kn-project-decision"},
		},
		{
			name: "retired entries included on request",
			query: ListQuery{Filter: Filter{
				Scope:          Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				IncludeRetired: true,
			}},
			want: []string{"kn-project-pitfall", "kn-retired", "kn-project-decision"},
		},
		{
			name: "limit applies after the tag filter",
			query: ListQuery{Filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Tags:  []string{"sqlite"},
			}, Limit: 1},
			want: []string{"kn-project-pitfall"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := f.svc.List(f.ctx, tc.query)
			if err != nil {
				t.Fatalf("List(): %v", err)
			}
			if got := entryIDs(entries); !sameStrings(got, tc.want) {
				t.Fatalf("List() = %v, want %v", got, tc.want)
			}
		})
	}

	// The pinned filter selects one side of the pinned flag.
	pinnedOnly, err := f.svc.List(f.ctx, ListQuery{
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
		Pinned: func() *bool { value := true; return &value }(),
	})
	if err != nil {
		t.Fatalf("List(pinned): %v", err)
	}
	if got := entryIDs(pinnedOnly); !sameStrings(got, []string{"kn-project-pitfall"}) {
		t.Fatalf("List(pinned) = %v, want [kn-project-pitfall]", got)
	}

	// Paging with a plain query keeps pinned entries first.
	firstPage, err := f.svc.List(f.ctx, ListQuery{
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
		Limit:  1,
	})
	if err != nil {
		t.Fatalf("List(limit 1): %v", err)
	}
	if got := entryIDs(firstPage); !sameStrings(got, []string{"kn-project-pitfall"}) {
		t.Fatalf("List(limit 1) = %v, want [kn-project-pitfall]", got)
	}
}

func TestListRejectsIncoherentScope(t *testing.T) {
	f := newFixture(t)

	_, err := f.svc.List(f.ctx, ListQuery{Filter: Filter{Scope: Scope{
		Layer: protocol.KnowledgeLayerGlobal, ProjectID: f.projectID,
	}}})
	requireInvalidArgument(t, err, "List(global with project)")

	_, err = f.svc.List(f.ctx, ListQuery{Filter: Filter{Scope: Scope{
		Layer: protocol.KnowledgeLayerDomain,
	}}})
	requireInvalidArgument(t, err, "List(domain without domain id)")

	_, err = f.svc.List(f.ctx, ListQuery{Filter: Filter{Scope: Scope{
		Layer: protocol.KnowledgeLayerProject,
	}}})
	requireInvalidArgument(t, err, "List(project without project id)")

	_, err = f.svc.List(f.ctx, ListQuery{Filter: Filter{
		Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
		Kinds: []protocol.KnowledgeKind{"rumour"},
	}})
	requireInvalidArgument(t, err, "List(bad kind filter)")
}

func TestEnsureSchemaIsIdempotent(t *testing.T) {
	f := newFixture(t)

	for i := 0; i < 2; i++ {
		if err := EnsureSchema(f.ctx, f.store.DB()); err != nil {
			t.Fatalf("EnsureSchema() run %d: %v", i+1, err)
		}
	}
	for _, table := range requiredTables {
		if table == "knowledge_fts" {
			continue
		}
		var name string
		if err := f.store.ReadDB().QueryRowContext(f.ctx,
			`SELECT name FROM sqlite_master WHERE name = ?`, table).Scan(&name); err != nil {
			t.Fatalf("required table %q is missing: %v", table, err)
		}
	}
	if err := EnsureSchema(f.ctx, nil); err == nil {
		t.Fatal("EnsureSchema(nil handle): got nil error, want invalid argument")
	}
}

func TestEnsureSchemaReportsUnmigratedDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "unmigrated.db"))
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close(): %v", err)
		}
	})

	_, err = New(ctx, st)
	if err == nil {
		t.Fatal("New() on an unmigrated store: got nil error, want a missing table report")
	}
	if !strings.Contains(err.Error(), "run the store migrations first") {
		t.Fatalf("New() error = %v, want it to name the missing migration", err)
	}
}

func TestNewRejectsNilStore(t *testing.T) {
	if _, err := New(context.Background(), nil); err == nil {
		t.Fatal("New(nil): got nil error, want invalid argument")
	}
}
