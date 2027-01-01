package capimport

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestMaskEnvMasksCredentialKeysAndTokenValues(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"GITHUB_TOKEN":      "plain-value",
		"API_KEY":           "another-value",
		"MY_SECRET":         "third-value",
		"PASSWORD":          "hunter2",
		"AWS_SESSION_TOKEN": "session-value",
		"LEAKY":             "sk-abcdefghijklmnop",
		"GH":                "ghp_abcdefghijklmnop",
		"SLACK":             "xoxb-123456789012-abcdef",
		"NODE_ENV":          "production",
		"PORT":              "8080",
		"SHORT_SK":          "sk-short",
	}

	masked := MaskEnv(env)

	if len(masked.Preview) != len(env) {
		t.Fatalf("preview has %d keys, want %d", len(masked.Preview), len(env))
	}
	wantSecret := []string{"API_KEY", "AWS_SESSION_TOKEN", "GH", "GITHUB_TOKEN", "LEAKY", "MY_SECRET", "PASSWORD", "SLACK"}
	if got := strings.Join(masked.SecretKeys, ","); got != strings.Join(wantSecret, ",") {
		t.Errorf("SecretKeys = %v, want %v", masked.SecretKeys, wantSecret)
	}
	for _, key := range wantSecret {
		if masked.Preview[key] != MaskedValue {
			t.Errorf("preview[%s] = %q, want %q", key, masked.Preview[key], MaskedValue)
		}
		if masked.Secrets[key] != env[key] {
			t.Errorf("secrets[%s] = %q, want the raw value", key, masked.Secrets[key])
		}
	}
	for _, key := range []string{"NODE_ENV", "PORT", "SHORT_SK"} {
		if masked.Preview[key] != env[key] {
			t.Errorf("preview[%s] = %q, want the plain value %q", key, masked.Preview[key], env[key])
		}
		if _, leaked := masked.Secrets[key]; leaked {
			t.Errorf("secrets[%s] must not be captured", key)
		}
	}
	if len(masked.Secrets) != len(wantSecret) {
		t.Errorf("secrets has %d keys, want %d", len(masked.Secrets), len(wantSecret))
	}
}

func TestMaskHeadersMasksCredentialHeaders(t *testing.T) {
	t.Parallel()
	headers := map[string]string{
		"Authorization": "Bearer super-secret",
		"X-Api-Key":     "header-key",
		"Cookie":        "session=abc",
		"X-Request-Id":  "req-42",
	}

	masked := MaskHeaders(headers)

	for _, key := range []string{"Authorization", "X-Api-Key", "Cookie"} {
		if masked.Preview[key] != MaskedValue {
			t.Errorf("preview[%s] = %q, want %q", key, masked.Preview[key], MaskedValue)
		}
	}
	if masked.Preview["X-Request-Id"] != "req-42" {
		t.Errorf("preview[X-Request-Id] = %q, want req-42", masked.Preview["X-Request-Id"])
	}
	wantSecret := []string{"Authorization", "Cookie", "X-Api-Key"}
	if got := strings.Join(masked.SecretKeys, ","); got != strings.Join(wantSecret, ",") {
		t.Errorf("SecretKeys = %v, want %v", masked.SecretKeys, wantSecret)
	}
	if masked.Secrets["Authorization"] != "Bearer super-secret" {
		t.Errorf("secrets[Authorization] = %q", masked.Secrets["Authorization"])
	}
}

func TestMaskKeepsEmptyCredentialSlotVisible(t *testing.T) {
	t.Parallel()
	masked := MaskEnv(map[string]string{"API_KEY": "", "GITHUB_TOKEN": "   "})
	if len(masked.SecretKeys) != 0 {
		t.Errorf("SecretKeys = %v, want none for empty values", masked.SecretKeys)
	}
	if masked.Preview["API_KEY"] != "" {
		t.Errorf("preview[API_KEY] = %q, want empty", masked.Preview["API_KEY"])
	}
	if len(masked.Secrets) != 0 {
		t.Errorf("secrets = %v, want none", masked.Secrets)
	}
}

func TestMaskEmptyInput(t *testing.T) {
	t.Parallel()
	for name, masked := range map[string]MaskedMap{
		"nil env":     MaskEnv(nil),
		"empty env":   MaskEnv(map[string]string{}),
		"nil headers": MaskHeaders(nil),
	} {
		if masked.Preview != nil || masked.Secrets != nil || masked.SecretKeys != nil {
			t.Errorf("%s: got %+v, want the zero value", name, masked)
		}
	}
}

func TestMaskSecretKeysAreSorted(t *testing.T) {
	t.Parallel()
	masked := MaskEnv(map[string]string{
		"token_b":  "one",
		"API_KEY":  "two",
		"secret_a": "three",
	})
	if !sort.StringsAreSorted(masked.SecretKeys) {
		t.Errorf("SecretKeys = %v, want sorted", masked.SecretKeys)
	}
}

func TestSecretKeyPattern(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"apiKey":        true,
		"API-KEY":       true,
		"api_key":       true,
		"Authorization": true,
		"AUTH_URL":      true,
		"bearer":        true,
		"Cookie":        true,
		"credentials":   true,
		"PASSWORD":      true,
		"private_key":   true,
		"privateKey":    true,
		"CLIENT_SECRET": true,
		"session_id":    true,
		"accessToken":   true,
		"NODE_ENV":      false,
		"PORT":          false,
		"PATH":          false,
		"LOG_LEVEL":     false,
	}
	for key, want := range cases {
		if got := IsSecretKey(key); got != want {
			t.Errorf("IsSecretKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestSecretValuePattern(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"sk-123456789012":           true,
		"sk-proj-abcdefghijkl":      true,
		"ghp_123456789012":          true,
		"gho_abcdefghijklmnop":      true,
		"xoxb-123456789012":         true,
		"xoxp-abcdefghijkl":         true,
		"sk-12345678901":            false,
		"ghp_12345678901":           false,
		"xoxb-12345678901":          false,
		"plain-value":               false,
		"http://127.0.0.1:8123/mcp": false,
		"Bearer local-token":        false,
	}
	for value, want := range cases {
		if got := IsSecretValue(value); got != want {
			t.Errorf("IsSecretValue(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestCandidateSecretsNeverSerialize(t *testing.T) {
	t.Parallel()
	const rawEnv = "ghp_abcdefghijklmnopqrst"
	const rawHeader = "Bearer header-secret-value"
	candidate := finishMCP(
		MCPServerPreview{Name: "github", Command: "npx", Source: SourceRef{Format: FormatClaudeJSON, Path: "/tmp/claude.json"}},
		map[string]string{"GITHUB_TOKEN": rawEnv},
		map[string]string{"Authorization": rawHeader},
		false,
	)
	if candidate.Secrets.Empty() {
		t.Fatal("Secrets is empty, want the captured values")
	}

	for name, value := range map[string]any{
		"candidate": candidate,
		"secrets":   candidate.Secrets,
		"report": Report{
			MCP: MCPScanResult{Servers: []ImportedMCPServer{candidate}},
		},
	} {
		blob, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		text := string(blob)
		if strings.Contains(text, rawEnv) || strings.Contains(text, rawHeader) {
			t.Errorf("%s JSON leaked a raw secret: %s", name, text)
		}
		if strings.Contains(text, "ghp_") || strings.Contains(text, "header-secret") {
			t.Errorf("%s JSON leaked secret material: %s", name, text)
		}
	}
}

func TestMaskArgsMasksCredentialArguments(t *testing.T) {
	t.Parallel()
	token := "sk-" + strings.Repeat("a", 16)
	args := []string{
		"-y", "@scope/server",
		"--api-key", "plain-flag-value",
		"--token=" + strings.Repeat("b", 12),
		"-e", "GITHUB_TOKEN=" + strings.Repeat("c", 12),
		token,
		"--port", "3000",
	}

	masked := MaskArgs(args)

	want := []string{
		"-y", "@scope/server",
		"--api-key", MaskedValue,
		"--token=" + MaskedValue,
		"-e", "GITHUB_TOKEN=" + MaskedValue,
		MaskedValue,
		"--port", "3000",
	}
	if strings.Join(masked.Preview, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("preview = %q, want %q", masked.Preview, want)
	}
	wantIndexes := []int{3, 4, 6, 7}
	if len(masked.SecretIndexes) != len(wantIndexes) {
		t.Fatalf("SecretIndexes = %v, want %v", masked.SecretIndexes, wantIndexes)
	}
	for i, index := range wantIndexes {
		if masked.SecretIndexes[i] != index {
			t.Fatalf("SecretIndexes = %v, want %v", masked.SecretIndexes, wantIndexes)
		}
	}
	if got := masked.Secrets["3"]; got != "plain-flag-value" {
		t.Errorf("secrets[3] = %q, want the value of the credential flag", got)
	}
	if got := masked.Secrets["7"]; got != token {
		t.Errorf("secrets[7] = %q, want the raw token", got)
	}
	if _, leaked := masked.Secrets["8"]; leaked {
		t.Error("secrets captured the port argument")
	}
}

func TestMaskArgsOfAnEmptyListIsEmpty(t *testing.T) {
	t.Parallel()
	masked := MaskArgs(nil)
	if masked.Preview != nil || masked.Secrets != nil || masked.SecretIndexes != nil {
		t.Errorf("MaskArgs(nil) = %+v, want the zero value", masked)
	}
}

func TestMaskURLMasksQueryCredentialsAndPassword(t *testing.T) {
	t.Parallel()
	raw := "https://ada:" + strings.Repeat("p", 10) + "@mcp.example.test/sse?api_key=" + strings.Repeat("k", 16) + "&sse=true"

	masked := MaskURL(raw)

	if !masked.Masked || masked.Secret != raw {
		t.Fatalf("MaskURL(%q) = %+v, want the raw URL kept as the secret", raw, masked)
	}
	for _, leaked := range []string{strings.Repeat("p", 10), strings.Repeat("k", 16)} {
		if strings.Contains(masked.Preview, leaked) {
			t.Errorf("preview = %q, leaked %q", masked.Preview, leaked)
		}
	}
	if !strings.Contains(masked.Preview, "sse=true") {
		t.Errorf("preview = %q, want the plain query parameter kept", masked.Preview)
	}
	if !strings.Contains(masked.Preview, "mcp.example.test/sse") {
		t.Errorf("preview = %q, want the endpoint kept", masked.Preview)
	}
}

func TestMaskURLLeavesAnEndpointWithoutCredentials(t *testing.T) {
	t.Parallel()
	const raw = "http://127.0.0.1:8123/mcp?sse=true"
	masked := MaskURL(raw)
	if masked.Masked || masked.Secret != "" || masked.Preview != raw {
		t.Fatalf("MaskURL(%q) = %+v, want the URL unchanged", raw, masked)
	}
}

func TestIsSecretValueKnowsJWTAndAWSAccessKeys(t *testing.T) {
	t.Parallel()
	jwt := "eyJ" + strings.Repeat("a", 10) + "." + strings.Repeat("b", 10) + "." + strings.Repeat("c", 10)
	aws := "AKIA" + strings.Repeat("Q", 16)
	for _, value := range []string{jwt, aws} {
		if !IsSecretValue(value) {
			t.Errorf("IsSecretValue(%q) = false, want true", value)
		}
	}
	if IsSecretValue("eyJshort") {
		t.Error("IsSecretValue accepted a value that is not a token")
	}
}

func TestFinishMCPMasksArgumentsAndURL(t *testing.T) {
	t.Parallel()
	token := "sk-" + strings.Repeat("z", 16)
	rawURL := "https://mcp.example.test/mcp?api_key=" + strings.Repeat("q", 16)
	candidate := finishMCP(MCPServerPreview{
		Name:    "search",
		Command: "npx",
		Args:    []string{"-y", "search-mcp", "--api-key", token},
		URL:     rawURL,
		Source:  SourceRef{Format: FormatClaudeJSON, Path: "/tmp/claude.json"},
	}, nil, nil, false)

	if candidate.Preview.Status != StatusReady {
		t.Fatalf("status = %q, problem = %q, want ready", candidate.Preview.Status, candidate.Preview.Problem)
	}
	if got := candidate.Preview.Args[3]; got != MaskedValue {
		t.Errorf("preview.Args[3] = %q, want %q", got, MaskedValue)
	}
	if strings.Contains(candidate.Preview.URL, strings.Repeat("q", 16)) {
		t.Errorf("preview.URL = %q, leaked the query key", candidate.Preview.URL)
	}
	if !candidate.Preview.SecretURL || len(candidate.Preview.SecretArgIndexes) != 1 || candidate.Preview.SecretArgIndexes[0] != 3 {
		t.Errorf("preview secret markers = %v / %v, want the argument and the url marked",
			candidate.Preview.SecretArgIndexes, candidate.Preview.SecretURL)
	}
	if candidate.Secrets.URL != rawURL || candidate.Secrets.Args["3"] != token {
		t.Errorf("secrets = %+v, want the raw argument and url", candidate.Secrets)
	}
	blob, err := json.Marshal(Report{MCP: MCPScanResult{Servers: []ImportedMCPServer{candidate}}})
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if strings.Contains(string(blob), token) || strings.Contains(string(blob), strings.Repeat("q", 16)) {
		t.Errorf("report JSON leaked a raw credential: %s", blob)
	}
	if !strings.Contains(string(blob), MaskedValue) {
		t.Errorf("report JSON holds no masked value: %s", blob)
	}
}

func TestIsSecretValueKnowsFineGrainedGithubAndGoogleKeys(t *testing.T) {
	t.Parallel()
	github := "github_pat_" + strings.Repeat("A", 12) + "_" + strings.Repeat("b", 20)
	google := "AIza" + strings.Repeat("S", 24)
	for _, value := range []string{github, google} {
		if !IsSecretValue(value) {
			t.Errorf("IsSecretValue(%q) = false, want true", value)
		}
	}
	if IsSecretValue("https://mcp.example.test/sse") {
		t.Error("IsSecretValue reported the plain endpoint as a token")
	}
}

func TestMaskArgsMasksTwoArgumentCredentialFlags(t *testing.T) {
	t.Parallel()
	args := []string{
		"--api-token", "plain-api-token",
		"--bearer-token", "plain-bearer-token",
		"--auth", "plain-auth",
		"--pass", "plain-pass",
		"--private-key", "plain-private-key",
	}

	masked := MaskArgs(args)

	for _, raw := range []string{"plain-api-token", "plain-bearer-token", "plain-auth", "plain-pass", "plain-private-key"} {
		if slices.Contains(masked.Preview, raw) {
			t.Errorf("preview = %q, leaked %q", masked.Preview, raw)
		}
	}
	wantIndexes := []int{1, 3, 5, 7, 9}
	if len(masked.SecretIndexes) != len(wantIndexes) {
		t.Fatalf("SecretIndexes = %v, want %v", masked.SecretIndexes, wantIndexes)
	}
	for i, index := range wantIndexes {
		if masked.SecretIndexes[i] != index {
			t.Fatalf("SecretIndexes = %v, want %v", masked.SecretIndexes, wantIndexes)
		}
	}
	if got := masked.Secrets["7"]; got != "plain-pass" {
		t.Errorf("secrets[7] = %q, want the value of the --pass flag", got)
	}
}

func TestMaskURLMasksFragmentCredentials(t *testing.T) {
	t.Parallel()
	secret := strings.Repeat("f", 24)
	raw := "https://mcp.example.test/sse#access_token=" + secret + "&state=ok"

	masked := MaskURL(raw)

	if !masked.Masked || masked.Secret != raw {
		t.Fatalf("MaskURL(%q) = %+v, want the raw URL kept as the secret", raw, masked)
	}
	if strings.Contains(masked.Preview, secret) {
		t.Errorf("preview = %q, leaked the fragment token", masked.Preview)
	}
	if !strings.Contains(masked.Preview, "state=ok") {
		t.Errorf("preview = %q, want the plain fragment parameter kept", masked.Preview)
	}
	if !strings.Contains(masked.Preview, "mcp.example.test/sse") {
		t.Errorf("preview = %q, want the endpoint kept", masked.Preview)
	}

	token := "sk-" + strings.Repeat("d", 16)
	rawToken := "https://mcp.example.test/sse#" + token
	rawMasked := MaskURL(rawToken)
	if !rawMasked.Masked || rawMasked.Secret != rawToken {
		t.Fatalf("MaskURL(%q) = %+v, want the raw URL kept as the secret", rawToken, rawMasked)
	}
	if strings.Contains(rawMasked.Preview, token) {
		t.Errorf("preview = %q, leaked the fragment token", rawMasked.Preview)
	}
}

func TestMaskURLLeavesAPlainFragmentAlone(t *testing.T) {
	t.Parallel()
	const raw = "https://mcp.example.test/sse#section-2"
	masked := MaskURL(raw)
	if masked.Masked || masked.Secret != "" || masked.Preview != raw {
		t.Fatalf("MaskURL(%q) = %+v, want the URL unchanged", raw, masked)
	}
}
