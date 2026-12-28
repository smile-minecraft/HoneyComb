package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// projectTarget is the destination project a legacy project row resolves to.
type projectTarget struct {
	// id is the destination project id every legacy reference is remapped to.
	id string
	// domainID is the domain the destination project belongs to.
	domainID string
	// name, commonDir and rootPath describe the destination project.
	name      string
	commonDir string
	rootPath  string
	// existing reports whether the destination database already holds the row.
	existing bool
}

// projectRow is the part of a legacy project row the importer resolves.
type projectRow struct {
	sourceID  string
	name      string
	commonDir string
	rootPath  string
}

// normalizeProjectPath cleans a registered directory so two spellings of the
// same repository compare equal. A blank path stays blank, because an empty
// column must never match another empty column.
func normalizeProjectPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

// projectFilterActive reports whether this run limits which projects it imports.
func (s *session) projectFilterActive() bool {
	return s.opts.ExistingProjectsOnly || len(s.opts.ProjectFilters) > 0
}

// rememberProject records a destination project this run created, aligned or
// already mapped. Later rows resolve it without another query, and a dry run
// sees it as present even though no row was written.
func (s *session) rememberProject(target projectTarget) {
	if target.id == "" {
		return
	}
	target.existing = true
	if s.projects == nil {
		s.projects = map[string]projectTarget{}
	}
	s.projects[target.id] = target
	if s.selectedProjects == nil {
		s.selectedProjects = map[string]bool{}
	}
	s.selectedProjects[target.id] = true
	s.notePlanned(projectsTableName, target.id)
}

// rememberSkippedWork records a legacy work item this run left out, so the rows
// that depend on it are skipped instead of being reported as broken references.
func (s *session) rememberSkippedWork(sourceID string) {
	trimmed := strings.TrimSpace(sourceID)
	if trimmed == "" {
		return
	}
	if s.skippedWork == nil {
		s.skippedWork = map[string]bool{}
	}
	s.skippedWork[trimmed] = true
}

// workSkipped reports whether a legacy work item was left out of this run.
func (s *session) workSkipped(sourceID string) bool {
	if len(s.skippedWork) == 0 {
		return false
	}
	return s.skippedWork[strings.TrimSpace(sourceID)]
}

// rememberSkippedKnowledge records a legacy memory entry this run left out, so
// its versions and embeddings are skipped with it instead of being reported as
// broken references.
func (s *session) rememberSkippedKnowledge(knowledgeID, sourceRowID string) {
	if trimmed := strings.TrimSpace(knowledgeID); trimmed != "" {
		if s.skippedKnowledge == nil {
			s.skippedKnowledge = map[string]bool{}
		}
		s.skippedKnowledge[trimmed] = true
	}
	if trimmed := strings.TrimSpace(sourceRowID); trimmed != "" {
		if s.skippedEntryRows == nil {
			s.skippedEntryRows = map[string]bool{}
		}
		s.skippedEntryRows[trimmed] = true
	}
}

// knowledgeSkipped reports whether a legacy memory entry was left out of this
// run, by its knowledge id or by its legacy row id.
func (s *session) knowledgeSkipped(knowledgeID, sourceRowID string) bool {
	if trimmed := strings.TrimSpace(knowledgeID); trimmed != "" && s.skippedKnowledge[trimmed] {
		return true
	}
	if trimmed := strings.TrimSpace(sourceRowID); trimmed != "" && s.skippedEntryRows[trimmed] {
		return true
	}
	return false
}

// projectDetails reads one destination project. The projects this run created or
// aligned answer first, so a dry run resolves a row it did not write.
func (s *session) projectDetails(ctx context.Context, projectID string) (projectTarget, error) {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" {
		return projectTarget{}, nil
	}
	if known, ok := s.projects[trimmed]; ok {
		return known, nil
	}
	var (
		domainID  sql.NullString
		name      sql.NullString
		commonDir sql.NullString
		rootPath  sql.NullString
	)
	err := s.queryRow(ctx,
		"SELECT domain_id, name, common_dir, root_path FROM "+quoteIdent(projectsTableName)+
			" WHERE project_id = ?", trimmed,
	).Scan(&domainID, &name, &commonDir, &rootPath)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return projectTarget{}, nil
	case err != nil:
		// A dry run may read a target that was never imported into, so the
		// projects table does not exist yet.
		if s.dryRun && missingTable(err) {
			return projectTarget{}, nil
		}
		return projectTarget{}, fmt.Errorf("migrate: read project %q: %w", trimmed, err)
	}
	return projectTarget{
		id:        trimmed,
		domainID:  domainID.String,
		name:      name.String,
		commonDir: normalizeProjectPath(commonDir.String),
		rootPath:  normalizeProjectPath(rootPath.String),
		existing:  true,
	}, nil
}

// projectByPath finds the destination project registered at the same directory,
// so a legacy database that spelled a project differently still merges into the
// project the target already knows.
func (s *session) projectByPath(ctx context.Context, commonDir, rootPath string) (projectTarget, error) {
	if commonDir == "" && rootPath == "" {
		return projectTarget{}, nil
	}
	candidates := make([]projectTarget, 0, len(s.projects)+4)
	for _, known := range s.projects {
		candidates = append(candidates, known)
	}
	rows, err := s.query(ctx,
		"SELECT project_id, name, common_dir, root_path FROM "+quoteIdent(projectsTableName)+" ORDER BY project_id")
	switch {
	case err == nil:
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id     string
				name   sql.NullString
				common sql.NullString
				root   sql.NullString
			)
			if err := rows.Scan(&id, &name, &common, &root); err != nil {
				return projectTarget{}, fmt.Errorf("migrate: scan project directories: %w", err)
			}
			candidates = append(candidates, projectTarget{
				id:        id,
				name:      name.String,
				commonDir: normalizeProjectPath(common.String),
				rootPath:  normalizeProjectPath(root.String),
				existing:  true,
			})
		}
		if err := rows.Err(); err != nil {
			return projectTarget{}, fmt.Errorf("migrate: read project directories: %w", err)
		}
	case s.dryRun && (errors.Is(err, sql.ErrNoRows) || missingTable(err)):
		// A dry run without a usable target only knows the projects this run
		// already planned.
	case err != nil:
		return projectTarget{}, fmt.Errorf("migrate: read project directories: %w", err)
	}
	for _, candidate := range candidates {
		if candidate.id == "" {
			continue
		}
		candidate.existing = true
		if commonDir != "" && candidate.commonDir == commonDir {
			return candidate, nil
		}
		if rootPath != "" && candidate.rootPath == rootPath {
			return candidate, nil
		}
	}
	return projectTarget{}, nil
}

// resolveProjectTarget finds the destination row a legacy project belongs to:
// the row an earlier run mapped it to, a row with the same identifier, or a row
// registered at the same directories. A project the target does not know is
// reported as a new target that the caller creates.
func (s *session) resolveProjectTarget(ctx context.Context, sourceTable string, source projectRow) (projectTarget, error) {
	if mapped, ok, err := s.lookupMapping(ctx, sourceTable, source.sourceID); err != nil {
		return projectTarget{}, err
	} else if ok {
		details, err := s.projectDetails(ctx, mapped.targetID)
		if err != nil {
			return projectTarget{}, err
		}
		details.id = mapped.targetID
		details.existing = true
		return fillProjectTarget(details, source), nil
	}
	details, err := s.projectDetails(ctx, source.sourceID)
	if err != nil {
		return projectTarget{}, err
	}
	if details.existing {
		return fillProjectTarget(details, source), nil
	}
	byPath, err := s.projectByPath(ctx, source.commonDir, source.rootPath)
	if err != nil {
		return projectTarget{}, err
	}
	if byPath.existing {
		return byPath, nil
	}
	return projectTarget{
		id:        source.sourceID,
		name:      source.name,
		commonDir: source.commonDir,
		rootPath:  source.rootPath,
	}, nil
}

// fillProjectTarget completes a destination project with the legacy values it
// did not carry, so filter checks and events still see a whole project.
func fillProjectTarget(target projectTarget, source projectRow) projectTarget {
	if target.id == "" {
		target.id = source.sourceID
	}
	if target.name == "" {
		target.name = source.name
	}
	if target.commonDir == "" {
		target.commonDir = source.commonDir
	}
	if target.rootPath == "" {
		target.rootPath = source.rootPath
	}
	return target
}

// projectMatchesFilters reports whether one of the --project filters names the
// project, by identifier, name or registered directory, on either side of the
// migration. A run without filters names every project.
func (s *session) projectMatchesFilters(source projectRow, target projectTarget) bool {
	if len(s.opts.ProjectFilters) == 0 {
		return true
	}
	candidates := []string{
		source.sourceID, source.name, source.commonDir, source.rootPath,
		target.id, target.name, target.commonDir, target.rootPath,
	}
	for _, filter := range s.opts.ProjectFilters {
		wanted := strings.ToLower(strings.TrimSpace(filter))
		if wanted == "" {
			continue
		}
		wantedPath := strings.ToLower(normalizeProjectPath(filter))
		for _, candidate := range candidates {
			trimmed := strings.TrimSpace(candidate)
			if trimmed == "" {
				continue
			}
			if strings.ToLower(trimmed) == wanted {
				return true
			}
			if wantedPath != "" && strings.ToLower(normalizeProjectPath(trimmed)) == wantedPath {
				return true
			}
		}
	}
	return false
}

// projectSkipReason explains why a legacy project is left out of this run, and
// returns an empty string when the project is imported or aligned.
func (s *session) projectSkipReason(source projectRow, target projectTarget) string {
	if s.opts.ExistingProjectsOnly && !target.existing {
		return fmt.Sprintf("the target database has no project registered at %q or %q",
			source.commonDir, source.rootPath)
	}
	if !s.projectMatchesFilters(source, target) {
		return "no --project filter names it"
	}
	return ""
}

// projectRowsSelected reports whether rows attributed to projectID belong to
// this run. A run without a project filter imports everything, and a row that
// names no project at all is never dropped here: each importer keeps its own
// rule for rows without a project.
func (s *session) projectRowsSelected(ctx context.Context, projectID string) (bool, error) {
	if !s.projectFilterActive() {
		return true, nil
	}
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" {
		return true, nil
	}
	if s.selectedProjects[trimmed] {
		return true, nil
	}
	if len(s.opts.ProjectFilters) == 0 {
		// --existing-only alone also accepts a project the target knows even
		// when the legacy database never described it.
		return s.exists(ctx, projectsTableName, "project_id", trimmed)
	}
	return false, nil
}
