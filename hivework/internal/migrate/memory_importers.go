package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/knowledge"
)

// importKnowledge imports the legacy memory entries, their version snapshots
// and their stored embeddings.
func (s *session) importKnowledge(ctx context.Context) error {
	table, ok := s.src.table(knowledgeTableName, "knowledge")
	if !ok {
		return nil
	}
	s.knowledgeTable = table
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, knowledgeTableName)

	if err := s.importKnowledgeEntries(ctx, report, rows); err != nil {
		return err
	}
	if err := s.importKnowledgeRevisions(ctx); err != nil {
		return err
	}
	if err := s.importKnowledgeVectors(ctx); err != nil {
		return err
	}
	return s.ensureRevisionCoverage(ctx)
}

// importKnowledgeEntries imports every legacy memory entry.
func (s *session) importKnowledgeEntries(ctx context.Context, report *TableReport, rows []row) error {
	table := s.knowledgeTable
	for index, record := range rows {
		report.Scanned++
		knowledgeID := strings.TrimSpace(record.text("knowledge_id", "knowledgeId", "id"))
		if knowledgeID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no knowledge id", table, index+1)
			continue
		}
		if target, mapped, err := s.lookupMapping(ctx, table, knowledgeID); err != nil {
			return err
		} else if mapped {
			if err := s.rememberExistingEntryRowID(ctx, record, target.targetID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}
		present, err := s.exists(ctx, knowledgeTableName, "knowledge_id", knowledgeID)
		if err != nil {
			return err
		}
		if present {
			if err := s.recordMapping(ctx, table, knowledgeID, knowledgeTableName, knowledgeID); err != nil {
				return err
			}
			if err := s.rememberExistingEntryRowID(ctx, record, knowledgeID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}

		title := strings.TrimSpace(record.text("title", "name"))
		if title == "" {
			report.Failed++
			s.builder.warn("%s: entry %q skipped because it has no title", table, knowledgeID)
			continue
		}
		domainID := s.mappedID(ctx, s.domainTable, record.text("domain_id", "domain", "domainId"))
		projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "project", "projectId"))
		if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
			return err
		} else if !selected {
			// The entry belongs to a project this run left out, so it is skipped
			// instead of being imported at the global layer.
			s.rememberSkippedKnowledge(knowledgeID, record.text("id"))
			report.Skipped++
			continue
		}

		layer, layerNote := normalizeLayer(record.text("layer", "scope"), domainID, projectID)
		if layerNote != "" {
			s.builder.warn("%s: entry %q: %s; layer inferred from its scope", table, knowledgeID, layerNote)
			layer, _ = normalizeLayer("", domainID, projectID)
		}
		domainID, projectID, layer = s.coherentScope(ctx, table, knowledgeID, layer, domainID, projectID)

		kind, kindNote := normalizeKnowledgeKind(record.text("kind", "knowledge_kind"))
		if kindNote != "" {
			s.builder.warn("%s: entry %q: %s", table, knowledgeID, kindNote)
		}
		knowledgeType, typeNote := normalizeKnowledgeType(record.text("type", "knowledge_type"))
		if typeNote != "" {
			s.builder.warn("%s: entry %q: %s", table, knowledgeID, typeNote)
		}
		status, statusNote := normalizeKnowledgeStatus(record.text("status", "state"))
		if statusNote != "" {
			s.builder.warn("%s: entry %q: %s", table, knowledgeID, statusNote)
		}

		version := record.integerOr(1, "current_version", "version")
		if version < 1 {
			version = 1
		}
		createdAt := s.sourceTime(record.text("created_at", "createdAt"))
		updatedAt := s.sourceTime(record.text("updated_at", "updatedAt", "created_at"))

		result, err := s.exec(ctx, `
			INSERT INTO knowledge_entries (knowledge_id, layer, domain_id, project_id, kind, type,
				title, description, body, scope_paths, tags, pinned, status, current_version,
				created_at, updated_at, created_by, updated_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			knowledgeID, layer, nullable(domainID), nullable(projectID), kind, knowledgeType,
			title, record.text("description", "summary"), record.text("body", "content"),
			record.jsonList("scope_paths", "scopePaths"),
			record.jsonList("tags"),
			boolToInt(record.boolean("pinned")),
			status, version,
			createdAt, updatedAt,
			record.text("created_by", "createdBy", "actor"),
			record.text("updated_by", "updatedBy", "actor"),
		)
		if err != nil {
			return fmt.Errorf("migrate: insert knowledge entry %q: %w", knowledgeID, err)
		}

		rowID := int64(0)
		if result != nil {
			if last, err := result.LastInsertId(); err == nil {
				rowID = last
			}
		}
		sourceRowID := strings.TrimSpace(record.text("id"))
		if sourceRowID != "" && (rowID != 0 || s.dryRun) {
			s.sourceEntryIDs[sourceRowID] = rowID
		}
		// A dry run allocates no row id, so the entry is remembered with id 0
		// and the revision import counts its versions without writing them.
		s.newEntryIDs[knowledgeID] = rowID
		s.importedEntries = append(s.importedEntries, importedEntry{
			knowledgeID:    knowledgeID,
			sourceRowID:    sourceRowID,
			rowID:          rowID,
			currentVersion: version,
			title:          title,
			description:    record.text("description", "summary"),
			body:           record.text("body", "content"),
			scopePaths:     record.jsonList("scope_paths", "scopePaths"),
			tags:           record.jsonList("tags"),
			updatedBy:      record.text("updated_by", "updatedBy", "actor"),
			updatedAt:      updatedAt,
		})

		if err := s.recordMapping(ctx, table, knowledgeID, knowledgeTableName, knowledgeID); err != nil {
			return err
		}
		if err := s.appendEvent(ctx, storeEvent("knowledge.imported", domainID, projectID, map[string]any{
			"knowledgeId": knowledgeID,
			"layer":       layer,
			"status":      status,
		})); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// rememberExistingEntryRowID records the destination row id for an entry
// skipped during replay so numeric entry_id references in knowledge_revisions
// and knowledge_vectors still resolve to the existing target row.
func (s *session) rememberExistingEntryRowID(ctx context.Context, record row, targetKnowledgeID string) error {
	sourceRowID := strings.TrimSpace(record.text("id"))
	if sourceRowID == "" {
		return nil
	}
	var rowID int64
	err := s.queryRow(ctx, `SELECT id FROM knowledge_entries WHERE knowledge_id = ?`, targetKnowledgeID).Scan(&rowID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("migrate: lookup knowledge entry %q: %w", targetKnowledgeID, err)
	}
	s.sourceEntryIDs[sourceRowID] = rowID
	s.newEntryIDs[targetKnowledgeID] = rowID
	return nil
}

// coherentScope forces a scope onto one of the three layers and drops scope
// identifiers that the destination does not know, so a migrated entry is always
// reachable by a layer search.
func (s *session) coherentScope(ctx context.Context, table, knowledgeID, layer, domainID, projectID string) (string, string, string) {
	switch layer {
	case "project":
		if projectID == "" {
			s.builder.warn("%s: entry %q has no project; imported at the global layer", table, knowledgeID)
			return "", "", "global"
		}
		owner, err := s.domainOfProject(ctx, projectID)
		if err != nil || owner == "" {
			s.builder.warn("%s: entry %q references unknown project %q; imported at the global layer",
				table, knowledgeID, projectID)
			return "", "", "global"
		}
		return owner, projectID, "project"
	case "domain":
		if domainID == "" {
			s.builder.warn("%s: entry %q has no domain; imported at the global layer", table, knowledgeID)
			return "", "", "global"
		}
		known, err := s.exists(ctx, domainsTableName, "domain_id", domainID)
		if err != nil || !known {
			s.builder.warn("%s: entry %q references unknown domain %q; imported at the global layer",
				table, knowledgeID, domainID)
			return "", "", "global"
		}
		return domainID, "", "domain"
	default:
		return "", "", "global"
	}
}

// domainOfProject reads the domain a project belongs to. A project this run
// created or aligned answers from what the run already resolved, so a dry run
// finds the project it did not write.
func (s *session) domainOfProject(ctx context.Context, projectID string) (string, error) {
	if known, ok := s.projects[projectID]; ok && known.domainID != "" {
		return known.domainID, nil
	}
	var domainID string
	err := s.queryRow(ctx, `SELECT domain_id FROM projects WHERE project_id = ?`, projectID).Scan(&domainID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("migrate: read project domain: %w", err)
	}
	return domainID, nil
}

// importKnowledgeRevisions imports the legacy version snapshots when the legacy
// database kept them.
func (s *session) importKnowledgeRevisions(ctx context.Context) error {
	table, ok := s.src.table(revisionsTableName, "knowledge_versions")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, revisionsTableName)

	for index, record := range rows {
		report.Scanned++
		if s.knowledgeSkipped(record.text("knowledge_id", "knowledgeId"), record.text("entry_id", "entryId")) {
			// The entry this version belongs to was left out by a project filter,
			// so the version goes with it.
			report.Skipped++
			continue
		}
		entryRowID, version, ok := s.resolveRevisionTarget(ctx, table, index+1, record)
		if !ok {
			report.Failed++
			continue
		}
		if entryRowID == 0 {
			// A dry run cannot allocate row ids, so the snapshot is counted but
			// not written; record coverage so ensureRevisionCoverage does not
			// double-count a synthetic baseline snapshot.
			if s.plannedRevisions == nil {
				s.plannedRevisions = map[string]bool{}
			}
			if sourceEntryRowID := strings.TrimSpace(record.text("entry_id", "entryId")); sourceEntryRowID != "" {
				s.plannedRevisions["row:"+sourceEntryRowID] = true
			}
			if knowledgeID := strings.TrimSpace(record.text("knowledge_id", "knowledgeId")); knowledgeID != "" {
				s.plannedRevisions["kn:"+knowledgeID] = true
			}
			report.Migrated++
			continue
		}
		present, err := s.rowExists(ctx, revisionsTableName,
			`entry_id = ? AND version = ?`, entryRowID, version)
		if err != nil {
			return err
		}
		if present {
			report.Skipped++
			continue
		}
		if _, err := s.exec(ctx, `
			INSERT INTO knowledge_revisions (entry_id, version, title, description, body,
				scope_paths, tags, updated_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entryRowID, version,
			record.text("title"),
			record.text("description"),
			record.text("body", "content"),
			record.jsonList("scope_paths", "scopePaths"),
			record.jsonList("tags"),
			record.text("updated_by", "updatedBy", "actor"),
			s.sourceTime(record.text("created_at", "createdAt")),
		); err != nil {
			return fmt.Errorf("migrate: insert knowledge revision: %w", err)
		}
		report.Migrated++
	}
	return nil
}

// resolveRevisionTarget resolves the destination entry row id and version of one
// legacy version row. The second return reports whether the row is usable.
func (s *session) resolveRevisionTarget(ctx context.Context, table string, line int, record row) (int64, int64, bool) {
	version := record.integerOr(1, "version", "revision")
	if version < 1 {
		version = 1
	}

	if sourceEntryRowID := strings.TrimSpace(record.text("entry_id", "entryId")); sourceEntryRowID != "" {
		if rowID, ok := s.sourceEntryIDs[sourceEntryRowID]; ok {
			return rowID, version, true
		}
	}
	knowledgeID := strings.TrimSpace(record.text("knowledge_id", "knowledgeId"))
	if knowledgeID == "" {
		s.builder.warn("%s: row %d does not name its entry", table, line)
		return 0, 0, false
	}
	if rowID, ok := s.newEntryIDs[knowledgeID]; ok {
		return rowID, version, true
	}
	var rowID int64
	err := s.queryRow(ctx,
		`SELECT id FROM knowledge_entries WHERE knowledge_id = ?`, knowledgeID).Scan(&rowID)
	switch {
	case err == nil:
		s.newEntryIDs[knowledgeID] = rowID
		return rowID, version, true
	case errors.Is(err, sql.ErrNoRows):
		s.builder.warn("%s: row %d references unknown entry %q", table, line, knowledgeID)
		return 0, 0, false
	default:
		s.builder.warn("%s: row %d: %v", table, line, err)
		return 0, 0, false
	}
}

// importKnowledgeVectors imports the stored embeddings, so a migrated memory
// base answers vector searches immediately after the import.
func (s *session) importKnowledgeVectors(ctx context.Context) error {
	table, ok := s.src.table(vectorsTableName)
	if !ok {
		return nil
	}
	if _, hasBlob := s.src.columns[strings.ToLower(table)]["vector_blob"]; !hasBlob {
		return nil
	}
	rows, err := s.src.readBlobRows(ctx, table, "entry_id", "vector_blob")
	if err != nil {
		return err
	}
	report := s.builder.table(table, vectorsTableName)

	for index, item := range rows {
		report.Scanned++
		if item.Dims <= 0 {
			report.Failed++
			s.builder.warn("%s: row %d has no dimensions", table, index+1)
			continue
		}
		if _, err := knowledge.DecodeVector(item.Blob, item.Dims); err != nil {
			report.Failed++
			s.builder.warn("%s: row %d holds an unreadable vector: %v", table, index+1, err)
			continue
		}
		if s.knowledgeSkipped("", item.EntryID) {
			// The entry this embedding belongs to was left out by a project
			// filter, so the embedding goes with it.
			report.Skipped++
			continue
		}
		entryRowID, ok := s.sourceEntryIDs[item.EntryID]
		if !ok || entryRowID == 0 {
			// A dry run has no destination row ids, and an entry that was not
			// imported has nothing to attach to.
			if !s.dryRun {
				report.Failed++
				s.builder.warn("%s: row %d references entry %q which was not imported", table, index+1, item.EntryID)
				continue
			}
			report.Migrated++
			continue
		}
		present, err := s.rowExists(ctx, vectorsTableName, `entry_id = ?`, entryRowID)
		if err != nil {
			return err
		}
		if present {
			report.Skipped++
			continue
		}
		model := item.Model
		if strings.TrimSpace(model) == "" {
			model = "unknown"
		}
		if _, err := s.exec(ctx, `
			INSERT INTO knowledge_vectors (entry_id, embed_model, dims, vector_blob, updated_at)
			VALUES (?, ?, ?, ?, ?)`,
			entryRowID, model, item.Dims, item.Blob, s.stamp(s.now()),
		); err != nil {
			return fmt.Errorf("migrate: insert knowledge vector: %w", err)
		}
		report.Migrated++
	}
	return nil
}

// ensureRevisionCoverage writes a first version snapshot for every imported
// entry that has none, so a migrated entry keeps a history the way an entry
// written through the knowledge service does.
func (s *session) ensureRevisionCoverage(ctx context.Context) error {
	if len(s.importedEntries) == 0 {
		return nil
	}
	report := s.builder.table(s.knowledgeTable, revisionsTableName)
	for _, entry := range s.importedEntries {
		if entry.rowID == 0 {
			if s.plannedRevisions["kn:"+entry.knowledgeID] ||
				(entry.sourceRowID != "" && s.plannedRevisions["row:"+entry.sourceRowID]) {
				continue
			}
			report.Migrated++
			continue
		}
		present, err := s.rowExists(ctx, revisionsTableName, `entry_id = ?`, entry.rowID)
		if err != nil {
			return err
		}
		if present {
			continue
		}
		if _, err := s.exec(ctx, `
			INSERT INTO knowledge_revisions (entry_id, version, title, description, body,
				scope_paths, tags, updated_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.rowID, entry.currentVersion, entry.title, entry.description, entry.body,
			entry.scopePaths, entry.tags, entry.updatedBy, entry.updatedAt,
		); err != nil {
			return fmt.Errorf("migrate: insert knowledge snapshot for %q: %w", entry.knowledgeID, err)
		}
		report.Migrated++
	}
	return nil
}

// rowExists reports whether a query over one table finds a row.
func (s *session) rowExists(ctx context.Context, table, condition string, args ...any) (bool, error) {
	var probe int
	err := s.queryRow(ctx, "SELECT 1 FROM "+quoteIdent(table)+" WHERE "+condition+" LIMIT 1", args...).Scan(&probe)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("migrate: probe %s: %w", table, err)
	}
	return true, nil
}

// importSignals imports the legacy signal table.
func (s *session) importSignals(ctx context.Context) error {
	table, ok := s.src.table(signalsTableName, "signal")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, signalsTableName)

	for index, record := range rows {
		report.Scanned++
		signalID := strings.TrimSpace(record.text("signal_id", "signalId", "id"))
		if signalID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no signal id", table, index+1)
			continue
		}
		if present, err := s.exists(ctx, signalsTableName, "signal_id", signalID); err != nil {
			return err
		} else if present {
			report.Skipped++
			continue
		}

		domainID := s.mappedID(ctx, s.domainTable, record.text("domain_id", "domain", "domainId"))
		projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "project", "projectId"))
		if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
			return err
		} else if !selected {
			// The signal belongs to a project this run left out, so it is skipped
			// instead of being imported at the global layer.
			report.Skipped++
			continue
		}
		scope, scopeNote := normalizeScope(record.text("scope"), domainID, projectID)
		if scopeNote != "" {
			s.builder.warn("%s: signal %q: %s; scope inferred", table, signalID, scopeNote)
			scope, _ = normalizeScope("", domainID, projectID)
		}
		domainID, projectID, scope = s.coherentScope(ctx, table, signalID, scope, domainID, projectID)

		kind, kindNote := normalizeSignalKind(record.text("kind", "signal_kind"))
		if kindNote != "" {
			s.builder.warn("%s: signal %q: %s", table, signalID, kindNote)
		}
		severity, severityNote := normalizeSignalSeverity(record.text("severity"))
		if severityNote != "" {
			s.builder.warn("%s: signal %q: %s", table, signalID, severityNote)
		}
		status, statusNote := normalizeSignalStatus(record.text("status", "state"))
		if statusNote != "" {
			s.builder.warn("%s: signal %q: %s", table, signalID, statusNote)
		}

		content := strings.TrimSpace(record.text("content", "body", "message"))
		if content == "" {
			report.Failed++
			s.builder.warn("%s: signal %q skipped because it has no content", table, signalID)
			continue
		}
		if len([]rune(content)) > signalContentLimit {
			report.Failed++
			s.builder.warn("%s: signal %q skipped because its content exceeds %d characters",
				table, signalID, signalContentLimit)
			continue
		}

		if _, err := s.exec(ctx, `
			INSERT INTO signals (signal_id, scope, domain_id, project_id, work_id, kind, severity,
				status, content, actor, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			signalID, scope, nullable(domainID), nullable(projectID),
			nullable(s.mappedID(ctx, s.workTable, record.text("work_id", "workId"))),
			kind, severity, status, content,
			record.text("actor", "created_by", "createdBy"),
			s.sourceTime(record.text("created_at", "createdAt")),
			s.sourceTime(record.text("updated_at", "updatedAt", "created_at")),
		); err != nil {
			return fmt.Errorf("migrate: insert signal %q: %w", signalID, err)
		}
		if err := s.appendEvent(ctx, storeEvent("signal.imported", domainID, projectID, map[string]any{
			"signalId": signalID,
			"kind":     kind,
			"scope":    scope,
		})); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// signalContentLimit is the longest signal content the schema accepts.
const signalContentLimit = 2000

// telemetryColumns lists the destination run telemetry columns a legacy row can
// fill. ingested_at and raw_json are added separately.
var telemetryColumns = []string{
	"session_id", "project_id", "work_id", "worktree_path", "branch_name",
	"harness", "harness_version", "model", "role", "prompt_prefix_hash",
	"started_at", "ended_at", "duration_ms", "stop_reason", "base_commit",
	"completed_commit", "steps", "max_steps", "input_tokens", "cache_read_tokens",
	"cache_write_tokens", "output_tokens", "estimated_cost_usd", "prefix_drift_count",
	"broker_cache_hits", "broker_cache_misses", "broker_cache_rejections",
	"codemode_search_calls", "codemode_exec_calls", "codemode_host_calls",
	"preflight_rejects", "sandbox_oom_kills", "sandbox_timeouts", "output_spill_count",
	"policy_denies", "loop_breaker_trips", "compaction_count", "exec_queue_wait_ms",
	"ram_throttle_ms",
}

// importTelemetry imports the legacy run telemetry table column by column, so a
// legacy table that only kept a subset of the columns still imports losslessly.
func (s *session) importTelemetry(ctx context.Context) error {
	table, ok := s.src.table(telemetryTableName, "telemetry", "runs")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, telemetryTableName)

	for index, record := range rows {
		report.Scanned++
		runID := strings.TrimSpace(record.text("run_id", "runId", "id"))
		if runID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no run id", table, index+1)
			continue
		}
		if _, mapped, err := s.lookupMapping(ctx, table, runID); err != nil {
			return err
		} else if mapped {
			report.Skipped++
			continue
		}
		present, err := s.exists(ctx, telemetryTableName, "run_id", runID)
		if err != nil {
			return err
		}
		if present {
			if err := s.recordMapping(ctx, table, runID, telemetryTableName, runID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}
		if selected, err := s.projectRowsSelected(ctx,
			s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))); err != nil {
			return err
		} else if !selected {
			report.Skipped++
			continue
		}

		columns := make([]string, 0, len(telemetryColumns)+2)
		placeholders := make([]string, 0, len(telemetryColumns)+2)
		args := make([]any, 0, len(telemetryColumns)+2)
		add := func(column string, argument any) {
			columns = append(columns, column)
			placeholders = append(placeholders, "?")
			args = append(args, argument)
		}

		add("run_id", runID)
		for _, column := range telemetryColumns {
			if column == "run_id" {
				continue
			}
			value, has := record.raw(column)
			if !has {
				continue
			}
			switch column {
			case "project_id":
				value = nullable(s.mappedID(ctx, s.projectTable, stringify(value)))
			case "work_id":
				value = nullable(s.mappedID(ctx, s.workTable, stringify(value)))
			}
			add(column, value)
		}
		add("ingested_at", s.stamp(s.now()))
		add("raw_json", record.jsonObject("raw_json", "raw", "payload", "run_json"))

		if _, err := s.exec(ctx, "INSERT INTO "+quoteIdent(telemetryTableName)+" ("+
			strings.Join(columns, ", ")+") VALUES ("+strings.Join(placeholders, ", ")+")",
			args...,
		); err != nil {
			return fmt.Errorf("migrate: insert telemetry run %q: %w", runID, err)
		}
		if err := s.recordMapping(ctx, table, runID, telemetryTableName, runID); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// importTranscripts imports the legacy transcript table.
func (s *session) importTranscripts(ctx context.Context) error {
	table, ok := s.src.table(transcriptsTableName, "transcript")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, transcriptsTableName)

	for index, record := range rows {
		report.Scanned++
		transcriptID := strings.TrimSpace(record.text("transcript_id", "transcriptId", "id"))
		if transcriptID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no transcript id", table, index+1)
			continue
		}
		sessionID := strings.TrimSpace(record.text("session_id", "sessionId"))
		if sessionID == "" {
			report.Failed++
			s.builder.warn("%s: transcript %q skipped because it has no session id", table, transcriptID)
			continue
		}
		content := record.text("content", "text", "message")
		if strings.TrimSpace(content) == "" {
			report.Failed++
			s.builder.warn("%s: transcript %q skipped because it has no content", table, transcriptID)
			continue
		}
		if present, err := s.exists(ctx, transcriptsTableName, "transcript_id", transcriptID); err != nil {
			return err
		} else if present {
			report.Skipped++
			continue
		}

		if selected, err := s.projectRowsSelected(ctx,
			s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))); err != nil {
			return err
		} else if !selected {
			report.Skipped++
			continue
		}

		if _, err := s.exec(ctx, `
			INSERT INTO transcripts (transcript_id, session_id, project_id, work_id, source, role, content, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			transcriptID, sessionID,
			nullable(s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))),
			nullable(s.mappedID(ctx, s.workTable, record.text("work_id", "workId"))),
			firstNonEmpty(record.text("source"), "migration"),
			firstNonEmpty(record.text("role"), "unknown"),
			content,
			s.sourceTime(record.text("created_at", "createdAt")),
		); err != nil {
			return fmt.Errorf("migrate: insert transcript %q: %w", transcriptID, err)
		}
		report.Migrated++
	}
	return nil
}
