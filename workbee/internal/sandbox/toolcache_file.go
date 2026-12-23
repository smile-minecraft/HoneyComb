package sandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	toolCacheFileRetryAttempts = 10
	toolCacheFileRetryDelay    = 5 * time.Millisecond
)

// retryToolCacheFileOp retries only errors classified as transient by the
// caller. A nil transient selects single-attempt behaviour.
func retryToolCacheFileOp(attempts int, delay time.Duration, transient func(error) bool, op func() error) error {
	if attempts <= 0 {
		attempts = 1
	}
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		err = op()
		if err == nil {
			return nil
		}
		if transient == nil || !transient(err) {
			return err
		}
		if attempt+1 < attempts && delay > 0 {
			time.Sleep(delay)
		}
	}
	return err
}

func retryToolCacheRead(transient func(error) bool, read func() ([]byte, error)) ([]byte, error) {
	var data []byte
	err := retryToolCacheFileOp(toolCacheFileRetryAttempts, toolCacheFileRetryDelay, transient, func() error {
		out, err := read()
		if err != nil {
			return err
		}
		data = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func readToolCacheFileOnce(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrToolCacheUnsafe, path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openNoFollowFlag, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %q is unexpectedly large", ErrToolCacheUnsafe, path)
	}
	return data, nil
}

func readToolCacheFileUsing(path string, limit int64, transient func(error) bool, read func(string, int64) ([]byte, error)) ([]byte, error) {
	return retryToolCacheRead(transient, func() ([]byte, error) {
		return read(path, limit)
	})
}

func readToolCacheFileWith(path string, limit int64, transient func(error) bool) ([]byte, error) {
	return readToolCacheFileUsing(path, limit, transient, readToolCacheFileOnce)
}

func readToolCacheFile(path string, limit int64) ([]byte, error) {
	return readToolCacheFileWith(path, limit, isTransientToolCacheReadError)
}

func validateToolCacheLastUsedFile(path string) error {
	data, err := readToolCacheFile(path, 64)
	if err != nil {
		return fmt.Errorf("%w: read last-used marker %q: %v", ErrToolCacheUnsafe, path, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data))); err != nil {
		return fmt.Errorf("%w: parse last-used marker %q: %v", ErrToolCacheUnsafe, path, err)
	}
	return nil
}

// writeToolCacheFileAtomic replaces path through a private temporary file.
// Transient replace conflicts are retried briefly. If the update still
// cannot be applied but an existing file is acceptable, acceptExisting
// decides whether the previous content is valid; otherwise the replacement
// is rejected as unsafe. Existing symlinks and non-regular files are never
// followed or replaced.
func writeToolCacheFileAtomic(path, tempPattern, content string, rename func(string, string) error, transient func(error) bool, acceptExisting, verify func() error) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: %q is not a regular file", ErrToolCacheUnsafe, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: stat %q: %v", ErrToolCacheUnsafe, path, err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), tempPattern)
	if err != nil {
		return fmt.Errorf("%w: create temporary for %q: %v", ErrToolCacheUnsafe, path, err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.WriteString(content); err != nil {
		_ = temp.Close()
		return fmt.Errorf("%w: write temporary for %q: %v", ErrToolCacheUnsafe, path, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("%w: close temporary for %q: %v", ErrToolCacheUnsafe, path, err)
	}
	renameErr := retryToolCacheFileOp(toolCacheFileRetryAttempts, toolCacheFileRetryDelay, transient, func() error {
		return rename(tempName, path)
	})
	if renameErr != nil {
		if transient != nil && transient(renameErr) && acceptExisting != nil {
			return acceptExisting()
		}
		return fmt.Errorf("%w: replace %q: %v", ErrToolCacheUnsafe, path, renameErr)
	}
	if verify != nil {
		return verify()
	}
	return nil
}

// writeToolCacheAliasFile records the short TMPDIR symlink created for a
// project cache. The record is replaced atomically and concurrent reads are
// tolerated through the shared read/replace retry policy.
func writeToolCacheAliasFile(path, content string) error {
	return writeToolCacheAliasFileWith(path, content, os.Rename, isTransientToolCacheReplaceError)
}

func writeToolCacheAliasFileWith(path, content string, rename func(string, string) error, transient func(error) bool) error {
	validate := func() error {
		data, err := readToolCacheFile(path, 4096)
		if err != nil {
			return fmt.Errorf("%w: read tmp alias record %q: %v", ErrToolCacheUnsafe, path, err)
		}
		if string(data) != content {
			return fmt.Errorf("%w: tmp alias record %q changed concurrently", ErrToolCacheUnsafe, path)
		}
		return nil
	}
	return writeToolCacheFileAtomic(path, ".tmp-alias-*", content, rename, transient, validate, validate)
}
