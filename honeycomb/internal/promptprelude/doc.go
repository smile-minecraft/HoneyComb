// Package promptprelude renders the deterministic <honeycomb_context> block that
// HoneyComb injects into the first system prompt of an agent session.
//
// The package is pure Go and free of side effects: it reads no file, no database
// and no environment variable, so the same Input always renders byte identical
// text. Every built-in sentence is plain English; the only localized part is the
// response language reminder, which follows the user's configured language.
//
// A lead session receives the role framing, the swarm concurrency quota, the
// high fan-out collaboration rules and the compiled skill index, all kept inside
// LeadPreludeTokenBudget tokens. A subagent session receives the short boundary
// prelude instead: stay inside the assigned scopePaths, do not dispatch further
// agents, verify with the real command. Both share the same response language
// reminder, and both carry the user's custom instructions in a separate,
// escaped <user_custom_instructions> block.
package promptprelude
