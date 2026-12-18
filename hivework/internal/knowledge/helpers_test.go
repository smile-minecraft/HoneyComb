package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fixture is a migrated store with a registry the layer rules can be checked
// against: two domains, one project per domain.
type fixture struct {
	ctx            context.Context
	store          *store.Store
	svc            *Service
	domainID       string
	otherDomainID  string
	projectID      string
	otherProjectID string
}

// newFixture opens a store in t.TempDir(), migrates it, registers the registry
// fixture and returns a service bound to it.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hivework.db"))
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close(): %v", err)
		}
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate(): %v", err)
	}

	f := &fixture{
		ctx:            ctx,
		store:          st,
		domainID:       "dom-core",
		otherDomainID:  "dom-other",
		projectID:      "proj-alpha",
		otherProjectID: "proj-beta",
	}
	for _, domain := range []store.Domain{
		{DomainID: f.domainID, Slug: "core", Name: "Core"},
		{DomainID: f.otherDomainID, Slug: "other", Name: "Other"},
	} {
		if _, err := st.EnsureDomain(ctx, domain); err != nil {
			t.Fatalf("EnsureDomain(%q): %v", domain.DomainID, err)
		}
	}
	for _, project := range []store.Project{
		{
			ProjectID: f.projectID,
			DomainID:  f.domainID,
			CommonDir: "/git/alpha.git",
			RootPath:  "/work/alpha",
			Name:      "Alpha",
		},
		{
			ProjectID: f.otherProjectID,
			DomainID:  f.otherDomainID,
			CommonDir: "/git/beta.git",
			RootPath:  "/work/beta",
			Name:      "Beta",
		},
	} {
		if _, err := st.RegisterProject(ctx, project); err != nil {
			t.Fatalf("RegisterProject(%q): %v", project.ProjectID, err)
		}
	}

	svc, err := New(ctx, st)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	f.svc = svc
	return f
}

// projectEntry builds a valid project-layer entry for the fixture project.
func (f *fixture) projectEntry(knowledgeID, title string) protocol.KnowledgeEntry {
	return protocol.KnowledgeEntry{
		KnowledgeID: knowledgeID,
		Layer:       protocol.KnowledgeLayerProject,
		ProjectID:   f.projectID,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeDecision,
		Title:       title,
		Description: "description of " + title,
		Body:        "body of " + title,
		CreatedBy:   "tester",
	}
}

// globalEntry builds a valid global-layer entry.
func globalEntry(knowledgeID, title string) protocol.KnowledgeEntry {
	return protocol.KnowledgeEntry{
		KnowledgeID: knowledgeID,
		Layer:       protocol.KnowledgeLayerGlobal,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeLesson,
		Title:       title,
		Description: "description of " + title,
		Body:        "body of " + title,
		CreatedBy:   "tester",
	}
}

// domainEntry builds a valid domain-layer entry for the fixture domain.
func (f *fixture) domainEntry(knowledgeID, title string) protocol.KnowledgeEntry {
	return protocol.KnowledgeEntry{
		KnowledgeID: knowledgeID,
		Layer:       protocol.KnowledgeLayerDomain,
		DomainID:    f.domainID,
		Kind:        protocol.KnowledgeKindSkill,
		Type:        protocol.KnowledgeReference,
		Title:       title,
		Description: "description of " + title,
		Body:        "body of " + title,
		CreatedBy:   "tester",
	}
}

// createEntry stores an entry and fails the test when the write fails.
func (f *fixture) createEntry(t *testing.T, entry protocol.KnowledgeEntry) protocol.KnowledgeEntry {
	t.Helper()
	stored, err := f.svc.Create(f.ctx, entry)
	if err != nil {
		t.Fatalf("Create(%q): %v", entry.KnowledgeID, err)
	}
	return stored
}

// events returns the committed events of one kind in sequence order.
func (f *fixture) events(t *testing.T, kind string) []store.EventRecord {
	t.Helper()
	all, err := f.store.ListEventsAfter(f.ctx, 0, 10_000)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	var matched []store.EventRecord
	for _, event := range all {
		if kind == "" || event.Kind == kind {
			matched = append(matched, event)
		}
	}
	return matched
}

// eventPayload decodes the JSON payload of one event.
func eventPayload(t *testing.T, event store.EventRecord) map[string]any {
	t.Helper()
	decoded := map[string]any{}
	if err := json.Unmarshal([]byte(event.Payload), &decoded); err != nil {
		t.Fatalf("decode payload of %s: %v", event.Kind, err)
	}
	return decoded
}

// errorIs reports whether err wraps target.
func errorIs(err, target error) bool { return errors.Is(err, target) }

// requireInvalidArgument fails the test unless err reports an invalid argument.
func requireInvalidArgument(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want invalid argument", what)
	}
	if !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("%s: got %v, want invalid argument", what, err)
	}
}

// requireNotFound fails the test unless err reports a missing row.
func requireNotFound(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want not found", what)
	}
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%s: got %v, want not found", what, err)
	}
}

// requireConflict fails the test unless err reports a conflict.
func requireConflict(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want conflict", what)
	}
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("%s: got %v, want conflict", what, err)
	}
}

// entryIDs extracts the knowledge ids of a result list in order.
func entryIDs(entries []protocol.KnowledgeEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.KnowledgeID)
	}
	return ids
}

// resultIDs extracts the knowledge ids of search results in order.
func resultIDs(results []Result) []string {
	ids := make([]string, 0, len(results))
	for _, result := range results {
		ids = append(ids, result.Entry.KnowledgeID)
	}
	return ids
}

// sameStrings reports whether two string lists hold the same values in order.
func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
