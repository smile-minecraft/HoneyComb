// Package nativedriver speaks to coding agent CLIs directly instead of through
// an ACP adapter process. Claude Code is driven over its stream-json mode and
// Codex over the codex app-server protocol, which keeps the native driver the
// primary transport while the ACP connector stays an opt-in fallback.
package nativedriver
