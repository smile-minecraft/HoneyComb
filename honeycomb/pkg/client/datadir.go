package client

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// MakeDataDir creates the data directory of honeycombd for its owner alone and
// leaves an existing one as it is. A link to a place that is not there, such as
// a drive that is not connected, is reported and never filled in: the data of
// the user would end up beside the real one.
func MakeDataDir(dir string) error {
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		return nil
	}
	if broken := brokenLink(dir); broken != nil {
		return broken
	}
	return err
}

// brokenLink describes the link in path that leads nowhere, or is nil when
// there is none.
func brokenLink(path string) error {
	for {
		if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			var missing *fs.PathError
			if _, err := filepath.EvalSymlinks(path); errors.Is(err, fs.ErrNotExist) && errors.As(err, &missing) {
				return fmt.Errorf("%s is a link to a place that is not there: %s is missing. Connect the drive it is on, or change the link: %w", path, missing.Path, fs.ErrNotExist)
			}
			return nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}
