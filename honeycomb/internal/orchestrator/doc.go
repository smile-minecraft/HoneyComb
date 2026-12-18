// Package orchestrator implements the HoneyComb three-tier agent supervision
// tree.
//
// The tree has three tiers:
//
//   - L1 domain bots are persistent, read-only coordinators. A bot keeps a
//     provider session alive between messages, sleeps while it is idle, wakes
//     when a message arrives, and rebuilds its session through acp.ResumeSession
//     when a provider connection drops. A bot may only converse, query, draft a
//     HiveWork plan and escalate that draft to a project lead; it can never
//     write code or call a git write tool, which is enforced by the read-only
//     role check of the capability broker.
//   - L2 project leads are project-scoped and started on demand. A lead reads
//     the ready work of its project, dispatches L3 workers in disjoint batches,
//     has their result reviewed by a heterogeneous reviewer, and reports a work
//     item that was rejected three times or that tripped the loop breaker to the
//     human and to the owning bot. A lead freezes itself after an idle timeout.
//   - L3 subagents are task-scoped. Each one owns exactly one run of a worker or
//     a reviewer inside an isolated worktree, is destroyed when the run reaches a
//     terminal state, and is canceled immediately when a quota bucket trips.
//
// Every actor is a goroutine that owns its state and is reached through a typed
// mailbox, so no caller ever shares mutable state with an actor. Actors are
// started from the supervisor context, so Supervisor.Close cancels and joins all
// of them and no goroutine outlives it.
package orchestrator
