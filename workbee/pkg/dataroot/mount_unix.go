//go:build unix

package dataroot

import (
	"errors"
	"os"
	"syscall"
)

// defaultVolumeMounted reports whether volumePath is the root of a mounted
// filesystem. It compares the device id of volumePath with the device id of
// the /Volumes mount table directory: a mounted volume reports its own device,
// while a plain directory left behind on the system disk shares the device of
// /Volumes.
func defaultVolumeMounted(volumePath string) (bool, error) {
	volume, err := os.Stat(volumePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !volume.IsDir() {
		return false, nil
	}
	table, err := os.Stat(volumesRoot)
	if err != nil {
		return false, err
	}
	volumeDevice, ok := deviceID(volume)
	if !ok {
		return false, nil
	}
	tableDevice, ok := deviceID(table)
	if !ok {
		return false, nil
	}
	return volumeDevice != tableDevice, nil
}

// deviceID reports the device number of a file, which identifies the mounted
// filesystem it lives on.
func deviceID(info os.FileInfo) (uint64, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return 0, false
	}
	return uint64(stat.Dev), true
}
