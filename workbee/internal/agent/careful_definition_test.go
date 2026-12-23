package agent

import "testing"

const goTests = `package demo

import (
	"testing"

	check "example.test/check"
)

var cases = []struct{ in, want int }{{1, 2}, {limit, 3}}

const limit = 2

func TestTwo(t *testing.T) {
	for _, c := range cases {
		check.Equal(t, helper(c.in), c.want)
	}
}

func helper(n int) int { return n + 1 }

type Suite struct{}

func TestSuite(t *testing.T) { run(t, new(Suite)) }

func (s *Suite) TestSave() { s.save(1) }
`

// TestGoDefinitionCoversTheTestAlone says which edits of a Go test file void
// the proof of one of its tests.
func TestGoDefinitionCoversTheTestAlone(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		test, from, to string
		voids          bool
	}{
		"another test":            {"TestTwo", "func helper", "func TestMore(t *testing.T) {}\n\nfunc helper", false},
		"a helper":                {"TestTwo", "return n + 1", "return n + 2", false},
		"a documented test":       {"TestTwo", "func TestTwo", "// TestMore is new.\nfunc TestMore(t *testing.T) {}\n\nfunc TestTwo", false},
		"another import":          {"TestTwo", `"testing"`, "\"strings\"\n\t\"testing\"", true},
		"a dot import":            {"TestTwo", `"testing"`, "\"testing\"\n\t. \"example.test/dot\"", true},
		"a blank import":          {"TestTwo", `"testing"`, "\"testing\"\n\t_ \"example.test/register\"", true},
		"an oddly named import":   {"TestTwo", `"testing"`, "\"testing\"\n\t\"example.test/go-odd.v2\"", true},
		"the package":             {"TestTwo", "package demo", "package demo_test", true},
		"a build constraint":      {"TestTwo", "package demo", "//go:build windows\n\npackage demo", true},
		"an old constraint":       {"TestTwo", "package demo", "// +build windows\n\npackage demo", true},
		"a directive on a helper": {"TestTwo", "func helper", "//go:linkname helper example.test/other.helper\nfunc helper", true},
		"a generated value":       {"TestTwo", "var cases", "//go:generate rewrite\nvar cases", true},
		"a cgo preamble":          {"TestTwo", "var cases", "// int two() { return 2; }\nimport \"C\"\n\nvar cases", true},
		"an init function":        {"TestTwo", "func helper", "func init() { cases = nil }\n\nfunc helper", true},
		"a main for tests":        {"TestTwo", "func helper", "func TestMain(m *testing.M) {}\n\nfunc helper", true},
		"the setup of a suite":    {"TestSuite/TestSave", "type Suite", "func (s *Suite) SetupTest() {}\n\ntype Suite", true},
		"the body":                {"TestTwo", "c.want)", "c.in)", true},
		"its table":               {"TestTwo", "{1, 2}", "{1, 1}", true},
		"a constant of a table":   {"TestTwo", "limit = 2", "limit = 1", true},
		"what an import means":    {"TestTwo", "example.test/check", "example.test/nothing", true},
		"the test is gone":        {"TestTwo", "func TestTwo", "func TestThree", true},
		"a subtest in the body":   {"TestTwo/one", "c.want)", "c.in)", true},
		"a method of a suite":     {"TestSuite/TestSave", "s.save(1)", "s.save(2)", true},
		"the runner of a suite":   {"TestSuite/TestSave", "new(Suite)", "nil", true},
		"a test beside a suite":   {"TestSuite/TestSave", "c.want)", "c.in)", false},
		"code that has no parse":  {"TestTwo", "return n + 1", "return n +", true},
	} {
		edited := replaceOnce(t, goTests, testCase.from, testCase.to)
		before, after := testDefinition("a/two_test.go", []byte(goTests), testCase.test), testDefinition("a/two_test.go", []byte(edited), testCase.test)
		if before == "" || (before != after) != testCase.voids {
			t.Errorf("%s: before %q, after %q, want a difference: %v", name, before, after, testCase.voids)
		}
	}
	if testDefinition("a/two.go", []byte("package demo\n\n// TestTwo covers this.\nfunc Two() {}\n"), "TestTwo") != "" {
		t.Error("product code that mentions a test counts as the test")
	}
}

func TestDefinitionOutsideGo(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		file, content, test string
		want                bool
	}{
		{"src/add.test.ts", `describe("store", () => { it("saves twice", f) })`, "store > saves twice", true},
		{"src/add.test.ts", `it("saves twice daily", f)`, "store > saves", true},
		{"src/add.test.ts", `it("saves", f)`, "store > loads", false},
		{"src/add.ts", `export function add() {}`, "add", false},
		{"src/inline.ts", `if (import.meta.vitest) { test("add", f) }`, "add", true},
		{"tests/test_a.py", "def test_save(n): pass", "tests/test_a.py::test_save[0]", true},
		{"tests/test_a.py", "def test_saved(n): pass", "tests/test_a.py::test_save[0]", false},
		{"src/lib.rs", "pub fn saves() {}", "store::tests::saves", false},
		{"src/odd.rs", "#[tokio::test]\nasync fn saves() {}", "store::tests::saves", true},
		{"src/lib.rs#inline-tests", "#[cfg(test)]\nmod tests { #[test] fn saves() {} }", "store::tests::saves", true},
		{"src/main/java/Saves.java", "class Saves { void savesTwice() {} }", "savesTwice()", false},
		{"src/main/java/Odd.java", "class Odd { @Test void savesTwice() {} }", "savesTwice()", true},
		{"src/StoreTests.cs", "public void SavesTwice() {}", "App.StoreTests.SavesTwice", true},
		// Data and documents only mention tests.
		{"docs/testing.md", "Run TestTwo first.", "TestTwo", false},
		{"tests/results.json", `{"test_save": "ok"}`, "test_save", false},
		{"src/__snapshots__/a.test.ts.snap", "exports[`saves twice 1`]", "saves twice", false},
		{"Makefile", "go test -run TestTwo", "TestTwo", false},
		{"tests/login.feature", "Scenario: logs in twice", "logs in twice", true},
		{"src/a.test.ts", "test.each([1])(`adds %i`, f)", "adds 1", false},
	} {
		if got := testDefinition(testCase.file, []byte(testCase.content), testCase.test) != ""; got != testCase.want {
			t.Errorf("%s defines %q = %v, want %v", testCase.file, testCase.test, got, testCase.want)
		}
	}
}
