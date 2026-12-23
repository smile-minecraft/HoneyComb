package worktree

import (
	"net/url"
	"regexp"
	"strings"
)

// urlPattern finds absolute URLs inside git and gh output.
var urlPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>]+`)

// scpPattern finds scp-like git remotes such as user@host:owner/repo.git and
// masks only the user. An ordinary email address has no colon after the host
// and stays untouched, and the host and path remain so the message still names
// the remote.
var scpPattern = regexp.MustCompile(`(^|[\s"'<>\(\[])([^\s@:/\\]+)@([A-Za-z0-9][A-Za-z0-9.-]*):(\S+)`)

// redactSecrets removes credentials and query strings from every URL found in
// text, and the user from scp-like remotes. git and gh both echo remote URLs
// in their failures, so a token embedded in a remote such as
// https://oauth2:<token>@host/repo.git would otherwise reach a log, a tool
// result or an error message.
func redactSecrets(text string) string {
	if text == "" {
		return text
	}
	redacted := urlPattern.ReplaceAllStringFunc(text, redactURL)
	return scpPattern.ReplaceAllString(redacted, "${1}${3}:${4}")
}

// redactURL drops the userinfo, the query and the fragment of rawURL. The
// scheme, host and path stay so the message still names the remote.
func redactURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return redactURLUserinfo(rawURL)
	}
	cleaned := *parsed
	cleaned.User = nil
	cleaned.RawQuery = ""
	cleaned.Fragment = ""
	return cleaned.String()
}

// redactURLUserinfo masks everything before the "@" of a URL that url could not
// parse, so a malformed URL cannot leak its credentials either.
func redactURLUserinfo(rawURL string) string {
	schemeIndex := strings.Index(rawURL, "://")
	if schemeIndex < 0 {
		return rawURL
	}
	rest := rawURL[schemeIndex+3:]
	at := strings.LastIndexByte(rest, '@')
	if at < 0 {
		return rawURL
	}
	return rawURL[:schemeIndex+3] + "***@" + rest[at+1:]
}

// remoteHost reports where a git remote URL points without its credentials or
// query, so an error can name the host without echoing a token. It accepts both
// URL syntax and the scp-like git@host:owner/repo.git syntax.
func remoteHost(remoteURL string) string {
	trimmed := strings.TrimSpace(remoteURL)
	if trimmed == "" {
		return "an empty remote URL"
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	if at := strings.IndexByte(trimmed, '@'); at >= 0 {
		rest := trimmed[at+1:]
		if colon := strings.IndexByte(rest, ':'); colon > 0 {
			return rest[:colon]
		}
		return "the configured remote"
	}
	if colon := strings.IndexByte(trimmed, ':'); colon > 0 && !strings.ContainsAny(trimmed[:colon], `/\`) {
		return trimmed[:colon]
	}
	return "the configured path"
}
