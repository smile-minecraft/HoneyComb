//go:build !darwin && !linux

package sessionworktree

// cloneTree clones nothing here. A computer whose file system is not known to
// give a file a second name without writing its bytes again - Windows, and
// every system this package does not name - is told that the folder cannot be
// warmed, and the caller skips it. Copying a dependency folder byte by byte
// would take the disk and the time the warm-up exists to save.
func cloneTree(src, dst string) error {
	return errCloneUnsupported
}
