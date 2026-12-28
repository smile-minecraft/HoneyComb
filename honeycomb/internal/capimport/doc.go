// Package capimport reads the MCP server and skill definitions that other local
// agent tools keep on disk and normalizes them into HoneyComb's import shape.
//
// The package is a read-only scanner. It never writes, moves, or rewrites a
// source file, and it never resolves a real user home directory on its own:
// every path it reads is injected by the caller, so callers and tests stay
// isolated from the host machine. The sources it understands are:
//
//   - Claude: the mcpServers table of ~/.claude.json and a project .mcp.json
//   - Cursor: ~/.cursor/mcp.json
//   - Codex: the [mcp_servers.<name>] tables of ~/.codex/config.toml
//   - OpenCode: the "mcp" table of opencode.json
//   - Gemini: settings that spell the streamable HTTP endpoint httpUrl
//   - HoneyComb: ~/.honeycomb/capabilities.toml
//   - skill roots such as ~/.claude/skills
//
// Every server candidate is normalized to the protocol.MCPServerSpec fields
// plus provenance and a ready/invalid/disabled status. Credentials found in env
// or headers are masked before a candidate leaves the package: the preview
// carries "***" and lists the masked keys, while the raw values live in a
// Secrets field that is never serialized and is meant for the secret store at
// apply time.
//
// The package is pure Go plus the TOML decoder the honeycomb module already
// depends on. It starts no subprocess, dials no network, and needs no CGO.
package capimport
