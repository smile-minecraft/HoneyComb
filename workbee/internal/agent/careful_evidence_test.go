package agent

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

func TestReadTestJudgesRunnerOutput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, test, stdout, stderr string
		exit                       int
		want                       testStatus
		detail                     string
	}{
		{name: "go fail", test: "TestSave", stdout: "--- FAIL: TestSave (0.00s)\nFAIL\nFAIL\tx\t0.1s", exit: 1, want: testFailed},
		{name: "go panic", test: "TestSave", stdout: "--- FAIL: TestSave (0.00s)\npanic: boom [recovered]", exit: 2, want: testFailed},
		{name: "go pass", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nPASS\nok  \tx\t0.1s", want: testPassed},
		{name: "go subtest", test: "TestSave/empty", stdout: "--- FAIL: TestSave (0.00s)\n    --- FAIL: TestSave/empty (0.00s)", exit: 1, want: testFailed},
		{name: "go other subtest failed", test: "TestSave/empty", stdout: "--- FAIL: TestSave (0.00s)\n    --- FAIL: TestSave/emptyish (0.00s)", exit: 1, want: testUnproven},
		{name: "go longer name", test: "TestSave", stdout: "--- PASS: TestSaveTwice (0.00s)\nok  \tx\t0.1s", want: testUnproven, detail: "no result line"},
		{name: "go skip", test: "TestSave", stdout: "--- SKIP: TestSave (0.00s)\nok  \tx\t0.1s", want: testUnproven, detail: "skipped"},
		{name: "go build failed", test: "TestSave", stdout: "# x\n./x_test.go:3: undefined: Save\nFAIL\tx [build failed]", exit: 1, want: testUnproven, detail: "did not compile"},
		{name: "go nothing selected", test: "TestSave", stdout: "testing: warning: no tests to run\nPASS\nok  \tx\t0.1s [no tests to run]", want: testUnproven, detail: "selected no test"},
		{name: "go without verbose", test: "TestSave", stdout: "ok  \tx\t0.1s", want: testUnproven, detail: "go test -v"},
		{name: "go cached", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nPASS\nok  \tx\t(cached)", want: testUnproven, detail: "-count=1"},
		{name: "go cached elsewhere", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nPASS\nok  \tx\t0.1s\n--- PASS: TestOther (0.00s)\nok  \ty\t(cached)", want: testUnproven, detail: "-count=1"},
		{name: "go json", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + goJSON("", "ok  \tx\t0.1s\n"), want: testPassed},
		{name: "go json cached elsewhere", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + `{"Action":"output","Package":"y","Output":"ok  \ty\t(cached)\n"}` + "\n" + goJSON("", "ok  \tx\t0.1s\n"), want: testUnproven, detail: "-count=1"},
		{name: "go json cached", test: "TestSave", stdout: `{"Action":"output","Package":"x","Test":"TestSave","Output":"--- PASS: TestSave (0.00s)\n"}` + "\n" + `{"Action":"output","Package":"x","Output":"ok  \tx\t(cached)\n"}`, want: testUnproven, detail: "cache"},
		{name: "same name fails in one package", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nok  \tx\t0.1s\n--- FAIL: TestSave (0.00s)\nFAIL\ty\t0.1s", exit: 1, want: testUnproven, detail: "passed and as failed"},
		{name: "failure hidden by exit code", test: "TestSave", stdout: "--- FAIL: TestSave (0.00s)", want: testUnproven, detail: "exited with code 0"},
		{name: "pass in a failed command", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\n--- FAIL: TestOther (0.00s)", exit: 1, want: testUnproven, detail: "as a whole failed"},
		{name: "name only mentioned", test: "TestSave", stdout: "running TestSave: PASS maybe", want: testUnproven},
		{name: "cargo", test: "store::saves", stdout: "running 1 test\ntest store::saves ... FAILED", exit: 101, want: testFailed},
		{name: "cargo module prefix", test: "saves", stdout: "test store::tests::saves ... ok", want: testPassed},
		{name: "cargo ignored", test: "saves", stdout: "test store::tests::saves ... ignored", want: testUnproven},
		{name: "cargo does not compile", test: "saves", stderr: "error[E0425]: cannot find function\nerror: could not compile `x`", exit: 101, want: testUnproven, detail: "did not compile"},
		{name: "pytest", test: "test_save", stdout: "tests/test_a.py::test_save FAILED        [100%]", exit: 1, want: testFailed},
		{name: "pytest parameter", test: "test_save[0]", stdout: "tests/test_a.py::test_save[0] PASSED [100%]", want: testPassed},
		{name: "pytest worker", test: "test_save", stdout: "[gw1] [ 50%] PASSED tests/test_a.py::test_save", want: testPassed},
		{name: "pytest fixture error", test: "test_save", stdout: "tests/test_a.py::test_save ERROR [100%]", exit: 1, want: testUnproven},
		{name: "pytest expected failure", test: "test_save", stdout: "tests/test_a.py::test_save XFAIL [100%]", want: testUnproven},
		{name: "pytest collection", test: "test_save", stdout: "ERROR collecting tests/test_a.py\nImportError", exit: 2, want: testUnproven, detail: "did not compile"},
		{name: "unittest", test: "test_save", stderr: "test_save (a.B.test_save) ... ERROR", exit: 1, want: testFailed},
		{name: "vitest", test: "saves twice", stdout: " \u2713 a.test.ts > store > saves twice 3ms", want: testPassed},
		{name: "vitest failure in colour", test: "saves twice", stdout: "\x1b[31m   \u00d7\x1b[39m saves twice\x1b[32m 3\x1b[2mms\x1b[22m", exit: 1, want: testFailed},
		{name: "jest", test: "saves twice", stderr: "    \u2715 saves twice (3 ms)", exit: 1, want: testFailed},
		{name: "jest other test", test: "saves twice", stderr: "    \u2713 never saves twice (3 ms)", want: testUnproven},
		{name: "mocha", test: "saves twice", stdout: "    1) saves twice", exit: 1, want: testFailed},
		{name: "bun", test: "saves twice", stderr: "(fail) store > saves twice [0.10ms]", exit: 1, want: testFailed},
		{name: "tap", test: "saves twice", stdout: "not ok 1 - saves twice", exit: 1, want: testFailed},
		{name: "tap skip", test: "saves twice", stdout: "ok 1 - saves twice # SKIP", want: testUnproven},
		{name: "xctest", test: "testSave", stdout: "Test Case '-[AppTests.StoreTests testSave]' passed (0.001 seconds).", want: testPassed},
		{name: "swift testing", test: "saves()", stdout: "\u2718 Test saves() failed after 0.001 seconds with 1 issue.", exit: 1, want: testFailed},
		{name: "gradle", test: "savesTwice", stdout: "StoreTest > savesTwice() FAILED", exit: 1, want: testFailed},
		{name: "dotnet", test: "SavesTwice", stdout: "  Passed App.StoreTests.SavesTwice [3 ms]", want: testPassed},
		{name: "googletest", test: "Store.Saves", stdout: "[       OK ] Store.Saves (0 ms)", want: testPassed},
		{name: "turbo replay", test: "saves twice", stdout: "app:test: cache hit, replaying logs abc\n \u2713 saves twice 3ms", want: testUnproven, detail: "cache"},

		// What a test prints must not hide what the runner says.
		{name: "text like a summary hides the cache", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nok spoof text\nPASS\nok  \tx\t(cached)", want: testUnproven, detail: "-count=1"},
		{name: "summary glued to other output", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nPASS\nno newlineok  \tx\t(cached)\tcoverage: 10.0% of statements", want: testUnproven, detail: "-count=1"},
		{name: "json text like a summary hides the cache", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + goJSON("", "ok spoof text\n") + goJSON("", "ok  \tx\t(cached)\n"), want: testUnproven, detail: "-count=1"},
		{name: "json summary in pieces", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + goJSON("", "ok  \tx\t") + goJSON("", "(cached)\n"), want: testUnproven, detail: "-count=1"},
		{name: "json summary in pieces of other tests", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + goJSON("TestOther", "ok  \tx") + goJSON("", "\t(cached)\n"), want: testUnproven, detail: "-count=1"},
		{name: "json behind text without a newline", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + "noise" + goJSON("", "ok  \tx\t(cached)\n"), want: testUnproven, detail: "-count=1"},
		{name: "json result as an event", test: "TestSave", stdout: `{"Action":"fail","Package":"x","Test":"TestSave"}` + "\n", exit: 1, want: testFailed},
		{name: "json skip behind a printed pass", test: "TestSave", stdout: goJSON("TestSave", "--- PASS: TestSave (0.00s)\n") + `{"Action":"skip","Package":"x","Test":"TestSave"}` + "\n", want: testUnproven, detail: "skipped"},
		{name: "printed pass and nothing selected", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\ntesting: warning: no tests to run\nPASS\nok  \tx\t0.1s [no tests to run]", want: testUnproven, detail: "one package"},
		{name: "printed failure and a broken build", test: "TestSave", stdout: "--- FAIL: TestSave (0.00s)\nFAIL\tx [build failed]", exit: 1, want: testUnproven, detail: "did not compile"},
		{name: "printed failure and a broken cargo build", test: "saves", stdout: "test saves ... FAILED", stderr: "error: could not compile `x` (lib) due to 1 previous error", exit: 101, want: testUnproven, detail: "did not compile"},
		{name: "printed failure of a passing test", test: "TestSave", stdout: "--- FAIL: TestSave (0.00s)\n--- PASS: TestSave (0.00s)\n--- FAIL: TestOther (0.00s)", exit: 1, want: testUnproven, detail: "passed and as failed"},
		{name: "printed pass and a glued skip", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nnoise--- SKIP: TestSave (0.00s)\nPASS\nok  \tx\t0.1s", want: testUnproven, detail: "skipped"},
		{name: "glued failure", test: "TestSave", stdout: "noise--- FAIL: TestSave (0.00s)\nFAIL", exit: 1, want: testFailed},
		{name: "pytest printed pass and a skip on its own line", test: "test_save", stdout: "a.py::test_save \nb.py::test_save PASSED\nSKIPPED (no database)   [100%]", want: testUnproven, detail: "skipped"},
		{name: "unittest printed pass and a skip on its own line", test: "test_save", stderr: "test_save (a.B.test_save) ... \ntest_save (a.B) ... ok\nskipped 'no database'", want: testUnproven, detail: "skipped"},
		{name: "node printed pass and a skip", test: "saves twice", stdout: "\u2714 saves twice (1ms)\n\ufe63 saves twice (0.1ms) # SKIP", want: testUnproven, detail: "skipped"},
		{name: "tap printed pass and a skip", test: "saves twice", stdout: "ok 1 - saves twice\nok 1 - saves twice # Skip no database", want: testUnproven, detail: "skipped"},
		{name: "nx replay with colours", test: "saves twice", stdout: "nx run app:test  [\x1b[2mlocal cache\x1b[22m]\n \u2713 saves twice 3ms", want: testUnproven, detail: "cache"},
		{name: "open colour code before a summary", test: "TestSave", stdout: "--- PASS: TestSave (0.00s)\nPASS\n\x1b[ok  \tx\t(cached)", want: testUnproven, detail: "-count=1"},
		{name: "open colour code before a skip", test: "test_save", stdout: "b.py::test_save PASSED\n\x1b[31SKIPPED (no database)", want: testUnproven, detail: "skipped"},
		{name: "name with pattern characters", test: "a.*(b)", stdout: " \u2713 axx(b) 3ms", want: testUnproven},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			status, detail := readTest(testCase.test, sandbox.CommandResult{Stdout: testCase.stdout, Stderr: testCase.stderr, ExitCode: testCase.exit})
			if status != testCase.want || !strings.Contains(detail, testCase.detail) {
				t.Fatalf("readTest = %v, %q; want %v with %q", status, detail, testCase.want, testCase.detail)
			}
		})
	}
}

// goJSON is one output event of go test -json.
func goJSON(test, output string) string {
	event := map[string]string{"Action": "output", "Package": "x", "Output": output}
	if test != "" {
		event["Test"] = test
	}
	encoded, _ := json.Marshal(event)
	return string(encoded) + "\n"
}

func TestReadTestIgnoresRunsThatWereCutShort(t *testing.T) {
	t.Parallel()
	failed := "--- FAIL: TestSave (0.00s)"
	for name, outcome := range map[string]sandbox.CommandResult{
		"timeout": {Stdout: failed, ExitCode: 1, TimedOut: true},
		"memory":  {Stdout: failed, ExitCode: 1, OOMKilled: true},
		"sandbox": {Stdout: failed, ExitCode: 1, SandboxBlockedIPC: true},
		// The part that is missing may hold the line that takes the result back.
		"long failure": {Stdout: failed, ExitCode: 1, Truncated: true},
		"long pass":    {Stdout: "--- PASS: TestSave (0.00s)", Truncated: true},
	} {
		if status, detail := readTest("TestSave", outcome); status != testUnproven {
			t.Errorf("%s: readTest = %v, %q; want no proof", name, status, detail)
		}
	}
}

// TestReadTestAgreesWithGoTest reads what the real go test prints, so the
// formats above can not drift away from the tool.
func TestReadTestAgreesWithGoTest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "go.mod", "module example.test/demo\n\ngo 1.21\n")
	const test = "package demo\n\nimport \"testing\"\n\nfunc TestTwo(t *testing.T) {\n\tif Two() != 2 {\n\t\tt.Fatal(\"not two\")\n\t}\n}\n"
	run := func(args ...string) (testStatus, string) {
		cmd := exec.Command("go", append([]string{"test"}, args...)...)
		cmd.Dir = env.root
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local")
		out, _ := cmd.CombinedOutput()
		return readTest("TestTwo", sandbox.CommandResult{Stdout: string(out), ExitCode: cmd.ProcessState.ExitCode()})
	}
	expect := func(step string, want testStatus, fragment string, args ...string) {
		t.Helper()
		if status, detail := run(args...); status != want || !strings.Contains(detail, fragment) {
			t.Fatalf("%s: readTest = %v, %q; want %v with %q", step, status, detail, want, fragment)
		}
	}
	env.writeFile(t, filepath.Join("two_test.go"), test)
	expect("no function yet", testUnproven, "did not compile", "-v", "./...")
	env.writeFile(t, "two.go", "package demo\n\nfunc Two() int { return 1 }\n")
	expect("stub", testFailed, "", "-v", "./...")
	expect("stub as json", testFailed, "", "-json", "./...")
	env.writeFile(t, "two.go", "package demo\n\nfunc Two() int { return 2 }\n")
	expect("fixed", testPassed, "", "-v", "-count=1", "./...")
	expect("fixed as json", testPassed, "", "-json", "-count=1", "./...")
	expect("first run fills the cache", testPassed, "", "-v", "./...")
	expect("cached", testUnproven, "-count=1", "-v", "./...")
	// go test keeps the two output modes apart in its cache.
	expect("first json run fills the cache", testPassed, "", "-json", "./...")
	expect("cached as json", testUnproven, "-count=1", "-json", "./...")
	expect("not verbose", testUnproven, "go test -v", "-count=1", "./...")
	expect("not selected", testUnproven, "selected no test", "-v", "-count=1", "-run", "TestThree", "./...")
}

func TestIsTestPath(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"a/b_test.go": true, "a/testdata/x.json": true, "tests/util.py": true, "src/__tests__/a.ts": true,
		"src/a.test.tsx": true, "src/a.spec.ts": true, "pkg/test_a.py": true, "conftest.py": true,
		"src/test/java/A.java": true, "StoreTests.swift": true, "AppTests/Fake.swift": true, "spec/a_spec.rb": true,
		"src/lib.rs#inline-tests": true,
		"fixtures/a.json":         true, "pkg/fixture/a.go": true, "e2e/login.ts": true, "src/__snapshots__/a.snap": true, "src/a.snap": true,
		"src/__fixtures__/a.ts": true, "src/test-utils/render.ts": true, "test_data/a.csv": true, "testutil/fake.go": true,
		"integration-tests/a.rs": true, "cypress/support/a.ts": true, "src/login.cy.ts": true, "src/login.e2e.ts": true, "want/a.golden": true, "internal/mocks/store.go": true,
		"src/latest-data/a.ts": false, "src/contest/a.ts": false, "src/e2e.ts": false, "src/snapshots/store.go": false,
		"a/b.go": false, "latest/a.go": false, "contest.py": false, "src/attest.ts": false,
		"src/lib.rs": false, "testing.go": false, "docs/tests.md": false,
	} {
		if got := isTestPath(path); got != want {
			t.Errorf("isTestPath(%q) = %v, want %v", path, got, want)
		}
	}
}
