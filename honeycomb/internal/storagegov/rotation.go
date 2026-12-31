package storagegov

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// PruneFiles gives back the files below root that are older than maxAge and
// then the oldest ones until the tree is back inside maxBytes.
func PruneFiles(root string, now time.Time, maxAge time.Duration, maxBytes int64) (int64, error) {
	if root == "" {
		return 0, nil
	}
	sweeper := &DirSweeper{Root: root, MaxAge: maxAge, MaxBytes: maxBytes, Now: func() time.Time { return now }}
	candidates, err := sweeper.fileCandidates(context.Background(), now.UTC())
	if err != nil {
		return 0, err
	}
	var freed int64
	for _, candidate := range candidates {
		amount, err := sweeper.Remove(context.Background(), candidate)
		if err != nil {
			return freed, err
		}
		freed += amount
	}
	return freed, nil
}

// RotateLogFile keeps a log file below maxBytes by renaming it to the next
// generation and dropping the oldest generations beyond keep.
func RotateLogFile(path string, maxBytes int64, keep int) (bool, error) {
	if path == "" {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.IsDir() || maxBytes <= 0 || info.Size() <= maxBytes {
		return false, nil
	}
	if keep <= 0 {
		if err := os.Remove(path); err != nil {
			return false, err
		}
		return true, nil
	}
	oldest := fmt.Sprintf("%s.%d", path, keep)
	if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for generation := keep - 1; generation >= 1; generation-- {
		from := fmt.Sprintf("%s.%d", path, generation)
		to := fmt.Sprintf("%s.%d", path, generation+1)
		if _, statErr := os.Stat(from); statErr != nil {
			continue
		}
		if err := os.Rename(from, to); err != nil {
			return false, err
		}
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return false, err
	}
	return true, nil
}

// LogGenerations lists the rotated generations of one log file, newest first.
func LogGenerations(path string) []string {
	var out []string
	for generation := 1; generation <= 64; generation++ {
		name := path + "." + strconv.Itoa(generation)
		if _, err := os.Stat(name); err != nil {
			break
		}
		out = append(out, name)
	}
	return out
}

// PruneStaleDirs removes the top level directories below root that neither the
// keep set names nor anything touched within maxAge does.
func PruneStaleDirs(root string, keep map[string]bool, now time.Time, maxAge time.Duration) (int64, error) {
	if root == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	type entry struct {
		path string
		mod  time.Time
	}
	var stale []entry
	for _, item := range entries {
		if !item.IsDir() || keep[item.Name()] {
			continue
		}
		info, infoErr := item.Info()
		if infoErr != nil {
			continue
		}
		if maxAge > 0 && now.Sub(info.ModTime()) < maxAge {
			continue
		}
		stale = append(stale, entry{path: filepath.Join(root, item.Name()), mod: info.ModTime()})
	}
	sort.SliceStable(stale, func(i, j int) bool { return stale[i].mod.Before(stale[j].mod) })
	var freed int64
	for _, item := range stale {
		sweeper := &DirSweeper{Root: item.path}
		size, _, usageErr := sweeper.Usage(context.Background())
		if usageErr != nil {
			size = 0
		}
		if err := os.RemoveAll(item.path); err != nil {
			return freed, err
		}
		freed += size
	}
	return freed, nil
}
