//go:build linux

package sessionworktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// cloneTree reflinks every file of the folder at src into dst. Btrfs and XFS
// clone a file into a new name without writing its bytes a second time, so the
// working copy has its dependencies at once and takes no storage of its own
// until something in either tree changes. The first file that refuses ends the
// clone, and the caller takes back the part written so far: no file is ever
// copied byte by byte.
func cloneTree(src, dst string) error {
	return cloneFolder(src, dst)
}

// cloneFolder reflinks one folder of a tree, and the folders below it.
func cloneFolder(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", src)
	}
	// The folders of the clone are the caller's to fill, so the copy keeps the
	// mode of the original without being read only before it is complete.
	if err := os.Mkdir(dst, info.Mode().Perm()|0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		child, err := os.Lstat(from)
		if err != nil {
			return err
		}
		switch {
		case child.IsDir():
			if err := cloneFolder(from, to); err != nil {
				return err
			}
		case child.Mode().IsRegular():
			if err := cloneFile(from, to, child.Mode().Perm()); err != nil {
				return err
			}
		case child.Mode()&os.ModeSymlink != 0:
			if err := cloneLink(from, to); err != nil {
				return err
			}
		}
	}
	return nil
}

// cloneFile reflinks one file of a dependency folder.
func cloneFile(src, dst string, perm fs.FileMode) error {
	from, err := os.Open(src)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm|0o600)
	if err != nil {
		return err
	}
	// FICLONE gives the new name the blocks of the old one: the two files share
	// their data until either of them is written.
	cloneErr := unix.IoctlFileClone(int(to.Fd()), int(from.Fd()))
	closeErr := to.Close()
	if cloneErr != nil {
		if cloneUnsupported(cloneErr) {
			return errCloneUnsupported
		}
		return cloneErr
	}
	return closeErr
}

// cloneLink writes a link again instead of what it points at: a link holds a
// name and no bytes, so a dependency folder keeps the links its package manager
// left without any file being copied.
func cloneLink(src, dst string) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	return os.Symlink(target, dst)
}

// cloneUnsupported reports a file system that answered with a reason of its
// own: the two folders are on different file systems, or this one cannot clone
// at all.
func cloneUnsupported(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS)
}
