package sandbox

import (
	"regexp"
	"strings"
)

// sandboxBlockedIPCPatterns recognize command output whose failure is an
// explicit OS-sandbox denial of a socket or pseudo-terminal operation. Generic
// file permission failures and file names that merely contain "socket" or
// "bind" (for example "touch: socket.txt: Operation not permitted") must not
// match.
var sandboxBlockedIPCPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:listen|dial)\s+(?:tcp|tcp4|tcp6|udp|udp4|udp6|unix|unixgram|unixpacket|ip)\b[^\n]*\b(?:bind|connect|listen|accept|socket)\b[^\n]*operation not permitted`),
	regexp.MustCompile(`(?i)\b(?:listen|connect|bind|socket|getaddrinfo)\s+(?:EPERM|EACCES)\b`),
	regexp.MustCompile(`(?i)\bE(?:PERM|ACCES)\b[^\n]*(?:/dev/ptmx\b|/dev/pts/\d+|/dev/ttys\d+)`),
	regexp.MustCompile(`(?i)(?:^|[\s"'(])(?:/dev/ptmx|/dev/pts/\d+|/dev/ttys\d+)\b[^\n]*(?:operation not permitted|permission denied)`),
	regexp.MustCompile(`(?i)\b(?:posix_openpt|openpty|forkpty|grantpt|unlockpt)\b[^\n]*(?:operation not permitted|permission denied|not permitted|\bEPERM\b)`),
	regexp.MustCompile(`(?i)\bpty:\s+start\s+"[^"\n]*":\s*operation not permitted\b`),
	regexp.MustCompile(`(?i)out of pty devices`),
}

// looksLikeSandboxBlockedIPC reports whether output carries a highly credible
// socket or PTY sandbox denial. A bare PermissionError or "operation not
// permitted" from a normal file write is deliberately not enough.
func looksLikeSandboxBlockedIPC(output string) bool {
	if output == "" {
		return false
	}
	for _, pattern := range sandboxBlockedIPCPatterns {
		if pattern.MatchString(output) {
			return true
		}
	}
	lower := strings.ToLower(output)
	if !strings.Contains(lower, "permissionerror") && !strings.Contains(lower, "oserror") {
		return false
	}
	if !strings.Contains(lower, "[errno 1]") || !strings.Contains(lower, "operation not permitted") {
		return false
	}
	for _, marker := range []string{
		"socket.py",
		"pty.py",
		".bind(",
		".connect(",
		"socket.socket",
		"openpty(",
		"posix_openpt",
		"socketpair(",
		"/dev/ptmx",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
