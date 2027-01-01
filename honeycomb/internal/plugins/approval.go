package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors reported by the L2 approval rail of the plugin host.
var (
	// ErrNeedsApproval is returned when a plugin action needs a confirmation of
	// the exact permission set and files it carries.
	ErrNeedsApproval = errors.New("plugins: needs a confirmation")
)

// MaxBindingFiles bounds how many files one binding hashes, so a plugin
// directory with a pathological number of files cannot stall the host.
const MaxBindingFiles = 4096

// PluginBinding is what an approval of a plugin is bound to: the permission set
// it carries and the hash of the files it was loaded from. A permission set that
// grew or a file that changed is a different binding, which is what makes an
// approval of one version of a plugin never carry over to the next.
type PluginBinding struct {
	// PluginID is the plugin the binding belongs to.
	PluginID string `json:"pluginId"`
	// Permissions is the sorted permission set, every entry written as
	// "<class>:<permission>" so two classes can never collide.
	Permissions []string `json:"permissions,omitempty"`
	// FileHash is the SHA-256 over the plugin files, in name order.
	FileHash string `json:"fileHash"`
	// Digest is the SHA-256 over the permission set and the file hash: the one
	// value an approval, a confirmation and a tool call name.
	Digest string `json:"digest"`
}

// NewPluginBinding builds the binding of one plugin from its manifest and its
// directory. The file hash covers every regular file of the plugin, so an entry
// script or a manifest that changed is a new binding.
func NewPluginBinding(candidate Candidate) (PluginBinding, error) {
	binding := PluginBinding{PluginID: candidate.ID}
	if candidate.Manifest != nil {
		binding.Permissions = flattenPermissions(candidate.Manifest.Permissions)
	}
	digest, err := hashPluginFiles(candidate.Dir)
	if err != nil {
		return PluginBinding{}, err
	}
	binding.FileHash = digest
	binding.Digest = bindingDigest(binding.Permissions, binding.FileHash)
	return binding, nil
}

// flattenPermissions writes one manifest permission set as a sorted list of
// "<class>:<permission>" entries.
func flattenPermissions(permissions protocol.PluginPermissions) []string {
	groups := []struct {
		class string
		items []string
	}{
		{"ui", permissions.UI},
		{"hiveWork", permissions.HiveWork},
		{"workspace", permissions.Workspace},
		{"network", permissions.Network},
	}
	out := make([]string, 0, len(permissions.UI)+len(permissions.HiveWork)+len(permissions.Workspace)+len(permissions.Network))
	for _, group := range groups {
		for _, item := range group.items {
			entry := strings.TrimSpace(item)
			if entry == "" {
				continue
			}
			out = append(out, group.class+":"+entry)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// bindingDigest is the one value the permission set and the file hash of a
// plugin are named by.
func bindingDigest(permissions []string, fileHash string) string {
	sum := sha256.Sum256([]byte(strings.Join(permissions, "\n") + "\x00" + fileHash))
	return hex.EncodeToString(sum[:])
}

// hashPluginFiles hashes every regular file of one plugin directory, in name
// order, so the same files always digest the same.
func hashPluginFiles(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("plugins: a plugin directory is required to hash its files")
	}
	hash := sha256.New()
	count := 0
	if err := hashTree(hash, dir, "", &count); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// hashWriter is the part of hash.Hash the tree walker uses.
type hashWriter interface{ Write([]byte) (int, error) }

// hashTree folds one directory level into hash, in name order, and descends into
// every subdirectory. Names are written with a marker before the contents, so a
// file renamed or moved is a different hash even when the bytes are the same.
func hashTree(hash hashWriter, root, prefix string, count *int) error {
	dir := root
	if prefix != "" {
		dir = filepath.Join(root, filepath.FromSlash(prefix))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("plugins: hashing %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if *count >= MaxBindingFiles {
			return fmt.Errorf("%w: %s has more than %d files", ErrSandboxBudget, root, MaxBindingFiles)
		}
		relative := entry.Name()
		if prefix != "" {
			relative = prefix + "/" + entry.Name()
		}
		if entry.IsDir() {
			if _, err := hash.Write([]byte("d:" + relative + "\n")); err != nil {
				return err
			}
			if err := hashTree(hash, root, relative, count); err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("plugins: hashing %s: %w", filepath.Join(dir, entry.Name()), err)
		}
		*count++
		if _, err := hash.Write([]byte("f:" + relative + "\n")); err != nil {
			return err
		}
		if _, err := hash.Write(data); err != nil {
			return err
		}
		if _, err := hash.Write([]byte("\n")); err != nil {
			return err
		}
	}
	return nil
}

// ApprovalStore records the binding of each plugin the person at this computer
// approved. Only a workspace (project) plugin needs one: a plugin of the user's
// own root is theirs without asking.
type ApprovalStore struct {
	mu      sync.Mutex
	entries map[string]PluginBinding
}

// NewApprovalStore returns an empty approval store.
func NewApprovalStore() *ApprovalStore {
	return &ApprovalStore{entries: make(map[string]PluginBinding)}
}

// Approve records the binding of one plugin as approved.
func (s *ApprovalStore) Approve(binding PluginBinding) error {
	if strings.TrimSpace(binding.PluginID) == "" || strings.TrimSpace(binding.Digest) == "" {
		return errors.New("plugins: an approval needs a plugin id and a binding digest")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[binding.PluginID] = binding
	return nil
}

// Approved reports whether the exact binding on record is the one presented. A
// wider permission set or a changed file hashes differently, so it answers false
// and the action has to be approved again.
func (s *ApprovalStore) Approved(binding PluginBinding) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	recorded, ok := s.entries[binding.PluginID]
	if !ok {
		return false
	}
	return recorded.Digest == binding.Digest
}

// Revoke forgets the approval of one plugin.
func (s *ApprovalStore) Revoke(pluginID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, pluginID)
}

// Recorded reports the binding on record for one plugin, if any.
func (s *ApprovalStore) Recorded(pluginID string) (PluginBinding, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.entries[pluginID]
	return binding, ok
}

// needsApproval reports whether an action on one plugin needs an approval at
// all: a plugin of the user's own root is theirs, while a plugin of a workspace
// has to match the binding that was approved for that workspace.
func (h *Host) needsApproval(candidate Candidate) bool {
	return candidate.Source == SourceProject
}

// requireApproval refuses a workspace plugin whose binding is not the approved
// one. The caller passes the binding it computed from the files on disk now, so
// a decision is always about the plugin as it is.
func (h *Host) requireApproval(candidate Candidate, binding PluginBinding) error {
	if !h.needsApproval(candidate) {
		return nil
	}
	approvals := h.opts.Approvals
	if approvals != nil && approvals.Approved(binding) {
		return nil
	}
	return fmt.Errorf("%w: workspace plugin %s needs a confirmation for permissions %s and files %s (binding %s)",
		ErrNeedsApproval, candidate.ID, strings.Join(binding.Permissions, ","), binding.FileHash, binding.Digest)
}
