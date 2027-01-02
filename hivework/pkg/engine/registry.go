package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// EnsureDomain creates or updates a domain and returns the stored row.
//
// The domain id is derived from the slug when the caller leaves it empty, so a
// host can register a domain by name alone.
func (e *engine) EnsureDomain(ctx context.Context, in EnsureDomainInput) (Domain, error) {
	slug := strings.TrimSpace(in.Slug)
	if slug == "" {
		return Domain{}, fmt.Errorf("engine: domain slug is required")
	}
	domainID := strings.TrimSpace(in.DomainID)
	if domainID == "" {
		domainID = "dom-" + slug
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = slug
	}
	stored, err := e.store.EnsureDomain(ctx, domainToStore(EnsureDomainInput{
		DomainID:    domainID,
		Slug:        slug,
		Name:        name,
		Description: in.Description,
		BotProfile:  in.BotProfile,
	}))
	if err != nil {
		return Domain{}, err
	}
	return domainFromStore(stored), nil
}

// ListDomains returns every registered domain.
func (e *engine) ListDomains(ctx context.Context) ([]Domain, error) {
	stored, err := e.store.ListDomains(ctx)
	if err != nil {
		return nil, err
	}
	domains := make([]Domain, 0, len(stored))
	for _, domain := range stored {
		domains = append(domains, domainFromStore(domain))
	}
	return domains, nil
}

// RegisterProject registers a git repository under a domain. The project id is
// derived from the name when the caller leaves it empty.
func (e *engine) RegisterProject(ctx context.Context, in RegisterProjectInput) (Project, error) {
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" {
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return Project{}, fmt.Errorf("engine: project name or id is required")
		}
		projectID = "proj-" + name
	}
	stored, err := e.store.RegisterProject(ctx, store.Project{
		ProjectID:   projectID,
		DomainID:    in.DomainID,
		CommonDir:   in.CommonDir,
		RootPath:    in.RootPath,
		Name:        in.Name,
		LeadProfile: in.LeadProfile,
	})
	if err != nil {
		return Project{}, err
	}
	return projectFromStore(stored), nil
}

// RemoveProject unregisters a project from the database without touching any
// files on disk.
func (e *engine) RemoveProject(ctx context.Context, in RemoveProjectInput) (Project, error) {
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" {
		return Project{}, fmt.Errorf("engine: project id is required")
	}
	removed, err := e.store.RemoveProject(ctx, projectID)
	if err != nil {
		return Project{}, err
	}
	return projectFromStore(removed), nil
}

// ListProjects returns every registered project.
func (e *engine) ListProjects(ctx context.Context) ([]Project, error) {
	stored, err := e.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	projects := make([]Project, 0, len(stored))
	for _, project := range stored {
		projects = append(projects, projectFromStore(project))
	}
	return projects, nil
}

// RegisterWorktree records the worktree allocated to a project for isolated
// agent work.
func (e *engine) RegisterWorktree(ctx context.Context, in RegisterWorktreeInput) (Worktree, error) {
	stored, err := e.store.UpsertWorktree(ctx, store.Worktree{
		ProjectID:    in.ProjectID,
		WorktreePath: in.WorktreePath,
		BranchName:   in.BranchName,
		GitDir:       in.GitDir,
	})
	if err != nil {
		return Worktree{}, err
	}
	return worktreeFromStore(stored), nil
}
