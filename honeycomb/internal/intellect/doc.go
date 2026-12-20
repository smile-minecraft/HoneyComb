// Package intellect holds the rule-first Intellect UI context engine of
// honeycombd.
//
// The engine is deterministic and needs no language model: five rules turn one
// Observation into a small set of protocol.IntellectDirective values, each
// graded with an IntellectTier, a Priority, a Reason and a DedupeKey. A caller
// that wants to add a cheap suggestion source later can hand the engine an
// Inferrer; with a nil Inferrer every directive comes from the rules alone.
//
// # Three tiers
//
// The tiers grade how strongly a directive pushes a surface. The daemon only
// suggests a tier; the desktop shell owns the guard rails that decide whether a
// tier 2 auto-follow may move the right hand deck.
//
//   - Tier 0 (protocol.IntellectTierHint) is ambient: no layout shift and no
//     popup, only a quiet marker such as a board header line or a dot.
//   - Tier 1 (protocol.IntellectTierSuggestion) is the suggestion pill. The
//     whole window shows at most one at a time, so the engine publishes at most
//     one tier 1 directive per evaluation and holds the slot while that pill is
//     valid, chosen by the rule order human_gate_waiting > verify_failed >
//     context_pressure > disjoint_batch_ready.
//   - Tier 2 (protocol.IntellectTierInterrupt) is the automatic follow the
//     desktop applies only when nothing guards it, for example switching the
//     deck to the failing output of the selected work item.
//
// # The five rules
//
//   - verify_failed reports a work item whose newest verification run failed:
//     tier 2 when it is the selected item (switch to the failing output), tier
//     1 otherwise (offer to view the failing output).
//   - review_ready reports the selected work item waiting in review: tier 2
//     when the review touches high risk changes (switch to the diff), tier 0
//     otherwise.
//   - context_pressure reports a session whose context window reached
//     ContextPressurePercent or that carries a quota warning: tier 1 on the
//     usage surface, suggesting a compaction.
//   - human_gate_waiting reports pending approvals or a tripped loop breaker:
//     tier 1 on the notification surface, aggregating at most
//     MaxAggregatedGates decision cards of one project.
//   - disjoint_batch_ready reports the open work items of one project whose
//     scope paths no longer conflict, once there are at least MinParallelBatch
//     of them: tier 0 on the kanban surface.
//
// # Dedupe, throttle and expiry
//
// One observation collapses into one directive per DedupeKey: while a directive
// of that key is still valid the engine stays silent. Every directive carries
// an ExpiresAt, and the engine forgets a key once its directive expired, so a
// long lived daemon never accumulates stale bookkeeping. On top of the per key
// silence the engine publishes at most maxPerWindow directives per throttle
// window, which bounds the event stream even when a caller observes something
// new on every tick.
package intellect
