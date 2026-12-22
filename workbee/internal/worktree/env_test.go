package worktree

import (
	"context"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

func TestCLIGitStripsProviderCredentialsFromChildProcess(t *testing.T) {
	repo := newTestRepo(t)
	baseGit, ok := repo.git.(CLIGit)
	if !ok {
		t.Fatalf("test git runner = %T, want CLIGit", repo.git)
	}
	t.Setenv(childenv.WorkBeeAPIKey, "inherited-workbee-secret")
	t.Setenv(childenv.OpenAIAPIKey, "inherited-openai-secret")
	env := append([]string{}, baseGit.Env...)
	env = append(env,
		childenv.GeminiAPIKey+"=git-env-secret",
		"WORKBEE_GIT_VISIBLE=visible-from-git-env",
	)
	git := CLIGit{Env: env}
	res, err := git.Run(context.Background(), repo.work, "-c", "alias.dumpenv=!printenv", "dumpenv")
	if err != nil {
		t.Fatalf("git alias printenv error: %v\nstdout: %s\nstderr: %s", err, res.Stdout, res.Stderr)
	}
	for _, secret := range []string{"inherited-workbee-secret", "inherited-openai-secret", "git-env-secret"} {
		if strings.Contains(res.Stdout, secret) {
			t.Fatalf("git child process leaked %q:\n%s", secret, res.Stdout)
		}
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		key, _, _ := strings.Cut(line, "=")
		if childenv.IsSecret(key) {
			t.Fatalf("git child process saw credential variable %q", key)
		}
	}
	if !strings.Contains(res.Stdout, "WORKBEE_GIT_VISIBLE=visible-from-git-env\n") {
		t.Fatalf("git child process missing non-secret override:\n%s", res.Stdout)
	}
}
