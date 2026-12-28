package mcpclient

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// newExecCmd builds the child process command of the stdio transport.
func newExecCmd(command string, args []string, env map[string]string) (*exec.Cmd, error) {
	name := strings.TrimSpace(command)
	if name == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalidConfig)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = mergeEnv(os.Environ(), env)
	return cmd, nil
}

// mergeEnv layers overrides over base and returns a deterministic KEY=VALUE
// list. Malformed override keys are ignored instead of corrupting the
// environment of the child process.
func mergeEnv(base []string, overrides map[string]string) []string {
	values := make(map[string]string, len(base)+len(overrides))
	for _, entry := range base {
		if key, value, ok := strings.Cut(entry, "="); ok && key != "" {
			// Inherited provider credentials never reach an MCP server. A
			// credential named explicitly in the server spec below still
			// passes because it is an intentional override.
			if childenv.IsSecret(key) {
				continue
			}
			values[key] = value
		}
	}
	for key, value := range overrides {
		if key == "" || strings.ContainsAny(key, "="+string(rune(0))) {
			continue
		}
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	merged := make([]string, 0, len(keys))
	for _, key := range keys {
		merged = append(merged, key+"="+values[key])
	}
	return merged
}
