package swarm

import (
	"encoding/json"
	"strings"
)

// Tracking comment markers. A dispatched prompt may lead with a single HTML
// comment line that attributes the task to a work item:
//
//	<!-- workbee: {"workId":"...","projectId":"...","scopePaths":["..."],"branchName":"..."} -->
//
// The line is machine metadata, never task content, so ParsePrompt removes it
// before the prompt reaches a model or a transcript.
const (
	TrackingPrefix = "<!-- workbee:"
	TrackingSuffix = "-->"
)

// Tracking is the attribution carried by a tracking comment.
type Tracking struct {
	WorkID     string   `json:"workId,omitempty"`
	ProjectID  string   `json:"projectId,omitempty"`
	ScopePaths []string `json:"scopePaths,omitempty"`
	BranchName string   `json:"branchName,omitempty"`
}

// Empty reports whether the tracking comment carried no attribution.
func (t Tracking) Empty() bool {
	return t.WorkID == "" && t.ProjectID == "" && t.BranchName == "" && len(t.ScopePaths) == 0
}

// Apply copies the non empty attribution fields of t into spec.
func (t Tracking) Apply(spec *RunSpec) {
	if spec == nil {
		return
	}
	if t.ProjectID != "" {
		spec.ProjectID = t.ProjectID
	}
	if t.WorkID != "" {
		spec.WorkID = t.WorkID
	}
	if t.BranchName != "" {
		spec.BranchName = t.BranchName
	}
	if len(t.ScopePaths) > 0 {
		spec.ScopePaths = append([]string(nil), t.ScopePaths...)
	}
}

// ParsePrompt extracts a leading tracking comment from prompt.
//
// It returns the prompt without the comment line and the parsed attribution.
// The attribution is nil when the prompt carries no tracking comment. A comment
// with malformed JSON is still stripped, because metadata must never reach the
// model, and is reported as an empty Tracking value.
func ParsePrompt(prompt string) (string, *Tracking) {
	leading := strings.TrimLeft(prompt, " \t\r\n")
	if !strings.HasPrefix(leading, TrackingPrefix) {
		return prompt, nil
	}

	firstLine := leading
	rest := ""
	if index := strings.IndexAny(leading, "\r\n"); index >= 0 {
		firstLine = leading[:index]
		rest = strings.TrimLeft(leading[index:], "\r\n")
	}
	trimmedLine := strings.TrimSpace(firstLine)
	if !strings.HasSuffix(trimmedLine, TrackingSuffix) {
		return prompt, nil
	}

	body := strings.TrimSpace(trimmedLine)
	body = strings.TrimPrefix(body, TrackingPrefix)
	body = strings.TrimSuffix(body, TrackingSuffix)
	body = strings.TrimSpace(body)

	var tracking Tracking
	if err := json.Unmarshal([]byte(body), &tracking); err != nil {
		return rest, &Tracking{}
	}
	tracking.WorkID = strings.TrimSpace(tracking.WorkID)
	tracking.ProjectID = strings.TrimSpace(tracking.ProjectID)
	tracking.BranchName = strings.TrimSpace(tracking.BranchName)
	return rest, &tracking
}
