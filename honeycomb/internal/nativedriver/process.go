package nativedriver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// ErrProcessClosed reports that a driver process is no longer running.
var ErrProcessClosed = errors.New("nativedriver: process closed")

// Process is one child process of a native driver, read line by line. The
// process runs in its own process group and is ended together with every child
// it started.
type Process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string
	done  chan struct{}

	mu      sync.Mutex
	stderr  []string
	closed  bool
	waitErr error
}

// startProcess starts exe with args in dir and env.
func startProcess(ctx context.Context, exe Executable, args []string, dir string, env []string) (*Process, error) {
	allArgs := append(append([]string(nil), exe.Args...), args...)
	cmd := exec.CommandContext(ctx, exe.Path, allArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	ownGroup(cmd)
	cmd.WaitDelay = 3 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("nativedriver: opening stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("nativedriver: opening stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("nativedriver: opening stderr: %w", err)
	}
	p := &Process{cmd: cmd, stdin: stdin, lines: make(chan string, 64), done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("nativedriver: starting %q: %w", exe.Path, err)
	}
	go p.readStderr(stderr)
	go p.readStdout(stdout)
	return p, nil
}

func (p *Process) readStdout(r io.Reader) {
	defer close(p.lines)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			p.lines <- line
		}
	}
}

func (p *Process) readStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 16*1024), 512*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		p.mu.Lock()
		if len(p.stderr) < 32 {
			p.stderr = append(p.stderr, line)
		}
		p.mu.Unlock()
	}
}

// Lines returns the stdout lines of the process. The channel closes when the
// process ends.
func (p *Process) Lines() <-chan string { return p.lines }

// Done closes when the process ended.
func (p *Process) Done() <-chan struct{} { return p.done }

// Wait waits for the process to end and records its exit state.
func (p *Process) Wait() error {
	p.mu.Lock()
	if p.closed {
		err := p.waitErr
		p.mu.Unlock()
		return err
	}
	p.mu.Unlock()
	err := p.cmd.Wait()
	p.mu.Lock()
	if !p.closed {
		p.waitErr = err
		p.closed = true
		close(p.done)
	}
	p.mu.Unlock()
	return err
}

// WriteLine writes one line to the process stdin.
func (p *Process) WriteLine(line string) error {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return ErrProcessClosed
	}
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		return fmt.Errorf("nativedriver: writing to process: %w", err)
	}
	return nil
}

// Stderr returns the last stderr lines the process wrote.
func (p *Process) Stderr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.stderr, "\n")
}

// Close ends the process and every child in its process group.
func (p *Process) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = killGroup(p.cmd.Process)
	}
	err := p.cmd.Wait()
	p.mu.Lock()
	p.waitErr = err
	p.mu.Unlock()
	return nil
}
