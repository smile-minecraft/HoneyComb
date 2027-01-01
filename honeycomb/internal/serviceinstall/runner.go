package serviceinstall

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// Output is what one service manager command wrote.
type Output struct {
	Stdout string
	Stderr string
}

// Runner runs one service manager command. Tests hand in their own runner so
// that installing or removing a service in a test never touches the machine
// running it.
type Runner interface {
	Run(ctx context.Context, args []string) (Output, error)
}

// CommandRunner runs service manager commands as the user the daemon runs as.
// It never elevates: the service it manages is a per-user one, so nothing it
// does needs an administrator.
type CommandRunner struct{}

// Run executes one command and returns what it wrote.
func (CommandRunner) Run(ctx context.Context, args []string) (Output, error) {
	if len(args) == 0 {
		return Output{}, errors.New("serviceinstall: no command to run")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return Output{Stdout: stdout.String(), Stderr: stderr.String()}, err
}
