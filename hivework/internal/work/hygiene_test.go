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

	newFile := "diff --git a/hivework/new.go b/hivework/new.go\n--- /dev/null\n+++ b/hivework/new.go\n@@ -0,0 +1,2 @@\n+package work\n+// " + needleTSIgnore + "\n"
	report := ScanDiff(newFile, []string{"hivework/**"})
	if got := strings.Join(report.ChangedFiles, ","); got != "hivework/new.go" {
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
