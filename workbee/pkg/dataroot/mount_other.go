//go:build !unix

package dataroot

import "errors"

// defaultVolumeMounted reports an error because the platform has no /Volumes
// mount table: the macOS volume guard only runs on darwin, where the unix
// implementation is linked.
func defaultVolumeMounted(string) (bool, error) {
	return false, errors.New("dataroot: mount detection is unavailable on this platform")
}
