package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/knowledge"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// WriteKnowledge stores a new memory entry and its first version snapshot.
// The knowledge id is generated when the caller leaves it empty, and CreatedBy
// carries the acting identity.
func (e *engine) WriteKnowledge(ctx context.Context, entry protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Create(ctx, entry)
}

// GetKnowledge loads one memory entry by its knowledge id.
func (e *engine) GetKnowledge(ctx context.Context, knowledgeID string) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Get(ctx, knowledgeID)
}

// UpdateKnowledge replaces every editable field of an entry and appends a new
// version snapshot. UpdatedBy carries the acting identity.
func (e *engine) UpdateKnowledge(ctx context.Context, entry protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Update(ctx, entry)
}

// RetireKnowledge marks an entry as retired, which keeps it for history while
// removing it from searches.
func (e *engine) RetireKnowledge(ctx context.Context, knowledgeID, actor, reason string) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Retire(ctx, knowledgeID, actor, reason)
}

// SetKnowledgeStatus moves an entry along its lifecycle. Setting the status the
// entry already has is a no-op that writes nothing.
func (e *engine) SetKnowledgeStatus(ctx context.Context, knowledgeID string, status protocol.KnowledgeStatus, actor, reason string) (protocol.KnowledgeEntry, error) {
	return e.knowledge.SetStatus(ctx, knowledgeID, status, actor, reason)
}

// RevertKnowledge writes the content of an older version as a new current
// version, so the intermediate versions stay readable.
func (e *engine) RevertKnowledge(ctx context.Context, knowledgeID string, version int64, actor string) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Revert(ctx, knowledgeID, version, actor)
}

// PinKnowledge pins or unpins an entry. Pinned entries are always ranked ahead
// of unpinned ones.
func (e *engine) PinKnowledge(ctx context.Context, knowledgeID string, pinned bool, actor string) (protocol.KnowledgeEntry, error) {
	return e.knowledge.Pin(ctx, knowledgeID, pinned, actor)
}

// SearchKnowledge runs the hybrid three layer memory search: SQLite FTS5 BM25
// over the keyword channel, a cosine scan over the in-memory vector index for
// the embedding channel and Reciprocal Rank Fusion over both rankings.
func (e *engine) SearchKnowledge(ctx context.Context, in KnowledgeSearchInput) ([]KnowledgeHit, error) {
	results, err := e.knowledge.Search(ctx, knowledge.SearchQuery{
		Text:           in.Text,
		QueryVector:    in.QueryVector,
		MinVectorScore: in.MinVectorScore,
		Limit:          in.Limit,
		RRFK:           in.RRFK,
		Filter: knowledge.Filter{
			Scope: knowledge.Scope{
				Layer:     in.Layer,
				DomainID:  in.DomainID,
				ProjectID: in.ProjectID,
				Inherit:   in.Inherit,
			},
			Kinds:          in.Kinds,
			Types:          in.Types,
			Tags:           in.Tags,
			IncludeRetired: in.IncludeRetired,
		},
	})
	if err != nil {
		return nil, err
	}
	hits := make([]KnowledgeHit, 0, len(results))
	for _, result := range results {
		hits = append(hits, KnowledgeHit{
			Entry:       result.Entry,
			Score:       result.Score,
			FTSRank:     result.FTSRank,
			BM25:        result.BM25,
			VectorRank:  result.VectorRank,
			VectorScore: result.VectorScore,
		})
	}
	return hits, nil
}

// KnowledgeHistory returns every recorded version of an entry, oldest first.
func (e *engine) KnowledgeHistory(ctx context.Context, knowledgeID string) ([]KnowledgeRevision, error) {
	revisions, err := e.knowledge.History(ctx, knowledgeID)
	if err != nil {
		return nil, err
	}
	history := make([]KnowledgeRevision, 0, len(revisions))
	for _, revision := range revisions {
		history = append(history, KnowledgeRevision{
			EntryID:     revision.EntryID,
			Version:     revision.Version,
			Title:       revision.Title,
			Description: revision.Description,
			Body:        revision.Body,
			ScopePaths:  nonNilStrings(revision.ScopePaths),
			Tags:        nonNilStrings(revision.Tags),
			UpdatedBy:   revision.UpdatedBy,
			CreatedAt:   revision.CreatedAt,
		})
	}
	return history, nil
}

// PutVector stores the embedding of one entry and updates the in-memory index.
func (e *engine) PutVector(ctx context.Context, knowledgeID, model string, vec []float32) error {
	return e.knowledge.PutVector(ctx, knowledgeID, model, vec)
}

// RecordSignal stores one signal for later triage.
func (e *engine) RecordSignal(ctx context.Context, signal protocol.Signal) (protocol.Signal, error) {
	return e.knowledge.RecordSignal(ctx, signal)
}

// ListSignals returns the signals matching the filter, most recently updated
// first.
func (e *engine) ListSignals(ctx context.Context, in SignalListInput) ([]protocol.Signal, error) {
	return e.knowledge.ListSignals(ctx, knowledge.SignalQuery{
		Scope:      in.Scope,
		DomainID:   in.DomainID,
		ProjectID:  in.ProjectID,
		Inherit:    in.Inherit,
		Statuses:   in.Statuses,
		Kinds:      in.Kinds,
		Severities: in.Severities,
		WorkID:     in.WorkID,
		Limit:      in.Limit,
	})
}

// UpdateSignalStatus moves a signal along the triage lifecycle.
func (e *engine) UpdateSignalStatus(ctx context.Context, signalID string, status protocol.SignalStatus, actor string) (protocol.Signal, error) {
	return e.knowledge.UpdateSignalStatus(ctx, signalID, status, actor)
}

// ParseKnowledgeLayer converts raw into a knowledge layer, rejecting unknown
// values. Callers that only hold strings, such as a CLI flag parser, use it
// before building a search input.
func ParseKnowledgeLayer(raw string) (protocol.KnowledgeLayer, error) {
	layer := protocol.KnowledgeLayer(strings.TrimSpace(raw))
	if layer == "" {
		return "", nil
	}
	if err := layer.Validate(); err != nil {
		return "", fmt.Errorf("engine: layer: %w", err)
	}
	return layer, nil
}
