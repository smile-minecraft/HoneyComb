package nativedriver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ErrExecutableNotFound reports that no executable could be resolved for an agent.
var ErrExecutableNotFound = errors.New("nativedriver: executable not found")

// Executable is the command to start a native agent CLI. A CLI installed by npm
// is usually a small shell or cmd shim that points at a JavaScript entry point,
// so Path may be the node interpreter with the script in Args.
type Executable struct {
	// Path is the executable to start.
	Path string
	// Args are the arguments that must precede the driver arguments.
	Args []string
	// Shim is the shim file the executable was resolved from, when it was one.
	Shim string
}

var (
	shBasedirPattern  = regexp.MustCompile("\\$basedir[\"']?/([^\"'\\s]+)")
	cmdBasedirPattern = regexp.MustCompile("%~dp0[\\\\/]?([^\"'\\s]+)")
)

// ResolveExecutable finds name on PATH and follows an npm shim to the program it
// actually runs. lookPath is injected so tests never depend on the host PATH.
func ResolveExecutable(name string, lookPath func(string) (string, error)) (Executable, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Executable{}, ErrExecutableNotFound
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	found, err := lookPath(name)
	if err != nil {
		return Executable{}, errors.Join(ErrExecutableNotFound, err)
	}
	if resolved, err := filepath.EvalSymlinks(found); err == nil {
		found = resolved
	}
	shim, ok := readShim(found)
	if !ok {
		return Executable{Path: found}, nil
	}
	return resolveShim(found, shim, name, lookPath), nil
}

// readShim returns the text of an npm shim, or ok=false when path is a real
// executable rather than a script wrapper.
func readShim(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > 1<<20 {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	text := string(data)
	if !strings.Contains(text, "node_modules") || !strings.Contains(text, "basedir") {
		return "", false
	}
	return text, true
}

// resolveShim follows the relative entry point an npm shim names.
func resolveShim(shimPath, shimText, name string, lookPath func(string) (string, error)) Executable {
	dir := filepath.Dir(shimPath)
	var candidates []string
	for _, match := range shBasedirPattern.FindAllStringSubmatch(shimText, -1) {
		candidates = append(candidates, match[1])
	}
	for _, match := range cmdBasedirPattern.FindAllStringSubmatch(shimText, -1) {
		candidates = append(candidates, strings.ReplaceAll(match[1], "\\", "/"))
	}
	for _, candidate := range candidates {
		candidate = strings.Trim(candidate, "\"'\"")
		if candidate == "" {
			continue
		}
		target := filepath.Clean(filepath.Join(dir, filepath.FromSlash(candidate)))
		info, err := os.Stat(target)
		if err != nil || info.IsDir() {
			continue
		}
		if isScript(target) {
			if native := nativeBinaryBeside(target, name); native != "" {
				return Executable{Path: native, Shim: shimPath}
			}
			if node, err := lookPath("node"); err == nil {
				return Executable{Path: node, Args: []string{target}, Shim: shimPath}
			}
			continue
		}
		if executableFile(target) {
			return Executable{Path: target, Shim: shimPath}
		}
	}
	// A shim that names nothing this resolver understands still runs on its
	// own; returning it keeps an unusual package install usable.
	return Executable{Path: shimPath}
}

// nativeBinaryBeside looks for the platform binary a JavaScript entry point
// wraps. Codex ships its real binary in a sibling package directory, and
// starting that binary skips one node process per session.
func nativeBinaryBeside(script, name string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".cmd")
	dirs := []string{
		filepath.Dir(script),
		filepath.Join(filepath.Dir(script), ".."),
		filepath.Join(filepath.Dir(script), "..", ".."),
	}
	for _, dir := range dirs {
		for _, candidate := range []string{base, base + ".exe"} {
			path := filepath.Join(dir, candidate)
			if executableFile(path) {
				return path
			}
		}
	}
	return ""
}

func isScript(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".js" || ext == ".mjs" || ext == ".cjs" {
		return true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	n := len(data)
	if n > 64 {
		n = 64
	}
	text := string(data[:n])
	return strings.HasPrefix(text, "#!") && strings.Contains(strings.ToLower(text), "node")
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(path))
		return ext == ".exe" || ext == ".cmd" || ext == ".bat"
	}
	return info.Mode().Perm()&0o111 != 0
}
