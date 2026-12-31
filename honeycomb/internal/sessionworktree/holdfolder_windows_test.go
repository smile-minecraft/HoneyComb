//go:build windows

package sessionworktree

import (
	"os"
	"sync"
	"syscall"
)

// holdFolder keeps a folder from being moved or deleted the way a program
// that stands in it does on Windows: the handle of the folder is opened
// without FILE_SHARE_DELETE, so a rename of the folder is refused until it is
// closed. A console program started with the folder as its working directory
// is no stand-in for it: the handle a process keeps for the folder it was
// started in lets go of the name, so the copy would move while the program
// still ran.
func holdFolder(folder string) (func(), error) {
	path, err := syscall.UTF16PtrFromString(folder)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(
		path,
		syscall.GENERIC_READ,
		// Everything but deletion: reading the folder stays possible, so git
		// still reports the files of the held copy.
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		// A folder is opened as a backup-semantics handle, as every directory
		// handle on Windows is.
		syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "hold", Path: folder, Err: err}
	}
	var once sync.Once
	return func() { once.Do(func() { _ = syscall.CloseHandle(handle) }) }, nil
}
