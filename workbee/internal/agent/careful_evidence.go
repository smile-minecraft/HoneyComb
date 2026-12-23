package agent

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// testStatus is what one command run says about one named test.
type testStatus int

const (
	// testUnproven is every run that says nothing for sure: the test did not
	// compile, was not selected, was skipped, came from a cache, or the output
	// and the exit code disagree.
	testUnproven testStatus = iota
	testFailed
	testPassed
)

// testLine is one output line, with its package when the runner names it.
type testLine struct {
	pkg  string
	text string
}

// testFormat recognises how one family of runners reports one test. %s stands
// for the quoted test name and the first group is the word or the glyph that
// carries the outcome. A format is anchored on both sides of the name, so
// "TestSave" never answers for "TestSaveTwice" and a log line that happens to
// mention the test answers for nothing.
type testFormat struct {
	pattern string
	// status overrides the meaning of the captured word.
	status map[string]testStatus
}

var testFormats = []testFormat{
	// go test -v, also through -json.
	{pattern: `^\s*--- (PASS|FAIL|SKIP): %s(?: \(|$)`},
	// cargo test and deno test.
	{pattern: `^(?:test )?(?:\S+::)?%s(?: - should panic)? \.\.\. (ok|FAILED|ignored)`},
	// cargo nextest.
	{pattern: `^\s*(PASS|FAIL|SKIP) \[[^\]]*\] (?:.*[ :])?%s$`},
	// pytest -v, its summary lines and its parallel workers.
	{pattern: `^(?:\[gw\d+\] )?(?:\S+::)?%s(?:\[.*\])? (PASSED|FAILED|SKIPPED|XFAIL|XPASS|ERROR)(?:\s|$)`},
	{pattern: `^(?:\[gw\d+\] (?:\[\s*\d+%%\] )?)?(PASSED|FAILED|SKIPPED|XFAIL|XPASS|ERROR) (?:\S+::)?%s(?:\[.*\])?(?: - .*)?$`},
	// python -m unittest -v. An ERROR there is an exception in the test body.
	{pattern: `^%s \(.*\.\.\. (ok|FAIL|ERROR|skipped|expected failure)`, status: map[string]testStatus{"error": testFailed}},
	// vitest, jest, mocha and node --test, which mark the outcome with a glyph.
	{pattern: "^\\s*([\u2713\u2714\u221a\u2717\u2715\u00d7\u2716\u2718\u25cb\u2193])\\s+(?:.* [>\u203a] )?%s(?:\\s+\\(?[\\d.]+\\s?m?s\\)?)?$"},
	{pattern: `^\s*(FAIL)\s+(?:.* > )%s$`},
	{pattern: "^\\s*(\u25cf) (?:.* \u203a )?%s$"},
	{pattern: `^\s*(\d+\)) %s:?$`},
	// bun test.
	{pattern: `^\((pass|fail|skip|todo)\) (?:.* > )?%s(?: \[.*\])?$`},
	// TAP.
	{pattern: `^\s*(?:ok|not ok) \d+ (?:- )?%s\s+# ?(SKIP|skip|TODO|todo)`},
	{pattern: `^\s*(ok|not ok) \d+ (?:- )?%s$`},
	// XCTest and Swift Testing.
	{pattern: `^Test Case '(?:.*[. ])?%s\]?' (passed|failed|skipped)`},
	{pattern: `^\S*\s*Test "?%s(?:\(.*\))?"? (passed|failed|skipped)`},
	// Gradle with test logging.
	{pattern: `^(?:.* > )?%s(?:\(.*\))?(?:\[.*\])? (PASSED|FAILED|SKIPPED)$`},
	// dotnet test with the normal console logger.
	{pattern: `^\s*(Passed|Failed|Skipped) (?:\S+\.)?%s(?:\(.*\))?(?: \[.*\])?$`},
	// GoogleTest and ctest.
	{pattern: `^\[\s+(OK|FAILED|SKIPPED)\s+\] %s(?: \(.*\))?$`},
	{pattern: `^\s*\d+/\d+ Test\s+#\d+: %s \.*\s*(?:\*\*\*)?(Passed|Failed|Exception|Not Run|Skipped|Timeout)`},
}

// outcomeWords maps a captured word to a status. Everything else, such as a
// skip, an expected failure or an error before the test body, proves nothing.
var outcomeWords = map[string]testStatus{
	"pass": testPassed, "passed": testPassed, "ok": testPassed,
	"\u2713": testPassed, "\u2714": testPassed, "\u221a": testPassed,
	"fail": testFailed, "failed": testFailed, "not ok": testFailed, "exception": testFailed,
	"\u2717": testFailed, "\u2715": testFailed, "\u00d7": testFailed,
	"\u2716": testFailed, "\u2718": testFailed, "\u25cf": testFailed,
}

var (
	ansiSequence = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
	mochaFailure = regexp.MustCompile(`^\d+\)$`)
	goPackage    = regexp.MustCompile(`^(?:ok|FAIL|\?)\s+\S+\s`)
	replayed     = regexp.MustCompile(`cache hit, (?:replaying|suppressing)|\[(?:local|remote) cache\]|\[existing outputs match the cache`)
	notCompiled  = regexp.MustCompile(`(?i)\[(?:build|setup) failed\]|could not compile|errors? during collection|error collecting|compilation (?:failed|error)|error TS\d+|SyntaxError|cannot find module|failed to resolve import`)
	notSelected  = regexp.MustCompile(`(?i)no tests? (?:to run|ran|found|files found)|collected 0 items|running 0 tests|executed 0 tests`)
)

// readTest says what one finished command proves about the test called name. It
// uses the exit code and the output the harness recorded, never what the model
// says about them.
//
//   - A failure needs a line of the runner that reports this test as failed and
//     a non-zero exit code. Code that does not compile is no failure of the
//     test, because the test never ran.
//   - A pass needs a line that reports this test as passed and exit code zero.
//   - A run that timed out, was killed, was blocked by the sandbox, skipped the
//     test, never selected it or replayed a cached result proves nothing.
func readTest(name string, outcome sandbox.CommandResult) (testStatus, string) {
	switch {
	case outcome.TimedOut:
		return testUnproven, "the command timed out"
	case outcome.OOMKilled:
		return testUnproven, "the command was killed for using too much memory"
	case outcome.SandboxBlockedIPC:
		return testUnproven, "the sandbox blocked local sockets, which says nothing about the program"
	}
	lines := testLines(outcome.Stdout, outcome.Stderr)
	formats := compileFormats(name)
	passed, failed, other, cached := false, false, false, false
	for at, line := range lines {
		status, found := formats.read(line.text)
		if !found {
			continue
		}
		switch status {
		case testPassed:
			passed = true
			cached = cached || fromGoCache(lines, at)
		case testFailed:
			failed = true
		default:
			other = true
		}
	}
	output := outcome.Stdout + "\n" + outcome.Stderr
	switch {
	case failed && outcome.ExitCode != 0:
		return testFailed, "failed"
	case failed:
		return testUnproven, "the output reports a failure, but the command exited with code 0"
	case other:
		return testUnproven, "the test was skipped, was expected to fail, or stopped before its body ran"
	case passed && outcome.ExitCode != 0:
		return testUnproven, "the test passed, but the command as a whole failed"
	case passed && (cached || replayed.MatchString(output)):
		return testUnproven, "the result came from a cache; run it again without the cache, for go test with -count=1"
	case passed:
		return testPassed, "passed"
	case outcome.ExitCode != 0 && notCompiled.MatchString(output):
		return testUnproven, "the code did not compile or load, so the test never ran; add a stub so that the test itself runs and fails"
	case notSelected.MatchString(output):
		return testUnproven, "the command selected no test of that name"
	case outcome.Truncated:
		return testUnproven, "the output was too long to be read in full and does not show the test; select fewer tests"
	default:
		return testUnproven, "the output has no result line for the test; use the exact name and the verbose output of the runner, for example go test -v or pytest -v"
	}
}

type compiledFormat struct {
	*regexp.Regexp
	status map[string]testStatus
}

type compiledFormats []compiledFormat

func compileFormats(name string) compiledFormats {
	quoted := regexp.QuoteMeta(name)
	compiled := make(compiledFormats, 0, len(testFormats))
	for _, format := range testFormats {
		source := strings.Replace(strings.ReplaceAll(format.pattern, "%%", "%"), "%s", quoted, 1)
		compiled = append(compiled, compiledFormat{regexp.MustCompile(source), format.status})
	}
	return compiled
}

// read returns what one line reports about the test, if it does.
func (f compiledFormats) read(text string) (testStatus, bool) {
	for _, format := range f {
		match := format.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		word := strings.ToLower(match[1])
		if status, ok := format.status[word]; ok {
			return status, true
		}
		if mochaFailure.MatchString(word) {
			return testFailed, true
		}
		return outcomeWords[word], true
	}
	return testUnproven, false
}

// testLines splits the output into lines without colour codes, and unwraps the
// JSON events of go test -json.
func testLines(streams ...string) []testLine {
	var lines []testLine
	for _, stream := range streams {
		for _, raw := range strings.Split(stream, "\n") {
			text := strings.TrimRight(ansiSequence.ReplaceAllString(raw, ""), "\r\t ")
			if text == "" {
				continue
			}
			line := testLine{text: text}
			if strings.HasPrefix(text, "{") {
				var event struct {
					Action  string
					Package string
					Output  string
				}
				if json.Unmarshal([]byte(text), &event) == nil && event.Action != "" {
					line = testLine{pkg: event.Package, text: strings.TrimRight(event.Output, "\r\n\t ")}
				}
			}
			lines = append(lines, line)
		}
	}
	return lines
}

// fromGoCache reports whether the package line that closes the test at index at
// says that go test repeated an earlier result.
func fromGoCache(lines []testLine, at int) bool {
	for _, line := range lines[at+1:] {
		if line.pkg == lines[at].pkg && goPackage.MatchString(line.text+" ") {
			return strings.Contains(line.text, "(cached)")
		}
	}
	return false
}

var (
	testDirectory  = regexp.MustCompile(`^(?:tests?|testdata|__tests__|__mocks__|__snapshots__|__fixtures__|.*[A-Za-z0-9]Tests?)$`)
	testFileName   = regexp.MustCompile(`(?:_test\.\w+|[._-](?:test|spec)\.\w+|_spec\.rb|Tests?\.(?:java|kt|kts|scala|swift|cs|groovy|php))$|^(?:test_.*\.py|conftest\.py)$`)
	testIdentifier = regexp.MustCompile(`(?:Test|Fuzz|Benchmark|test)[A-Za-z0-9_]{3,}`)
)

// isTestPath reports whether a path holds tests or what only tests use.
func isTestPath(file string) bool {
	if strings.HasSuffix(file, worktree.InlineTests) {
		return true
	}
	dir, base := path.Split(file)
	if testFileName.MatchString(base) {
		return true
	}
	for _, segment := range strings.Split(strings.Trim(dir, "/"), "/") {
		if testDirectory.MatchString(segment) {
			return true
		}
	}
	return false
}
