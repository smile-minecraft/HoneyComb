// Package agentsession gives every Studio session a live coding agent.
//
// A session owns one agent process that speaks the Agent Client Protocol and
// works in the session's own copy of the project. A user message starts a turn;
// what the agent says, does and asks is folded into one State a shell renders;
// and the files it changed wait in the copy until the user approves them.
//
// Every session has one worker goroutine, so turns of one session never
// overlap, while sessions run independently of each other.
package agentsession
