package sandbox

import (
	"fmt"
	"slices"
	"strings"
)

// readOnlyTools is the read-only contract of the toolchains a session may
// reach, one row each: the verbs that only read, test, check or report, and
// the flags and flags-with-a-verb that install, publish, clear or rewrite
// files. A program with no row keeps the behaviour checkReadOnlyCommand gave
// it before, so adding a toolchain is a row here.
//
// The same principle holds for every row: reading, testing, checking the
// version and asking for help are allowed, and installing, updating,
// publishing, clearing, rewriting files and running a program no row governs
// are refused. A test or a type check does leave build output behind, which
// the read-only rules already allow for go test and cargo check; a build that
// only produces that output is allowed for the toolchains whose type check is
// a build, as swift build and zig build are.
//
// make, just, rake, ninja and sbt run targets their own files name, and no
// list can say what a target does. Those rows allow the target names that
// check, test or lint a project, and a dry run of any target; every other
// target is refused, so a project whose check runs under another name is
// checked with the language's own toolchain instead.
var readOnlyTools = []readOnlyTool{
	{
		// black rewrites every file it is given unless it is only checking.
		programs:   []string{"black"},
		verbs:      []string{anyVerb},
		needs:      map[string][]string{anyVerb: {"--check", "--help", "--version"}},
		valueFlags: []string{"-t", "--target-version", "-l", "--line-length", "--config", "--include", "--exclude", "--extend-exclude"},
	},
	{
		// biome check, lint and format all write with --write or --apply.
		// biome init and migrate write the configuration.
		programs: []string{"biome"},
		verbs:    []string{"check", "lint", "format", "ci", "explain", "search", "rage", "version", "help"},
		needs:    map[string][]string{"": {"--version", "-V", "--help", "-h"}},
		flags:    []string{"--write", "--apply", "--apply-unsafe", "--fix"},
	},
	{
		// bundle install, update and add fetch and write the lock file;
		// bundle exec runs a program no row governs.
		programs: []string{"bundle", "bundler"},
		verbs:    []string{"check", "list", "show", "info", "outdated", "version", "help"},
		needs:    map[string][]string{"": {"--version", "-v", "--help", "-h"}},
	},
	{
		// cabal update, install and upload fetch and write; its build and
		// check only read the project and its store.
		programs: []string{"cabal"},
		verbs:    []string{"test", "build", "check", "info", "list"},
		needs:    map[string][]string{"": {"--version", "--help", "-h"}},
	},
	{
		// cmake writes the build tree it configures, and --build runs
		// whatever generator the tree holds, so only its version and help
		// are read.
		programs: []string{"cmake"},
		needs:    map[string][]string{"": {"--version", "--help", "-h"}},
	},
	{
		// composer install, require, update and dump-autoload write vendor
		// and the lock file.
		programs: []string{"composer"},
		verbs:    []string{"validate", "show", "audit", "diagnose", "check-platform-reqs", "licenses", "depends", "explain", "version", "help"},
		needs:    map[string][]string{"": {"--version", "-V", "--help", "-h"}},
	},
	{
		// ctest runs the tests a build tree holds, which is what it is for;
		// --build-and-test also runs a build. Its test selection flags take
		// the value that says which tests to run.
		programs:   []string{"ctest"},
		flags:      []string{"--build-and-test"},
		valueFlags: []string{"--test-dir", "--build-config", "-C", "-j", "-R", "-E", "-L", "-LE", "--output-junit"},
	},
	{
		// dart format writes unless it is told to write nothing, and dart
		// pub gets and upgrades packages.
		programs: []string{"dart"},
		verbs:    []string{"analyze", "test", "format", "info"},
		needs: map[string][]string{
			"format": {"--output=none"},
			"":       {"--version", "--help", "-h"},
		},
		flags: []string{"--update-goldens", "--output=write"},
	},
	{
		// deno install, add, run, compile and task install or run programs;
		// its check, lint, test and fmt --check only report.
		programs:   []string{"deno"},
		verbs:      []string{"check", "lint", "test", "fmt", "info", "doc", "version", "help"},
		needs:      map[string][]string{"fmt": {"--check"}, "": {"--version", "-V", "--help", "-h"}},
		valueFlags: []string{"--config", "-c", "--import-map", "--lock", "--filter", "-F"},
		flags:      []string{"--fix", "--update", "--write"},
	},
	{
		// dotnet format rewrites the sources unless it only verifies, and
		// dotnet add, remove, restore and publish write the project and its
		// packages.
		programs: []string{"dotnet"},
		verbs:    []string{"test", "format", "list"},
		needs: map[string][]string{
			"format": {"--verify-no-changes"},
			"":       {"--version", "--info", "--help", "--list-sdks", "--list-runtimes"},
		},
		valueFlags: []string{"-p", "--property", "-c", "--configuration", "-f", "--framework", "--filter", "-v", "--verbosity"},
	},
	{
		// eslint --fix and --output-file write; a plain run only reports.
		programs: []string{"eslint"},
		verbs:    []string{anyVerb},
		flags:    []string{"--fix", "-o", "--output-file"},
	},
	{
		// flutter pub get and pub upgrade fetch and write; analyze and test
		// only read, and --update-goldens rewrites the test images.
		programs:   []string{"flutter"},
		verbs:      []string{"analyze", "test", "doctor", "version", "help"},
		needs:      map[string][]string{"": {"--version", "--help", "-h"}},
		valueFlags: []string{"-d", "--device-id", "-t", "--target", "--dart-define", "--name"},
		flags:      []string{"--update-goldens"},
	},
	{
		// gem install, uninstall, update and cleanup write; gem list and
		// contents only report what is installed.
		programs: []string{"gem"},
		verbs:    []string{"list", "contents", "specification", "env", "which", "outdated", "search", "version", "help"},
		needs:    map[string][]string{"": {"--version", "-v", "--help", "-h"}},
	},
	{
		// gofmt writes the files it is given with -w, and -cpuprofile writes
		// a profile; without them it prints the formatted source.
		programs: []string{"gofmt"},
		verbs:    []string{anyVerb},
		flags:    []string{"-w", "-cpuprofile"},
	},
	{
		// gradle and its wrapper run the tasks they are given. test, check
		// and the reporting tasks are allowed; a task that publishes,
		// cleans or uploads is not a task any list can name as read-only,
		// and --write-* and --init-script write or run what the project
		// gives them.
		programs:   []string{"gradle", "gradlew"},
		verbs:      []string{"test", "check", "tasks", "dependencies", "properties", "projects", "model", "buildEnvironment", "version", "help"},
		targets:    true,
		taskNames:  true,
		needs:      map[string][]string{"": {"--version", "-v", "--help", "-h", "-?"}},
		valueFlags: []string{"-p", "--project-dir", "-b", "--build-file", "-c", "--settings-file", "-x", "--exclude-task", "--tests", "-I", "--init-script"},
		flags:      []string{"--write-verification-metadata", "--write-locks", "--update-locks", "--refresh-dependencies", "--init-script", "-I"},
	},
	{
		// isort writes every file it is given unless it only checks.
		programs:   []string{"isort"},
		verbs:      []string{anyVerb},
		needs:      map[string][]string{anyVerb: {"--check", "--check-only", "--help", "--version"}},
		valueFlags: []string{"--settings-path", "--profile", "-p", "--line-length", "-l"},
	},
	{
		// just runs the recipes its justfile names, so like make it allows
		// the recipes that check a project and a dry run of any recipe.
		programs:   []string{"just"},
		verbs:      []string{"test", "check", "lint", "vet", "typecheck", "format-check"},
		targets:    true,
		needs:      map[string][]string{"": {"--list", "-l", "--summary", "--variables", "--dump", "--version", "-V", "--help", "-h"}},
		valueFlags: []string{"-f", "--justfile", "-d", "--working-directory", "--set", "-E", "--dotenv-filename", "--dotenv-path", "--show"},
		dryRun:     []string{"-n", "--dry-run", "--list", "-l", "--summary", "--show", "--variables", "--dump", "--highlight"},
		flags:      []string{"--init"},
	},
	{
		// make runs the targets its makefiles name. The targets that test or
		// check a project are allowed, and so is a dry run, which prints the
		// commands without running them; --eval and -E would run make
		// syntax of their own.
		programs:   []string{"make", "gmake"},
		verbs:      []string{"test", "tests", "check", "lint", "vet", "typecheck"},
		targets:    true,
		needs:      map[string][]string{"": {"--version", "-v", "--help", "-h", "-p", "--print-data-base"}},
		valueFlags: []string{"-C", "--directory", "-f", "--file", "--makefile", "-j", "--jobs", "-o", "--old-file", "-W", "--what-if", "-I", "--include-dir", "-l", "--load-average"},
		dryRun:     []string{"-n", "--dry-run", "--just-print", "-q", "--question"},
		flags:      []string{"-E", "--eval"},
	},
	{
		// mix deps.get, release and publish fetch and write; compile and
		// test write the build output, and format --check-formatted only
		// reports.
		programs:   []string{"mix"},
		verbs:      []string{"test", "compile", "format", "help"},
		needs:      map[string][]string{"format": {"--check-formatted", "--dry-run"}, "": {"--version", "--help", "-h"}},
		valueFlags: []string{"--only", "--exclude", "--stale", "--seed", "--max-failures"},
	},
	{
		// mvn and its wrapper run the goals they are given: test and verify
		// run the tests, and install, deploy, package and clean write the
		// local repository or the build tree.
		programs:   []string{"mvn", "mvnw"},
		verbs:      []string{"test", "verify", "checkstyle:check", "dependency:tree", "help:effective-pom", "help:help"},
		targets:    true,
		needs:      map[string][]string{"": {"-v", "--version", "-h", "--help"}},
		valueFlags: []string{"-pl", "--projects", "-P", "--activate-profiles", "-s", "--settings", "-gs", "--global-settings", "-f", "--file", "-T", "-l", "--log-file"},
	},
	{
		// mypy and pyright read the sources and report; the types they
		// install are the only thing they write.
		programs:   []string{"mypy"},
		verbs:      []string{anyVerb},
		valueFlags: []string{"--config-file", "-p", "--python-version", "--python-executable", "--exclude", "--follow-imports", "--cache-dir", "-m"},
		flags:      []string{"--install-types"},
	},
	{
		// ninja builds the targets it is given, so only a dry run, its
		// reporting tools as -t targets and -t query, and its version are
		// read.
		programs:   []string{"ninja"},
		verbs:      []string{"targets", "query", "deps", "list", "rules", "graph", "inputs", "commands", "browse", "version", "help"},
		needs:      map[string][]string{"": {"--version", "--help", "-h"}},
		valueFlags: []string{"-f", "-C", "-j", "-d", "-k", "-l", "-w"},
		dryRun:     []string{"-n"},
	},
	{
		// pip and pip3 read what is installed; install, download, wheel and
		// cache write.
		programs:   []string{"pip", "pip3"},
		verbs:      []string{"list", "show", "freeze", "check", "index", "inspect", "debug", "help"},
		needs:      map[string][]string{"": {"--version", "-V", "--help", "-h"}},
		valueFlags: []string{"--path", "--python"},
	},
	{
		// poetry install, add, lock, update, build and publish write; run
		// runs a program that must itself be one these rows govern.
		programs:   []string{"poetry"},
		verbs:      []string{"run", "check", "show", "version", "about", "list"},
		runner:     "run",
		bare:       []string{"version"},
		needs:      map[string][]string{"": {"--version", "-V", "--help", "-h"}},
		valueFlags: []string{"-C", "--directory", "--project", "--with", "--without", "-E", "--extras", "-G", "--group"},
	},
	{
		// prettier writes with --write; without it, it prints to stdout.
		programs: []string{"prettier"},
		verbs:    []string{anyVerb},
		flags:    []string{"-w", "--write"},
	},
	{
		// pytest runs the tests of a project; the flags that rewrite its
		// snapshots are refused.
		programs:   []string{"pytest"},
		verbs:      []string{anyVerb},
		valueFlags: []string{"-k", "-m", "-p", "-c", "--rootdir", "--basetemp", "-o", "-n", "--maxfail", "--tb", "--junit-xml", "--deselect", "--ignore", "-W", "-r", "--log-level"},
		flags:      []string{"--snapshot-update", "--update-snapshots", "--force-regen", "--cache-clear"},
	},
	{
		// pyright reads the project and reports; --createstub and
		// --writebaseline write.
		programs:   []string{"pyright"},
		verbs:      []string{anyVerb},
		valueFlags: []string{"-p", "--project", "--pythonpath", "--pythonversion", "--typeshedpath", "--venvpath"},
		flags:      []string{"--createstub", "--writebaseline"},
	},
	{
		// rake, like make, runs the tasks its rakefiles name: the ones that
		// test or check a project, and a dry run of any task.
		programs:   []string{"rake"},
		verbs:      []string{"test", "spec", "check", "lint"},
		targets:    true,
		needs:      map[string][]string{"": {"-T", "--tasks", "-P", "--prereqs", "--version", "-V", "--help", "-h"}},
		valueFlags: []string{"-f", "--rakefile", "-C", "--directory", "-I", "-r", "--require", "-j", "--jobs", "-E", "--execute-continue"},
		dryRun:     []string{"-n", "--dry-run"},
		flags:      []string{"-E"},
	},
	{
		// ruff format writes unless it is checking, and check writes with
		// --fix; ruff clean clears its cache.
		programs:   []string{"ruff"},
		verbs:      []string{"check", "format", "rule", "linter", "config", "version", "help"},
		needs:      map[string][]string{"format": {"--check", "--diff"}, "": {"--version", "-V", "--help", "-h"}},
		valueFlags: []string{"--config", "--select", "--ignore", "--extend-select", "--extend-ignore", "--line-length", "--output-format", "--target-version", "--exclude", "--per-file-ignores"},
		flags:      []string{"--fix", "--fix-only", "--add-noqa", "--unsafe-fixes"},
	},
	{
		// rustfmt rewrites the files it is given unless it is checking.
		programs:   []string{"rustfmt"},
		verbs:      []string{anyVerb},
		needs:      map[string][]string{anyVerb: {"--check", "--help", "--version"}},
		valueFlags: []string{"--edition", "--config", "--config-path", "--color"},
	},
	{
		// sbt runs the commands it is given; publish and publishLocal are
		// not among the read-only ones.
		programs: []string{"sbt"},
		verbs:    []string{"test", "compile", "version", "about", "help"},
		targets:  true,
		needs:    map[string][]string{"": {"--version", "-version", "--help", "-h"}},
	},
	{
		// stack install, upgrade, clean, sdist and upload write; build and
		// test write the build output that cargo check writes.
		programs: []string{"stack"},
		verbs:    []string{"test", "build", "path", "ls"},
		needs:    map[string][]string{"": {"--version", "--help", "-h"}},
	},
	{
		// swift build and test write the build tree that cargo check writes;
		// swift package resolve, update and clean write packages, so the
		// package verb is left out.
		programs:   []string{"swift"},
		verbs:      []string{"build", "test", "version", "help"},
		needs:      map[string][]string{"": {"--version", "--help", "-h"}},
		valueFlags: []string{"--package-path", "-c", "--configuration", "--build-path", "--scratch-path", "-Xswiftc", "-Xlinker", "-j", "--filter"},
	},
	{
		// terraform plan and apply write state, and fmt writes the files it
		// is given unless it only checks them.
		programs: []string{"terraform", "tofu"},
		verbs:    []string{"validate", "fmt", "version"},
		needs:    map[string][]string{"fmt": {"-check", "-check=true"}, "": {"--version", "-version", "--help", "-help"}},
	},
	{
		// tsc -b, --watch and --init write; without them tsc only reads when
		// it is told not to emit.
		programs:   []string{"tsc"},
		verbs:      []string{anyVerb},
		needs:      map[string][]string{anyVerb: {"--noEmit", "--version", "-v", "--help", "-h"}},
		valueFlags: []string{"-p", "--project", "-t", "--target", "-m", "--module", "--outDir", "--outFile", "--rootDir", "--jsx", "--lib", "--types"},
		flags:      []string{"--init", "-b", "--build", "--watch", "-w"},
	},
	{
		// uv add, sync, lock and venv install and write the project's
		// environment; uv run runs a program that must itself be one these
		// rows govern, and uv lock only reads with --check.
		programs: []string{"uv"},
		verbs:    []string{"run", "tree", "lock", "version", "help"},
		runner:   "run",
		bare:     []string{"version"},
		needs:    map[string][]string{"lock": {"--check"}, "": {"--version", "-V", "--help", "-h"}},
		valueFlags: []string{
			"--with", "--python", "-p", "--directory", "--project", "--env-file", "--group", "--extra",
			"--index-url", "--from", "--with-editable", "--with-requirements", "--constraint", "-C", "--module", "--package",
		},
		flags: []string{"--upgrade", "--refresh", "--reinstall", "--bump"},
	},
	{
		// zig build and test write the build cache that cargo check writes;
		// zig fmt writes unless it is checking.
		programs:   []string{"zig"},
		verbs:      []string{"build", "test", "version", "env", "ast-check", "fmt", "help"},
		needs:      map[string][]string{"fmt": {"--check"}, "": {"version", "--version", "--help", "-h"}},
		valueFlags: []string{"--prefix", "-p", "--cache-dir", "--global-cache-dir", "--zig-lib-dir", "--main-mod-path", "-D", "-M"},
	},
}

// anyVerb marks a row that covers every verb of its tool: the tool has no
// subcommands, as black has none, and its flags say what the run does.
const anyVerb = "*"

// readOnlyTool is one toolchain's read-only contract: the names it runs by,
// the verbs and targets that only read, and the flags that write, install,
// publish or clear whatever the verb.
type readOnlyTool struct {
	// programs are the names the toolchain runs by, in lower case: "pip"
	// and "pip3", or the "gradlew" of a wrapper a repository ships. A path
	// and the .exe, .bat and .cmd extensions of Windows are dropped before
	// the lookup, so ./gradlew, /usr/bin/ruff, ruff.exe and gradlew.bat all
	// find their row.
	programs []string
	// verbs are the subcommands, goals and tasks that read, test, check or
	// report; any other verb is refused. anyVerb covers a tool that has no
	// verbs. An empty list leaves the run to needs, as cmake has none of
	// its own that reads.
	verbs []string
	// targets says that every argument that is not a flag is a verb or a
	// target that will run, as make's targets are: all of them must be
	// allowed, not just the first.
	targets bool
	// taskNames says that a target may name a subproject and follow the
	// naming of a build plugin, as Gradle's :app:testDebugUnitTest and
	// spotlessCheck do; see readOnlyTask.
	taskNames bool
	// bare lists the verbs that only read while they take no argument, as
	// "poetry version" prints the version and "poetry version 1.2" writes it.
	bare []string
	// runner names the verb that runs another program, as "run" in
	// "uv run pytest": the program after it is checked against these same
	// rows, so "uv run pytest" is allowed where "uv run ./deploy.sh" is not.
	runner string
	// needs holds the flags one of which a run must carry to stay read-only:
	// the verb's own, the run's own under the empty verb when it names no
	// verb, and anyVerb's when the row covers every verb.
	needs map[string][]string
	// valueFlags are the flags that take the argument after them, so that
	// argument is not read as a verb or a target, as make's -C dir is not.
	valueFlags []string
	// dryRun lists the flags under which a run of any verb or target writes
	// nothing, as make -n does.
	dryRun []string
	// flags are the flags that write files, update snapshots, install or
	// publish whatever the verb: they are refused anywhere in the run.
	flags []string
}

// checkReadOnlyToolchain checks a command of a toolchain these rules hadn't
// looked at: deno, uv, pip, gradle, maven, terraform and the rest of the
// toolchains a session may reach. A program with no row keeps the answer
// checkReadOnlyCommand gave it before.
func checkReadOnlyToolchain(program string, args []string) error {
	tool, ok := readOnlyToolFor(program)
	if !ok {
		return nil
	}
	for _, arg := range args {
		if tool.writes(arg) != "" {
			return readOnlyRunError(program + " " + arg)
		}
	}
	if hasAnyFlag(args, tool.dryRun) {
		return nil
	}
	positions := tool.positionals(args)
	if len(positions) == 0 {
		return tool.checkNeeds(program, "", args)
	}
	if tool.runner != "" && args[positions[0]] == tool.runner {
		return checkReadOnlyRunNext(program, tool, args[positions[0]+1:])
	}
	checked := positions
	if !tool.targets {
		checked = positions[:1]
	}
	for _, at := range checked {
		verb := args[at]
		if !tool.allows(verb) {
			return readOnlySubcommandError(program + " " + verb)
		}
		if len(positions) > 1 && slices.Contains(tool.bare, verb) {
			return readOnlyRunError(program + " " + verb + " " + args[positions[1]])
		}
		if err := tool.checkNeeds(program, verb, args); err != nil {
			return err
		}
	}
	return nil
}

// readOnlyToolFor returns the row that governs a program, if any does.
func readOnlyToolFor(program string) (readOnlyTool, bool) {
	name := strings.ToLower(program)
	for _, suffix := range []string{".exe", ".bat", ".cmd"} {
		name = strings.TrimSuffix(name, suffix)
	}
	for _, tool := range readOnlyTools {
		for _, known := range tool.programs {
			if known == name {
				return tool, true
			}
		}
	}
	return readOnlyTool{}, false
}

// checkReadOnlyRunNext checks the program a runner verb runs, as uv run and
// poetry run do: the program must be one these rows govern, and its own
// arguments must be read-only too. A repository script or an installed
// program no row knows is refused, since nothing says it only reads.
func checkReadOnlyRunNext(program string, tool readOnlyTool, args []string) error {
	positions := tool.positionals(args)
	if len(positions) == 0 {
		return readOnlyRunError(program + " " + tool.runner + " without a program")
	}
	target := args[positions[0]]
	rest := args[positions[0]+1:]
	switch commandBase(target) {
	case "python", "python3":
		// python -m pytest is pytest: the module is the program that runs.
		if len(rest) >= 2 && rest[0] == "-m" {
			if rest[1] == "unittest" {
				return nil
			}
			target, rest = rest[1], rest[2:]
		}
	}
	if _, ok := readOnlyToolFor(commandBase(target)); !ok {
		return readOnlyRunError(program + " " + tool.runner + " " + target)
	}
	return checkReadOnlyToolchain(commandBase(target), rest)
}

// checkNeeds checks that a run carries the flag its verb needs to stay
// read-only, as black's --check and tsc's --noEmit are.
func (t readOnlyTool) checkNeeds(program, verb string, args []string) error {
	needs := t.required(verb)
	if len(needs) == 0 || hasAnyFlag(args, needs) {
		return nil
	}
	label := program
	if verb != "" {
		label += " " + verb
	}
	return readOnlyRunError(label + " without " + needs[0])
}

// required returns the flags one of which a run must carry: the verb's own,
// the run's own when it names no verb, or anyVerb's when the row covers every
// verb.
func (t readOnlyTool) required(verb string) []string {
	if verb == "" && !t.allowsAny() {
		return t.needs[""]
	}
	if needs, ok := t.needs[verb]; ok {
		return needs
	}
	if t.allowsAny() {
		return t.needs[anyVerb]
	}
	return nil
}

// allows reports whether a verb, a goal or a target is one the row reads with.
func (t readOnlyTool) allows(verb string) bool {
	for _, allowed := range t.verbs {
		if allowed == anyVerb || allowed == verb {
			return true
		}
	}
	return t.taskNames && readOnlyTask(verb)
}

// readOnlyTask reports whether a Gradle task tests, compiles or checks, going
// by the names Gradle and its common plugins give such tasks. The task may be
// one of a subproject, as :app:test is.
func readOnlyTask(task string) bool {
	name := task[strings.LastIndexByte(task, ':')+1:]
	switch name {
	case "test", "check", "lint", "detekt", "classes", "testClasses", "dependencies", "tasks", "properties":
		return true
	}
	if strings.HasPrefix(name, "connected") || strings.HasPrefix(name, "device") {
		// These install the app on a phone first.
		return false
	}
	return strings.HasPrefix(name, "test") || strings.HasPrefix(name, "compile") ||
		strings.HasSuffix(name, "Test") || strings.HasSuffix(name, "Check")
}

// allowsAny reports whether the row covers every verb of its tool.
func (t readOnlyTool) allowsAny() bool {
	for _, allowed := range t.verbs {
		if allowed == anyVerb {
			return true
		}
	}
	return false
}

// positionals returns where in args the verbs, targets and file names are:
// the arguments that are not flags, and not the argument a flag takes.
func (t readOnlyTool) positionals(args []string) []int {
	at := make([]int, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			for j := i + 1; j < len(args); j++ {
				at = append(at, j)
			}
			return at
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if !strings.Contains(arg, "=") && t.takesValue(arg) {
				i++
			}
			continue
		}
		at = append(at, i)
	}
	return at
}

// takesValue reports whether a flag takes the argument after it.
func (t readOnlyTool) takesValue(flag string) bool {
	for _, known := range t.valueFlags {
		if known == flag {
			return true
		}
	}
	return false
}

// writes returns the flag of the row that an argument carries, as --write or
// --write=true, or "" when the argument is one a read-only run may carry.
func (t readOnlyTool) writes(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	for _, flag := range t.flags {
		if arg == flag || name == flag {
			return flag
		}
	}
	return ""
}

// hasAnyFlag reports whether args carries one of the flags, written as the
// flag or as the flag and a value. A flag that is switched off, as
// -check=false is, is not carried.
func hasAnyFlag(args, flags []string) bool {
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		off := strings.EqualFold(value, "false") || value == "0"
		for _, flag := range flags {
			if arg == flag || name == flag && !off {
				return true
			}
		}
	}
	return false
}

// readOnlyRunError says that a run of a toolchain is not one a read-only
// session may make.
func readOnlyRunError(label string) error {
	return fmt.Errorf("%w: %q is not a read-only run", ErrReadOnly, label)
}
