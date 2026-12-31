package storagegov

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DirSweeper measures a directory tree and offers the files, or the top level
// directories, past their age or over the byte budget as candidates.
type DirSweeper struct {
	StorageClass protocol.StorageClass
	Root         string
	Now          func() time.Time
	// MaxAge makes files older than it candidates. Zero disables the age rule.
	MaxAge time.Duration
	// MaxBytes caps the root: the oldest entries above it become candidates.
	MaxBytes int64
	// Directories treats every top level directory as one candidate, which is
	// how shared toolchain caches of whole projects are reclaimed.
	Directories bool
	// Skip keeps a path out of every candidate list. Usage still counts it.
	Skip func(path string, info os.FileInfo) bool
}

// Class names the storage class the sweeper measures.
func (s *DirSweeper) Class() protocol.StorageClass { return s.StorageClass }

func (s *DirSweeper) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Usage walks the root and counts every regular file below it. A root that
// does not exist holds nothing, which is where a fresh data directory starts.
func (s *DirSweeper) Usage(ctx context.Context) (int64, int64, error) {
	if s.Root == "" {
		return 0, 0, nil
	}
	var bytes, files int64
	err := filepath.WalkDir(s.Root, func(path string, entry os.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		bytes += info.Size()
		files++
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return bytes, files, nil
}

// Candidates lists what the sweeper would give back, oldest first.
func (s *DirSweeper) Candidates(ctx context.Context) ([]protocol.StorageGCCandidate, error) {
	if s.Root == "" {
		return nil, nil
	}
	if _, err := os.Stat(s.Root); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	now := s.now()
	if s.Directories {
		return s.directoryCandidates(ctx, now)
	}
	return s.fileCandidates(ctx, now)
}

func (s *DirSweeper) directoryCandidates(ctx context.Context, now time.Time) ([]protocol.StorageGCCandidate, error) {
	entries, err := os.ReadDir(s.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	type dirEntry struct {
		path string
		size int64
		mod  time.Time
	}
	dirs := make([]dirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(s.Root, entry.Name())
		info, infoErr := entry.Info()
		if s.Skip != nil && infoErr == nil && s.Skip(path, info) {
			continue
		}
		if infoErr != nil {
			continue
		}
		sub := &DirSweeper{StorageClass: s.StorageClass, Root: path}
		size, _, err := sub.Usage(ctx)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, dirEntry{path: path, size: size, mod: info.ModTime().UTC()})
	}
	sort.SliceStable(dirs, func(i, j int) bool { return dirs[i].mod.Before(dirs[j].mod) })
	var total int64
	for _, dir := range dirs {
		total += dir.size
	}
	var candidates []protocol.StorageGCCandidate
	seen := map[string]bool{}
	for _, dir := range dirs {
		if s.MaxAge > 0 && now.Sub(dir.mod) >= s.MaxAge {
			stamp := dir.mod
			candidates = append(candidates, protocol.StorageGCCandidate{
				Path: dir.path, Class: s.StorageClass, Bytes: dir.size, LastUsedAt: &stamp,
			})
			seen[dir.path] = true
		}
	}
	remaining := total
	for _, dir := range dirs {
		if s.MaxBytes > 0 && remaining > s.MaxBytes && !seen[dir.path] {
			stamp := dir.mod
			candidates = append(candidates, protocol.StorageGCCandidate{
				Path: dir.path, Class: s.StorageClass, Bytes: dir.size, LastUsedAt: &stamp,
			})
			seen[dir.path] = true
		}
		if seen[dir.path] {
			remaining -= dir.size
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return oldestFirst(candidates[i].LastUsedAt, candidates[j].LastUsedAt)
	})
	return candidates, nil
}

func (s *DirSweeper) fileCandidates(ctx context.Context, now time.Time) ([]protocol.StorageGCCandidate, error) {
	type fileEntry struct {
		path string
		size int64
		mod  time.Time
	}
	var files []fileEntry
	var total int64
	err := filepath.WalkDir(s.Root, func(path string, entry os.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if path == s.Root {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		if s.Skip != nil && s.Skip(path, info) {
			return nil
		}
		files = append(files, fileEntry{path: path, size: info.Size(), mod: info.ModTime().UTC()})
		total += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	var candidates []protocol.StorageGCCandidate
	seen := map[string]bool{}
	for _, file := range files {
		if s.MaxAge > 0 && now.Sub(file.mod) >= s.MaxAge {
			stamp := file.mod
			candidates = append(candidates, protocol.StorageGCCandidate{
				Path: file.path, Class: s.StorageClass, Bytes: file.size, LastUsedAt: &stamp,
			})
			seen[file.path] = true
		}
	}
	remaining := total
	for _, file := range files {
		if s.MaxBytes > 0 && remaining > s.MaxBytes && !seen[file.path] {
			stamp := file.mod
			candidates = append(candidates, protocol.StorageGCCandidate{
				Path: file.path, Class: s.StorageClass, Bytes: file.size, LastUsedAt: &stamp,
			})
			seen[file.path] = true
		}
		if seen[file.path] {
			remaining -= file.size
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return oldestFirst(candidates[i].LastUsedAt, candidates[j].LastUsedAt)
	})
	return candidates, nil
}

// Remove deletes one candidate and reports the bytes it freed.
func (s *DirSweeper) Remove(ctx context.Context, candidate protocol.StorageGCCandidate) (int64, error) {
	if candidate.Path == "" || s.Root == "" {
		return 0, nil
	}
	root := filepath.Clean(s.Root)
	path := filepath.Clean(candidate.Path)
	if path == root || !within(root, path) {
		return 0, errors.New("storagegov: candidate lies outside the sweeper root")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if info.IsDir() {
		var freed int64
		sub := &DirSweeper{Root: path}
		if size, _, usageErr := sub.Usage(ctx); usageErr == nil {
			freed = size
		}
		if err := os.RemoveAll(path); err != nil {
			return 0, err
		}
		return freed, nil
	}
	freed := info.Size()
	if err := os.Remove(path); err != nil {
		return 0, err
	}
	return freed, nil
}

// within reports whether path sits strictly below root.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
