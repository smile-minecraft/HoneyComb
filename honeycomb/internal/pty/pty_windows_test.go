//go:build windows

package pty

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func collectUntilExit(t *testing.T, s *Session) (output string, titles []string, exitCode int) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatalf("events closed without exit event")
			}
			switch ev.Kind {
			case EventOutput:
				output += string(ev.Data)
			case EventTitle:
				titles = append(titles, ev.Title)
			case EventExit:
				return output, titles, ev.ExitCode
			}
		case <-timeout:
			t.Fatalf("timed out waiting for exit; output so far %q", output)
		}
	}
}

func windowsComSpec() string {
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func buildConsoleSizeProbe(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "consolesize.exe")
	build := exec.Command("go", "build", "-o", out, "./testdata/consolesize")
	if combined, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the console size probe: %v\n%s", err, combined)
	}
	return out
}

func TestWindowsConPTYRunsShortCommand(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: windowsComSpec(),
		Args:    []string{"/c", "echo conpty-hi"},
		Dir:     t.TempDir(),
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	out, _, code := collectUntilExit(t, s)
	if !strings.Contains(out, "conpty-hi") {
		t.Fatalf("output = %q, want it to contain conpty-hi", out)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	waitCode, err := s.Wait()
	if err != nil || waitCode != 0 {
		t.Fatalf("Wait = %d, %v; want 0, nil", waitCode, err)
	}
}

func TestWindowsConPTYExitCodePropagates(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: windowsComSpec(),
		Args:    []string{"/c", "exit 3"},
		Dir:     t.TempDir(),
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_, _, code := collectUntilExit(t, s)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
}

func TestWindowsConPTYResizeAndInput(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: buildConsoleSizeProbe(t),
		Dir:     t.TempDir(),
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.Resize(132, 43); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if _, err := s.Write([]byte("size\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	var out strings.Builder
	timeout := time.After(10 * time.Second)
	for !strings.Contains(out.String(), "43 132") || !strings.Contains(out.String(), "pty-ok") {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatalf("events closed early; output %q", out.String())
			}
			if ev.Kind == EventOutput {
				out.Write(ev.Data)
			}
			if ev.Kind == EventExit {
				t.Fatalf("probe exited early (code %d); output %q", ev.ExitCode, out.String())
			}
		case <-timeout:
			t.Fatalf("timed out waiting for the resized size; output %q", out.String())
		}
	}
	if _, err := s.Write([]byte("exit 3\r\n")); err != nil {
		t.Fatalf("write exit: %v", err)
	}
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatalf("events closed without exit event")
			}
			if ev.Kind == EventExit {
				if ev.ExitCode != 3 {
					t.Fatalf("exit code = %d, want 3", ev.ExitCode)
				}
				waitCode, err := s.Wait()
				if err != nil || waitCode != 3 {
					t.Fatalf("Wait = %d, %v; want 3, nil", waitCode, err)
				}
				return
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for the exit event")
		}
	}
}
