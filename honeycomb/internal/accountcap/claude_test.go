package accountcap

import (
	"slices"
	"testing"
)

func TestClaudeHostSessionEnvKeys(t *testing.T) {
	want := []string{
		"CLAUDECODE",
		"CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_HOST_SESSION_ID",
		"CLAUDE_CODE_CHILD_SESSION",
		"CLAUDE_CODE_SESSION_ATTENDED",
		"CLAUDE_CODE_MESSAGING_SOCKET",
		"CLAUDE_CODE_MESSAGING_TOKEN",
		"CLAUDE_CODE_EXECPATH",
		"CLAUDE_CODE_DESKTOP_APP_VERSION",
		"CLAUDE_EFFORT",
		"CLAUDE_PID",
		"CLAUDE_AGENT_SDK_VERSION",
	}
	got := ClaudeHostSessionEnvKeys()
	if !slices.Equal(got, want) {
		t.Fatalf("ClaudeHostSessionEnvKeys() = %v, want %v", got, want)
	}
	seen := make(map[string]struct{}, len(got))
	for _, key := range got {
		if _, twice := seen[key]; twice {
			t.Errorf("ClaudeHostSessionEnvKeys() names %s twice", key)
		}
		seen[key] = struct{}{}
	}
}

func TestClaudeHostSessionEnvKeysReturnsACopy(t *testing.T) {
	keys := ClaudeHostSessionEnvKeys()
	if len(keys) == 0 {
		t.Fatal("ClaudeHostSessionEnvKeys() is empty")
	}
	first := keys[0]
	keys[0] = "CHANGED"
	if again := ClaudeHostSessionEnvKeys(); again[0] != first {
		t.Fatalf("ClaudeHostSessionEnvKeys() = %q after the caller changed its copy, want %q", again[0], first)
	}
}

func TestWithoutClaudeHostSessionEnv(t *testing.T) {
	env := []string{
		"PATH=/usr/bin",
		"CLAUDECODE=1",
		"CLAUDE_CODE_SESSION_ID=session-of-the-host",
		"CLAUDE_CONFIG_DIR=/tmp/account-1",
		"ANTHROPIC_API_KEY=removed-by-the-account-isolation",
		"CLAUDE_PID=4242",
		"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/socket",
	}
	want := []string{
		"PATH=/usr/bin",
		"CLAUDE_CONFIG_DIR=/tmp/account-1",
		"ANTHROPIC_API_KEY=removed-by-the-account-isolation",
	}
	got := WithoutClaudeHostSessionEnv(env)
	if !slices.Equal(got, want) {
		t.Fatalf("WithoutClaudeHostSessionEnv() = %v, want %v", got, want)
	}
	if env[1] != "CLAUDECODE=1" {
		t.Fatalf("WithoutClaudeHostSessionEnv() changed the environment it was given: %v", env)
	}
}

func TestWithoutClaudeHostSessionEnvKeepsAnEnvironmentWithoutThem(t *testing.T) {
	env := []string{"PATH=/usr/bin", "HOME=/home/person"}
	if got := WithoutClaudeHostSessionEnv(env); !slices.Equal(got, env) {
		t.Fatalf("WithoutClaudeHostSessionEnv() = %v, want %v", got, env)
	}
}

func TestWithoutEnvKeysFoldsTheCaseOfAName(t *testing.T) {
	env := []string{"claudecode=1", "Path=/usr/bin", "Claude_Code_Session_Id=abc", "CLAUDECODE"}
	want := []string{"Path=/usr/bin"}
	if got := WithoutEnvKeys(env, []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID"}); !slices.Equal(got, want) {
		t.Fatalf("WithoutEnvKeys() = %v, want %v", got, want)
	}
}

func TestWithoutEnvKeysReadsOnlyTheNameOfAnEntry(t *testing.T) {
	env := []string{"KEEP=a=b=c", "DROP=x=y"}
	want := []string{"KEEP=a=b=c"}
	if got := WithoutEnvKeys(env, []string{"DROP"}); !slices.Equal(got, want) {
		t.Fatalf("WithoutEnvKeys() = %v, want %v", got, want)
	}
}

func TestWithoutEnvKeysWithNothingToRemove(t *testing.T) {
	if got := WithoutEnvKeys(nil, []string{"A"}); got != nil {
		t.Fatalf("WithoutEnvKeys(nil, keys) = %v, want nil", got)
	}
	env := []string{"A=1"}
	if got := WithoutEnvKeys(env, nil); !slices.Equal(got, env) {
		t.Fatalf("WithoutEnvKeys(env, nil) = %v, want %v", got, env)
	}
}
