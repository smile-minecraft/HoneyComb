package capbroker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCapabilitiesValid(t *testing.T) {
	t.Parallel()
	const document = `
# HoneyComb capability configuration
[mcp.context7]                      # streamable HTTP upstream
url = "http://127.0.0.1:8123/mcp"
scopes = ["domain:study", "role:worker"]
read_only = true

[mcp.context7.headers]
Authorization = "Bearer local-token"

[mcp.filesystem]
command = "npx"
args = [
    "-y",
    "@modelcontextprotocol/server-filesystem",   # inline comment
    "/tmp/honeycomb",
]
scopes = []

[mcp.filesystem.env]
NODE_ENV = 'production'

[skills]
paths = ["~/.honeycomb/skills", "/opt/honeycomb/skills"]
lazy_load = true
`
	caps, err := ParseCapabilities([]byte(document))
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if len(caps.Servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(caps.Servers))
	}
	context7 := caps.Servers[0]
	if context7.Name != "context7" {
		t.Errorf("servers[0].Name = %q, want context7", context7.Name)
	}
	if context7.URL != "http://127.0.0.1:8123/mcp" {
		t.Errorf("servers[0].URL = %q", context7.URL)
	}
	if !context7.ReadOnly {
		t.Error("servers[0].ReadOnly = false, want true")
	}
	if got := strings.Join(context7.Scopes, ","); got != "domain:study,role:worker" {
		t.Errorf("servers[0].Scopes = %q", got)
	}
	if got := context7.Headers["Authorization"]; got != "Bearer local-token" {
		t.Errorf("servers[0].Headers[Authorization] = %q", got)
	}
	filesystem := caps.Servers[1]
	if filesystem.Command != "npx" {
		t.Errorf("servers[1].Command = %q", filesystem.Command)
	}
	wantArgs := []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp/honeycomb"}
	if len(filesystem.Args) != len(wantArgs) {
		t.Fatalf("servers[1].Args = %v, want %v", filesystem.Args, wantArgs)
	}
	for i, want := range wantArgs {
		if filesystem.Args[i] != want {
			t.Errorf("servers[1].Args[%d] = %q, want %q", i, filesystem.Args[i], want)
		}
	}
	if filesystem.ReadOnly {
		t.Error("servers[1].ReadOnly = true, want false")
	}
	if got := filesystem.Env["NODE_ENV"]; got != "production" {
		t.Errorf("servers[1].Env[NODE_ENV] = %q", got)
	}
	if len(filesystem.Scopes) != 0 {
		t.Errorf("servers[1].Scopes = %v, want empty", filesystem.Scopes)
	}
	if len(caps.Skills.Paths) != 2 || caps.Skills.Paths[0] != "~/.honeycomb/skills" {
		t.Errorf("skills.Paths = %v", caps.Skills.Paths)
	}
	if !caps.Skills.LazyLoad {
		t.Error("skills.LazyLoad = false, want true")
	}
	for _, spec := range caps.Servers {
		if err := spec.Validate(); err != nil {
			t.Errorf("spec %q failed Validate: %v", spec.Name, err)
		}
	}
}

func TestParseCapabilitiesDefaults(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		document     string
		wantServers  int
		wantLazyLoad bool
		wantPaths    int
	}{
		{
			name:         "empty file",
			document:     "",
			wantLazyLoad: true,
		},
		{
			name:         "comments only",
			document:     "# nothing configured yet\n\n",
			wantLazyLoad: true,
		},
		{
			name:         "lazy load disabled",
			document:     "[skills]\nlazy_load = false\n",
			wantLazyLoad: false,
		},
		{
			name:         "skills paths single string",
			document:     "[skills]\npaths = \"/srv/skills\"\n",
			wantLazyLoad: true,
			wantPaths:    1,
		},
		{
			name:         "one server",
			document:     "[mcp.notes]\ncommand = \"notes\"\nargs = [\"--stdio\"]\n",
			wantServers:  1,
			wantLazyLoad: true,
		},
		{
			name:         "escaped quote in string",
			document:     "[mcp.notes]\ncommand = \"notes\"\nurl = \"http://localhost/\\\"x\"\n",
			wantServers:  1,
			wantLazyLoad: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caps, err := ParseCapabilities([]byte(tc.document))
			if err != nil {
				t.Fatalf("ParseCapabilities: %v", err)
			}
			if len(caps.Servers) != tc.wantServers {
				t.Errorf("servers = %d, want %d", len(caps.Servers), tc.wantServers)
			}
			if caps.Skills.LazyLoad != tc.wantLazyLoad {
				t.Errorf("LazyLoad = %v, want %v", caps.Skills.LazyLoad, tc.wantLazyLoad)
			}
			if len(caps.Skills.Paths) != tc.wantPaths {
				t.Errorf("Paths = %v, want %d entries", caps.Skills.Paths, tc.wantPaths)
			}
		})
	}
}

func TestParseCapabilitiesErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		document string
		wantText string
	}{
		{
			name:     "bare mcp table",
			document: "[mcp]\ncommand = \"x\"\n",
			wantText: "must name a server",
		},
		{
			name:     "unknown table",
			document: "[mcp.notes.mystery]\nkey = \"x\"\n",
			wantText: "unknown table",
		},
		{
			name:     "unknown key",
			document: "[mcp.notes]\ncommand = \"x\"\ntimeout = \"30s\"\n",
			wantText: "unknown key",
		},
		{
			name:     "unknown skills key",
			document: "[skills]\nbudget = 100\n",
			wantText: "unknown key",
		},
		{
			name:     "missing value",
			document: "[mcp.notes]\ncommand =\n",
			wantText: "expected key = value",
		},
		{
			name:     "key outside table",
			document: "command = \"x\"\n",
			wantText: "must appear inside a table",
		},
		{
			name:     "unterminated string",
			document: "[mcp.notes]\ncommand = \"npx\n",
			wantText: "unterminated string",
		},
		{
			name:     "unterminated array",
			document: "[mcp.notes]\ncommand = \"x\"\nargs = [\"a\",\n",
			wantText: "unterminated array",
		},
		{
			name:     "non string array element",
			document: "[mcp.notes]\ncommand = \"x\"\nargs = [1, 2]\n",
			wantText: "expected a quoted string",
		},
		{
			name:     "wrong type for args",
			document: "[mcp.notes]\ncommand = \"x\"\nargs = \"a\"\n",
			wantText: "must be a list of strings",
		},
		{
			name:     "wrong type for read_only",
			document: "[mcp.notes]\ncommand = \"x\"\nread_only = \"yes\"\n",
			wantText: "must be a boolean",
		},
		{
			name:     "inline env map rejected",
			document: "[mcp.notes]\ncommand = \"x\"\nenv = \"FOO=bar\"\n",
			wantText: "must be declared as its own table",
		},
		{
			name:     "nested env value must be string",
			document: "[mcp.notes]\ncommand = \"x\"\n[mcp.notes.env]\nPORT = 8080\n",
			wantText: "must be a string",
		},
		{
			name:     "duplicate key",
			document: "[mcp.notes]\ncommand = \"x\"\ncommand = \"y\"\n",
			wantText: "duplicate key",
		},
		{
			name:     "missing transport",
			document: "[mcp.notes]\nread_only = true\n",
			wantText: "either command or url is required",
		},
		{
			name:     "unknown scope key",
			document: "[mcp.notes]\ncommand = \"x\"\nscopes = [\"tier:bot\"]\n",
			wantText: "unknown scope key",
		},
		{
			name:     "scope without value",
			document: "[mcp.notes]\ncommand = \"x\"\nscopes = [\"domain:\"]\n",
			wantText: "non-empty token",
		},
		{
			name:     "scope with invalid role",
			document: "[mcp.notes]\ncommand = \"x\"\nscopes = [\"role:wizard\"]\n",
			wantText: "must be one of",
		},
		{
			name:     "scope without separator",
			document: "[mcp.notes]\ncommand = \"x\"\nscopes = [\"study\"]\n",
			wantText: "key:value",
		},
		{
			name:     "empty skills path",
			document: "[skills]\npaths = [\"\"]\n",
			wantText: "empty entry",
		},
		{
			name:     "invalid table name",
			document: "[mcp.\"my server\"]\ncommand = \"x\"\n",
			wantText: "invalid table name",
		},
		{
			name:     "malformed table header",
			document: "[mcp.notes\ncommand = \"x\"\n",
			wantText: "malformed table header",
		},
		{
			name:     "unsupported escape",
			document: "[mcp.notes]\ncommand = \"x\"\nurl = \"http://a/\\q\"\n",
			wantText: "unsupported escape",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseCapabilities([]byte(tc.document))
			if err == nil {
				t.Fatalf("ParseCapabilities(%q) = nil error, want %q", tc.document, tc.wantText)
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.wantText)
			}
		})
	}
}

func TestParseCapabilitiesReportsLineNumbers(t *testing.T) {
	t.Parallel()
	document := "[mcp.notes]\ncommand = \"x\"\nbogus = \"y\"\n"
	_, err := ParseCapabilities([]byte(document))
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("error = %q, want it to name line 3", err.Error())
	}
}

func TestParseCapabilitiesPreservesServerOrder(t *testing.T) {
	t.Parallel()
	document := "[mcp.a]\ncommand = \"a\"\n\n[mcp.b]\nurl = \"http://127.0.0.1:1/mcp\"\n"
	caps, err := ParseCapabilities([]byte(document))
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if len(caps.Servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(caps.Servers))
	}
	if caps.Servers[0].Name != "a" || caps.Servers[1].Name != "b" {
		t.Fatalf("server order = %q, %q", caps.Servers[0].Name, caps.Servers[1].Name)
	}
}

func TestLoadCapabilities(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "capabilities.toml")
	content := "[mcp.notes]\ncommand = \"notes\"\nscopes = [\"project:alpha\"]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write capabilities: %v", err)
	}
	caps, err := LoadCapabilities(path)
	if err != nil {
		t.Fatalf("LoadCapabilities: %v", err)
	}
	if len(caps.Servers) != 1 || caps.Servers[0].Name != "notes" {
		t.Fatalf("servers = %+v", caps.Servers)
	}
	if _, err := LoadCapabilities(filepath.Join(dir, "missing.toml")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

func TestDefaultCapabilitiesPath(t *testing.T) {
	t.Parallel()
	path, err := DefaultCapabilitiesPath()
	if err != nil {
		t.Fatalf("DefaultCapabilitiesPath: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(path), ".honeycomb/capabilities.toml") {
		t.Fatalf("path = %q", path)
	}
}

func TestValidateScope(t *testing.T) {
	t.Parallel()
	cases := []struct {
		scope string
		ok    bool
	}{
		{scope: "domain:study", ok: true},
		{scope: "project:alpha", ok: true},
		{scope: "role:bot", ok: true},
		{scope: "role:reviewer", ok: true},
		{scope: "role:lead", ok: true},
		{scope: "role:worker", ok: true},
		{scope: "work:42", ok: true},
		{scope: "actor:workbee", ok: true},
		{scope: "role:overlord", ok: false},
		{scope: "domain:", ok: false},
		{scope: "domain:a b", ok: false},
		{scope: "study", ok: false},
		{scope: "tier:bot", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.scope, func(t *testing.T) {
			t.Parallel()
			err := validateScope(tc.scope)
			if tc.ok && err != nil {
				t.Fatalf("validateScope(%q) = %v, want nil", tc.scope, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("validateScope(%q) = nil, want an error", tc.scope)
			}
		})
	}
}
