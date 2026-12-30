// Package agentsession gives every Studio session a live coding agent.
//
// A session owns one agent process that speaks the Agent Client Protocol and
// works in the folder of the project. A user message starts a turn, and what
// the agent says, does and asks is folded into one State a shell renders.
//
// What an agent may do is up to the agent and the permission settings the user
// gave it. This package adds no rule of its own: a question of the agent goes
// to the user, and the answer goes back unchanged. A launch that says its
// conversation is read-only is the one exception: every question is answered
// with the choice that turns the agent down, and the user is not asked.
//
// Every session has one worker goroutine, so turns of one session never
// overlap, while sessions run independently of each other.
package agentsession
