package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source identifies the root a plugin was discovered in.
type Source string

// Plugin sources, ordered from least to most privileged.
const (
	// SourceUser is ~/.honeycomb/plugins/<id>, owned by the local user.
	SourceUser Source = "user"
	// SourceProject is <project>/.honeycomb/plugins/<id>, gated by trust.
	SourceProject Source = "project"
)

// trustFileName is the file inside ~/.honeycomb that stores trusted workspaces.
const trustFileName = "plugin-trust.json"

// ProjectPluginsDir returns the plugin directory of a workspace.
func ProjectPluginsDir(projectPath string) string {
	return filepath.Join(projectPath, ".honeycomb", "plugins")
}

// DefaultUserRoot returns ~/.honeycomb/plugins.
func DefaultUserRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("plugins: locating the user home directory: %w", err)
	}
	return filepath.Join(home, ".honeycomb", "plugins"), nil
}

// DefaultTrustPath returns ~/.honeycomb/plugin-trust.json.
func DefaultTrustPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("plugins: locating the user home directory: %w", err)
	}
	return filepath.Join(home, ".honeycomb", trustFileName), nil
}

// TrustStore records the workspaces a user explicitly trusted for project
// plugins. Trust is never inferred from file ownership, a checkout location, or
// a previous run: a workspace stays untrusted until ApproveWorkspace records a
// decision, and every decision can be revoked.
type TrustStore struct {
	mu       sync.RWMutex
	path     string
	approved map[string]time.Time
}

// trustDocument is the on-disk shape of a trust store.
type trustDocument struct {
	Version  int               `json:"version"`
	Approved map[string]string `json:"approved"`
}

// NewTrustStore returns an in-memory trust store that trusts no workspace.
func NewTrustStore() *TrustStore {
	return &TrustStore{approved: make(map[string]time.Time)}
}

// LoadTrustStore reads the trust file at path and returns the recorded
// approvals. A missing file yields an empty store; a corrupt file is an error so
// that a damaged store never silently widens trust.
func LoadTrustStore(path string) (*TrustStore, error) {
	store := &TrustStore{path: path, approved: make(map[string]time.Time)}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("plugins: reading trust store %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return store, nil
	}
	var doc trustDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("plugins: decoding trust store %s: %w", path, err)
	}
	for workspace, stamp := range doc.Approved {
		canonical, err := canonicalWorkspacePath(workspace)
		if err != nil {
			continue
		}
		recorded, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			recorded = time.Time{}
		}
		store.approved[canonical] = recorded
	}
	return store, nil
}

// Path reports the file the store persists to, empty for an in-memory store.
func (s *TrustStore) Path() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}

// ApproveWorkspace records an explicit user decision to trust the project
// plugins of projectPath and persists the store when it has a backing file.
func (s *TrustStore) ApproveWorkspace(projectPath string) error {
	canonical, err := canonicalWorkspacePath(projectPath)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.approved[canonical] = time.Now().UTC()
	s.mu.Unlock()
	return s.Save()
}

// RevokeWorkspace withdraws a previous approval.
func (s *TrustStore) RevokeWorkspace(projectPath string) error {
	canonical, err := canonicalWorkspacePath(projectPath)
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.approved, canonical)
	s.mu.Unlock()
	return s.Save()
}

// IsWorkspaceTrusted reports whether projectPath was approved explicitly.
func (s *TrustStore) IsWorkspaceTrusted(projectPath string) bool {
	if s == nil || strings.TrimSpace(projectPath) == "" {
		return false
	}
	canonical, err := canonicalWorkspacePath(projectPath)
	if err != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.approved[canonical]
	return ok
}

// ApprovedWorkspaces lists the trusted workspaces in sorted order.
func (s *TrustStore) ApprovedWorkspaces() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.approved))
	for workspace := range s.approved {
		out = append(out, workspace)
	}
	sort.Strings(out)
	return out
}

// Save writes the approved workspaces to the backing file. An in-memory store
// without a path does nothing.
func (s *TrustStore) Save() error {
	s.mu.RLock()
	path := s.path
	if path == "" {
		s.mu.RUnlock()
		return nil
	}
	doc := trustDocument{Version: 1, Approved: make(map[string]string, len(s.approved))}
	for workspace, stamp := range s.approved {
		doc.Approved[workspace] = stamp.UTC().Format(time.RFC3339Nano)
	}
	s.mu.RUnlock()

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("plugins: encoding trust store: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("plugins: creating trust store directory: %w", err)
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, append(encoded, '\n'), 0o600); err != nil {
		return fmt.Errorf("plugins: writing trust store: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("plugins: replacing trust store: %w", err)
	}
	return nil
}

// canonicalWorkspacePath resolves a workspace path to a stable identity so that
// trusting a symlinked checkout trusts the same directory.
func canonicalWorkspacePath(projectPath string) (string, error) {
	trimmed := strings.TrimSpace(projectPath)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty workspace path", ErrWorkspaceNotTrusted)
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("plugins: resolving workspace path %s: %w", trimmed, err)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved, nil
	}
	return filepath.Clean(absolute), nil
}

// Candidate is one plugin directory that parsed cleanly.
type Candidate struct {
	// ID is the manifest id, which must equal the directory name.
	ID string
	// Source is the root the plugin was found in.
	Source Source
	// Dir is the absolute plugin directory.
	Dir string
	// Manifest is the validated descriptor.
	Manifest *Manifest
	// Trusted reports whether the host may load the plugin.
	Trusted bool
}

// Rejection records why one plugin directory was not offered to the host.
type Rejection struct {
	// Path is the plugin.toml path or directory that was refused.
	Path string `json:"path"`
	// ID is the plugin id when the manifest declared one.
	ID string `json:"id,omitempty"`
	// Reason is the operator-facing explanation.
	Reason string `json:"reason"`
	// Err is the underlying error, when one exists.
	Err error `json:"-"`
}

// Error implements the error interface so a rejection can be returned as one.
func (r Rejection) Error() string {
	if r.ID != "" {
		return fmt.Sprintf("plugins: rejected %s (%s): %s", r.ID, r.Path, r.Reason)
	}
	return fmt.Sprintf("plugins: rejected %s: %s", r.Path, r.Reason)
}

// Unwrap exposes the underlying error to errors.Is and errors.As.
func (r Rejection) Unwrap() error { return r.Err }

// DiscoveryResult collects everything one scan found.
type DiscoveryResult struct {
	// Plugins are the accepted candidates in scan order.
	Plugins []Candidate
	// Rejected explains every directory that was skipped.
	Rejected []Rejection
}

// Discoverer scans the user and project plugin roots. Project plugins remain
// untrusted until the trust store records an explicit approval, and symlinked
// directories, escaping paths, and malformed descriptors are always rejected.
type Discoverer struct {
	// UserRoot is the user plugin root, usually ~/.honeycomb/plugins.
	UserRoot string
	// ProjectPath is the workspace whose .honeycomb/plugins directory is scanned.
	ProjectPath string
	// Trust gates project plugins. A nil store trusts nothing.
	Trust *TrustStore
	// Auditor publishes discovery and rejection audit events.
	Auditor *Auditor
}

// discoveredPayload is the audit payload of a discovered plugin.
type discoveredPayload struct {
	PluginID string `json:"pluginId"`
	Source   string `json:"source"`
	Dir      string `json:"dir"`
	Version  string `json:"version"`
	Runtime  string `json:"runtime"`
	Trusted  bool   `json:"trusted"`
	At       string `json:"at"`
}

// rejectedPayload is the audit payload of a rejected plugin directory.
type rejectedPayload struct {
	Path   string `json:"path"`
	ID     string `json:"id,omitempty"`
	Reason string `json:"reason"`
}

// Discover scans both roots in order and returns the accepted candidates.
func (d *Discoverer) Discover(ctx context.Context) (DiscoveryResult, error) {
	if err := ctx.Err(); err != nil {
		return DiscoveryResult{}, err
	}
	var result DiscoveryResult
	seen := make(map[string]string)

	if d.UserRoot != "" {
		d.scanRoot(ctx, d.UserRoot, SourceUser, true, &result, seen)
	}
	if d.ProjectPath != "" {
		trusted := d.Trust != nil && d.Trust.IsWorkspaceTrusted(d.ProjectPath)
		d.scanRoot(ctx, ProjectPluginsDir(d.ProjectPath), SourceProject, trusted, &result, seen)
	}
	return result, ctx.Err()
}

// scanRoot walks one plugin root and appends every accepted candidate and every
// rejection to result.
func (d *Discoverer) scanRoot(ctx context.Context, root string, source Source, trusted bool, result *DiscoveryResult, seen map[string]string) {
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		d.reject(result, root, "", fmt.Sprintf("reading plugin root: %v", err), err)
		return
	}
	if !info.IsDir() {
		d.reject(result, root, "", "plugin root is not a directory", nil)
		return
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		d.reject(result, root, "", fmt.Sprintf("resolving plugin root: %v", err), err)
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		d.reject(result, root, "", fmt.Sprintf("listing plugin root: %v", err), err)
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		name := entry.Name()
		dir := filepath.Join(root, name)
		entryInfo, err := os.Lstat(dir)
		if err != nil {
			d.reject(result, dir, name, fmt.Sprintf("inspecting plugin directory: %v", err), err)
			continue
		}
		if entryInfo.Mode()&os.ModeSymlink != 0 {
			d.reject(result, dir, name, "plugin directory is a symlink", ErrUnsafePath)
			continue
		}
		if !entryInfo.IsDir() {
			continue
		}
		canonicalDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			d.reject(result, dir, name, fmt.Sprintf("resolving plugin directory: %v", err), err)
			continue
		}
		if !pathInside(canonicalRoot, canonicalDir) {
			d.reject(result, dir, name, "plugin directory escapes its root", ErrPathEscape)
			continue
		}
		manifest, err := LoadManifest(dir)
		if err != nil {
			d.reject(result, filepath.Join(dir, ManifestFileName), name, err.Error(), err)
			continue
		}
		if manifest.ID != name {
			d.reject(result, manifest.Path, manifest.ID,
				fmt.Sprintf("directory name %q does not match manifest id %q", name, manifest.ID),
				ErrInvalidManifest)
			continue
		}
		if previous, duplicate := seen[manifest.ID]; duplicate {
			d.reject(result, manifest.Path, manifest.ID,
				fmt.Sprintf("duplicate plugin id, already provided by %s", previous),
				ErrRegistryConflict)
			continue
		}
		seen[manifest.ID] = manifest.Path
		result.Plugins = append(result.Plugins, Candidate{
			ID:       manifest.ID,
			Source:   source,
			Dir:      manifest.Dir,
			Manifest: manifest,
			Trusted:  trusted,
		})
		if d.Auditor != nil {
			payload := discoveredPayload{
				PluginID: manifest.ID,
				Source:   string(source),
				Dir:      manifest.Dir,
				Version:  manifest.Version,
				Runtime:  string(manifest.Runtime),
				Trusted:  trusted,
				At:       time.Now().UTC().Format(time.RFC3339Nano),
			}
			_ = d.Auditor.Emit(ctx, EventPluginDiscovered, payload)
		}
	}
}

// reject appends a rejection and publishes its audit event.
func (d *Discoverer) reject(result *DiscoveryResult, path, id, reason string, err error) {
	result.Rejected = append(result.Rejected, Rejection{
		Path:   path,
		ID:     id,
		Reason: reason,
		Err:    err,
	})
	if d.Auditor != nil {
		_ = d.Auditor.Emit(context.Background(), EventPluginRejected, rejectedPayload{
			Path:   path,
			ID:     id,
			Reason: reason,
		})
	}
}

// pathInside reports whether target is root itself or a descendant of root.
// Both arguments must already be symlink-free absolute paths.
func pathInside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
