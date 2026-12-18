//go:build darwin || linux

package pty

import (
	"errors"
	"os"
	"os/exec"

	gpty "github.com/creack/pty"
)

type unixHandle struct {
	f *os.File
}

func (h *unixHandle) Read(p []byte) (int, error)  { return h.f.Read(p) }
func (h *unixHandle) Write(p []byte) (int, error) { return h.f.Write(p) }
func (h *unixHandle) Close() error                { return h.f.Close() }

func (h *unixHandle) Resize(cols, rows uint16) error {
	return gpty.Setsize(h.f, &gpty.Winsize{Rows: rows, Cols: cols})
}

func startPTY(cmd *exec.Cmd, cols, rows uint16) (ptyHandle, func() (int, error), error) {
	f, err := gpty.StartWithSize(cmd, &gpty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, nil, err
	}
	waitFn := func() (int, error) {
		werr := cmd.Wait()
		if werr == nil {
			return 0, nil
		}
		var exitErr *exec.ExitError
		if errors.As(werr, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return -1, werr
	}
	return &unixHandle{f: f}, waitFn, nil
}
