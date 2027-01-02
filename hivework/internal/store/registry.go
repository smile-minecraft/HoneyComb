package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Event kinds emitted by the registry operations.
const (
	EventDomainCreated     = "domain.created"
	EventDomainUpdated     = "domain.updated"
	EventProjectRegistered = "project.registered"
	EventProjectUpdated    = "project.updated"
	EventProjectRemoved    = "project.removed"
	EventWorktreeUpserted  = "worktree.upserted"
	EventWorktreeRemoved   = "worktree.removed"
)

// registryActor is recorded as the actor of events emitted by registry writes,
// which carry no caller identity of their own.
const registryActor = "store"

// Domain is a collaboration domain that groups projects.
type Domain struct {
	DomainID    string
	Slug        string
	Name        string
	Description string
	BotProfile  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Project is a git repository registered with a domain.
type Project struct {
	ProjectID   string
	DomainID    string
	CommonDir   string
	RootPath    string
	Name        string
	LeadProfile string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	LastSeenAt  time.Time
}

// Worktree is a working tree of a registered project.
type Worktree struct {
	ProjectID    string
	WorktreePath string
	BranchName   string
	GitDir       string
	CreatedAt    time.Time
	LastSeenAt   time.Time
}

type domainEvent struct {
	DomainID string `json:"domain_id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
}

type projectEvent struct {
	ProjectID string `json:"project_id"`
	DomainID  string `json:"domain_id"`
	CommonDir string `json:"common_dir"`
	RootPath  string `json:"root_path"`
	Name      string `json:"name"`
}

type worktreeEvent struct {
	ProjectID    string `json:"project_id"`
	WorktreePath string `json:"worktree_path"`
	BranchName   string `json:"branch_name"`
}

// EnsureDomain inserts a domain, or refreshes it when domain_id already
// exists, and emits domain.created or domain.updated in the same transaction.
//
// The returned Domain is the stored row: on update, created_at is preserved.
func (s *Store) EnsureDomain(ctx context.Context, d Domain) (Domain, error) {
	if err := validateDomain(d); err != nil {
		return Domain{}, err
	}

	var stored Domain
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		owner, err := domainIDBySlug(ctx, tx, d.Slug)
		switch {
		case err == nil && owner != d.DomainID:
			return fmt.Errorf("%w: slug %q already belongs to domain %q", ErrConflict, d.Slug, owner)
		case err != nil && !errors.Is(err, ErrNotFound):
			return err
		}

		now, stamp := nowStamp()
		var createdText string
		err = tx.QueryRowContext(ctx, `SELECT created_at FROM domains WHERE domain_id = ?`, d.DomainID).Scan(&createdText)
		switch {
		case err == nil:
			created, parseErr := parseTime(createdText)
			if parseErr != nil {
				return parseErr
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE domains
				SET slug = ?, name = ?, description = ?, bot_profile = ?, updated_at = ?
				WHERE domain_id = ?
			`, d.Slug, d.Name, d.Description, d.BotProfile, stamp, d.DomainID); err != nil {
				return fmt.Errorf("store: update domain %q: %w", d.DomainID, err)
			}
			stored = Domain{
				DomainID:    d.DomainID,
				Slug:        d.Slug,
				Name:        d.Name,
				Description: d.Description,
				BotProfile:  d.BotProfile,
				CreatedAt:   created,
				UpdatedAt:   now,
			}
			return s.appendRegistryEvent(ctx, tx, EventDomainUpdated, d.DomainID, "", domainEvent{
				DomainID: d.DomainID,
				Slug:     d.Slug,
				Name:     d.Name,
			})
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO domains (domain_id, slug, name, description, bot_profile, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, d.DomainID, d.Slug, d.Name, d.Description, d.BotProfile, stamp, stamp); err != nil {
				return fmt.Errorf("store: insert domain %q: %w", d.DomainID, err)
			}
			stored = Domain{
				DomainID:    d.DomainID,
				Slug:        d.Slug,
				Name:        d.Name,
				Description: d.Description,
				BotProfile:  d.BotProfile,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			return s.appendRegistryEvent(ctx, tx, EventDomainCreated, d.DomainID, "", domainEvent{
				DomainID: d.DomainID,
				Slug:     d.Slug,
				Name:     d.Name,
			})
		default:
			return fmt.Errorf("store: load domain %q: %w", d.DomainID, err)
		}
	})
	if err != nil {
		return Domain{}, err
	}
	return stored, nil
}

// GetDomain loads one domain by id.
func (s *Store) GetDomain(ctx context.Context, domainID string) (Domain, error) {
	if strings.TrimSpace(domainID) == "" {
		return Domain{}, fmt.Errorf("%w: domain_id is required", ErrInvalidArgument)
	}
	row := s.readDB.QueryRowContext(ctx, `
		SELECT domain_id, slug, name, description, bot_profile, created_at, updated_at
		FROM domains
		WHERE domain_id = ?
	`, domainID)
	domain, err := scanDomain(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Domain{}, fmt.Errorf("%w: domain %q", ErrNotFound, domainID)
		}
		return Domain{}, fmt.Errorf("store: get domain %q: %w", domainID, err)
	}
	return domain, nil
}

// ListDomains returns every domain ordered by slug.
func (s *Store) ListDomains(ctx context.Context) ([]Domain, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT domain_id, slug, name, description, bot_profile, created_at, updated_at
		FROM domains
		ORDER BY slug ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("store: list domains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var domains []Domain
	for rows.Next() {
		domain, err := scanDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan domain: %w", err)
		}
		domains = append(domains, domain)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list domains: %w", err)
	}
	return domains, nil
}

// RegisterProject inserts a project, or refreshes the existing row with the
// same project_id, and emits project.registered or project.updated in the same
// transaction. The project must belong to a domain that already exists.
func (s *Store) RegisterProject(ctx context.Context, p Project) (Project, error) {
	if err := validateProject(p); err != nil {
		return Project{}, err
	}

	var stored Project
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := ensureDomainExists(ctx, tx, p.DomainID); err != nil {
			return err
		}
		owner, err := projectIDByCommonDir(ctx, tx, p.CommonDir)
		switch {
		case err == nil && owner != p.ProjectID:
			return fmt.Errorf("%w: common_dir %q already belongs to project %q", ErrConflict, p.CommonDir, owner)
		case err != nil && !errors.Is(err, ErrNotFound):
			return err
		}

		now, stamp := nowStamp()
		seen := p.LastSeenAt.UTC().Truncate(time.Microsecond)
		if seen.IsZero() {
			seen = now
		}
		seenStamp := formatTime(seen)

		var createdText string
		err = tx.QueryRowContext(ctx, `SELECT created_at FROM projects WHERE project_id = ?`, p.ProjectID).Scan(&createdText)
		switch {
		case err == nil:
			created, parseErr := parseTime(createdText)
			if parseErr != nil {
				return parseErr
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE projects
				SET domain_id = ?, common_dir = ?, root_path = ?, name = ?, lead_profile = ?,
					updated_at = ?, last_seen_at = ?
				WHERE project_id = ?
			`, p.DomainID, p.CommonDir, p.RootPath, p.Name, p.LeadProfile, stamp, seenStamp, p.ProjectID); err != nil {
				return fmt.Errorf("store: update project %q: %w", p.ProjectID, err)
			}
			stored = Project{
				ProjectID:   p.ProjectID,
				DomainID:    p.DomainID,
				CommonDir:   p.CommonDir,
				RootPath:    p.RootPath,
				Name:        p.Name,
				LeadProfile: p.LeadProfile,
				CreatedAt:   created,
				UpdatedAt:   now,
				LastSeenAt:  seen,
			}
			return s.appendRegistryEvent(ctx, tx, EventProjectUpdated, p.DomainID, p.ProjectID, projectEvent{
				ProjectID: p.ProjectID,
				DomainID:  p.DomainID,
				CommonDir: p.CommonDir,
				RootPath:  p.RootPath,
				Name:      p.Name,
			})
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO projects (
					project_id, domain_id, common_dir, root_path, name, lead_profile,
					created_at, updated_at, last_seen_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, p.ProjectID, p.DomainID, p.CommonDir, p.RootPath, p.Name, p.LeadProfile, stamp, stamp, seenStamp); err != nil {
				return fmt.Errorf("store: insert project %q: %w", p.ProjectID, err)
			}
			stored = Project{
				ProjectID:   p.ProjectID,
				DomainID:    p.DomainID,
				CommonDir:   p.CommonDir,
				RootPath:    p.RootPath,
				Name:        p.Name,
				LeadProfile: p.LeadProfile,
				CreatedAt:   now,
				UpdatedAt:   now,
				LastSeenAt:  seen,
			}
			return s.appendRegistryEvent(ctx, tx, EventProjectRegistered, p.DomainID, p.ProjectID, projectEvent{
				ProjectID: p.ProjectID,
				DomainID:  p.DomainID,
				CommonDir: p.CommonDir,
				RootPath:  p.RootPath,
				Name:      p.Name,
			})
		default:
			return fmt.Errorf("store: load project %q: %w", p.ProjectID, err)
		}
	})
	if err != nil {
		return Project{}, err
	}
	return stored, nil
}

// GetProject loads one project by id.
func (s *Store) GetProject(ctx context.Context, projectID string) (Project, error) {
	if strings.TrimSpace(projectID) == "" {
		return Project{}, fmt.Errorf("%w: project_id is required", ErrInvalidArgument)
	}
	row := s.readDB.QueryRowContext(ctx, `
		SELECT project_id, domain_id, common_dir, root_path, name, lead_profile,
			created_at, updated_at, last_seen_at
		FROM projects
		WHERE project_id = ?
	`, projectID)
	project, err := scanProject(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, fmt.Errorf("%w: project %q", ErrNotFound, projectID)
		}
		return Project{}, fmt.Errorf("store: get project %q: %w", projectID, err)
	}
	return project, nil
}

// RemoveProject unregisters one project from the database and emits
// project.removed in the same transaction. It never deletes or modifies any
// source files or directories on disk.
func (s *Store) RemoveProject(ctx context.Context, projectID string) (Project, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return Project{}, fmt.Errorf("%w: project_id is required", ErrInvalidArgument)
	}

	var removed Project
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `
			SELECT project_id, domain_id, common_dir, root_path, name, lead_profile,
				created_at, updated_at, last_seen_at
			FROM projects
			WHERE project_id = ?
		`, projectID)
		existing, err := scanProject(row)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: project %q", ErrNotFound, projectID)
			}
			return fmt.Errorf("store: load project %q: %w", projectID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE project_id = ?`, projectID); err != nil {
			return fmt.Errorf("store: delete project %q: %w", projectID, err)
		}
		removed = existing
		return s.appendRegistryEvent(ctx, tx, EventProjectRemoved, existing.DomainID, existing.ProjectID, projectEvent{
			ProjectID: existing.ProjectID,
			DomainID:  existing.DomainID,
			CommonDir: existing.CommonDir,
			RootPath:  existing.RootPath,
			Name:      existing.Name,
		})
	})
	if err != nil {
		return Project{}, err
	}
	return removed, nil
}

// ListProjects returns every project ordered by creation time, then by id.
func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	return s.listProjects(ctx, `
		SELECT project_id, domain_id, common_dir, root_path, name, lead_profile,
			created_at, updated_at, last_seen_at
		FROM projects
		ORDER BY created_at ASC, project_id ASC
	`)
}

// ListProjectsByDomain returns the projects of one domain ordered by creation
// time, then by id.
func (s *Store) ListProjectsByDomain(ctx context.Context, domainID string) ([]Project, error) {
	if strings.TrimSpace(domainID) == "" {
		return nil, fmt.Errorf("%w: domain_id is required", ErrInvalidArgument)
	}
	return s.listProjects(ctx, `
		SELECT project_id, domain_id, common_dir, root_path, name, lead_profile,
			created_at, updated_at, last_seen_at
		FROM projects
		WHERE domain_id = ?
		ORDER BY created_at ASC, project_id ASC
	`, domainID)
}

func (s *Store) listProjects(ctx context.Context, query string, args ...any) ([]Project, error) {
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var projects []Project
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan project: %w", err)
		}
		projects = append(projects, project)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
	}
	return projects, nil
}

// UpsertWorktree inserts or refreshes a worktree of projectID and emits
// worktree.upserted in the same transaction. The project must already exist,
// and a worktree path belongs to exactly one project.
func (s *Store) UpsertWorktree(ctx context.Context, w Worktree) (Worktree, error) {
	if err := validateWorktree(w); err != nil {
		return Worktree{}, err
	}

	var stored Worktree
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := ensureProjectExists(ctx, tx, w.ProjectID); err != nil {
			return err
		}
		owner, err := worktreeProjectByPath(ctx, tx, w.WorktreePath)
		switch {
		case err == nil && owner != w.ProjectID:
			return fmt.Errorf("%w: worktree %q already belongs to project %q", ErrConflict, w.WorktreePath, owner)
		case err != nil && !errors.Is(err, ErrNotFound):
			return err
		}

		now, stamp := nowStamp()
		seen := w.LastSeenAt.UTC().Truncate(time.Microsecond)
		if seen.IsZero() {
			seen = now
		}
		seenStamp := formatTime(seen)

		var createdText string
		err = tx.QueryRowContext(ctx, `
			SELECT created_at FROM project_worktrees
			WHERE project_id = ? AND worktree_path = ?
		`, w.ProjectID, w.WorktreePath).Scan(&createdText)
		switch {
		case err == nil:
			created, parseErr := parseTime(createdText)
			if parseErr != nil {
				return parseErr
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE project_worktrees
				SET branch_name = ?, git_dir = ?, last_seen_at = ?
				WHERE project_id = ? AND worktree_path = ?
			`, w.BranchName, w.GitDir, seenStamp, w.ProjectID, w.WorktreePath); err != nil {
				return fmt.Errorf("store: update worktree %q: %w", w.WorktreePath, err)
			}
			stored = Worktree{
				ProjectID:    w.ProjectID,
				WorktreePath: w.WorktreePath,
				BranchName:   w.BranchName,
				GitDir:       w.GitDir,
				CreatedAt:    created,
				LastSeenAt:   seen,
			}
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO project_worktrees (
					project_id, worktree_path, branch_name, git_dir, created_at, last_seen_at
				) VALUES (?, ?, ?, ?, ?, ?)
			`, w.ProjectID, w.WorktreePath, w.BranchName, w.GitDir, stamp, seenStamp); err != nil {
				return fmt.Errorf("store: insert worktree %q: %w", w.WorktreePath, err)
			}
			stored = Worktree{
				ProjectID:    w.ProjectID,
				WorktreePath: w.WorktreePath,
				BranchName:   w.BranchName,
				GitDir:       w.GitDir,
				CreatedAt:    now,
				LastSeenAt:   seen,
			}
		default:
			return fmt.Errorf("store: load worktree %q: %w", w.WorktreePath, err)
		}

		return s.appendRegistryEvent(ctx, tx, EventWorktreeUpserted, "", w.ProjectID, worktreeEvent{
			ProjectID:    w.ProjectID,
			WorktreePath: w.WorktreePath,
			BranchName:   w.BranchName,
		})
	})
	if err != nil {
		return Worktree{}, err
	}
	return stored, nil
}

// ListWorktrees returns the worktrees of one project ordered by path.
func (s *Store) ListWorktrees(ctx context.Context, projectID string) ([]Worktree, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, fmt.Errorf("%w: project_id is required", ErrInvalidArgument)
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT project_id, worktree_path, branch_name, git_dir, created_at, last_seen_at
		FROM project_worktrees
		WHERE project_id = ?
		ORDER BY worktree_path ASC
	`, projectID)
	if err != nil {
		return nil, fmt.Errorf("store: list worktrees: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var worktrees []Worktree
	for rows.Next() {
		w, err := scanWorktree(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan worktree: %w", err)
		}
		worktrees = append(worktrees, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list worktrees: %w", err)
	}
	return worktrees, nil
}

// DeleteWorktree removes one worktree and emits worktree.removed in the same
// transaction. Deleting an unknown worktree reports ErrNotFound.
func (s *Store) DeleteWorktree(ctx context.Context, projectID, worktreePath string) error {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(worktreePath) == "" {
		return fmt.Errorf("%w: project_id and worktree_path are required", ErrInvalidArgument)
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			DELETE FROM project_worktrees
			WHERE project_id = ? AND worktree_path = ?
		`, projectID, worktreePath)
		if err != nil {
			return fmt.Errorf("store: delete worktree %q: %w", worktreePath, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: delete worktree %q: %w", worktreePath, err)
		}
		if affected == 0 {
			return fmt.Errorf("%w: worktree %q of project %q", ErrNotFound, worktreePath, projectID)
		}
		return s.appendRegistryEvent(ctx, tx, EventWorktreeRemoved, "", projectID, worktreeEvent{
			ProjectID:    projectID,
			WorktreePath: worktreePath,
		})
	})
}

// appendRegistryEvent writes a registry event into the caller's transaction.
func (s *Store) appendRegistryEvent(ctx context.Context, tx *sql.Tx, kind, domainID, projectID string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("store: encode %s payload: %w", kind, err)
	}
	ev := EventRecord{
		DomainID:  domainID,
		ProjectID: projectID,
		Kind:      kind,
		Actor:     registryActor,
		Payload:   string(raw),
	}
	return s.AppendEventTx(ctx, tx, &ev)
}

func validateDomain(d Domain) error {
	if strings.TrimSpace(d.DomainID) == "" {
		return fmt.Errorf("%w: domain_id is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(d.Slug) == "" {
		return fmt.Errorf("%w: slug is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidArgument)
	}
	return nil
}

func validateProject(p Project) error {
	switch {
	case strings.TrimSpace(p.ProjectID) == "":
		return fmt.Errorf("%w: project_id is required", ErrInvalidArgument)
	case strings.TrimSpace(p.DomainID) == "":
		return fmt.Errorf("%w: domain_id is required", ErrInvalidArgument)
	case strings.TrimSpace(p.CommonDir) == "":
		return fmt.Errorf("%w: common_dir is required", ErrInvalidArgument)
	case strings.TrimSpace(p.RootPath) == "":
		return fmt.Errorf("%w: root_path is required", ErrInvalidArgument)
	case strings.TrimSpace(p.Name) == "":
		return fmt.Errorf("%w: name is required", ErrInvalidArgument)
	}
	return nil
}

func validateWorktree(w Worktree) error {
	switch {
	case strings.TrimSpace(w.ProjectID) == "":
		return fmt.Errorf("%w: project_id is required", ErrInvalidArgument)
	case strings.TrimSpace(w.WorktreePath) == "":
		return fmt.Errorf("%w: worktree_path is required", ErrInvalidArgument)
	}
	return nil
}

func ensureDomainExists(ctx context.Context, tx *sql.Tx, domainID string) error {
	var found string
	err := tx.QueryRowContext(ctx, `SELECT domain_id FROM domains WHERE domain_id = ?`, domainID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: domain %q", ErrNotFound, domainID)
	}
	if err != nil {
		return fmt.Errorf("store: load domain %q: %w", domainID, err)
	}
	return nil
}

func ensureProjectExists(ctx context.Context, tx *sql.Tx, projectID string) error {
	var found string
	err := tx.QueryRowContext(ctx, `SELECT project_id FROM projects WHERE project_id = ?`, projectID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: project %q", ErrNotFound, projectID)
	}
	if err != nil {
		return fmt.Errorf("store: load project %q: %w", projectID, err)
	}
	return nil
}

func domainIDBySlug(ctx context.Context, tx *sql.Tx, slug string) (string, error) {
	var domainID string
	err := tx.QueryRowContext(ctx, `SELECT domain_id FROM domains WHERE slug = ?`, slug).Scan(&domainID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: domain with slug %q", ErrNotFound, slug)
	}
	if err != nil {
		return "", fmt.Errorf("store: load domain by slug %q: %w", slug, err)
	}
	return domainID, nil
}

func projectIDByCommonDir(ctx context.Context, tx *sql.Tx, commonDir string) (string, error) {
	var projectID string
	err := tx.QueryRowContext(ctx, `SELECT project_id FROM projects WHERE common_dir = ?`, commonDir).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: project with common_dir %q", ErrNotFound, commonDir)
	}
	if err != nil {
		return "", fmt.Errorf("store: load project by common_dir %q: %w", commonDir, err)
	}
	return projectID, nil
}

func worktreeProjectByPath(ctx context.Context, tx *sql.Tx, path string) (string, error) {
	var projectID string
	err := tx.QueryRowContext(ctx, `SELECT project_id FROM project_worktrees WHERE worktree_path = ?`, path).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: worktree at %q", ErrNotFound, path)
	}
	if err != nil {
		return "", fmt.Errorf("store: load worktree by path %q: %w", path, err)
	}
	return projectID, nil
}

func scanDomain(row rowScanner) (Domain, error) {
	var (
		d                    Domain
		createdAt, updatedAt string
	)
	if err := row.Scan(
		&d.DomainID,
		&d.Slug,
		&d.Name,
		&d.Description,
		&d.BotProfile,
		&createdAt,
		&updatedAt,
	); err != nil {
		return Domain{}, err
	}
	var err error
	if d.CreatedAt, err = parseTime(createdAt); err != nil {
		return Domain{}, err
	}
	if d.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return Domain{}, err
	}
	return d, nil
}

func scanProject(row rowScanner) (Project, error) {
	var (
		p                                Project
		createdAt, updatedAt, lastSeenAt string
	)
	if err := row.Scan(
		&p.ProjectID,
		&p.DomainID,
		&p.CommonDir,
		&p.RootPath,
		&p.Name,
		&p.LeadProfile,
		&createdAt,
		&updatedAt,
		&lastSeenAt,
	); err != nil {
		return Project{}, err
	}
	var err error
	if p.CreatedAt, err = parseTime(createdAt); err != nil {
		return Project{}, err
	}
	if p.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return Project{}, err
	}
	if p.LastSeenAt, err = parseTime(lastSeenAt); err != nil {
		return Project{}, err
	}
	return p, nil
}

func scanWorktree(row rowScanner) (Worktree, error) {
	var (
		w                     Worktree
		createdAt, lastSeenAt string
	)
	if err := row.Scan(
		&w.ProjectID,
		&w.WorktreePath,
		&w.BranchName,
		&w.GitDir,
		&createdAt,
		&lastSeenAt,
	); err != nil {
		return Worktree{}, err
	}
	var err error
	if w.CreatedAt, err = parseTime(createdAt); err != nil {
		return Worktree{}, err
	}
	if w.LastSeenAt, err = parseTime(lastSeenAt); err != nil {
		return Worktree{}, err
	}
	return w, nil
}
