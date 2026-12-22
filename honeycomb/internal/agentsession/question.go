package agentsession

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// toolCall is what an agent says about the tool it asks to use.
type toolCall struct {
	Kind     string         `json:"kind"`
	RawInput map[string]any `json:"rawInput"`
	Content  []struct {
		Type    string `json:"type"`
		Path    string `json:"path"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	} `json:"content"`
}

// toolVerbs words the kinds of tool whose title may be nothing but a path.
var toolVerbs = map[string]string{"edit": "Edit", "delete": "Delete", "move": "Move", "read": "Read"}

// pathInputs and textInputs name the input of edit tools that a diff repeats.
var (
	pathInputs = map[string]bool{"path": true, "filePath": true, "file_path": true}
	textInputs = map[string]bool{
		"oldString": true, "newString": true, "old_string": true, "new_string": true, "content": true,
	}
)

// describe words a permission question for the user: what the agent wants to
// do, and exactly what with. Whatever the agent reported about it is in the
// detail, so an answer never covers something the user could not see.
func describe(request acp.PermissionRequest, root string) (title, detail string) {
	var call toolCall
	if err := json.Unmarshal(request.Payload, &call); err != nil {
		// A payload this display does not understand is still shown as it
		// arrived, so an answer never covers input the user can not see.
		return questionTitle(request, "", root), rawDetail(request.Payload)
	}
	return questionTitle(request, call.Kind, root), questionDetail(call, root)
}

// rawDetail shows the payload as it arrived when it can not be read as a
// tool call.
func rawDetail(payload json.RawMessage) string {
	raw := strings.TrimSpace(string(payload))
	if raw == "" {
		return ""
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, []byte(raw), "", "  ") == nil {
		raw = pretty.String()
	}
	return cutDetail(raw)
}

func questionTitle(request acp.PermissionRequest, kind, root string) string {
	title := oneLine(request.Title)
	if title == "" {
		title = oneLine(request.ToolName)
	}
	if title == "" {
		return "The agent asks for permission"
	}
	if !looksLikePath(title) {
		return title
	}
	verb := toolVerbs[kind]
	if verb == "" {
		verb = oneLine(request.ToolName)
	}
	if verb == "" || verb == title || hasVerbPrefix(title, verb) {
		return title
	}
	if filepath.IsAbs(title) {
		title = inProject(title, root)
	}
	return verb + " " + title
}

// looksLikePath reports a title that names a file rather than a phrase. A
// relative path needs the same verb as an absolute one.
func looksLikePath(value string) bool {
	return filepath.IsAbs(value) || strings.ContainsAny(value, `/\`) || filepath.Ext(value) != ""
}

func hasVerbPrefix(title, verb string) bool {
	return strings.HasPrefix(strings.ToLower(title), strings.ToLower(verb)+" ")
}

// inProject shortens a path inside the project; any other path stays whole,
// because being outside is what the user has to notice.
func inProject(path, root string) string {
	if root == "" {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return path
	}
	return rel
}

func questionDetail(call toolCall, root string) string {
	var parts []string
	rest := maps.Clone(call.RawInput)
	if command, ok := rest["command"].(string); ok && command != "" {
		// A command reads best as it would be typed.
		parts = append(parts, command)
		delete(rest, "command")
	}
	for _, content := range call.Content {
		if content.Type != "diff" {
			continue
		}
		parts = append(parts, inProject(content.Path, root)+"\n"+changedLines(content.OldText, content.NewText))
		// The diff says these better. Input it does not cover stays.
		for name, value := range rest {
			text, ok := value.(string)
			switch {
			case !ok:
			case pathInputs[name] && samePath(text, content.Path, root),
				textInputs[name] && (strings.Contains(content.OldText, text) || strings.Contains(content.NewText, text)):
				delete(rest, name)
			}
		}
	}
	if len(rest) > 0 {
		if raw, err := json.MarshalIndent(rest, "", "  "); err == nil {
			parts = append(parts, string(raw))
		}
	}
	return cutDetail(strings.Join(parts, "\n"))
}

// samePath reports two spellings of one path: the raw input may be relative to
// the project while the diff carries the full path, or the other way round.
func samePath(a, b, root string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if a == b || filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	abs := func(path string) string {
		path = filepath.Clean(path)
		if root != "" && !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		return path
	}
	return abs(a) == abs(b)
}

func cutDetail(detail string) string {
	if len(detail) > maxDetailBytes {
		detail = strings.ToValidUTF8(detail[:maxDetailBytes], "") + "\n(cut: the request is longer than what is shown)"
	}
	return detail
}

// changedLines shows an edit as the lines it takes out and puts in. The lines
// between the first and the last change are all listed.
func changedLines(before, after string) string {
	old, now := splitLines(before), splitLines(after)
	for len(old) > 0 && len(now) > 0 && old[0] == now[0] {
		old, now = old[1:], now[1:]
	}
	for len(old) > 0 && len(now) > 0 && old[len(old)-1] == now[len(now)-1] {
		old, now = old[:len(old)-1], now[:len(now)-1]
	}
	lines := make([]string, 0, len(old)+len(now)+1)
	for _, line := range old {
		lines = append(lines, "- "+line)
	}
	for _, line := range now {
		lines = append(lines, "+ "+line)
	}
	if strings.HasSuffix(before, "\n") != strings.HasSuffix(after, "\n") {
		// The lines read the same, but the file ends differently.
		if strings.HasSuffix(before, "\n") {
			lines = append(lines, "- (newline at end of file)")
		} else {
			lines = append(lines, "+ (newline at end of file)")
		}
	}
	if len(lines) == 0 {
		return "(no line changes)"
	}
	return strings.Join(lines, "\n")
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
