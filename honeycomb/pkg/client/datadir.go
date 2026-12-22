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
// there is none. Readlink also knows the junctions of Windows, which the file
// mode does not tell from other special files.
func brokenLink(path string) error {
	for {
		if target, ok := linkTarget(path); ok {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			// A link to a link: what is missing is behind the last one. They end,
			// because links in a circle are another error of Stat.
			for next, more := linkTarget(target); more; next, more = linkTarget(target) {
				target = next
			}
			return fmt.Errorf("%s is a link to %s, which is not there. Connect the drive it is on, or change the link: %w", path, target, fs.ErrNotExist)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

// linkTarget reports where path leads when it is a link.
func linkTarget(path string) (string, bool) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return target, true
}
