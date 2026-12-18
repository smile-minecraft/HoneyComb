package swarm

import (
	"testing"
)

func TestParsePromptStripsTrackingComment(t *testing.T) {
	prompt := "<!-- workbee: {\"workId\":\"item-9\",\"projectId\":\"project-2\",\"scopePaths\":[\"workbee/**\"],\"branchName\":\"feat/x\"} -->\nFix the flaky test."
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != "Fix the flaky test." {
		t.Fatalf("cleaned prompt = %q, want the task text only", cleaned)
	}
	if tracking == nil {
		t.Fatal("ParsePrompt did not report the tracking comment")
	}
	if tracking.WorkID != "item-9" || tracking.ProjectID != "project-2" || tracking.BranchName != "feat/x" {
		t.Fatalf("tracking = %+v, want the parsed attribution", tracking)
	}
	if len(tracking.ScopePaths) != 1 || tracking.ScopePaths[0] != "workbee/**" {
		t.Fatalf("tracking scope = %v, want workbee/**", tracking.ScopePaths)
	}

	spec := RunSpec{}
	tracking.Apply(&spec)
	if spec.WorkID != "item-9" || spec.ProjectID != "project-2" || spec.BranchName != "feat/x" {
		t.Fatalf("spec after Apply = %+v, want the tracking attribution", spec)
	}
	if len(spec.ScopePaths) != 1 || spec.ScopePaths[0] != "workbee/**" {
		t.Fatalf("spec scope after Apply = %v, want workbee/**", spec.ScopePaths)
	}
}

func TestParsePromptWithoutTrackingCommentKeepsThePrompt(t *testing.T) {
	prompt := "Fix the flaky test.\n\nDo not touch main."
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != prompt {
		t.Fatalf("cleaned prompt = %q, want the original prompt", cleaned)
	}
	if tracking != nil {
		t.Fatalf("tracking = %+v, want nil for a prompt without a comment", tracking)
	}
}

func TestParsePromptStripsMalformedTrackingComment(t *testing.T) {
	prompt := "<!-- workbee: not-json -->\nDo the thing."
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != "Do the thing." {
		t.Fatalf("cleaned prompt = %q, want the task text only", cleaned)
	}
	if tracking == nil {
		t.Fatal("ParsePrompt did not report the stripped comment")
	}
	if !tracking.Empty() {
		t.Fatalf("tracking = %+v, want an empty attribution for malformed JSON", tracking)
	}
}

func TestParsePromptKeepsACommentThatIsNotTheFirstLine(t *testing.T) {
	prompt := "Explain this snippet:\n<!-- workbee: {\"workId\":\"item-1\"} -->\nDone."
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != prompt {
		t.Fatalf("cleaned prompt = %q, want the original prompt", cleaned)
	}
	if tracking != nil {
		t.Fatalf("tracking = %+v, want nil when the comment is not the leading line", tracking)
	}
}

func TestParsePromptKeepsAnUnterminatedComment(t *testing.T) {
	prompt := "<!-- workbee: {\"workId\":\"item-1\"} \nDo the thing."
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != prompt {
		t.Fatalf("cleaned prompt = %q, want the original prompt", cleaned)
	}
	if tracking != nil {
		t.Fatalf("tracking = %+v, want nil for an unterminated comment", tracking)
	}
}

func TestParsePromptStripsCommentWithoutTrailingText(t *testing.T) {
	prompt := "<!-- workbee: {\"workId\":\"item-1\"} -->\n"
	cleaned, tracking := ParsePrompt(prompt)
	if cleaned != "" {
		t.Fatalf("cleaned prompt = %q, want an empty prompt", cleaned)
	}
	if tracking == nil || tracking.WorkID != "item-1" {
		t.Fatalf("tracking = %+v, want the parsed work id", tracking)
	}
}
