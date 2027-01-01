package sandbox

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync/atomic"
)

// ErrHeavyExecCanceled is wrapped by a preset command that gave up waiting for a
// heavy execution slot because the context of its caller was done. No process
// was started.
var ErrHeavyExecCanceled = errors.New("sandbox: heavy execution slot was not granted")

// HeavyExecGuard bounds how many heavy commands run at the same time across every
// runner of one process. The HoneyComb daemon gate is one: its Acquire takes a
// labelled slot and returns the function that gives it back, and it reports a
// canceled wait through its own error.
type HeavyExecGuard interface {
	// Acquire takes one slot for the command named by label and returns the
	// function that releases it. A canceled wait returns no slot and an error.
	Acquire(ctx context.Context, label string) (func(), error)
}

// heavyGuardSlot holds the installed guard so the process wide guard can be
// swapped atomically. A slot with a nil guard means no guard is installed.
type heavyGuardSlot struct {
	guard HeavyExecGuard
}

var processHeavyGuard atomic.Pointer[heavyGuardSlot]

// SetProcessHeavyExecGuard installs guard as the guard every heavy preset of
// every runner of this process queues behind. It returns the function that puts
// the previous guard back, so a host that installs a guard for a while can undo
// it; the restore function is a no-op once a later call installed another one.
//
// A nil guard removes the guard, which is the state of a process that never
// installed one: heavy presets then run without waiting for a slot.
func SetProcessHeavyExecGuard(guard HeavyExecGuard) (restore func()) {
	installed := &heavyGuardSlot{guard: guard}
	previous := processHeavyGuard.Swap(installed)
	return func() {
		// Only the guard this call installed is taken back. A newer install
		// wins, because the newest host owns the slots of the process.
		processHeavyGuard.CompareAndSwap(installed, previous)
	}
}

// ProcessHeavyExecGuard reports the guard installed for this process, nil when
// none was installed.
func ProcessHeavyExecGuard() HeavyExecGuard {
	slot := processHeavyGuard.Load()
	if slot == nil {
		return nil
	}
	return slot.guard
}

// SetHeavyExecGuard binds this runner to a guard of its own, which wins over the
// process wide one. A nil guard falls back to the process wide guard again.
func (r *Runner) SetHeavyExecGuard(guard HeavyExecGuard) {
	if r == nil {
		return
	}
	r.heavy = guard
}

// acquireHeavySlot waits for a heavy execution slot when args is one of the
// heavy commands a guard covers. It returns a no-op release for every other
// command, so a fast preset never queues.
func (r *Runner) acquireHeavySlot(ctx context.Context, args []string) (func(), error) {
	guard := r.heavyGuard()
	if guard == nil || !IsHeavyPreset(args) {
		return func() {}, nil
	}
	label := HeavyExecLabel(args)
	release, err := guard.Acquire(ctx, label)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrHeavyExecCanceled, label, err)
	}
	if release == nil {
		return func() {}, nil
	}
	return release, nil
}

// heavyGuard reports the guard of this runner: the one bound to the runner, or
// the one installed for the process.
func (r *Runner) heavyGuard() HeavyExecGuard {
	if r != nil && r.heavy != nil {
		return r.heavy
	}
	return ProcessHeavyExecGuard()
}

// HeavyExecLabel names a heavy command for whoever reads a queue: the program
// and, when it has one, the subcommand that made it heavy.
func HeavyExecLabel(args []string) string {
	if len(args) == 0 {
		return "preset"
	}
	parts := []string{"preset", presetProgram(args[0])}
	if sub := heavySubcommand(args); sub != "" {
		parts = append(parts, sub)
	}
	return strings.Join(parts, " ")
}

// IsHeavyPreset reports whether args names one of the compile, type check or
// test commands that take a heavy execution slot before they run.
//
// The list is a whitelist: a command it does not name, such as a formatter, a
// repository script or git, runs without a slot. The commands covered are the
// ones that build or test a project of the documented preset allowlist:
//
//   - go build, go test, go vet, go run, go install and go generate
//   - cargo build, test, check, clippy, bench, run, doc and install
//   - swift build, test and run, and the other project build systems
//   - npm, pnpm, yarn and bun run, test, install and exec, and the launchers
//     npx, bunx and pnpx whichever program they start
//   - the test runners pytest, jest, vitest, mocha, ava, tap, tox and nox
//   - the type checkers and linters tsc, eslint, biome, ruff, mypy, pyright,
//     pylint, flake8, staticcheck and golangci-lint
//   - python3 -m pytest, -m unittest, -m mypy, -m ruff and -m build
func IsHeavyPreset(args []string) bool {
	if len(args) == 0 {
		return false
	}
	program := presetProgram(args[0])
	if program == "" {
		return false
	}
	if isPython(program) {
		return pythonHeavyModule(args[1:])
	}
	allowed, known := heavySubcommands[program]
	if !known {
		return false
	}
	if len(allowed) == 0 {
		// The program is heavy whatever its arguments, such as make.
		return true
	}
	sub := heavySubcommand(args)
	for _, name := range allowed {
		if sub == name {
			return true
		}
	}
	return false
}

// presetProgram is the name of the program of a preset command without its
// folder and without the .exe suffix a Windows path may carry.
func presetProgram(program string) string {
	trimmed := strings.TrimSpace(program)
	if trimmed == "" {
		return ""
	}
	name := path.Base(strings.ReplaceAll(trimmed, `\`, "/"))
	return strings.ToLower(strings.TrimSuffix(name, ".exe"))
}

// heavyValueFlags names, per program, the flags that carry their value in the
// argument after them. The scan for the subcommand has to skip that value, or
// "go -C sub test ./..." would read the directory as the subcommand and slip
// past the execution slot. A flag that carries its value in the same token
// (--prefix=web) is one argument and consumes nothing after it.
var heavyValueFlags = map[string][]string{
	"go":     {"-C"},
	"cargo":  {"--manifest-path", "--config"},
	"npm":    {"--prefix", "--workspace", "-w", "--userconfig", "--cache"},
	"pnpm":   {"--prefix", "--dir", "-C", "--workspace", "-w", "--filter", "-F", "--config"},
	"yarn":   {"--cwd", "--modules-folder"},
	"bun":    {"--cwd"},
	"npx":    {"--prefix"},
	"pnpx":   {"--prefix"},
	"bunx":   {"--cwd"},
	"deno":   {"--config", "--import-map"},
	"dotnet": {"--project", "--output"},
}

// heavySubcommand is the subcommand a command line selects: the first argument
// after the program that is not a flag and is not the value of one.
func heavySubcommand(args []string) string {
	if len(args) < 2 {
		return ""
	}
	valueFlags := heavyValueFlags[presetProgram(args[0])]
	for index := 1; index < len(args); index++ {
		trimmed := strings.TrimSpace(args[index])
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "-") {
			if flagTakesSeparateValue(trimmed, valueFlags) {
				index++
			}
			continue
		}
		return strings.ToLower(trimmed)
	}
	return ""
}

// flagTakesSeparateValue reports whether arg is one of flags and still needs
// the next argument as its value, which is false once the value rides in the
// same token.
func flagTakesSeparateValue(arg string, flags []string) bool {
	if len(flags) == 0 || strings.Contains(arg, "=") {
		return false
	}
	// The program may write a flag in either case, go -C and pnpm -C being the
	// two that do, so the comparison folds case on both sides.
	name := strings.ToLower(arg)
	for _, flag := range flags {
		if name == strings.ToLower(flag) {
			return true
		}
	}
	return false
}

// isPython reports whether a program name is a Python interpreter, versioned or
// not.
func isPython(program string) bool {
	return program == "python" || strings.HasPrefix(program, "python3") || strings.HasPrefix(program, "python2")
}

// pythonHeavyModule reports whether a Python command line runs one of the heavy
// modules with -m.
func pythonHeavyModule(args []string) bool {
	for index := 0; index+1 < len(args); index++ {
		if strings.TrimSpace(args[index]) != "-m" {
			continue
		}
		module := strings.ToLower(strings.TrimSpace(args[index+1]))
		for _, name := range []string{"pytest", "unittest", "mypy", "ruff", "build"} {
			if module == name {
				return true
			}
		}
		return false
	}
	return false
}

// heavySubcommands names, per program, the subcommands that compile, type check
// or test a project. An empty list marks a program that is heavy whatever its
// arguments; a program that is not listed runs without a heavy execution slot.
var heavySubcommands = map[string][]string{
	// Go.
	"go": {"build", "test", "vet", "run", "install", "generate"},
	// Rust.
	"cargo":  {"build", "test", "check", "clippy", "bench", "run", "doc", "install"},
	"rustc":  nil,
	"rustup": nil,
	// Swift and the Apple toolchain.
	"swift":      {"build", "test", "run"},
	"swiftc":     nil,
	"xcodebuild": nil,
	// JavaScript package managers, launchers, bundlers, testers and type
	// checkers.
	"npm":     {"run", "run-script", "test", "t", "ci", "install", "i", "exec", "x", "build"},
	"pnpm":    {"run", "test", "t", "install", "i", "add", "exec", "dlx", "build"},
	"yarn":    {"run", "test", "install", "add", "dlx", "build"},
	"bun":     {"run", "test", "install", "i", "add", "build", "x"},
	"npx":     nil,
	"bunx":    nil,
	"pnpx":    nil,
	"deno":    {"test", "bench", "check", "compile", "bundle", "install"},
	"tsc":     nil,
	"eslint":  nil,
	"biome":   {"check", "lint", "ci", "build"},
	"vite":    {"build"},
	"jest":    nil,
	"vitest":  nil,
	"mocha":   nil,
	"ava":     nil,
	"tap":     nil,
	"next":    {"build"},
	"turbo":   nil,
	"nx":      nil,
	"webpack": nil,
	"esbuild": nil,
	"rollup":  nil,
	"parcel":  nil,
	// Python test runners, type checkers and linters.
	"pytest":  nil,
	"py.test": nil,
	"tox":     nil,
	"nox":     nil,
	"mypy":    nil,
	"pyright": nil,
	"pylint":  nil,
	"flake8":  nil,
	"ruff":    {"check"},
	"uv":      {"run", "sync", "lock", "build", "pip", "venv"},
	"uvx":     nil,
	"poetry":  {"run", "install", "build", "sync"},
	"pipenv":  {"run", "install", "sync"},
	"hatch":   {"run", "build", "test"},
	// Native build systems and compilers.
	"make":     nil,
	"gmake":    nil,
	"cmake":    nil,
	"ninja":    nil,
	"meson":    nil,
	"scons":    nil,
	"bazel":    nil,
	"bazelisk": nil,
	"gradle":   nil,
	"gradlew":  nil,
	"mvn":      nil,
	"mvnw":     nil,
	"just":     nil,
	"dotnet":   {"build", "test", "restore", "publish", "run", "pack"},
	"javac":    nil,
	"kotlinc":  nil,
	"scalac":   nil,
	"gcc":      nil,
	"g++":      nil,
	"clang":    nil,
	"clang++":  nil,
	// Go linters that type check a whole module.
	"golangci-lint": nil,
	"staticcheck":   nil,
}
