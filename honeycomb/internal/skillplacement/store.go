package skillplacement

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Package is one skill in a store: the directory it lives in and its digest.
type Package struct {
	Name    string
	Dir     string
	Digest  string
	Files   int
	Bytes   int64
	Skipped []string
}

// Store is a directory of skill packages, one directory per skill name. A
// managed store is the canonical copy that honeycomb owns and may harden; a
// read-only source is somebody else's directory that is only ever read.
type Store struct {
	root    string
	managed bool
}

// NewStore opens the canonical skill store. Its packages may be made read-only
// so an isolated agent cannot edit the master copy through a link.
func NewStore(root string) (*Store, error) {
	return newStore(root, true)
}

// NewReadOnlySource opens an external skill directory that is only read. Its
// content is never modified and its permissions are left alone.
func NewReadOnlySource(root string) (*Store, error) {
	return newStore(root, false)
}

func newStore(root string, managed bool) (*Store, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return nil, errors.New("skillplacement: store root is required")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("skillplacement: resolve store root: %w", err)
	}
	return &Store{root: abs, managed: managed}, nil
}

// Root is the absolute directory the store reads from.
func (s *Store) Root() string { return s.root }

// Managed reports whether the store owns its content.
func (s *Store) Managed() bool { return s.managed }

// List resolves every package in the store, sorted by name. A missing store
// directory is an empty store rather than an error.
func (s *Store) List() ([]Package, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("skillplacement: read store %s: %w", s.root, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if skipDirectoryName(name) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		if err := ValidateSkillName(name); err != nil {
			continue
		}
		if len(names) >= MaxSkillCandidates {
			return nil, fmt.Errorf("%w: %s holds more than %d skill candidates", ErrScanLimit, s.root, MaxSkillCandidates)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	packages := make([]Package, 0, len(names))
	for _, name := range names {
		pkg, err := s.Resolve(name)
		if err != nil {
			return nil, err
		}
		packages = append(packages, pkg)
	}
	return packages, nil
}

// Resolve computes the digest of one package. A package is always a real
// directory: a link in the store would make the master copy ambiguous.
func (s *Store) Resolve(name string) (Package, error) {
	if err := ValidateSkillName(name); err != nil {
		return Package{}, err
	}
	dir := filepath.Join(s.root, name)
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Package{}, fmt.Errorf("%w: %s", ErrSkillNotFound, name)
		}
		return Package{}, fmt.Errorf("skillplacement: stat package %s: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return Package{}, fmt.Errorf("%w: %s", ErrSkillNotFound, name)
	}
	digest, err := PackageDigest(dir)
	if err != nil {
		return Package{}, err
	}
	return Package{
		Name:    name,
		Dir:     dir,
		Digest:  digest.Sum,
		Files:   digest.Files,
		Bytes:   digest.Bytes,
		Skipped: digest.Skipped,
	}, nil
}

// ProtectPackage marks a managed package read-only. It is a no-op for a
// read-only source, which the engine never owns.
func (s *Store) ProtectPackage(name string) error {
	if !s.managed {
		return nil
	}
	if err := ValidateSkillName(name); err != nil {
		return err
	}
	dir := filepath.Join(s.root, name)
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrSkillNotFound, name)
		}
		return fmt.Errorf("skillplacement: stat package %s: %w", name, err)
	}
	return protectTree(dir)
}

// ReleasePackage restores write access to a protected package so an update can
// rewrite it. The engine re-protects after the update.
func (s *Store) ReleasePackage(name string) error {
	if !s.managed {
		return nil
	}
	if err := ValidateSkillName(name); err != nil {
		return err
	}
	dir := filepath.Join(s.root, name)
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrSkillNotFound, name)
		}
		return fmt.Errorf("skillplacement: stat package %s: %w", name, err)
	}
	return releaseTree(dir)
}
