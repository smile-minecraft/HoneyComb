//go:build windows

package debugprof

import (
	"errors"

	"golang.org/x/sys/windows"
)

// socketRefused reports whether a dial to a unix socket was refused because no
// process listens on it any more. Windows uses WSAECONNREFUSED (10061); the
// invented syscall.ECONNREFUSED constant there is a different number and never
// matches the Winsock error.
func socketRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED)
}
