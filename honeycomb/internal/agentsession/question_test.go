package agentsession

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

func TestAQuestionSaysWhatItIsAbout(t *testing.T) {
	const root = "/work/garden"
	cases := []struct {
		name, title, tool, payload string
		wantTitle, wantDetail      string
	}{
		{
			name: "an edit reads as a diff", title: root + "/README.md", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"/work/garden/README.md","oldString":"Roses","newString":"Roses\nTulips"},"content":[{"type":"diff","path":"/work/garden/README.md","oldText":"# Garden\nRoses\n","newText":"# Garden\nRoses\nTulips\n"}]}`,
			wantTitle: "Edit README.md", wantDetail: "README.md\n+ Tulips",
		},
		{
			name: "input the diff does not show stays", title: root + "/a.txt", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"/work/garden/a.txt","replaceAll":true},"content":[{"type":"diff","path":"/work/garden/a.txt","oldText":"x","newText":"y"}]}`,
			wantTitle: "Edit a.txt", wantDetail: "a.txt\n- x\n+ y\n{\n  \"replaceAll\": true\n}",
		},
		{
			name: "a path outside the project stays whole", title: "/etc/hosts", tool: "read",
			payload:   `{"kind":"read"}`,
			wantTitle: "Read /etc/hosts",
		},
		{
			name: "a folder that only starts like the project is outside", title: "/work/garden-two/a.txt", tool: "write",
			payload:   `{"kind":"other"}`,
			wantTitle: "write /work/garden-two/a.txt",
		},
		{
			name: "a command is shown as typed", title: "Run a command", tool: "bash",
			payload:   `{"kind":"execute","rawInput":{"command":"make deploy","cwd":"/tmp"}}`,
			wantTitle: "Run a command", wantDetail: "make deploy\n{\n  \"cwd\": \"/tmp\"\n}",
		},
		{
			name: "a relative path title gets the same verb", title: "README.md", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"README.md","oldString":"Roses","newString":"Tulips"},"content":[{"type":"diff","path":"/work/garden/README.md","oldText":"Roses\n","newText":"Tulips\n"}]}`,
			wantTitle: "Edit README.md", wantDetail: "README.md\n- Roses\n+ Tulips",
		},
		{
			name: "a relative path in the input is not repeated", title: "src/main.go", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"src/main.go","oldString":"a","newString":"b"},"content":[{"type":"diff","path":"src/main.go","oldText":"a\n","newText":"b\n"}]}`,
			wantTitle: "Edit src/main.go", wantDetail: "src/main.go\n- a\n+ b",
		},
		{
			name: "a trailing newline added is shown", title: root + "/README.md", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"/work/garden/README.md","oldString":"Roses","newString":"Roses\n"},"content":[{"type":"diff","path":"/work/garden/README.md","oldText":"Roses","newText":"Roses\n"}]}`,
			wantTitle: "Edit README.md", wantDetail: "README.md\n+ (newline at end of file)",
		},
		{
			name: "a trailing newline removed is shown", title: root + "/README.md", tool: "edit",
			payload:   `{"kind":"edit","rawInput":{"path":"/work/garden/README.md","oldString":"Roses\n","newString":"Roses"},"content":[{"type":"diff","path":"/work/garden/README.md","oldText":"Roses\n","newText":"Roses"}]}`,
			wantTitle: "Edit README.md", wantDetail: "README.md\n- (newline at end of file)",
		},
		{name: "nothing is known", payload: `[]`, wantTitle: "The agent asks for permission", wantDetail: "[]"},
		{name: "an unreadable payload is still shown", payload: `{"kind":`, wantTitle: "The agent asks for permission", wantDetail: `{"kind":`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			title, detail := describe(acp.PermissionRequest{Title: c.title, ToolName: c.tool, Payload: json.RawMessage(c.payload)}, root)
			if title != c.wantTitle || detail != c.wantDetail {
				t.Errorf("got %q\n%s\nwant %q\n%s", title, detail, c.wantTitle, c.wantDetail)
			}
		})
	}
	longCmd := strings.Repeat("x", 2*maxDetailBytes)
	longPayload, err := json.Marshal(map[string]any{"rawInput": map[string]string{"command": longCmd}})
	if err != nil {
		t.Fatal(err)
	}
	if _, detail := describe(acp.PermissionRequest{Payload: longPayload}, root); detail != longCmd {
		t.Errorf("an 8 KiB command was truncated: got len %d, want %d", len(detail), len(longCmd))
	}
	payload, err := json.Marshal(map[string]any{"rawInput": map[string]string{"command": strings.Repeat("x", 2*maxPermissionDetailBytes)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, detail := describe(acp.PermissionRequest{Payload: payload}, root); !strings.HasSuffix(detail, "(cut: the request is longer than what is shown)") {
		t.Error("a request that does not fit does not say so")
	}
}

func TestChangedLinesKeepsAnUnchangedEditUnchanged(t *testing.T) {
	cases := []struct{ before, after, want string }{
		{"Roses", "Tulips", "- Roses\n+ Tulips"},
		{"Roses\n", "Roses\n\n", "+ "},
		{"Roses\n", "Roses\nTulips\n", "+ Tulips"},
		{"Roses\n", "Roses\n", "(no line changes)"},
		{"Roses\nTulips\n", "Roses\nLilies\n", "- Tulips\n+ Lilies"},
		{"Roses", "Roses\nTulips\n", "+ Tulips\n+ (newline at end of file)"},
	}
	for _, c := range cases {
		if got := changedLines(c.before, c.after); got != c.want {
			t.Errorf("changedLines(%q, %q) = %q, want %q", c.before, c.after, got, c.want)
		}
	}
}
