package workspace

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// openPatience is how long a failure to open a file is waited for.
const openPatience = 5 * time.Second

// OpenExternally opens one file of the project in the program the system keeps
// for it. The path is an argument of its own and no shell reads it, so a file
// name cannot carry a command.
func OpenExternally(root, rel string) error {
	full, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	info, err := os.Stat(full)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("workspace: %s is not a file", rel)
	}
	program, args, err := openCommand(runtime.GOOS, full, info.Mode())
	if err != nil {
		return err
	}
	return launch(exec.Command(program, args...), openPatience)
}

// launch starts a command and tells about a failure that comes within patience.
// On some desktops the opener stays for as long as the program it opened, so it
// is never ended.
func launch(cmd *exec.Cmd, patience time.Duration) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(patience):
		return nil
	}
}

// windowsPrograms are the endings Windows runs instead of opening.
var windowsPrograms = map[string]bool{
	".exe": true, ".com": true, ".bat": true, ".cmd": true, ".msi": true, ".msp": true, ".scr": true, ".pif": true,
	".ps1": true, ".vbs": true, ".vbe": true, ".js": true, ".jse": true, ".wsf": true, ".wsh": true, ".hta": true,
	".cpl": true, ".lnk": true, ".url": true, ".reg": true, ".jar": true, ".py": true, ".pyw": true, ".msc": true,
	".appref-ms": true, ".application": true, ".scf": true, ".inf": true, ".chm": true,
}

// openCommand is the program that opens path on goos and its arguments. A file
// the system would run rather than show opens in a text editor: looking at a
// script of a project must not start it.
func openCommand(goos, path string, mode os.FileMode) (string, []string, error) {
	if !filepath.IsAbs(path) && goos == runtime.GOOS {
		return "", nil, errors.New("workspace: only an absolute path is opened")
	}
	ending := strings.ToLower(filepath.Ext(path))
	switch goos {
	case "darwin":
		if mode.Perm()&0o111 != 0 || ending == ".command" || ending == ".tool" || ending == ".terminal" {
			return "open", []string{"-t", path}, nil
		}
		return "open", []string{path}, nil
	case "windows":
		if windowsPrograms[ending] {
			return "notepad.exe", []string{path}, nil
		}
		return "rundll32.exe", []string{"url.dll,FileProtocolHandler", path}, nil
	default:
		if ending == ".desktop" {
			return "", nil, errors.New("workspace: a launcher is not opened, because that would start it")
		}
		return "xdg-open", []string{path}, nil
	}
}
