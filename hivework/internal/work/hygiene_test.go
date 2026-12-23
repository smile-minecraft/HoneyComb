package work

import (
	"strings"
	"testing"
)

// diffFor builds a minimal unified diff that adds lines to a file.
func diffFor(path string, added ...string) string {
	var builder strings.Builder
	builder.WriteString("diff --git a/" + path + " b/" + path + "\n")
	builder.WriteString("--- a/" + path + "\n")
	builder.WriteString("+++ b/" + path + "\n")
	builder.WriteString("@@ -1,1 +1," + itoaTest(len(added)+1) + " @@\n")
	builder.WriteString(" package example\n")
	for _, line := range added {
		builder.WriteString("+" + line + "\n")
	}
	return builder.String()
}

// itoaTest renders a small non-negative integer for diff headers.
func itoaTest(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

func TestScanDiffDetectsAddedDirectives(t *testing.T) {
	tests := []struct {
		name      string
		diff      string
		wantKinds []string
		wantLines []int
	}{
		{
			name:      "a type suppression comment is flagged",
			diff:      diffFor("web/app.ts", "// "+needleTSIgnore, "const value = read();"),
			wantKinds: []string{kindTSIgnore},
			wantLines: []int{2},
		},
		{
			name:      "a linter suppression comment is flagged",
			diff:      diffFor("web/app.ts", "/* "+needleEslintDisable+" no-console */"),
			wantKinds: []string{kindEslintDisable},
			wantLines: []int{2},
		},
		{
			name:      "nolint is flagged",
			diff:      diffFor("hivework/x.go", "//nolint:errcheck // temporary"),
			wantKinds: []string{"nolint"},
			wantLines: []int{2},
		},
		{
			name:      "t.Skip is flagged",
			diff:      diffFor("hivework/x_test.go", `t.Skip("flaky")`),
			wantKinds: []string{"t-skip"},
			wantLines: []int{2},
		},
		{
			name:      "clean additions are not flagged",
			diff:      diffFor("hivework/x.go", "// helper without suppressions", "func helper() {}"),
			wantKinds: nil,
			wantLines: nil,
		},
		{
			name:      "removed directives are not flagged",
			diff:      "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -3,2 +3,1 @@\n-//nolint:errcheck\n func helper() {}\n",
			wantKinds: nil,
			wantLines: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report := ScanDiff(test.diff, nil)
			kinds := make([]string, 0, len(report.Banned))
			lines := make([]int, 0, len(report.Banned))
			for _, violation := range report.Banned {
				kinds = append(kinds, violation.Kind)
				lines = append(lines, violation.Line)
			}
			if strings.Join(kinds, ",") != strings.Join(test.wantKinds, ",") {
				t.Fatalf("banned kinds = %v, want %v", kinds, test.wantKinds)
			}
			for index, want := range test.wantLines {
				if lines[index] != want {
					t.Errorf("violation %d line = %d, want %d", index, lines[index], want)
				}
			}
			if got, want := report.HasFindings(), len(test.wantKinds) > 0; got != want {
				t.Errorf("HasFindings() = %v, want %v", got, want)
			}
		})
	}
}

func TestScanDiffReportsViolationFile(t *testing.T) {
	diff := diffFor("hivework/internal/work/service.go", "//nolint:errcheck")
	report := ScanDiff(diff, []string{"hivework/internal/work/**"})
	if len(report.Banned) != 1 {
		t.Fatalf("banned = %v, want one violation", report.Banned)
	}
	violation := report.Banned[0]
	if violation.File != "hivework/internal/work/service.go" {
		t.Errorf("file = %q, want the changed path", violation.File)
	}
	if violation.Directive != "//nolint" {
		t.Errorf("directive = %q, want //nolint", violation.Directive)
	}
	if !strings.Contains(violation.Text, "//nolint:errcheck") {
		t.Errorf("text = %q, want the added line", violation.Text)
	}
	if len(report.OutOfScope) != 0 {
		t.Errorf("out of scope = %v, want none inside the declared scope", report.OutOfScope)
	}
}

func TestScanDiffReportsOutOfScopeChanges(t *testing.T) {
	tests := []struct {
		name      string
		diff      string
		scope     []string
		wantPaths []string
	}{
		{
			name:      "outside the declared scope",
			diff:      diffFor("hivework/go.mod", "// module bump") + diffFor("hivework/internal/work/x.go", "func x() {}"),
			scope:     []string{"hivework/internal/work/**"},
			wantPaths: []string{"hivework/go.mod"},
		},
		{
			name:      "no declared scope is unrestricted",
			diff:      diffFor("hivework/go.mod", "// module bump"),
			scope:     nil,
			wantPaths: nil,
		},
		{
			name:      "all changes inside the scope",
			diff:      diffFor("hivework/internal/work/x.go", "func x() {}"),
			scope:     []string{"hivework/internal/work/**"},
			wantPaths: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report := ScanDiff(test.diff, test.scope)
			if strings.Join(report.OutOfScope, ",") != strings.Join(test.wantPaths, ",") {
				t.Fatalf("out of scope = %v, want %v", report.OutOfScope, test.wantPaths)
			}
			scopeViolations := 0
			for _, violation := range report.Violations {
				if violation.Kind == HygieneOutOfScope {
					scopeViolations++
				}
			}
			if scopeViolations != len(test.wantPaths) {
				t.Errorf("scope violations = %d, want %d", scopeViolations, len(test.wantPaths))
			}
		})
	}
}

func TestScanDiffHandlesEmptyAndNewFiles(t *testing.T) {
	if report := ScanDiff("", []string{"a/**"}); report.HasFindings() {
		t.Errorf("empty diff findings = %+v, want none", report)
	}

	// The fixture is a TypeScript file because the directive rules only apply
	// to the files of the language that owns them.
	newFile := "diff --git a/hivework/new.ts b/hivework/new.ts\n--- /dev/null\n+++ b/hivework/new.ts\n@@ -0,0 +1,2 @@\n+export const ready = true\n+// " + needleTSIgnore + "\n"
	report := ScanDiff(newFile, []string{"hivework/**"})
	if got := strings.Join(report.ChangedFiles, ","); got != "hivework/new.ts" {
		t.Fatalf("changed files = %q, want the new file", got)
	}
	if len(report.Banned) != 1 || report.Banned[0].Line != 2 {
		t.Fatalf("banned = %+v, want one violation on line 2", report.Banned)
	}

	deleted := "diff --git a/hivework/old.go b/hivework/old.go\ndeleted file mode 100644\n--- a/hivework/old.go\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-package work\n"
	if got := ChangedPaths(deleted); len(got) != 1 || got[0] != "hivework/old.go" {
		t.Errorf("deleted paths = %v, want the removed file", got)
	}
}

// needlesOf returns every needle registered for one kind, so tests build their
// fixtures from the rule table instead of repeating directive spellings.
func needlesOf(t *testing.T, kind string) []string {
	t.Helper()
	needles := make([]string, 0, 2)
	for _, rule := range bannedDirectives {
		if rule.kind == kind {
			needles = append(needles, rule.needle)
		}
	}
	if len(needles) == 0 {
		t.Fatalf("kind %q has no rule in the table", kind)
	}
	return needles
}

// needleOf returns the first needle registered for one kind.
func needleOf(t *testing.T, kind string) string {
	t.Helper()
	return needlesOf(t, kind)[0]
}

// samplePathFor returns a repository path that belongs to one language.
func samplePathFor(t *testing.T, language directiveLanguage) string {
	t.Helper()
	switch {
	case len(language.exts) > 0:
		return "src/sample" + language.exts[0]
	case len(language.names) > 0:
		return "src/" + language.names[0]
	default:
		t.Fatalf("language %q registers no files", language.key)
		return ""
	}
}

func TestDirectiveTablesAreConsistent(t *testing.T) {
	languages := map[string]directiveLanguage{}
	for _, language := range directiveLanguages {
		if _, ok := languages[language.key]; ok {
			t.Fatalf("language %q is registered twice", language.key)
		}
		languages[language.key] = language
	}
	if _, ok := languages[langBlood]; !ok {
		t.Fatal("blood is not registered as a known language")
	}

	covered := map[string]bool{}
	for _, rule := range bannedDirectives {
		if _, ok := languages[rule.language]; !ok {
			t.Errorf("rule %q names the unregistered language %q", rule.kind, rule.language)
			continue
		}
		if strings.TrimSpace(rule.needle) == "" {
			t.Errorf("rule %q has an empty needle", rule.kind)
			continue
		}
		covered[rule.language] = true
	}
	for _, language := range directiveLanguages {
		if language.key == langBlood {
			if covered[langBlood] {
				t.Errorf("blood carries rules %v, want none because no bypass syntax is confirmed", bannedDirectives)
			}
			continue
		}
		if !covered[language.key] {
			t.Errorf("language %q has no rule in the table", language.key)
		}
	}

	// A rule only ever applies to the files of its own language.
	for _, rule := range bannedDirectives {
		language := languages[rule.language]
		rules := rulesForFile(samplePathFor(t, language))
		found := false
		for _, candidate := range rules {
			if candidate.kind == rule.kind && candidate.needle == rule.needle {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("rule %q (%q) does not apply to %s", rule.kind, rule.needle, samplePathFor(t, language))
		}
	}
	if rules := rulesForFile("src/sample.blood"); len(rules) != 0 {
		t.Errorf("blood rules = %v, want none", rules)
	}
	if rules := rulesForFile("docs/guide.md"); len(rules) != 0 {
		t.Errorf("markdown rules = %v, want none", rules)
	}
	if rules := rulesForFile("README"); len(rules) != 0 {
		t.Errorf("extensionless rules = %v, want none", rules)
	}
}

func TestScanDiffFlagsEveryTableRule(t *testing.T) {
	languages := map[string]directiveLanguage{}
	for _, language := range directiveLanguages {
		languages[language.key] = language
	}
	for _, rule := range bannedDirectives {
		t.Run(rule.kind+"/"+rule.needle, func(t *testing.T) {
			path := samplePathFor(t, languages[rule.language])
			line := "call(" + rule.needle + ")"
			if rule.match == matchStatement {
				line = "\t" + rule.needle + "(reason)"
			}
			report := ScanDiff(diffFor(path, line), nil)
			if len(report.Banned) == 0 {
				t.Fatalf("added %q to %s = no violation, want %q", line, path, rule.kind)
			}
			if got := report.Banned[0].Kind; got != rule.kind {
				t.Fatalf("kind = %q, want %q", got, rule.kind)
			}
			if got := report.Banned[0].Directive; got != rule.needle {
				t.Fatalf("directive = %q, want %q", got, rule.needle)
			}
		})
	}
}

func TestScanDiffScopesRulesToTheirLanguage(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		line      string
		wantKinds []string
	}{
		{
			name:      "a type suppression in a typescript file",
			path:      "web/app.ts",
			line:      "// " + needleOf(t, "ts"+"-nocheck"),
			wantKinds: []string{"ts" + "-nocheck"},
		},
		{
			name: "a typescript suppression in a python file",
			path: "tools/report.py",
			line: "# " + needleOf(t, "ts"+"-nocheck"),
		},
		{
			name:      "a noqa comment in a python file",
			path:      "tools/report.py",
			line:      "value = 1  # " + needleOf(t, "python"+"-noqa") + ": E501",
			wantKinds: []string{"python" + "-noqa"},
		},
		{
			name:      "a skip call in a go test",
			path:      "hivework/internal/work/x_test.go",
			line:      "func helper() { " + needleOf(t, kindTSkip) + "Now() }",
			wantKinds: []string{kindTSkip},
		},
		{
			name:      "an ignore attribute in rust",
			path:      "crates/core/src/lib.rs",
			line:      needleOf(t, "rust"+"-ignore"),
			wantKinds: []string{"rust" + "-ignore"},
		},
		{
			name:      "a suppress annotation in kotlin",
			path:      "app/src/Main.kt",
			line:      needleOf(t, "jvm"+"-suppress") + "(UNCHECKED_CAST)",
			wantKinds: []string{"jvm" + "-suppress"},
		},
		{
			name:      "a shellcheck disable comment",
			path:      "scripts/deploy.sh",
			line:      "# " + needleOf(t, "shell"+"-shellcheck-disable") + "=SC2086",
			wantKinds: []string{"shell" + "-shellcheck-disable"},
		},
		{
			name: "a shell directive inside a markdown note",
			path: "docs/notes.md",
			line: needleOf(t, "shell"+"-shellcheck-disable"),
		},
		{
			name: "every kind of needle inside a markdown note",
			path: "docs/notes.md",
			line: needleOf(t, kindTSIgnore) + " " + needleOf(t, kindNolint) + " " + needleOf(t, kindTSkip) + " " + needleOf(t, "python"+"-noqa"),
		},
		{
			name: "another language's directive inside a blood file",
			path: "src/main.blood",
			line: needleOf(t, kindTSIgnore) + " " + needleOf(t, kindNolint) + " " + needleOf(t, kindTSkip),
		},
		{
			name: "identifiers that merely contain a directive word",
			path: "lib/report.rb",
			line: "skipped = true; xitem = 2; exit 1",
		},
		{
			name: "a ruby comment and argument with an everyday word",
			path: "lib/report.rb",
			line: "rows.drop(skip) # skip the header",
		},
		{
			name: "a csharp property named like the test argument",
			path: "src/Paging.cs",
			line: "var page = new Paging { Skip = 20, Take = 10 };",
		},
		{
			name: "a dart argument named like the analyzer comment",
			path: "lib/app.dart",
			line: "IgnorePointer(ignore: true)",
		},
		{
			name:      "a script inside a vue component",
			path:      "src/App.vue",
			line:      "// " + needleOf(t, kindTSIgnore),
			wantKinds: []string{kindTSIgnore},
		},
		{
			name:      "a bare skip call in ruby",
			path:      "lib/report.rb",
			line:      "it does " + needleOf(t, "ruby"+"-test-skip") + " pending",
			wantKinds: []string{"ruby" + "-test-skip"},
		},
		{
			name: "a swiftui view modifier that is not a test trait",
			path: "App/View.swift",
			line: "Text(hi).disabled(true)",
		},
		{
			name:      "a disabled trait in a swift test",
			path:      "Tests/AppTests.swift",
			line:      "@Test(" + needleOf(t, "swift"+"-disabled-trait") + "no fixtures" + "))) func loads() {}",
			wantKinds: []string{"swift" + "-disabled-trait"},
		},
		{
			name: "a csharp attribute that only starts like the directive",
			path: "src/Options.cs",
			line: "public bool [Ignore" + "Case] { get; set; }",
		},
		{
			name:      "an ignore attribute in a csharp test",
			path:      "tests/FeatureTests.cs",
			line:      needleOf(t, "csharp"+"-ignore") + "]",
			wantKinds: []string{"csharp" + "-ignore"},
		},
		{
			name: "a dart analyzer directive inside a yaml manifest",
			path: "pubspec.yaml",
			line: needleOf(t, "dart"+"-ignore"),
		},
		{
			name:      "a skip tag in an elixir test",
			path:      "test/app_test.exs",
			line:      needleOf(t, "elixir"+"-tag-skip"),
			wantKinds: []string{"elixir" + "-tag-skip"},
		},
		{
			name:      "a zig test skip error",
			path:      "src/main.zig",
			line:      needleOf(t, "zig"+"-test-skip"),
			wantKinds: []string{"zig" + "-test-skip"},
		},
		{
			name:      "a haskell options pragma",
			path:      "src/Main.hs",
			line:      "{-# " + needleOf(t, "haskell"+"-options-ghc") + "-unused-imports #-}",
			wantKinds: []string{"haskell" + "-options-ghc"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report := ScanDiff(diffFor(test.path, test.line), nil)
			flags := map[string]bool{}
			for _, violation := range report.Banned {
				flags[violation.Kind] = true
			}
			for _, kind := range test.wantKinds {
				if !flags[kind] {
					t.Errorf("kinds = %+v, want %q", report.Banned, kind)
				}
				delete(flags, kind)
			}
			for kind := range flags {
				t.Errorf("unexpected kind %q in %+v", kind, report.Banned)
			}
			if len(test.wantKinds) == 0 && len(report.Banned) != 0 {
				t.Errorf("banned = %+v, want none", report.Banned)
			}
		})
	}
}
