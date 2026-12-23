package sandbox

import (
	"errors"
	"strings"
	"testing"
)

// readOnlyToolchainPolicy is a review session that may run any command the
// allowlist carries, so that only the read-only rules decide.
func readOnlyToolchainPolicy(t *testing.T) Policy {
	t.Helper()
	return Policy{
		Role:           RoleReviewer,
		WorktreeRoot:   t.TempDir(),
		ScopePaths:     []string{"**"},
		AllowedPresets: []string{"*"},
	}
}

// TestCheckCommandReadOnlyToolchains checks the read-only rules of the
// toolchains the language table names: what a read-only session may check,
// test and report, and what it may not install, publish, clear or rewrite.
func TestCheckCommandReadOnlyToolchains(t *testing.T) {
	policy := readOnlyToolchainPolicy(t)

	allowed := [][]string{
		// deno: check, lint, test and fmt --check report; install, add, run,
		// task and an unguarded fmt write or run.
		{"deno", "check", "main.ts"},
		{"deno", "lint", "."},
		{"deno", "test"},
		{"deno", "fmt", "--check", "."},
		{"deno", "info", "main.ts"},
		{"deno", "--version"},
		// uv: a run of a tool these rules allow, the dependency tree, and a
		// lock check that only reads.
		{"uv", "run", "pytest", "-q"},
		{"uv", "run", "--with", "pytest", "pytest", "-q"},
		{"uv", "run", "ruff", "check", "."},
		{"uv", "lock", "--check"},
		{"uv", "tree"},
		{"uv", "version"},
		{"uv", "run", "python", "-m", "pytest", "-q"},
		{"uv", "run", "python3", "-m", "unittest"},
		// pip: what is installed, not what is fetched.
		{"pip", "list"},
		{"pip3", "show", "requests"},
		{"pip", "freeze"},
		{"pip", "check"},
		{"pip", "--version"},
		// poetry: a run of an allowed tool, and the project's own reports.
		{"poetry", "check"},
		{"poetry", "run", "pytest"},
		{"poetry", "show"},
		{"poetry", "version"},
		// ruff: check and format --check report, --fix and clean write.
		{"ruff", "check", "."},
		{"ruff", "check", "--select", "E,F", "."},
		{"ruff", "format", "--check", "."},
		{"ruff", "format", "--diff", "."},
		{"ruff", "rule", "E501"},
		{"ruff", "--version"},
		// black and isort only read when they are told to check.
		{"black", "--check", "."},
		{"black", "--check", "--diff", "src"},
		{"isort", "--check", "."},
		{"isort", "--check-only", "."},
		// mypy, pyright and pytest read and report; snapshot updates write.
		{"mypy", "."},
		{"mypy", "--config-file", "pyproject.toml", "src"},
		{"pyright"},
		{"pyright", "--project", "tsconfig.json"},
		{"pytest"},
		{"pytest", "-q", "tests"},
		{"pytest", "-k", "unit", "--maxfail", "1"},
		// gradle and its wrapper: test, check and the reporting tasks.
		{"gradle", "test"},
		{"./gradlew", "test"},
		{"./gradlew", "check"},
		{"./gradlew", "tasks"},
		{"./gradlew", "test", "--tests", "com.example.FooTest"},
		{"./gradlew", ":app:testDebugUnitTest", ":core:check"},
		{"./gradlew", "spotlessCheck", "compileKotlin", ":api:dependencies"},
		{"./gradlew", "--version"},
		// maven and its wrapper: test, verify and the reporting goals.
		{"mvn", "test"},
		{"mvn", "-q", "-DskipTests", "verify"},
		{"mvn", "dependency:tree"},
		{"./mvnw", "test"},
		{"mvn", "--version"},
		// dotnet: test reads, format only verifies with its flag.
		{"dotnet", "test"},
		{"dotnet", "format", "--verify-no-changes"},
		{"dotnet", "list", "package"},
		{"dotnet", "--version"},
		// swift: the build tree a type check writes.
		{"swift", "build"},
		{"swift", "test"},
		{"swift", "--version"},
		// cmake only reports its version; ctest runs the tests of a tree.
		{"cmake", "--version"},
		{"cmake", "--help"},
		{"ctest"},
		{"ctest", "-N"},
		{"ctest", "--test-dir", "build", "--output-on-failure"},
		// make, just, ninja and rake: the targets that check, and a dry run.
		{"make", "test"},
		{"make", "-C", "build", "check"},
		{"make", "-n", "deploy"},
		{"make", "--version"},
		{"just", "test"},
		{"just", "--list"},
		{"just", "-n", "deploy"},
		{"ninja", "-n"},
		{"ninja", "-t", "targets"},
		{"ninja", "--version"},
		{"rake", "test"},
		{"rake", "-T"},
		{"rake", "-n", "deploy"},
		// bundler, rubygems, composer, dart, flutter, mix and sbt.
		{"bundle", "check"},
		{"bundle", "list"},
		{"bundle", "outdated"},
		{"gem", "list"},
		{"gem", "which", "rake"},
		{"composer", "validate"},
		{"composer", "show"},
		{"composer", "audit"},
		{"dart", "analyze"},
		{"dart", "test"},
		{"dart", "format", "--output=none", "--set-exit-if-changed", "."},
		{"flutter", "analyze"},
		{"flutter", "test"},
		{"mix", "test"},
		{"mix", "compile"},
		{"mix", "format", "--check-formatted"},
		{"mix", "--version"},
		{"sbt", "test"},
		{"sbt", "compile"},
		// zig, haskell and cabal.
		{"zig", "build"},
		{"zig", "test"},
		{"zig", "fmt", "--check", "."},
		{"zig", "version"},
		{"stack", "test"},
		{"stack", "build"},
		{"stack", "ls", "dependencies"},
		{"cabal", "test"},
		{"cabal", "check"},
		// the formatters and linters of the web toolchains.
		{"prettier", "--check", "."},
		{"prettier", "src/app.ts"},
		{"eslint", "."},
		{"eslint", "--fix-dry-run", "."},
		{"biome", "check", "."},
		{"tsc", "--noEmit"},
		{"tsc", "-p", "tsconfig.json", "--noEmit"},
		{"tsc", "--version"},
		{"tsc", "-v"},
		// terraform only validates, checks its format and reports.
		{"terraform", "validate"},
		{"terraform", "fmt", "-check"},
		{"terraform", "version"},
		{"terraform", "--version"},
		// rustfmt and gofmt rewrite unless they are told not to.
		{"rustfmt", "--check", "src/main.rs"},
		{"rustfmt", "--edition", "2021", "--check"},
		{"gofmt", "-l", "."},
		{"gofmt", "src/main.go"},
		{"gofmt", "-d", "."},
	}
	for _, args := range allowed {
		if err := policy.CheckCommand(args); err != nil {
			t.Errorf("CheckCommand(%v) = %v, want it allowed", args, err)
		}
	}

	denied := [][]string{
		// deno
		{"deno", "install"},
		{"deno", "add", "npm:chalk"},
		{"deno", "run", "main.ts"},
		{"deno", "task", "build"},
		{"deno", "compile", "main.ts"},
		{"deno", "cache", "main.ts"},
		{"deno", "fmt", "."},
		{"deno", "lint", "--fix", "."},
		{"deno", "test", "--update"},
		// uv
		{"uv", "add", "requests"},
		{"uv", "sync"},
		{"uv", "venv"},
		{"uv", "pip", "install", "requests"},
		{"uv", "lock"},
		{"uv", "--upgrade", "tree"},
		{"uv", "run", "./deploy.sh"},
		{"uv", "run", "python3", "script.py"},
		{"uv", "run", "python", "-m", "pip", "install", "requests"},
		{"uv", "run", "python", "-m", "black", "."},
		{"uv", "version", "1.2.3"},
		{"uv", "version", "--bump", "minor"},
		{"poetry", "version", "minor"},
		{"biome", "init"},
		{"pyright", "--createstub", "requests"},
		{"terraform", "fmt", "-check=false"},
		// pip
		{"pip", "install", "requests"},
		{"pip3", "uninstall", "-y", "requests"},
		{"pip", "download", "requests"},
		{"pip", "cache", "purge"},
		{"pip", "config", "set", "global.timeout", "10"},
		{"pip", "wheel", "."},
		// poetry
		{"poetry", "install"},
		{"poetry", "add", "requests"},
		{"poetry", "lock"},
		{"poetry", "publish"},
		{"poetry", "build"},
		{"poetry", "run", "./build.sh"},
		// ruff, black, isort
		{"ruff", "format", "."},
		{"ruff", "check", "--fix", "."},
		{"ruff", "check", "--fix-only", "."},
		{"ruff", "clean"},
		{"black", "."},
		{"black", "src"},
		{"isort", "."},
		// mypy, pytest
		{"mypy", "--install-types"},
		{"pytest", "--snapshot-update"},
		{"pytest", "-q", "--update-snapshots"},
		// gradle
		{"gradle", "publish"},
		{"./gradlew", "clean"},
		{"./gradlew", ":app:publish"},
		{"./gradlew", ":app:connectedDebugAndroidTest"},
		{"./gradlew", ":app:spotlessApply"},
		{"./gradlew", "install"},
		{"./gradlew", "test", "publish"},
		{"./gradlew", "--write-locks", "test"},
		{"./gradlew", "-I", "init.gradle", "test"},
		// maven
		{"mvn", "install"},
		{"mvn", "clean", "test"},
		{"mvn", "deploy"},
		{"mvn", "package"},
		// dotnet
		{"dotnet", "format"},
		{"dotnet", "add", "package", "Newtonsoft.Json"},
		{"dotnet", "publish"},
		{"dotnet", "build"},
		// swift
		{"swift", "package"},
		{"swift", "package", "update"},
		{"swift", "package", "clean"},
		// cmake
		{"cmake", "-S", ".", "-B", "build"},
		{"cmake", "--build", "build"},
		// make, just, ninja, rake
		{"make", "install"},
		{"make", "clean"},
		{"make", "--eval", "x := 1", "test"},
		{"just", "deploy"},
		{"just", "--init"},
		{"ninja"},
		{"ninja", "install"},
		{"ninja", "-t", "clean"},
		{"rake", "deploy"},
		{"rake", "db:migrate"},
		// bundle, gem, composer
		{"bundle", "install"},
		{"bundle", "update"},
		{"bundle", "exec", "rspec"},
		{"gem", "install", "rails"},
		{"gem", "uninstall", "rails"},
		{"composer", "install"},
		{"composer", "update"},
		{"composer", "require", "monolog/monolog"},
		// dart, flutter, mix, sbt
		{"dart", "pub", "get"},
		{"dart", "format", "."},
		{"dart", "run", "bin/main.dart"},
		{"flutter", "pub", "get"},
		{"flutter", "test", "--update-goldens"},
		{"mix", "deps.get"},
		{"mix", "release"},
		{"mix", "format"},
		{"mix", "publish"},
		{"sbt", "publish"},
		{"sbt", "publishLocal"},
		{"sbt", "clean"},
		// zig, stack, cabal
		{"zig", "fmt", "."},
		{"zig", "build-exe", "main.zig"},
		{"stack", "install"},
		{"stack", "clean"},
		{"stack", "upload"},
		{"cabal", "install"},
		{"cabal", "update"},
		{"cabal", "upload"},
		// prettier, eslint, biome, tsc
		{"prettier", "--write", "."},
		{"prettier", "-w", "."},
		{"eslint", "--fix", "."},
		{"eslint", "-o", "report.json", "."},
		{"biome", "check", "--write", "."},
		{"biome", "--apply", "."},
		{"tsc"},
		{"tsc", "src/index.ts"},
		{"tsc", "--init"},
		{"tsc", "-b"},
		{"tsc", "--watch"},
		// terraform
		{"terraform", "apply"},
		{"terraform", "plan"},
		{"terraform", "destroy"},
		{"terraform", "init"},
		{"terraform", "fmt"},
		{"terraform", "state", "list"},
		// rustfmt and gofmt
		{"rustfmt"},
		{"rustfmt", "src/main.rs"},
		{"gofmt", "-w", "."},
		{"gofmt", "-cpuprofile", "cpu.out", "."},
	}
	for _, args := range denied {
		err := policy.CheckCommand(args)
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("CheckCommand(%v) = %v, want %v", args, err, ErrReadOnly)
		}
	}
}

// TestCheckCommandReadOnlyToolchainPaths checks that a toolchain run by a path
// or by the wrapper and executable names of Windows finds its row, since a
// session runs ./gradlew, /usr/bin/ruff, ruff.exe and gradlew.bat alike.
func TestCheckCommandReadOnlyToolchainPaths(t *testing.T) {
	policy := readOnlyToolchainPolicy(t)
	allowed := [][]string{
		{"./gradlew", "test"},
		{"bin/gradlew", "check"},
		{"/usr/bin/ruff", "check", "."},
		{"ruff.exe", "check", "."},
		{"gradlew.bat", "test"},
		{"mvnw.cmd", "test"},
		{"./mvnw", "verify"},
		{"/usr/local/bin/gofmt", "-l", "."},
	}
	for _, args := range allowed {
		if err := policy.CheckCommand(args); err != nil {
			t.Errorf("CheckCommand(%v) = %v, want it allowed", args, err)
		}
	}
	denied := [][]string{
		{"/usr/bin/ruff", "check", "--fix", "."},
		{"ruff.exe", "format", "."},
		{"gradlew.bat", "publish"},
		{"mvnw.cmd", "deploy"},
		{"./gradlew", "--write-verification-metadata", "test"},
	}
	for _, args := range denied {
		err := policy.CheckCommand(args)
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("CheckCommand(%v) = %v, want %v", args, err, ErrReadOnly)
		}
	}
}

// TestCheckCommandReadOnlyUnknownProgram checks that a program the tables do
// not name keeps the answer the read-only rules gave it before, so that a row
// is only ever added on purpose.
func TestCheckCommandReadOnlyUnknownProgram(t *testing.T) {
	policy := readOnlyToolchainPolicy(t)
	allowed := [][]string{
		{"python3", "-m", "pytest"},
		{"python3", "scripts/build.py"},
		{"rg", "TODO"},
		{"ls", "-la"},
	}
	for _, args := range allowed {
		if err := policy.CheckCommand(args); err != nil {
			t.Errorf("CheckCommand(%v) = %v, want it allowed", args, err)
		}
	}
}

// TestReadOnlyToolRows checks that the table says one thing per program: a
// name in two rows would leave the rule a program gets to the row order.
func TestReadOnlyToolRows(t *testing.T) {
	seen := make(map[string]string, len(readOnlyTools))
	for _, tool := range readOnlyTools {
		if len(tool.programs) == 0 {
			t.Error("a row of readOnlyTools names no program")
		}
		for _, program := range tool.programs {
			if program != programBase(program) {
				t.Errorf("program %q is not a lower case program name", program)
			}
			if other, ok := seen[program]; ok {
				t.Errorf("program %q is in the table twice: %q and %q", program, other, strings.Join(tool.verbs, " "))
			}
			seen[program] = strings.Join(tool.verbs, " ")
		}
	}
	// Every row is reachable: a program the rules have already decided on
	// never reaches these rows.
	for _, decided := range []string{"git", "go", "cargo", "blood", "npm", "pnpm", "yarn", "bun", "npx", "bunx"} {
		if _, ok := readOnlyToolFor(decided); ok {
			t.Errorf("program %q is decided before the toolchain rows are read", decided)
		}
	}
}

// programBase is the part of a program name the rows hold: the name itself,
// without a path.
func programBase(program string) string {
	for i := len(program) - 1; i >= 0; i-- {
		if program[i] == '/' || program[i] == '\\' {
			return program[i+1:]
		}
	}
	return program
}
