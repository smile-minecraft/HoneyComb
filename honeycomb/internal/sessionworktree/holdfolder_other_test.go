//go:build !windows

package sessionworktree

import "os"

// holdFolder keeps a folder from being moved: the folder loses its write bit,
// which stops a rename of it on this system. The chmod is what stands in for a
// program that still stands in the copy, which is what holds a folder on
// Windows.
func holdFolder(folder string) (func(), error) {
	if err := os.Chmod(folder, 0o500); err != nil {
		return nil, err
	}
	return func() { _ = os.Chmod(folder, 0o700) }, nil
}
