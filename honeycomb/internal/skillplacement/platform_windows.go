//go:build windows

package skillplacement

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Win32 reparse point plumbing. A directory junction is a mount point reparse
// point, which needs no administrator rights and no CGO, unlike a symbolic
// link.
const (
	fsctlSetReparsePoint = 0x000900A4
	fsctlGetReparsePoint = 0x000900A8

	reparseTagMountPoint = 0xA0000003
	reparseTagSymlink    = 0xA000000C

	maxReparseBuffer = 16 * 1024
)

// createAlias links dest to target with a directory junction. The junction is
// created empty first and only becomes a reparse point once the buffer is
// written, so a failure leaves nothing behind.
func createAlias(dest, target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("skillplacement: resolve junction target: %w", err)
	}
	abs = filepath.Clean(abs)

	if err := os.Mkdir(dest, 0o755); err != nil {
		return fmt.Errorf("skillplacement: create junction directory: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(dest)
		}
	}()

	substitute, err := windows.UTF16FromString(`\??\` + abs)
	if err != nil {
		return fmt.Errorf("skillplacement: encode junction target: %w", err)
	}
	printable, err := windows.UTF16FromString(abs)
	if err != nil {
		return fmt.Errorf("skillplacement: encode junction target: %w", err)
	}

	substituteBytes := len(substitute) * 2
	printableBytes := len(printable) * 2
	pathBufferBytes := substituteBytes + printableBytes
	dataLength := 8 + pathBufferBytes
	buffer := make([]byte, 8+dataLength)
	binary.LittleEndian.PutUint32(buffer[0:4], reparseTagMountPoint)
	binary.LittleEndian.PutUint16(buffer[4:6], uint16(dataLength))
	binary.LittleEndian.PutUint16(buffer[6:8], 0)
	binary.LittleEndian.PutUint16(buffer[8:10], 0)
	binary.LittleEndian.PutUint16(buffer[10:12], uint16(substituteBytes-2))
	binary.LittleEndian.PutUint16(buffer[12:14], uint16(substituteBytes))
	binary.LittleEndian.PutUint16(buffer[14:16], uint16(printableBytes-2))
	for i, unit := range substitute {
		binary.LittleEndian.PutUint16(buffer[16+i*2:], unit)
	}
	for i, unit := range printable {
		binary.LittleEndian.PutUint16(buffer[16+substituteBytes+i*2:], unit)
	}

	path, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return fmt.Errorf("skillplacement: encode junction path: %w", err)
	}
	handle, err := windows.CreateFile(
		path,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("skillplacement: open junction directory: %w", err)
	}
	defer windows.CloseHandle(handle)

	var returned uint32
	if err := windows.DeviceIoControl(
		handle,
		fsctlSetReparsePoint,
		&buffer[0],
		uint32(len(buffer)),
		nil,
		0,
		&returned,
		nil,
	); err != nil {
		return fmt.Errorf("skillplacement: set junction reparse point: %w", err)
	}
	published = true
	return nil
}

// readAlias reports where a link or junction points. The reparse point itself
// is authoritative: a junction is not always reported as a symbolic link, so
// the directory is opened without following it and the tag is read directly.
func readAlias(path string) (string, bool) {
	if _, err := os.Lstat(path); err != nil {
		return "", false
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	handle, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(handle)

	buffer := make([]byte, maxReparseBuffer)
	var returned uint32
	if err := windows.DeviceIoControl(
		handle,
		fsctlGetReparsePoint,
		nil,
		0,
		&buffer[0],
		uint32(len(buffer)),
		&returned,
		nil,
	); err != nil {
		return "", false
	}
	if returned < 16 {
		return "", false
	}
	tag := binary.LittleEndian.Uint32(buffer[0:4])
	base := 0
	switch tag {
	case reparseTagMountPoint:
		base = 16
	case reparseTagSymlink:
		base = 20
	default:
		return "", false
	}
	if base > int(returned) {
		return "", false
	}
	offset := int(binary.LittleEndian.Uint16(buffer[8:10]))
	length := int(binary.LittleEndian.Uint16(buffer[10:12]))
	start := base + offset
	end := start + length
	if length == 0 || start < base || end > len(buffer) || end > int(returned) {
		return "", false
	}
	name := decodeUTF16(buffer[start:end])
	name = strings.TrimPrefix(name, `\??\`)
	if name == "" {
		return "", false
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(filepath.Dir(path), name)
	}
	return filepath.Clean(name), true
}

// decodeUTF16 turns a little-endian UTF-16 byte slice into a string, stopping
// at the first terminator.
func decodeUTF16(raw []byte) string {
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		unit := binary.LittleEndian.Uint16(raw[i:])
		if unit == 0 {
			break
		}
		units = append(units, unit)
	}
	return windows.UTF16ToString(units)
}

// samePathFold compares two cleaned paths the way the host filesystem does.
func samePathFold(a, b string) bool {
	return strings.EqualFold(a, b)
}

// makeWritableTree clears read-only attributes so a tree can be removed.
func makeWritableTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type().IsRegular() {
			_ = os.Chmod(path, 0o666)
		}
		return nil
	})
}

// protectTree is a no-op on Windows: the read-only attribute is advisory and a
// junction is already guarded by the digest check that runs before any
// overwrite.
func protectTree(string) error { return nil }

// releaseTree is a no-op on Windows.
func releaseTree(string) error { return nil }
