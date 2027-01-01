//go:build !windows

package debugprof

import (
	"errors"
	"syscall"
)

// socketRefused reports whether a dial to a unix socket was refused because no
// process listens on it any more.
func socketRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
