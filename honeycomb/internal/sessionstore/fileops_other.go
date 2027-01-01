//go:build !windows

package sessionstore

import "os"

// replaceFile renames a file over its destination. Unix lets a rename replace a
// file that is open, so there is nothing to retry here.
func replaceFile(tmp, path string) error { return os.Rename(tmp, path) }

// removeFile deletes a file. Unix unlinks a file that is open, so there is
// nothing to retry here.
func removeFile(path string) error { return os.Remove(path) }
