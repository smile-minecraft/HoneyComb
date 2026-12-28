package accountcap

import (
	"slices"
	"strings"
)

// A Claude Code session of the host sets variables that describe the session it
// is in: the identifier it reports to its own children, the socket its
// messaging listens on, the program that started it, the effort level it was
// given. An isolated Claude Code started below such a session inherits them and
// takes itself for a child of the session of the host: its transcripts are
// attributed to that session, its messages go to that socket, and the identity
// it reports is the identity of the host rather than the one of the account.
//
// None of that belongs to the account, so the variables are removed before an
// isolated Claude Code starts. They are the session plumbing of Claude Code, not
// the credential variables that would answer for the sign-in of an account
// (those are removed by the account isolation of the daemon), and not the
// variables a person sets to point an agent at a folder: CLAUDE_CONFIG_DIR and
// its neighbours are how an account is told which folder is its own.
var claudeHostSessionEnvKeys = []string{
	// CLAUDECODE marks a process that runs inside a Claude Code session.
	"CLAUDECODE",
	// CLAUDE_CODE_SESSION_ID names the session the process belongs to.
	"CLAUDE_CODE_SESSION_ID",
	// CLAUDE_CODE_HOST_SESSION_ID names the session that started this one.
	"CLAUDE_CODE_HOST_SESSION_ID",
	// CLAUDE_CODE_CHILD_SESSION marks a session started by another session.
	"CLAUDE_CODE_CHILD_SESSION",
	// CLAUDE_CODE_SESSION_ATTENDED marks a session a person is watching.
	"CLAUDE_CODE_SESSION_ATTENDED",
	// CLAUDE_CODE_MESSAGING_SOCKET and CLAUDE_CODE_MESSAGING_TOKEN are the
	// endpoint and the key a session answers its messages on.
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	// CLAUDE_CODE_EXECPATH is the program the session itself was started from.
	"CLAUDE_CODE_EXECPATH",
	// CLAUDE_CODE_DESKTOP_APP_VERSION is the desktop application of the host.
	"CLAUDE_CODE_DESKTOP_APP_VERSION",
	// CLAUDE_EFFORT is the effort level of the session of the host.
	"CLAUDE_EFFORT",
	// CLAUDE_PID is the process the session of the host runs as.
	"CLAUDE_PID",
	// CLAUDE_AGENT_SDK_VERSION is the version of the agent SDK of the host.
	"CLAUDE_AGENT_SDK_VERSION",
}

// ClaudeHostSessionEnvKeys returns the variables of a Claude Code session of the
// host that an isolated Claude Code must not inherit. The result is a copy: a
// caller that appends to it changes nothing here.
func ClaudeHostSessionEnvKeys() []string {
	return slices.Clone(claudeHostSessionEnvKeys)
}

// WithoutClaudeHostSessionEnv returns env with every variable of
// ClaudeHostSessionEnvKeys removed.
func WithoutClaudeHostSessionEnv(env []string) []string {
	return WithoutEnvKeys(env, claudeHostSessionEnvKeys)
}

// WithoutEnvKeys returns env with every entry whose name is one of keys
// removed. The entries that stay keep their order and their text.
//
// The comparison ignores case, because the environment of Windows names a
// variable in whatever case the program that reads it likes, and only the part
// before the first '=' is a name: a value of its own may hold '=' or anything
// else.
func WithoutEnvKeys(env []string, keys []string) []string {
	if len(env) == 0 || len(keys) == 0 {
		return slices.Clone(env)
	}
	drop := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		drop[strings.ToLower(key)] = struct{}{}
	}
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if _, found := drop[strings.ToLower(name)]; found {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}
