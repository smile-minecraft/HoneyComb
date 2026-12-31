package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// decodeArgs unmarshals tool arguments into target. An empty argument object is
// accepted for every tool whose arguments are all optional.
func decodeArgs(args json.RawMessage, target any) error {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if err := json.Unmarshal(args, target); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// handleStatus answers the status tool.
func (s *Server) handleStatus(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.SummaryInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.Summary(ctx, in)
}

// handleProjectRegister answers the project_register tool. A domain named by
// slug is ensured first, so a fresh database needs no second entry point before
// work_create can succeed.
func (s *Server) handleProjectRegister(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		ProjectID   string `json:"projectId"`
		Name        string `json:"name"`
		DomainID    string `json:"domainId"`
		DomainSlug  string `json:"domainSlug"`
		DomainName  string `json:"domainName"`
		RootPath    string `json:"rootPath"`
		CommonDir   string `json:"commonDir"`
		LeadProfile string `json:"leadProfile"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	domainID := strings.TrimSpace(in.DomainID)
	if domainID == "" {
		slug := strings.TrimSpace(in.DomainSlug)
		if slug == "" {
			return nil, errors.New("domainId or domainSlug is required")
		}
		domain, err := s.engine.EnsureDomain(ctx, engine.EnsureDomainInput{
			Slug: slug,
			Name: strings.TrimSpace(in.DomainName),
		})
		if err != nil {
			return nil, err
		}
		domainID = domain.ID
	}
	rootPath := strings.TrimSpace(in.RootPath)
	commonDir := strings.TrimSpace(in.CommonDir)
	if commonDir == "" && rootPath != "" {
		// A plain checkout keeps its git directory inside the root, so the
		// common directory is derived when the caller only knows the root.
		commonDir = filepath.Join(rootPath, ".git")
	}
	return s.engine.RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID:   strings.TrimSpace(in.ProjectID),
		DomainID:    domainID,
		CommonDir:   commonDir,
		RootPath:    rootPath,
		Name:        strings.TrimSpace(in.Name),
		LeadProfile: strings.TrimSpace(in.LeadProfile),
	})
}

// handleWorkCreate answers the work_create tool.
func (s *Server) handleWorkCreate(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.CreateWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.CreateWork(ctx, in)
}

// handleWorkGet answers the work_get tool.
func (s *Server) handleWorkGet(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		WorkID string `json:"workId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.WorkID) == "" {
		return nil, errors.New("workId is required")
	}
	return s.engine.GetWork(ctx, in.WorkID)
}

// handleWorkList answers the work_list tool.
func (s *Server) handleWorkList(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.ListWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	items, err := s.engine.ListWork(ctx, in)
	if err != nil {
		return nil, err
	}
	return listResult("work", items), nil
}

// handleWorkReady answers the work_ready tool.
func (s *Server) handleWorkReady(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.ReadyWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.ReadyWork(ctx, in)
}

// handleWorkUpdate answers the work_update tool.
func (s *Server) handleWorkUpdate(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.UpdateWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.UpdateWork(ctx, in)
}

// handleWorkReview answers the work_review tool.
func (s *Server) handleWorkReview(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.ReviewWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.ReviewWork(ctx, in)
}

// handleWorkComplete answers the work_complete tool.
func (s *Server) handleWorkComplete(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.CompleteWorkInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	return s.engine.CompleteWork(ctx, in)
}

// handleVerifyRun answers the verify_run tool. The schema takes the timeout in
// seconds while the engine takes a duration.
func (s *Server) handleVerifyRun(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		WorkID          string   `json:"workId"`
		ExpectedVersion int      `json:"expectedVersion"`
		Actor           string   `json:"actor"`
		Kind            string   `json:"kind"`
		Summary         string   `json:"summary"`
		Contracts       []string `json:"contracts"`
		TimeoutSeconds  int      `json:"timeoutSeconds"`
		WorktreePath    string   `json:"worktreePath"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.WorkID) == "" {
		return nil, errors.New("workId is required")
	}
	var timeout time.Duration
	if in.TimeoutSeconds > 0 {
		timeout = time.Duration(in.TimeoutSeconds) * time.Second
	}
	return s.engine.VerifyRun(ctx, engine.VerifyRunInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
		Kind:            in.Kind,
		Summary:         in.Summary,
		Contracts:       in.Contracts,
		Timeout:         timeout,
		WorktreePath:    in.WorktreePath,
	})
}

// handleSignalNote answers the signal_note tool.
func (s *Server) handleSignalNote(ctx context.Context, args json.RawMessage) (any, error) {
	var signal protocol.Signal
	if err := decodeArgs(args, &signal); err != nil {
		return nil, err
	}
	return s.engine.RecordSignal(ctx, signal)
}

// handleSignalList answers the signal_list tool.
func (s *Server) handleSignalList(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.SignalListInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	signals, err := s.engine.ListSignals(ctx, in)
	if err != nil {
		return nil, err
	}
	return listResult("signals", signals), nil
}

// handleSignalMark answers the signal_mark tool.
func (s *Server) handleSignalMark(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		SignalID string `json:"signalId"`
		Status   string `json:"status"`
		Actor    string `json:"actor"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.SignalID) == "" {
		return nil, errors.New("signalId is required")
	}
	status := protocol.SignalStatus(strings.TrimSpace(in.Status))
	if err := status.Validate(); err != nil {
		return nil, fmt.Errorf("status: %w", err)
	}
	return s.engine.UpdateSignalStatus(ctx, in.SignalID, status, in.Actor)
}

// handleKnowledgeSearch answers the knowledge_search tool.
func (s *Server) handleKnowledgeSearch(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.KnowledgeSearchInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	hits, err := s.engine.SearchKnowledge(ctx, in)
	if err != nil {
		return nil, err
	}
	return listResult("hits", hits), nil
}

// handleKnowledgeRead answers the knowledge_read tool.
func (s *Server) handleKnowledgeRead(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		KnowledgeID string `json:"knowledgeId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.KnowledgeID) == "" {
		return nil, errors.New("knowledgeId is required")
	}
	return s.engine.GetKnowledge(ctx, in.KnowledgeID)
}

// handleKnowledgeWrite answers the knowledge_write tool.
func (s *Server) handleKnowledgeWrite(ctx context.Context, args json.RawMessage) (any, error) {
	var entry protocol.KnowledgeEntry
	if err := decodeArgs(args, &entry); err != nil {
		return nil, err
	}
	return s.engine.WriteKnowledge(ctx, entry)
}

// handleKnowledgeRetire answers the knowledge_retire tool.
func (s *Server) handleKnowledgeRetire(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		KnowledgeID string `json:"knowledgeId"`
		Actor       string `json:"actor"`
		Reason      string `json:"reason"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.KnowledgeID) == "" {
		return nil, errors.New("knowledgeId is required")
	}
	return s.engine.RetireKnowledge(ctx, in.KnowledgeID, in.Actor, in.Reason)
}

// promoteResult reports what knowledge_promote changed.
type promoteResult struct {
	// Entry is the entry that carries the memory after the call.
	Entry protocol.KnowledgeEntry `json:"entry"`
	// Changed reports whether anything was written.
	Changed bool `json:"changed"`
	// PromotedFrom names the entry a wider layer copy was made from.
	PromotedFrom string `json:"promotedFrom,omitempty"`
	// Retired is the original entry once it was retired in favour of the copy.
	Retired *protocol.KnowledgeEntry `json:"retired,omitempty"`
}

// handleKnowledgePromote answers the knowledge_promote tool: activating a
// retired entry, or copying an entry into a wider layer and retiring the
// original.
func (s *Server) handleKnowledgePromote(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		KnowledgeID string `json:"knowledgeId"`
		Actor       string `json:"actor"`
		ToLayer     string `json:"toLayer"`
		DomainID    string `json:"domainId"`
		Title       string `json:"title"`
		Reason      string `json:"reason"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	knowledgeID := strings.TrimSpace(in.KnowledgeID)
	if knowledgeID == "" {
		return nil, errors.New("knowledgeId is required")
	}
	entry, err := s.engine.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return nil, err
	}
	toLayer := protocol.KnowledgeLayer(strings.TrimSpace(in.ToLayer))
	if toLayer == "" {
		if entry.Status == protocol.KnowledgeStatusActive {
			return promoteResult{Entry: entry, Changed: false}, nil
		}
		activated, err := s.engine.SetKnowledgeStatus(ctx, knowledgeID, protocol.KnowledgeStatusActive, in.Actor, in.Reason)
		if err != nil {
			return nil, err
		}
		return promoteResult{Entry: activated, Changed: true}, nil
	}
	if err := toLayer.Validate(); err != nil {
		return nil, fmt.Errorf("toLayer: %w", err)
	}
	if toLayer == entry.Layer {
		return nil, fmt.Errorf("knowledge %q already lives in layer %q", knowledgeID, entry.Layer)
	}
	if toLayer == protocol.KnowledgeLayerProject {
		return nil, errors.New("toLayer must widen a memory entry: use domain or global")
	}

	copyEntry := protocol.KnowledgeEntry{
		Layer:       toLayer,
		Kind:        entry.Kind,
		Type:        entry.Type,
		Title:       entry.Title,
		Description: entry.Description,
		Body:        entry.Body,
		ScopePaths:  entry.ScopePaths,
		Tags:        entry.Tags,
		Pinned:      entry.Pinned,
		CreatedBy:   in.Actor,
	}
	if title := strings.TrimSpace(in.Title); title != "" {
		copyEntry.Title = title
	}
	if toLayer == protocol.KnowledgeLayerDomain {
		domainID := strings.TrimSpace(in.DomainID)
		if domainID == "" {
			domainID = entry.DomainID
		}
		if domainID == "" {
			return nil, errors.New("domainId is required to promote an entry into the domain layer")
		}
		copyEntry.DomainID = domainID
	}

	created, err := s.engine.WriteKnowledge(ctx, copyEntry)
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "promoted to " + created.KnowledgeID
	} else {
		reason += " (promoted to " + created.KnowledgeID + ")"
	}
	retired, err := s.engine.RetireKnowledge(ctx, knowledgeID, in.Actor, reason)
	if err != nil {
		return nil, err
	}
	return promoteResult{
		Entry:        created,
		Changed:      true,
		PromotedFrom: knowledgeID,
		Retired:      &retired,
	}, nil
}

// handleKnowledgeHistory answers the knowledge_history tool.
func (s *Server) handleKnowledgeHistory(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		KnowledgeID string `json:"knowledgeId"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.KnowledgeID) == "" {
		return nil, errors.New("knowledgeId is required")
	}
	versions, err := s.engine.KnowledgeHistory(ctx, in.KnowledgeID)
	if err != nil {
		return nil, err
	}
	return listResult("versions", versions), nil
}

// handleKnowledgeRevert answers the knowledge_revert tool.
func (s *Server) handleKnowledgeRevert(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		KnowledgeID string `json:"knowledgeId"`
		Version     int64  `json:"version"`
		Actor       string `json:"actor"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.KnowledgeID) == "" {
		return nil, errors.New("knowledgeId is required")
	}
	if in.Version <= 0 {
		return nil, errors.New("version must be at least 1")
	}
	return s.engine.RevertKnowledge(ctx, in.KnowledgeID, in.Version, in.Actor)
}

// handleTranscriptSearch answers the transcript_search tool.
func (s *Server) handleTranscriptSearch(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.TranscriptSearchInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	hits, err := s.engine.SearchTranscripts(ctx, in)
	if err != nil {
		return nil, err
	}
	return listResult("hits", hits), nil
}

// handleTranscriptRead answers the transcript_read tool.
func (s *Server) handleTranscriptRead(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.TranscriptListInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	records, err := s.engine.ListTranscripts(ctx, in)
	if err != nil {
		return nil, err
	}
	return listResult("transcripts", records), nil
}

// handleTelemetryIngest answers the telemetry_ingest tool. Inline records are
// ingested one line at a time so a malformed line is reported next to the lines
// that were accepted.
func (s *Server) handleTelemetryIngest(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		JSONL string `json:"jsonl"`
		Path  string `json:"path"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(in.Path)
	jsonl := strings.TrimSpace(in.JSONL)
	if path == "" && jsonl == "" {
		return nil, errors.New("either jsonl or path is required")
	}
	if path != "" {
		report, err := s.engine.IngestJSONLFile(ctx, path)
		if err != nil {
			return report, err
		}
		return report, nil
	}

	report := engine.BatchReport{Files: 1}
	for index, line := range strings.Split(jsonl, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		report.Lines++
		var record protocol.RunTelemetry
		if err := json.Unmarshal([]byte(trimmed), &record); err != nil {
			report.Failed++
			report.Errors = append(report.Errors, engine.LineError{
				Line: index + 1,
				Err:  err.Error(),
			})
			continue
		}
		summary, err := s.engine.IngestTelemetry(ctx, record)
		if err != nil {
			report.Failed++
			report.Errors = append(report.Errors, engine.LineError{
				Line: index + 1,
				Err:  err.Error(),
			})
			continue
		}
		switch {
		case summary.Created:
			report.Created++
		case summary.Updated:
			report.Updated++
		default:
			report.Unchanged++
		}
	}
	return report, nil
}

// handleScorecard answers the scorecard tool: the five dimension scorecard for
// the requested role plus the routing recommendation it implies.
func (s *Server) handleScorecard(ctx context.Context, args json.RawMessage) (any, error) {
	var in engine.ScorecardInput
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	card, err := s.engine.Scorecard(ctx, in)
	if err != nil {
		return nil, err
	}
	candidates, err := s.engine.RecommendModel(ctx, engine.RecommendInput{
		Role:   in.Role,
		Tags:   in.Tags,
		Filter: in.Filter,
		Meta:   in.Meta,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scorecard":      card,
		"recommendation": candidates,
	}, nil
}

// listResult wraps a slice with its count, so a client reads the size without
// counting the array.
func listResult(key string, items any) map[string]any {
	count := 0
	switch typed := items.(type) {
	case []engine.Work:
		count = len(typed)
	case []engine.KnowledgeHit:
		count = len(typed)
	case []engine.TranscriptHit:
		count = len(typed)
	case []engine.TranscriptRecord:
		count = len(typed)
	case []engine.KnowledgeRevision:
		count = len(typed)
	case []protocol.Signal:
		count = len(typed)
	}
	return map[string]any{key: items, "count": count}
}
