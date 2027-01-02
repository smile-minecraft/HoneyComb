package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	// ErrChangedOnDisk reports a file that no longer holds what the editor read.
	ErrChangedOnDisk = errors.New("workspace: the file changed on disk after it was opened")
	// ErrNotEditable reports a path the editor never writes.
	ErrNotEditable = errors.New("workspace: this file cannot be edited here")
)

// WriteText replaces one text file of the project in one step: a reader sees the
// old text or the new one, and a write that fails leaves the old one. expected is
// the text the file has to hold still; nil writes over whatever is there. Like
// Resolve it refuses a path that leaves root, also through a link, and it never
// writes into the data of git.
func WriteText(root, rel, text string, expected *string) error {
	if len(text) > MaxFileBytes {
		return fmt.Errorf("workspace: %s would be larger than %d bytes", rel, MaxFileBytes)
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return ErrBinaryFile
	}
	full, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if realRoot, err = filepath.Abs(realRoot); err != nil {
		return err
	}
	// A link keeps being one: the file it points at is what gets written.
	target, err := filepath.EvalSymlinks(full)
	if errors.Is(err, fs.ErrNotExist) && expected == nil {
		var dir string
		if dir, err = filepath.EvalSymlinks(filepath.Dir(full)); err == nil {
			target = filepath.Join(dir, filepath.Base(full))
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return ErrChangedOnDisk
	}
	if err != nil {
		return err
	}
	inside, err := filepath.Rel(realRoot, target)
	if err != nil || !filepath.IsLocal(inside) || inside == "." {
		return ErrOutsideRoot
	}
	for _, step := range strings.Split(filepath.ToSlash(inside), "/") {
		if strings.EqualFold(step, ".git") {
			return ErrNotEditable
		}
	}
	// Everything from here on goes through the opened folder, so a link that is
	// put in the way after the checks cannot lead the write out of it.
	folder, err := os.OpenRoot(realRoot)
	if err != nil {
		return err
	}
	defer folder.Close()
	return replaceFile(folder, inside, text, expected)
}

// replaceFile writes text next to name and moves it into its place.
func replaceFile(folder *os.Root, name, text string, expected *string) error {
	mode := fs.FileMode(0o644)
	info, err := folder.Lstat(name)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return ErrNotEditable
	case err == nil:
		mode = info.Mode().Perm()
		// Moving a file into place only asks for the folder to be writable, so
		// the file is asked for itself.
		file, err := folder.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		current, err := io.ReadAll(io.LimitReader(file, MaxFileBytes+1))
		_ = file.Close()
		if err != nil {
			return err
		}
		if expected != nil && string(current) != *expected {
			return ErrChangedOnDisk
		}
	case errors.Is(err, fs.ErrNotExist) && expected == nil:
	case errors.Is(err, fs.ErrNotExist):
		return ErrChangedOnDisk
	default:
		return err
	}
	mark := make([]byte, 8)
	if _, err := rand.Read(mark); err != nil {
		return err
	}
	draft := filepath.Join(filepath.Dir(name), ".honeycomb-save-"+hex.EncodeToString(mark))
	file, err := folder.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(file, text)
	if err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = folder.Rename(draft, name)
	}
	if err != nil {
		_ = folder.Remove(draft)
	}
	return err
}
