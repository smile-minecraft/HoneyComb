package engine

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// writeEntry stores one domain scoped memory entry.
func (h *harness) writeEntry(t *testing.T, title, body string) protocol.KnowledgeEntry {
	t.Helper()
	entry, err := h.engine.WriteKnowledge(h.ctx, protocol.KnowledgeEntry{
		Layer:       protocol.KnowledgeLayerDomain,
		DomainID:    h.domain.ID,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeDecision,
		Title:       title,
		Description: "why " + title,
		Body:        body,
		ScopePaths:  []string{"hivework/**"},
		Tags:        []string{"sqlite"},
		CreatedBy:   "lead",
		UpdatedBy:   "lead",
	})
	if err != nil {
		t.Fatalf("WriteKnowledge(%q) = %v", title, err)
	}
	return entry
}

func TestWriteReadUpdateRevertKnowledge(t *testing.T) {
	h := newHarness(t)
	created := h.writeEntry(t, "Keep migrations append only", "Every schema change appends a statement.")
	if created.KnowledgeID == "" {
		t.Fatal("WriteKnowledge returned an empty knowledge id")
	}
	if created.CurrentVersion != 1 {
		t.Fatalf("CurrentVersion = %d, want 1", created.CurrentVersion)
	}
	if created.Status != protocol.KnowledgeStatusActive {
		t.Fatalf("Status = %q, want active", created.Status)
	}

	loaded, err := h.engine.GetKnowledge(h.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("GetKnowledge() = %v", err)
	}
	if loaded.Title != created.Title || loaded.Body != created.Body {
		t.Fatalf("GetKnowledge() = %+v, want the stored entry", loaded)
	}

	updated := loaded
	updated.Title = "Keep migrations strictly append only"
	updated.Body = "Never rewrite a committed migration."
	updated.UpdatedBy = "worker-1"
	afterUpdate, err := h.engine.UpdateKnowledge(h.ctx, updated)
	if err != nil {
		t.Fatalf("UpdateKnowledge() = %v", err)
	}
	if afterUpdate.CurrentVersion != 2 {
		t.Fatalf("UpdateKnowledge().CurrentVersion = %d, want 2", afterUpdate.CurrentVersion)
	}

	history, err := h.engine.KnowledgeHistory(h.ctx, created.KnowledgeID)
	if err != nil {
		t.Fatalf("KnowledgeHistory() = %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("KnowledgeHistory() returned %d versions, want 2", len(history))
	}
	if history[0].Body != created.Body || history[1].Body != updated.Body {
		t.Fatalf("KnowledgeHistory() bodies = %q, %q", history[0].Body, history[1].Body)
	}

	reverted, err := h.engine.RevertKnowledge(h.ctx, created.KnowledgeID, 1, "lead")
	if err != nil {
		t.Fatalf("RevertKnowledge() = %v", err)
	}
	if reverted.CurrentVersion != 3 {
		t.Fatalf("RevertKnowledge().CurrentVersion = %d, want 3", reverted.CurrentVersion)
	}
	if reverted.Body != created.Body {
		t.Fatalf("RevertKnowledge().Body = %q, want %q", reverted.Body, created.Body)
	}
}

func TestPinAndRetireKnowledge(t *testing.T) {
	h := newHarness(t)
	entry := h.writeEntry(t, "Pin the cache contract", "The cache key covers the prompt prefix.")

	pinned, err := h.engine.PinKnowledge(h.ctx, entry.KnowledgeID, true, "lead")
	if err != nil {
		t.Fatalf("PinKnowledge() = %v", err)
	}
	if !pinned.Pinned {
		t.Fatal("PinKnowledge(true) left the entry unpinned")
	}

	retired, err := h.engine.RetireKnowledge(h.ctx, entry.KnowledgeID, "lead", "superseded")
	if err != nil {
		t.Fatalf("RetireKnowledge() = %v", err)
	}
	if retired.Status != protocol.KnowledgeStatusRetired {
		t.Fatalf("RetireKnowledge().Status = %q, want retired", retired.Status)
	}

	hits, err := h.engine.SearchKnowledge(h.ctx, KnowledgeSearchInput{
		Text:     "cache contract",
		DomainID: h.domain.ID,
		Inherit:  true,
		Layer:    protocol.KnowledgeLayerDomain,
	})
	if err != nil {
		t.Fatalf("SearchKnowledge() = %v", err)
	}
	for _, hit := range hits {
		if hit.Entry.KnowledgeID == entry.KnowledgeID {
			t.Fatalf("SearchKnowledge() returned the retired entry %s", entry.KnowledgeID)
		}
	}
}

func TestSearchKnowledgeRanksByBM25AndHonoursLayerInheritance(t *testing.T) {
	h := newHarness(t)
	domainEntry := h.writeEntry(t, "SQLite writer serialises transactions", "Only one writer at a time keeps SQLite safe.")
	projectEntry, err := h.engine.WriteKnowledge(h.ctx, protocol.KnowledgeEntry{
		Layer:       protocol.KnowledgeLayerProject,
		DomainID:    h.domain.ID,
		ProjectID:   h.project.ID,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeLesson,
		Title:       "Project uses SQLite for the work queue",
		Description: "project level note",
		Body:        "The queue lives in SQLite.",
		CreatedBy:   "lead",
		UpdatedBy:   "lead",
	})
	if err != nil {
		t.Fatalf("WriteKnowledge(project) = %v", err)
	}

	hits, err := h.engine.SearchKnowledge(h.ctx, KnowledgeSearchInput{
		Text:      "sqlite",
		DomainID:  h.domain.ID,
		ProjectID: h.project.ID,
		Inherit:   true,
	})
	if err != nil {
		t.Fatalf("SearchKnowledge() = %v", err)
	}
	seen := map[string]bool{}
	for _, hit := range hits {
		seen[hit.Entry.KnowledgeID] = true
		if hit.FTSRank == 0 {
			t.Fatalf("hit %s carries no keyword rank", hit.Entry.KnowledgeID)
		}
		if hit.Score <= 0 {
			t.Fatalf("hit %s carries score %v", hit.Entry.KnowledgeID, hit.Score)
		}
	}
	if !seen[domainEntry.KnowledgeID] {
		t.Fatal("SearchKnowledge() missed the inherited domain entry")
	}
	if !seen[projectEntry.KnowledgeID] {
		t.Fatal("SearchKnowledge() missed the project entry")
	}

	scoped, err := h.engine.SearchKnowledge(h.ctx, KnowledgeSearchInput{
		Text:      "sqlite",
		ProjectID: h.project.ID,
		Layer:     protocol.KnowledgeLayerProject,
	})
	if err != nil {
		t.Fatalf("SearchKnowledge(project layer) = %v", err)
	}
	for _, hit := range scoped {
		if hit.Entry.Layer != protocol.KnowledgeLayerProject {
			t.Fatalf("SearchKnowledge(project layer) returned %q", hit.Entry.Layer)
		}
	}
}

func TestSearchKnowledgeFusesVectorRanking(t *testing.T) {
	h := newHarness(t)
	entry := h.writeEntry(t, "Writer lease", "A lease bounds how long a worker owns a work item.")
	if err := h.engine.PutVector(h.ctx, entry.KnowledgeID, "test-embedding", []float32{1, 0, 0}); err != nil {
		t.Fatalf("PutVector() = %v", err)
	}

	hits, err := h.engine.SearchKnowledge(h.ctx, KnowledgeSearchInput{
		QueryVector: []float32{0.95, 0.05, 0},
		Layer:       protocol.KnowledgeLayerDomain,
		DomainID:    h.domain.ID,
	})
	if err != nil {
		t.Fatalf("SearchKnowledge(vector) = %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("SearchKnowledge(vector) returned no hits")
	}
	if hits[0].Entry.KnowledgeID != entry.KnowledgeID {
		t.Fatalf("SearchKnowledge(vector) top hit = %s, want %s", hits[0].Entry.KnowledgeID, entry.KnowledgeID)
	}
	if hits[0].VectorRank != 1 || hits[0].VectorScore <= 0 {
		t.Fatalf("SearchKnowledge(vector) hit = %+v, want rank 1 with a positive score", hits[0])
	}
}

func TestRecordListAndTriageSignals(t *testing.T) {
	h := newHarness(t)
	recorded, err := h.engine.RecordSignal(h.ctx, protocol.Signal{
		Scope:    protocol.SignalScopeDomain,
		DomainID: h.domain.ID,
		Kind:     protocol.SignalKindFailure,
		Content:  "The migration helper rewrites the version table.",
		Severity: protocol.SignalSeverityWarning,
		Actor:    "worker-1",
	})
	if err != nil {
		t.Fatalf("RecordSignal() = %v", err)
	}
	if recorded.ID == "" {
		t.Fatal("RecordSignal returned an empty id")
	}
	if recorded.Status != protocol.SignalStatusOpen {
		t.Fatalf("RecordSignal().Status = %q, want open", recorded.Status)
	}

	open, err := h.engine.ListSignals(h.ctx, SignalListInput{
		Scope:    protocol.SignalScopeDomain,
		DomainID: h.domain.ID,
		Statuses: []protocol.SignalStatus{protocol.SignalStatusOpen},
	})
	if err != nil {
		t.Fatalf("ListSignals() = %v", err)
	}
	if len(open) != 1 || open[0].ID != recorded.ID {
		t.Fatalf("ListSignals() = %+v, want the recorded signal", open)
	}

	triaged, err := h.engine.UpdateSignalStatus(h.ctx, recorded.ID, protocol.SignalStatusTriaged, "lead")
	if err != nil {
		t.Fatalf("UpdateSignalStatus() = %v", err)
	}
	if triaged.Status != protocol.SignalStatusTriaged {
		t.Fatalf("UpdateSignalStatus().Status = %q, want triaged", triaged.Status)
	}

	stillOpen, err := h.engine.ListSignals(h.ctx, SignalListInput{
		Scope:    protocol.SignalScopeDomain,
		DomainID: h.domain.ID,
		Statuses: []protocol.SignalStatus{protocol.SignalStatusOpen},
	})
	if err != nil {
		t.Fatalf("ListSignals(open) = %v", err)
	}
	if len(stillOpen) != 0 {
		t.Fatalf("ListSignals(open) = %+v, want no open signals", stillOpen)
	}
}

func TestParseKnowledgeLayer(t *testing.T) {
	layer, err := ParseKnowledgeLayer(" domain ")
	if err != nil {
		t.Fatalf("ParseKnowledgeLayer(domain) = %v", err)
	}
	if layer != protocol.KnowledgeLayerDomain {
		t.Fatalf("ParseKnowledgeLayer(domain) = %q", layer)
	}
	empty, err := ParseKnowledgeLayer("")
	if err != nil || empty != "" {
		t.Fatalf("ParseKnowledgeLayer(empty) = %q, %v", empty, err)
	}
	if _, err := ParseKnowledgeLayer("galaxy"); err == nil {
		t.Fatal("ParseKnowledgeLayer(galaxy) must fail")
	}
}
