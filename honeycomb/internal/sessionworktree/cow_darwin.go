//go:build darwin

package sessionworktree

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// cloneTree clones the folder at src into dst as one copy-on-write clone. On
// APFS one call clones the whole tree, so no byte of a dependency is read,
// written or counted twice: the folder takes the room of its own names until
// something in either tree changes.
func cloneTree(src, dst string) error {
	// CLONE_NOFOLLOW keeps a link of the project folder from being followed
	// into a folder nobody asked to clone.
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err != nil {
		if cloneUnsupported(err) {
			return errCloneUnsupported
		}
		return err
	}
	info, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder after the clone", dst)
	}
	return nil
}

// cloneUnsupported reports a file system that answered with a reason of its
// own: the two folders are on different file systems, or this one cannot clone
// at all.
func cloneUnsupported(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS)
}
