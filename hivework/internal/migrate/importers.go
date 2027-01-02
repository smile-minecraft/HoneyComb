package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// The legacy table names the importers look for. A database that spells a table
// differently is still imported as long as one of the candidates exists.
const (
	domainsTableName      = "domains"
	projectsTableName     = "projects"
	worktreesTableName    = "project_worktrees"
	workItemsTableName    = "work_items"
	dependenciesTableName = "work_dependencies"
	evidenceTableName     = "evidence"
	knowledgeTableName    = "knowledge_entries"
	revisionsTableName    = "knowledge_revisions"
	vectorsTableName      = "knowledge_vectors"
	signalsTableName      = "signals"
	telemetryTableName    = "run_telemetry"
	transcriptsTableName  = "transcripts"
)

// exists reports whether table already holds a row where column equals value.
func (s *session) exists(ctx context.Context, table, column string, value any) (bool, error) {
	if s.dryRun && s.plannedExists(table, value) {
		return true, nil
	}
	var probe int
	err := s.queryRow(ctx,
		"SELECT 1 FROM "+quoteIdent(table)+" WHERE "+quoteIdent(column)+" = ? LIMIT 1", value).Scan(&probe)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("migrate: probe %s.%s: %w", table, column, err)
	}
	return true, nil
}

// sourceTime reads a legacy timestamp, falling back to the run clock.
func (s *session) sourceTime(raw string) string {
	if parsed, ok := parseSourceTime(raw); ok {
		return s.stamp(parsed)
	}
	return s.stamp(s.now())
}

// firstNonEmpty returns the first candidate that is not blank.
func firstNonEmpty(candidates ...string) string {
	for _, candidate := range candidates {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// importJSONList reads one JSON list column of a legacy row. A value that opens
// a JSON array but does not parse is reported as a warning and turns ok false,
// so the caller skips the row instead of importing an empty list.
func (s *session) importJSONList(record row, table, noun, id string, aliases ...string) (string, bool) {
	value, err := record.jsonList(aliases...)
	if err != nil {
		s.builder.warn("%s: %s %q skipped because %v", table, noun, id, err)
		return "[]", false
	}
	return value, true
}

// nullable returns nil for a blank string so a nullable column stores NULL.
func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

// normalizeSlug renders a domain slug: lower case, alphanumerics and dashes.
func normalizeSlug(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	var builder strings.Builder
	for _, char := range trimmed {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		case char == '-' || char == '_' || char == ' ' || char == '.' || char == '/':
			if builder.Len() > 0 && !strings.HasSuffix(builder.String(), "-") {
				builder.WriteRune('-')
			}
		}
	}
	return strings.Trim(builder.String(), "-")
}

// importDomains imports the legacy domain table.
func (s *session) importDomains(ctx context.Context) error {
	table, ok := s.src.table(domainsTableName, "domain")
	if !ok {
		return nil
	}
	s.domainTable = table
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, domainsTableName)

	for _, record := range rows {
		report.Scanned++
		domainID := strings.TrimSpace(record.text("domain_id", "id", "slug"))
		if domainID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no domain id", table, report.Scanned)
			continue
		}
		if _, mapped, err := s.lookupMapping(ctx, table, domainID); err != nil {
			return err
		} else if mapped {
			report.Skipped++
			continue
		}

		present, err := s.exists(ctx, domainsTableName, "domain_id", domainID)
		if err != nil {
			return err
		}
		if present {
			if err := s.recordMapping(ctx, table, domainID, domainsTableName, domainID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}

		name := firstNonEmpty(record.text("name", "title"), domainID)
		slug := firstNonEmpty(normalizeSlug(record.text("slug")), normalizeSlug(name), normalizeSlug(domainID))
		if slug == "" {
			slug = "domain"
		}
		slugTaken, err := s.exists(ctx, domainsTableName, "slug", slug)
		if err != nil {
			return err
		}
		if slugTaken {
			report.Failed++
			s.builder.warn("%s: domain %q skipped because slug %q is already taken", table, domainID, slug)
			continue
		}

		createdAt := s.sourceTime(record.text("created_at", "createdAt"))
		updatedAt := s.sourceTime(record.text("updated_at", "updatedAt", "created_at"))
		if _, err := s.exec(ctx, `
			INSERT INTO domains (domain_id, slug, name, description, bot_profile, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			domainID, slug, name,
			record.text("description", "summary"),
			record.text("bot_profile", "botProfile"),
			createdAt, updatedAt,
		); err != nil {
			return fmt.Errorf("migrate: insert domain %q: %w", domainID, err)
		}
		if err := s.recordMapping(ctx, table, domainID, domainsTableName, domainID); err != nil {
			return err
		}
		if err := s.appendEvent(ctx, storeEvent("domain.imported", domainID, "", map[string]any{
			"domainId": domainID,
			"slug":     slug,
		})); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// ensureDefaultDomain creates or reuses the domain that rows without a domain
// of their own are attached to.
func (s *session) ensureDefaultDomain(ctx context.Context) error {
	slug := s.opts.DomainSlug
	var domainID string
	err := s.queryRow(ctx, `SELECT domain_id FROM domains WHERE slug = ?`, slug).Scan(&domainID)
	switch {
	case err == nil:
		s.defaultDomainID = domainID
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("migrate: look up default domain: %w", err)
	}

	domainID = "dom-" + slug
	suffix := 2
	for {
		taken, err := s.exists(ctx, domainsTableName, "domain_id", domainID)
		if err != nil {
			return err
		}
		if !taken {
			break
		}
		domainID = fmt.Sprintf("dom-%s-%d", slug, suffix)
		suffix++
	}
	stamp := s.stamp(s.now())
	if _, err := s.exec(ctx, `
		INSERT INTO domains (domain_id, slug, name, description, bot_profile, created_at, updated_at)
		VALUES (?, ?, ?, '', '', ?, ?)`,
		domainID, slug, slug, stamp, stamp,
	); err != nil {
		return fmt.Errorf("migrate: create default domain: %w", err)
	}
	s.defaultDomainID = domainID
	s.builder.warn("default domain %q was created for rows that carry no domain of their own", slug)
	return nil
}

// importProjects imports the legacy project table.
func (s *session) importProjects(ctx context.Context) error {
	table, ok := s.src.table(projectsTableName, "project")
	if !ok {
		return nil
	}
	s.projectTable = table
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, projectsTableName)

	for _, record := range rows {
		report.Scanned++
		projectID := strings.TrimSpace(record.text("project_id", "id"))
		if projectID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no project id", table, report.Scanned)
			continue
		}
		rootPath := normalizeProjectPath(firstNonEmpty(record.text("root_path", "rootPath", "path", "repo_path")))
		commonDir := normalizeProjectPath(firstNonEmpty(record.text("common_dir", "commonDir", "git_dir"), rootPath, projectID))
		if rootPath == "" {
			rootPath = commonDir
		}
		name := firstNonEmpty(record.text("name", "title"), filepath.Base(rootPath), projectID)
		legacy := projectRow{sourceID: projectID, name: name, commonDir: commonDir, rootPath: rootPath}

		target, err := s.resolveProjectTarget(ctx, table, legacy)
		if err != nil {
			return err
		}
		if reason := s.projectSkipReason(legacy, target); reason != "" {
			report.Skipped++
			s.builder.warn("%s: project %q skipped because %s", table, projectID, reason)
			continue
		}
		if target.existing {
			// Align: keep the single row the target already holds and point every
			// legacy reference at it, so one repository never becomes two projects.
			if err := s.recordMapping(ctx, table, projectID, projectsTableName, target.id); err != nil {
				return err
			}
			s.rememberProject(target)
			report.Skipped++
			continue
		}

		domainID := s.mappedID(ctx, s.domainTable, record.text("domain_id", "domain", "domainId"))
		if domainID == "" {
			domainID = s.defaultDomainID
		}
		if known, err := s.exists(ctx, domainsTableName, "domain_id", domainID); err != nil {
			return err
		} else if !known {
			domainID = s.defaultDomainID
			s.builder.warn("%s: project %q referenced an unknown domain; attached to %q", table, projectID, s.opts.DomainSlug)
		}
		createdAt := s.sourceTime(record.text("created_at", "createdAt"))
		updatedAt := s.sourceTime(record.text("updated_at", "updatedAt", "created_at"))
		lastSeen := s.sourceTime(firstNonEmpty(record.text("last_seen_at", "lastSeenAt", "updated_at"), record.text("created_at")))

		if _, err := s.exec(ctx, `
			INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at, last_seen_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			projectID, domainID, commonDir, rootPath, name,
			record.text("lead_profile", "leadProfile"),
			createdAt, updatedAt, lastSeen,
		); err != nil {
			return fmt.Errorf("migrate: insert project %q: %w", projectID, err)
		}
		if err := s.recordMapping(ctx, table, projectID, projectsTableName, projectID); err != nil {
			return err
		}
		s.rememberProject(projectTarget{
			id:        projectID,
			domainID:  domainID,
			name:      name,
			commonDir: commonDir,
			rootPath:  rootPath,
		})
		if err := s.appendEvent(ctx, storeEvent("project.imported", domainID, projectID, map[string]any{
			"projectId": projectID,
			"domainId":  domainID,
		})); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// importWorktrees imports the legacy worktree table.
func (s *session) importWorktrees(ctx context.Context) error {
	table, ok := s.src.table(worktreesTableName, "worktrees")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, worktreesTableName)

	for _, record := range rows {
		report.Scanned++
		worktreePath := firstNonEmpty(record.text("worktree_path", "path", "worktreePath"))
		projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))
		if worktreePath == "" || projectID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no worktree path or project id", table, report.Scanned)
			continue
		}
		if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
			return err
		} else if !selected {
			report.Skipped++
			continue
		}
		if known, err := s.exists(ctx, projectsTableName, "project_id", projectID); err != nil {
			return err
		} else if !known {
			report.Failed++
			s.builder.warn("%s: worktree %q skipped because project %q is unknown", table, worktreePath, projectID)
			continue
		}

		conflict, err := s.exists(ctx, worktreesTableName, "worktree_path", worktreePath)
		if err != nil {
			return err
		}
		if conflict {
			report.Skipped++
			continue
		}
		createdAt := s.sourceTime(record.text("created_at", "createdAt"))
		lastSeen := s.sourceTime(firstNonEmpty(record.text("last_seen_at", "lastSeenAt", "updated_at"), record.text("created_at")))
		if _, err := s.exec(ctx, `
			INSERT INTO project_worktrees (project_id, worktree_path, branch_name, git_dir, created_at, last_seen_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			projectID, worktreePath,
			record.text("branch_name", "branchName"),
			record.text("git_dir", "gitDir"),
			createdAt, lastSeen,
		); err != nil {
			return fmt.Errorf("migrate: insert worktree %q: %w", worktreePath, err)
		}
		report.Migrated++
	}
	return nil
}

// workItemColumns is the full column list of the destination work item table.
const workItemColumns = `work_id, project_id, kind, work_type, title, status, resolution, owner, priority, ` +
	`plan_id, objective, non_goals, context_refs, scope_paths, acceptance, acceptance_frozen, risk, ` +
	`require_repro, worktree_path, branch_name, base_commit, completed_commit, worker_session_id, ` +
	`lease_expires_at, max_verify_attempts, verify_attempts, last_error_sig, same_error_streak, ` +
	`review_verdict, reviewed_by, reviewed_version, acceptance_results, version, created_at, updated_at, ` +
	`created_by, updated_by`

// workItemPlaceholders matches workItemColumns.
const workItemPlaceholders = `?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?`

// importWorkItems imports the legacy work item table, parents before children.
func (s *session) importWorkItems(ctx context.Context) error {
	table, ok := s.src.table(workItemsTableName, "work_items", "work")
	if !ok {
		return nil
	}
	s.workTable = table
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, workItemsTableName)

	pending := make([]workItemRecord, 0, len(rows))
	for _, record := range rows {
		report.Scanned++
		workID := strings.TrimSpace(record.text("work_id", "id"))
		if workID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no work id", table, report.Scanned)
			continue
		}
		if _, mapped, err := s.lookupMapping(ctx, table, workID); err != nil {
			return err
		} else if mapped {
			report.Skipped++
			continue
		}
		present, err := s.exists(ctx, workItemsTableName, "work_id", workID)
		if err != nil {
			return err
		}
		if present {
			if err := s.recordMapping(ctx, table, workID, workItemsTableName, workID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}
		pending = append(pending, workItemRecord{
			sourceID: workID,
			parentID: strings.TrimSpace(record.text("plan_id", "parent_id", "parent", "parentId")),
			record:   record,
		})
	}

	// Insert in passes: a task whose plan is not imported yet waits for the next
	// pass, so a legacy table that stores children before parents still imports
	// with its plan edges intact.
	inserted := append([]workItemRecord(nil), pending...)
	for {
		remaining := make([]workItemRecord, 0, len(inserted))
		progressed := false
		for _, item := range inserted {
			if item.parentID != "" && !s.workImported(ctx, item.parentID) {
				remaining = append(remaining, item)
				continue
			}
			if err := s.insertWorkItem(ctx, report, item); err != nil {
				return err
			}
			progressed = true
		}
		if len(remaining) == 0 {
			return nil
		}
		if !progressed {
			// The parent is missing from the source: import the row without the
			// edge and say so, rather than dropping the work item.
			for _, item := range remaining {
				s.builder.warn("%s: work %q references unknown plan %q; imported without the plan edge",
					table, item.sourceID, item.parentID)
				item.parentID = ""
				if err := s.insertWorkItem(ctx, report, item); err != nil {
					return err
				}
			}
			return nil
		}
		inserted = remaining
	}
}

// workItemRecord is one pending work item, with the parent it waits for.
type workItemRecord struct {
	sourceID string
	parentID string
	record   row
}

// workImported reports whether a legacy work item was already imported.
func (s *session) workImported(ctx context.Context, sourceID string) bool {
	_, mapped, err := s.lookupMapping(ctx, s.workTable, sourceID)
	return err == nil && mapped
}

// insertWorkItem writes one work item and its migration event.
func (s *session) insertWorkItem(ctx context.Context, report *TableReport, item workItemRecord) error {
	record := item.record
	workID := item.sourceID

	projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))
	if projectID == "" && s.projectFilterActive() {
		// A work item that names no project cannot belong to a project this run
		// selected, so it is left out instead of being attached to the only
		// project the target happens to hold.
		s.rememberSkippedWork(workID)
		report.Skipped++
		return nil
	}
	if projectID == "" {
		projectID = s.defaultProject(ctx)
	}
	if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
		return err
	} else if !selected {
		s.rememberSkippedWork(workID)
		report.Skipped++
		return nil
	}
	if projectID == "" {
		report.Failed++
		s.builder.warn("%s: work %q skipped because it has no project", s.workTable, workID)
		return nil
	}
	if known, err := s.exists(ctx, projectsTableName, "project_id", projectID); err != nil {
		return err
	} else if !known {
		report.Failed++
		s.builder.warn("%s: work %q skipped because project %q is unknown", s.workTable, workID, projectID)
		return nil
	}

	kind := normalizeKind(record.text("kind", "work_kind", "typeKind"))
	workType, workTypeNote := normalizeWorkType(firstNonEmpty(record.text("work_type", "workType", "type"), "feature"))
	if workTypeNote != "" {
		s.builder.warn("%s: work %q: %s", s.workTable, workID, workTypeNote)
	}
	status, statusNote := normalizeStatus(firstNonEmpty(record.text("status", "state"), "open"))
	if statusNote != "" {
		s.builder.warn("%s: work %q: %s", s.workTable, workID, statusNote)
	}
	priority, priorityNote := normalizePriority(firstNonEmpty(record.text("priority"), "normal"))
	if priorityNote != "" {
		s.builder.warn("%s: work %q: %s", s.workTable, workID, priorityNote)
	}
	risk, riskNote := normalizeRisk(record.text("risk", "risk_level"))
	if riskNote != "" {
		s.builder.warn("%s: work %q: %s", s.workTable, workID, riskNote)
	}
	verdict, verdictNote := normalizeVerdict(record.text("review_verdict", "verdict"))
	if verdictNote != "" {
		s.builder.warn("%s: work %q: %s", s.workTable, workID, verdictNote)
	}

	title := firstNonEmpty(record.text("title", "name"), record.text("objective"), workID)
	createdAt := s.sourceTime(record.text("created_at", "createdAt"))
	updatedAt := s.sourceTime(record.text("updated_at", "updatedAt", "created_at"))

	planID := ""
	if item.parentID != "" {
		planID = s.mappedID(ctx, s.workTable, item.parentID)
	}
	maxAttempts, hasMaxAttempts := record.integer("max_verify_attempts", "maxVerifyAttempts")
	var maxAttemptsArg any
	if hasMaxAttempts {
		maxAttemptsArg = maxAttempts
	}
	reviewedVersion := record.integerOr(0, "reviewed_version", "reviewedVersion")
	version := record.integerOr(1, "version")
	if version < 1 {
		version = 1
	}
	verifyAttempts := record.integerOr(0, "verify_attempts", "verifyAttempts")
	streak := record.integerOr(0, "same_error_streak", "sameErrorStreak")

	// The JSON list columns are read before the insert: a malformed legacy value
	// skips the row with a warning instead of importing an empty list.
	nonGoals, ok := s.importJSONList(record, s.workTable, "work", workID, "non_goals", "nonGoals")
	if !ok {
		report.Failed++
		return nil
	}
	contextRefs, ok := s.importJSONList(record, s.workTable, "work", workID, "context_refs", "contextRefs")
	if !ok {
		report.Failed++
		return nil
	}
	scopePaths, ok := s.importJSONList(record, s.workTable, "work", workID, "scope_paths", "scopePaths")
	if !ok {
		report.Failed++
		return nil
	}
	acceptance, ok := s.importJSONList(record, s.workTable, "work", workID, "acceptance", "acceptance_criteria")
	if !ok {
		report.Failed++
		return nil
	}
	acceptanceResults, ok := s.importJSONList(record, s.workTable, "work", workID, "acceptance_results", "acceptanceResults")
	if !ok {
		report.Failed++
		return nil
	}

	lease := strings.TrimSpace(record.text("lease_expires_at", "leaseExpiresAt"))
	if lease != "" {
		parsed, ok := parseSourceTime(lease)
		if !ok {
			s.builder.warn("%s: work %q skipped because lease_expires_at %q is not a valid timestamp", s.workTable, workID, lease)
			report.Failed++
			return nil
		}
		lease = s.stamp(parsed)
	}

	if _, err := s.exec(ctx, `
		INSERT INTO work_items (`+workItemColumns+`)
		VALUES (`+workItemPlaceholders+`)`,
		workID, projectID, kind, workType, title, status,
		nullable(record.text("resolution")),
		nullable(record.text("owner", "assignee")),
		priority,
		nullable(planID),
		record.text("objective", "description"),
		nonGoals,
		contextRefs,
		scopePaths,
		acceptance,
		boolToInt(record.boolean("acceptance_frozen", "acceptanceFrozen")),
		risk,
		boolToInt(record.boolean("require_repro", "requireRepro")),
		nullable(record.text("worktree_path", "worktreePath")),
		nullable(record.text("branch_name", "branchName")),
		nullable(record.text("base_commit", "baseCommit")),
		nullable(record.text("completed_commit", "completedCommit")),
		nullable(record.text("worker_session_id", "workerSessionId", "session_id")),
		nullable(lease),
		maxAttemptsArg,
		verifyAttempts,
		nullable(record.text("last_error_sig", "lastErrorSig")),
		streak,
		nullable(verdict),
		nullable(record.text("reviewed_by", "reviewedBy")),
		reviewedVersion,
		acceptanceResults,
		version,
		createdAt, updatedAt,
		record.text("created_by", "createdBy", "actor"),
		record.text("updated_by", "updatedBy", "actor"),
	); err != nil {
		return fmt.Errorf("migrate: insert work %q: %w", workID, err)
	}
	if err := s.recordMapping(ctx, s.workTable, workID, workItemsTableName, workID); err != nil {
		return err
	}
	// Remember the project of the row so evidence imported later in the same
	// dry run can resolve it without a written work item.
	if s.workProjects == nil {
		s.workProjects = map[string]string{}
	}
	s.workProjects[workID] = projectID
	if err := s.appendEvent(ctx, storeEvent("work.imported", "", projectID, map[string]any{
		"workId":     workID,
		"projectId":  projectID,
		"status":     status,
		"importedAs": workItemsTableName,
	})); err != nil {
		return err
	}
	report.Migrated++
	return nil
}

// defaultProject returns the only project registered in the target, so a legacy
// row without a project reference still imports when there is exactly one
// candidate.
func (s *session) defaultProject(ctx context.Context) string {
	rows, err := s.query(ctx, `SELECT project_id FROM projects ORDER BY project_id LIMIT 2`)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	var found []string
	for rows.Next() {
		var projectID string
		if err := rows.Scan(&projectID); err != nil {
			return ""
		}
		found = append(found, projectID)
	}
	if len(found) == 1 {
		return found[0]
	}
	return ""
}

// importWorkDependencies imports the legacy dependency edges.
func (s *session) importWorkDependencies(ctx context.Context) error {
	table, ok := s.src.table(dependenciesTableName, "dependencies")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, dependenciesTableName)

	for _, record := range rows {
		report.Scanned++
		sourceWorkID := strings.TrimSpace(record.text("work_id", "workId", "task_id"))
		sourceDependsOn := strings.TrimSpace(record.text("depends_on_work_id", "depends_on", "dependsOn", "dependency_id"))
		if s.workSkipped(sourceWorkID) || s.workSkipped(sourceDependsOn) {
			// One side of the edge was left out by a project filter, so the edge
			// goes with it rather than looking like a broken reference.
			report.Skipped++
			continue
		}
		workID := s.mappedID(ctx, s.workTable, sourceWorkID)
		dependsOn := s.mappedID(ctx, s.workTable, sourceDependsOn)
		if workID == "" || dependsOn == "" || workID == dependsOn {
			report.Failed++
			s.builder.warn("%s: row %d has no usable work edge", table, report.Scanned)
			continue
		}
		known, err := s.exists(ctx, workItemsTableName, "work_id", workID)
		if err != nil {
			return err
		}
		if !known {
			report.Failed++
			s.builder.warn("%s: edge %q -> %q skipped because the left work item is unknown", table, workID, dependsOn)
			continue
		}
		if known, err := s.exists(ctx, workItemsTableName, "work_id", dependsOn); err != nil {
			return err
		} else if !known {
			report.Failed++
			s.builder.warn("%s: edge %q -> %q skipped because the right work item is unknown", table, workID, dependsOn)
			continue
		}

		present, err := s.rowExists(ctx, dependenciesTableName,
			`work_id = ? AND depends_on_work_id = ?`, workID, dependsOn)
		if err != nil {
			return err
		}
		if present {
			report.Skipped++
			continue
		}
		if _, err := s.exec(ctx, `
			INSERT INTO work_dependencies (work_id, depends_on_work_id, created_at)
			VALUES (?, ?, ?)`,
			workID, dependsOn, s.sourceTime(record.text("created_at", "createdAt")),
		); err != nil {
			return fmt.Errorf("migrate: insert dependency edge: %w", err)
		}
		report.Migrated++
	}
	return nil
}

// importEvidence imports the legacy evidence table.
func (s *session) importEvidence(ctx context.Context) error {
	table, ok := s.src.table(evidenceTableName, "evidences")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, evidenceTableName)

	for _, record := range rows {
		report.Scanned++
		evidenceID := strings.TrimSpace(record.text("evidence_id", "id"))
		if evidenceID == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no evidence id", table, report.Scanned)
			continue
		}
		if present, err := s.exists(ctx, evidenceTableName, "evidence_id", evidenceID); err != nil {
			return err
		} else if present {
			report.Skipped++
			continue
		}

		workID := s.mappedID(ctx, s.workTable, record.text("work_id", "workId"))
		projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId"))
		if projectID == "" && workID != "" {
			projectID = s.projectOfWork(ctx, workID)
		}
		if projectID == "" && s.projectFilterActive() {
			// The work item this evidence documents was left out, so the evidence
			// is left out with it instead of being reported as broken.
			report.Skipped++
			continue
		}
		if projectID == "" {
			report.Failed++
			s.builder.warn("%s: evidence %q skipped because its project is unknown", table, evidenceID)
			continue
		}
		if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
			return err
		} else if !selected {
			report.Skipped++
			continue
		}
		if known, err := s.exists(ctx, projectsTableName, "project_id", projectID); err != nil {
			return err
		} else if !known {
			report.Failed++
			s.builder.warn("%s: evidence %q skipped because project %q is unknown", table, evidenceID, projectID)
			continue
		}
		output, spillPath, outputCodec, outputBytes, err := s.evidenceOutput(evidenceID, record.text("output", "stdout"))
		if err != nil {
			return err
		}
		var exitCode any
		if parsed, ok := record.integer("exit_code", "exitCode"); ok {
			exitCode = parsed
		}
		var durationMS any
		if parsed, ok := record.integer("duration_ms", "durationMs"); ok {
			durationMS = parsed
		}
		outputPath := record.text("output_path", "outputPath")
		if spillPath != "" {
			outputPath = spillPath
		}
		if _, err := s.exec(ctx, `
			INSERT INTO evidence (evidence_id, project_id, work_id, kind, actor, actor_model, summary,
				command, output, output_path, exit_code, duration_ms, worktree_hash, server_issued,
				details_json, created_at, output_codec, output_bytes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			evidenceID, projectID, nullable(workID),
			firstNonEmpty(record.text("kind", "evidence_type"), "note"),
			record.text("actor"),
			record.text("actor_model", "actorModel"),
			record.text("summary", "title"),
			record.text("command", "cmd"),
			output,
			outputPath,
			exitCode,
			durationMS,
			record.text("worktree_hash", "worktreeHash"),
			boolToInt(record.boolean("server_issued", "serverIssued")),
			record.jsonObject("details_json", "details", "detailsJson", "payload"),
			s.sourceTime(record.text("created_at", "createdAt")),
			outputCodec,
			outputBytes,
		); err != nil {
			return fmt.Errorf("migrate: insert evidence %q: %w", evidenceID, err)
		}
		report.Migrated++
	}
	return nil
}

// evidenceOutput decides how one imported evidence output is stored. A small
// output is imported verbatim; a large one is compressed, kept in the row when
// the compressed form is small enough and spilled to a file otherwise. A dry
// run spills nothing, so it reports what the database would hold without
// writing a file that no row points at.
func (s *session) evidenceOutput(evidenceID, raw string) (output, path, codec string, size int, err error) {
	if s.dryRun || s.opts.EvidenceThreshold < 0 || len(raw) < s.opts.EvidenceThreshold {
		return raw, "", "", len(raw), nil
	}
	encoded, blob, err := store.EncodeBlob([]byte(raw))
	if err != nil {
		return "", "", "", 0, fmt.Errorf("migrate: compress evidence %q: %w", evidenceID, err)
	}
	if len(blob) <= store.DefaultEvidenceInlineLimit {
		return string(blob), "", encoded, len(raw), nil
	}
	spilled, err := store.EvidenceSpiller{Dir: s.opts.EvidenceSpillDir}.Spill(evidenceID, raw)
	if err != nil {
		return "", "", "", 0, fmt.Errorf("migrate: spill evidence %q: %w", evidenceID, err)
	}
	return "", spilled.Path, spilled.Codec, spilled.Bytes, nil
}

// projectOfWork reads the project of an already imported work item. A dry run
// writes no work item, so it answers from the rows it would have created.
func (s *session) projectOfWork(ctx context.Context, workID string) string {
	var projectID string
	if err := s.queryRow(ctx, `SELECT project_id FROM work_items WHERE work_id = ?`, workID).Scan(&projectID); err == nil && projectID != "" {
		return projectID
	}
	return s.workProjects[workID]
}
