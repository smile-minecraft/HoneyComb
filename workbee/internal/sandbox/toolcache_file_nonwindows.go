//go:build !windows

package sandbox

// POSIX rename replaces the destination entry atomically, so concurrent
// readers never cause sharing violations.
func isTransientToolCacheReplaceError(error) bool { return false }

func isTransientToolCacheReadError(error) bool { return false }
