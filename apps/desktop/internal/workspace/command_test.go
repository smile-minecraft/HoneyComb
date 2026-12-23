package workspace

import (
	"context"
	"errors"
	"testing"
)

// TestRedactSecretsKeepsTheCredentialsOfAnAddressOutOfAnError removes the login
// a remote address can carry: an error the deck prints never holds it.
func TestRedactSecretsKeepsTheCredentialsOfAnAddressOutOfAnError(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want string
	}{
		{
			name: "an address with a login",
			text: "fatal: unable to access 'https://oauth:s3cr3t-value@github.com/acme/app.git/'",
			want: "fatal: unable to access 'https://***@github.com/acme/app.git/'",
		},
		{
			name: "an address with a token alone",
			text: "fatal: unable to access 'https://ghp_abcdef@github.com/acme/app.git/'",
			want: "fatal: unable to access 'https://***@github.com/acme/app.git/'",
		},
		{
			name: "an address without a login",
			text: "fatal: unable to access 'https://github.com/acme/app.git/'",
			want: "fatal: unable to access 'https://github.com/acme/app.git/'",
		},
		{
			name: "a text without an address",
			text: "git push: exit status 1",
			want: "git push: exit status 1",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := redactSecrets(test.text); got != test.want {
				t.Errorf("redactSecrets(%q) = %q, want %q", test.text, got, test.want)
			}
		})
	}
}

// TestRunCommandNamesTheCommandItCouldNotStart says what could not run instead
// of an empty failure.
func TestRunCommandNamesTheCommandItCouldNotStart(t *testing.T) {
	_, err := runCommand(context.Background(), t.TempDir(), "git-no-such-command", "")
	if err == nil {
		t.Fatal("runCommand started a command that does not exist")
	}
	if errors.Is(err, ErrGHUnavailable) {
		t.Errorf("error = %v, want the missing command itself", err)
	}
}
