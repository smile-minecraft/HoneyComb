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
	// Output without a newline runs into the line of the runner. That may cost a
	// pass, but it must not hide a failure or a skip.
	{pattern: `--- (FAIL|SKIP): %s(?: \(|$)`},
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
	{pattern: `^\s*\S+\s+(?:.* > )?%s(?: \([\d.]+\s?m?s\))? # (?i:(SKIP|TODO))`},
	{pattern: "^\\s*([\u2713\u2714\u221a\u2717\u2715\u00d7\u2716\u2718\u25cb\u2193\ufe63])\\s+(?:.* [>\u203a] )?%s(?:\\s+\\(?[\\d.]+\\s?m?s\\)?)?$"},
	{pattern: `^\s*(FAIL)\s+(?:.* > )%s$`},
	{pattern: "^\\s*(\u25cf) (?:.* \u203a )?%s$"},
	{pattern: `^\s*(\d+\)) %s:?$`},
	// bun test.
	{pattern: `^\((pass|fail|skip|todo)\) (?:.* > )?%s(?: \[.*\])?$`},
	// TAP.
	{pattern: `^\s*(?:ok|not ok) \d+ (?:- )?%s\s+# ?(?i:(SKIP|TODO))`},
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
	// ansiSequence covers colours, erasing and cursor moves. A sequence a test
	// left open ends at the first letter after it, so no letter that starts a
	// word of a runner may end one here.
	ansiSequence = regexp.MustCompile("\x1b\\[(?:\\?[0-9]+[hl]|[0-9;]*[mKJHABCDG]?)")
	mochaFailure = regexp.MustCompile(`^\d+\)$`)
	// loneOutcome is a skip whose test name ended up on an earlier line, because
	// the test printed something in between.
	loneOutcome = regexp.MustCompile(`^(?:SKIPPED|XFAIL|XPASS)(?: \(.*\))?(?:\s+\[\s*\d+%\])?$|^skipped ['"]|^(?:expected failure|unexpected success)$`)
	// goCached matches the summary of a package anywhere in a line, because
	// output without a newline can precede it.
	goCached = regexp.MustCompile(`ok\s+\S+\s+\(cached\)`)
	replayed = regexp.MustCompile(`cache hit, (?:replaying|suppressing)|\[(?:local|remote) cache\]|\[existing outputs match the cache|Nx read the output from the cache`)
	// goNothingRan and brokenBuild are the exact words of the tools. They count
	// against a result even when the output shows one, so they are narrower than
	// the two below, which only explain why there is none.
	goNothingRan = regexp.MustCompile(`testing: warning: no tests to run|\[no tests to run\]`)
	brokenBuild  = regexp.MustCompile(`\[(?:build|setup) failed\]|(?m:^error: could not compile )|Interrupted: \d+ errors? during collection|(?m:^ERROR collecting )|Test suite failed to run`)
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
//
// A test can print lines that look like those of its runner. So a sign that
// speaks against the result counts wherever it stands, for whichever package,
// and nothing printed next to it takes it back. A command that selects one test
// in one package never meets that by accident.
func readTest(name string, outcome sandbox.CommandResult) (testStatus, string) {
	switch {
	case outcome.TimedOut:
		return testUnproven, "the command timed out"
	case outcome.OOMKilled:
		return testUnproven, "the command was killed for using too much memory"
	case outcome.SandboxBlockedIPC:
		return testUnproven, "the sandbox blocked local sockets, which says nothing about the program"
	case outcome.Truncated:
		return testUnproven, "the output was too long to be read in full; select fewer tests or print less"
	}
	lines := testLines(name, outcome.Stdout, outcome.Stderr)
	formats := compileFormats(name)
	passed, failed, other, lone := false, false, false, false
	for _, line := range lines {
		lone = lone || loneOutcome.MatchString(line)
		status, found := formats.read(line)
		if !found {
			continue
		}
		switch status {
		case testPassed:
			passed = true
		case testFailed:
			failed = true
		default:
			other = true
		}
	}
	output := strings.Join(lines, "\n")
	shown := passed || failed
	switch {
	case other || shown && lone:
		return testUnproven, "the test was skipped, was expected to fail, or stopped before its body ran; select only this test if that was another one"
	case passed && failed:
		return testUnproven, "the output reports the test both as passed and as failed; select the one test in the one package that has it"
	case goCached.MatchString(output) || replayed.MatchString(output):
		return testUnproven, "a result in the output came from a cache; run it again without the cache, for go test with -count=1"
	case shown && goNothingRan.MatchString(output):
		return testUnproven, "a package in the output ran no test; name only the one package that has the test"
	case failed && brokenBuild.MatchString(output):
		return testUnproven, "a part of the code did not compile or load, so it is unclear what ran; select only what the test needs"
	case failed && outcome.ExitCode != 0:
		return testFailed, "failed"
	case failed:
		return testUnproven, "the output reports a failure, but the command exited with code 0"
	case passed && outcome.ExitCode != 0:
		return testUnproven, "the test passed, but the command as a whole failed"
	case passed:
		return testPassed, "passed"
	case outcome.ExitCode != 0 && notCompiled.MatchString(output):
		return testUnproven, "the code did not compile or load, so the test never ran; add a stub so that the test itself runs and fails"
	case notSelected.MatchString(output):
		return testUnproven, "the command selected no test of that name"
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

// jsonEvent finds the start of a go test -json event, also behind output that
// did not end with a newline.
var jsonEvent = regexp.MustCompile(`\{"(?:Time|Action|ImportPath)":"`)

// testLines splits the output into lines without colour codes. The events of go
// test -json are put together again first, because one line can arrive in
// several of them: once for each test and once for each package. A result event
// of the test itself becomes the line that go test -v prints for it.
func testLines(name string, streams ...string) []string {
	var lines []string
	add := func(text string) {
		for _, line := range strings.Split(ansiSequence.ReplaceAllString(text, ""), "\n") {
			if line = strings.TrimRight(line, "\r\t "); line != "" {
				lines = append(lines, line)
			}
		}
	}
	for _, stream := range streams {
		var order []string
		joined := map[string]*strings.Builder{}
		collect := func(key, text string) {
			if joined[key] == nil {
				joined[key] = &strings.Builder{}
				order = append(order, key)
			}
			joined[key].WriteString(text)
		}
		var plain strings.Builder
		for _, raw := range strings.Split(stream, "\n") {
			var event struct {
				Action  string
				Package string
				Test    string
				Output  string
			}
			at := jsonEvent.FindStringIndex(raw)
			if at == nil || json.Unmarshal([]byte(strings.TrimSpace(raw[at[0]:])), &event) != nil || event.Action == "" {
				plain.WriteString(raw + "\n")
				continue
			}
			plain.WriteString(raw[:at[0]] + "\n")
			if event.Test == name {
				if word, ok := map[string]string{"pass": "PASS", "fail": "FAIL", "skip": "SKIP"}[event.Action]; ok {
					lines = append(lines, "--- "+word+": "+name)
				}
			}
			collect(event.Package+"\x00"+event.Test, event.Output)
			collect(event.Package, event.Output)
		}
		add(plain.String())
		for _, key := range order {
			add(joined[key].String())
		}
	}
	return lines
}

var (
	testDirectory = regexp.MustCompile(`^(?:tests?|testdata|test[-_].+|.+[-_]tests?|testutils?|testhelpers?|e2e|fixtures?|goldens?|mocks|cypress|__(?:tests|mocks|snapshots|fixtures)__|.*[A-Za-z0-9]Tests?)$`)
	testFileName  = regexp.MustCompile(`(?:_test\.\w+|[._-](?:test|spec|e2e|cy)\.\w+|_spec\.rb|Tests?\.(?:java|kt|kts|scala|swift|cs|groovy|php)|\.(?:snap|golden))$|^(?:test_.*\.py|conftest\.py)$`)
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
