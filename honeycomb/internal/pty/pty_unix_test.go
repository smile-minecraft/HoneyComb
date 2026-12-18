//go:build darwin || linux

package pty

import (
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

func TestUnixPTYRunsShortCommand(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: "/bin/sh",
		Args:    []string{"-c", "printf hi"},
		Dir:     t.TempDir(),
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.Resize(120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	out, _, code := collectUntilExit(t, s)
	if !strings.Contains(out, "hi") {
		t.Fatalf("output = %q, want it to contain hi", out)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	waitCode, err := s.Wait()
	if err != nil || waitCode != 0 {
		t.Fatalf("Wait = %d, %v; want 0, nil", waitCode, err)
	}
}

func TestUnixPTYExitCodePropagates(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: "/bin/sh",
		Args:    []string{"-c", "exit 3"},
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

func TestUnixPTYWriteAndTitle(t *testing.T) {
	m := NewManager()
	defer m.CloseAll()
	s, err := m.Start(StartRequest{
		Command: "/bin/sh",
		Args:    []string{"-c", "printf '\033]2;term-title\007done'"},
		Dir:     t.TempDir(),
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	out, titles, code := collectUntilExit(t, s)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out, "done") {
		t.Fatalf("output = %q, want it to contain done", out)
	}
	if len(titles) != 1 || titles[0] != "term-title" {
		t.Fatalf("titles = %v, want [term-title]", titles)
	}
	if s.Title() != "term-title" {
		t.Fatalf("Title() = %q", s.Title())
	}
	if waitCode, err := s.Wait(); err != nil || waitCode != 0 {
		t.Fatalf("Wait = %d, %v; want 0, nil", waitCode, err)
	}
	if _, err := s.Write([]byte("x")); err == nil {
		t.Fatalf("Write after exit = nil error, want ErrClosed")
	}
}
