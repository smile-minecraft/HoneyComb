package theme

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStripJSONCAcceptsCommentsAndTrailingCommas(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "line and block comments",
			src:  "{\n  // leading comment\n  \"a\": 1, /* inline */ \"b\": 2\n}",
			want: "{\n  \n  \"a\": 1,  \"b\": 2\n}",
		},
		{
			name: "trailing commas",
			src:  "{\n  \"list\": [1, 2, 3,],\n  \"nested\": {\"x\": 1,},\n}",
			want: "",
		},
		{
			name: "comment markers inside strings",
			src:  "{\"url\": \"https://example.com/*keep*/\", \"glob\": \"src//**\"}",
			want: "{\"url\": \"https://example.com/*keep*/\", \"glob\": \"src//**\"}",
		},
		{
			name: "comma before closing brace inside a string",
			src:  "{\"text\": \"a,}\"}",
			want: "{\"text\": \"a,}\"}",
		},
		{
			name: "escaped quotes and backslashes",
			src:  "{\"path\": \"C:\\\\//x\", // drop\n\"other\": 2}",
			want: "{\"path\": \"C:\\\\//x\", \n\"other\": 2}",
		},
		{
			name: "byte order mark",
			src:  "\xef\xbb\xbf{\"a\": 1}",
			want: "{\"a\": 1}",
		},
		{
			name: "empty object",
			src:  "{}",
			want: "{}",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got, err := StripJSONC([]byte(tc.src))
			if err != nil {
				t.Fatalf("StripJSONC returned error: %v", err)
			}
			if tc.want == "" {
				return
			}
			if string(got) != tc.want {
				t.Errorf("StripJSONC = %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestParseJSONCDecodesThemeShapes(t *testing.T) {
	cases := []struct {
		name string
		src  string
		// check runs against the decoded payload.
		check func(t *testing.T, payload map[string]any)
	}{
		{
			name: "url with comment marker survives",
			src:  "{\n  \"url\": \"https://example.com//v1\" // trailing\n}",
			check: func(t *testing.T, payload map[string]any) {
				if got := payload["url"]; got != "https://example.com//v1" {
					t.Errorf("url = %v, want https://example.com//v1", got)
				}
			},
		},
		{
			name: "trailing commas in nested arrays",
			src:  "{\"scopes\": [\"comment\", \"string\",], \"count\": 2,}",
			check: func(t *testing.T, payload map[string]any) {
				scopes, ok := payload["scopes"].([]any)
				if !ok || len(scopes) != 2 {
					t.Fatalf("scopes = %v, want 2 element array", payload["scopes"])
				}
				if scopes[0] != "comment" || scopes[1] != "string" {
					t.Errorf("scopes = %v", scopes)
				}
			},
		},
		{
			name: "block comment spanning lines",
			src:  "{/* theme\n metadata */ \"name\": \"Fixture\"}",
			check: func(t *testing.T, payload map[string]any) {
				if got := payload["name"]; got != "Fixture" {
					t.Errorf("name = %v, want Fixture", got)
				}
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var payload map[string]any
			if err := ParseJSONC([]byte(tc.src), &payload); err != nil {
				t.Fatalf("ParseJSONC returned error: %v", err)
			}
			tc.check(t, payload)
		})
	}
}

func TestParseJSONCRejectsBrokenInput(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"unterminated block comment", "{\"a\": 1 /* never closed"},
		{"truncated object", "{\"a\": "},
		{"garbage", "not json at all"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var payload map[string]any
			err := ParseJSONC([]byte(tc.src), &payload)
			if err == nil {
				t.Fatal("ParseJSONC should fail")
			}
			if tc.name == "unterminated block comment" && !strings.Contains(err.Error(), "block comment") {
				t.Errorf("error %q should mention the block comment", err.Error())
			}
		})
	}
}

func TestStripJSONCKeepsDocumentSemantics(t *testing.T) {
	src := `{
  // HoneyComb fixture with every tricky case.
  "name": "Tricky",
  "url": "https://example.com//not-a-comment",
  "globs": ["src/**/*.ts", "a/*b*/c"],
  "nested": {"depth": 2, "keep": "a,b}"},
}`
	var decoded map[string]any
	if err := ParseJSONC([]byte(src), &decoded); err != nil {
		t.Fatalf("ParseJSONC returned error: %v", err)
	}
	round, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal decoded payload: %v", err)
	}
	if !strings.Contains(string(round), "https://example.com//not-a-comment") {
		t.Errorf("url lost data: %s", round)
	}
	if !strings.Contains(string(round), "a/*b*/c") {
		t.Errorf("glob lost data: %s", round)
	}
}
