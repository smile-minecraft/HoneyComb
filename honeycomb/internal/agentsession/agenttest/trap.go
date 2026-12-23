package agenttest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// realAgents names every command a catalog agent is started by, and those of the
// agents behind the connectors.
func realAgents() []string {
	var commands []string
	for _, entry := range acp.DefaultRegistryEntries() {
		commands = append(commands, entry.Command)
		for _, legacy := range entry.LegacyCommands {
			commands = append(commands, legacy.Command)
		}
		if entry.Connector != nil {
			commands = append(commands, entry.Connector.CLI)
		}
	}
	slices.Sort(commands)
	return slices.Compact(commands)
}

// TrapRealAgents makes sure no test starts an agent of the person who runs it:
// that would work with their accounts, in their home folder, at the speed of
// their computer. It puts a stand-in for each of them in front of PATH, for this
// process and all it starts, which writes down that it was started and fails.
//
// TestMain calls it first, and the function it returns after the tests. That
// one takes the stand-ins away and answers with an error when any was started,
// whatever the test made of it.
func TrapRealAgents() (sprung func() error, err error) {
	dir, err := os.MkdirTemp("", "hc-agents-")
	if err != nil {
		return nil, err
	}
	log := filepath.Join(dir, "started.log")
	for _, command := range realAgents() {
		name, script := command, "#!/bin/sh\necho \""+command+" $*\" >> '"+log+"'\necho 'a test started a real agent' >&2\nexit 97\n"
		if runtime.GOOS == "windows" {
			name, script = command+".bat", "@echo off\r\necho "+command+" %* >> \""+log+"\"\r\necho a test started a real agent 1>&2\r\nexit /b 97\r\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	return func() error {
		defer func() { _ = os.RemoveAll(dir) }()
		started, err := os.ReadFile(log)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		return fmt.Errorf("tests started agents of this computer instead of the test agent:\n%s", started)
	}, nil
}
