package capbroker

import (
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SwarmDecomposeSkillName is the name of the builtin guide that teaches a lead
// to split one wide task into a wave of 10 to 20 disjoint WorkBee items.
const SwarmDecomposeSkillName = "honeycomb-swarm-decompose"

// WaveMergeReviewSkillName is the name of the builtin guide that teaches a lead
// or reviewer to review, requeue and land a finished wave of worktrees.
const WaveMergeReviewSkillName = "honeycomb-wave-merge-review"

// swarmDecomposeSkillBody is the builtin decomposition guide. It stays plain
// ASCII with no emoji and no markup, and it names the exact tools the lead
// calls so the guidance can be followed without guessing.
const swarmDecomposeSkillBody = `# Swarm decompose: fan out 10-20 WorkBees without collisions

You are the Lead. A wide task does not fit in one head, so you split it into 10
to 20 independent work items and let a wave of WorkBees land them in parallel.
The whole method exists to stop two bees editing the same file: every rule
below protects that one goal.

## Wave 0: lock the contract before you split

Never fan out over an unsettled interface. Wave 0 is one small sequential work
item that lands first:

- the types, schemas, error values and function signatures every later item
  calls, written so the tree compiles with them in place;
- the wire contract: JSON field names, MCP tool names, HTTP routes, CLI flags;
- the acceptance command every later item runs, plus the shared fixture or
  test helper it may call (write the helper in Wave 0 so no two bees race to
  create it).

If two items would each pick the same type name, that is a Wave 0 gap and not a
merge problem. Land Wave 0, re-read it, then slice.

## Slice horizontally, by place on disk

Cut along module, package directory, endpoint or file group boundaries. Never
cut along step numbers (step 1 of every file), because that makes every item
touch every file. A horizontal slice owns one directory or one endpoint end to
end (code, test and docs in that folder), so its diff and its review stay
local.

Every item carries an exact scopePaths list, and the lists must be pairwise
disjoint:

- write paths as they are matched: honeycomb/internal/foo/bar.go or
  honeycomb/internal/foo/**; never a bare catch all such as honeycomb/**;
- two items never share a file, and a new file belongs to exactly one item;
- shared fixtures, shared helpers and generated files stay in Wave 0;
- confirm the batch before launching: hivework_work_ready(disjointBatch: true)
  returns the largest set of ready items whose scopePaths do not overlap. Launch
  that batch only, and re-run it before every later wave instead of guessing.

A scope you cannot make disjoint means the split is wrong: merge the two items,
or move the shared part into Wave 0.

## Canary first, then the full wave

Send one canary bee before the swarm. Pick the riskiest or most central item
and run it alone to completion:

- it proves the spec is complete enough to implement without asking questions;
- it proves the acceptance command runs and is green in this checkout;
- its diff shows what the other 19 items will look like, so you fix the
  contract once instead of twenty times.

Only when the canary lands green do you fan out the rest, all at once, through
start_swarm_batch. One batch call for 10 to 20 items beats ten sequential
delegations: the bees start together, the wave ends together, and you keep one
place to watch. Keep each brief self-contained (goal, non-goals, scopePaths,
acceptance command, files it may read) because a bee never sees its siblings.

## Collect with wait_tasks, never with a poll loop

- wait_tasks with mode "any" returns as soon as the first task settles; use it
  to review or unblock early while the rest still run.
- wait_tasks with mode "all" returns when the wave is done; use it before you
  compute the next disjoint batch.
- Do not walk the task list one by one and do not poll in a loop: react to
  settled results, not to elapsed time.
- Read four fields of every result: status, the acceptance command output, the
  commit or branch of its worktree, and any handoff note saying the bee stopped.

## Every item ships an executable acceptance command

An item without a command a machine can run is not a work item. Write the exact
command and the expected exit code, for example
go test -race ./honeycomb/internal/capbroker/... or bun test path/to.test.ts.
The server records the evidence through verify_run, so a pass is never claimed
in prose. If you cannot name the command, the item is a note, not a slice.

## Granularity: too fine, too coarse

Too fine looks like: one file per item, items that cannot build alone, a scope
of a few lines, more items than useful files, a wave where every bee waits on
another bee's type. The symptom is a train of red builds and a merge queue
longer than the work. Fix: merge items that build and land together.

Too coarse looks like: one item owning half the repo, a scope a reviewer cannot
read in one sitting, an acceptance command that takes ten minutes, one bee's
failure blocking the wave. The symptom is one bee running for an hour while
nineteen sit idle. Fix: cut by directory or endpoint until one item is a single
focused diff a reviewer can hold in mind.

Aim for 10 to 20 items per wave: one focused diff each, its own acceptance
command, a scope of one module or endpoint, and a build that is green alone.

## Launch checklist

1. Wave 0 contract landed and re-read.
2. 10 to 20 items, each with goal, non-goals, scopePaths and acceptance command.
3. hivework_work_ready(disjointBatch: true) confirms the batch is disjoint.
4. Canary landed green and the contract corrected from what it taught you.
5. start_swarm_batch launches the whole wave in one call.
6. wait_tasks(mode: "any") for early results, wait_tasks(mode: "all") to close
   the wave, then recompute the next disjoint batch.
`

// waveMergeReviewSkillBody is the builtin wave review guide. Like every builtin
// it is plain ASCII, carries no emoji and loads on demand.
const waveMergeReviewSkillBody = `# Wave merge review: review, requeue and land a whole wave

You are the Lead or the Reviewer of a finished wave of worktrees. The wave is
many focused diffs, each in its own worktree and PR. Your job is to land all of
them without re-running the wave and without letting a self-review through.

## Review the wave as a set, not one diff at a time

- the list of PRs or branches, one per item, with its scopePaths;
- per item, the diff of that branch against its base and the verify_run
  evidence that the acceptance command passed;
- the union of the scopes: overlapping hunks, duplicated helpers, the same type
  declared twice, items that drifted apart while they ran in parallel;
- the Wave 0 contract, to confirm each item still matches it.

Triage every item into land, fix here or requeue. The wave is not reviewed
until every item has a verdict and a reason.

## Never review your own work

An author never signs its own diff, and a Lead who wrote an item hands that
item's review to someone else:

- prefer a read-only reviewer bee: it reads the diff, runs the acceptance
  command and reports, and it changes nothing;
- a reviewer from a different model family is the safest second opinion on a
  risky or wide change;
- a reviewer that cannot say no is not a reviewer. It names the finding, the
  file and the line, and states what would fix it.

## When an item sticks: requeue locally, never restart the wave

- Finding: one focused defect. Comment on that PR with the file, the line and
  the expected behaviour, and let the same bee fix it.
- Stuck: no progress, a timeout, or a repeated failed verify. Requeue only that
  item with a sharper brief (the failing output, the narrowed scope, the
  contract file to re-read) and one fresh bee.
- Loop breaker tripped: the item is paused after it exceeded its verify
  attempts. Read what it kept doing wrong before requeueing. If the brief or the
  contract was wrong, fix the brief, not another run. If the item is too big
  for one bee, split it and requeue the halves.
- Merge conflict: rebase that branch on the new base inside its own worktree,
  resolve it there, rerun the acceptance command, then push. A conflict in a
  shared file is a decomposition bug: give the shared file a follow-up item
  that owns it alone.

## Land in dependency order

Land the Wave 0 contract first, then the items nothing else waits on, then the
rest. After each landing, rebase the remaining branches on the new base and
rerun their acceptance commands: a wave is green against one base, not against
each branch's stale base.

## Close the wave: verification checklist

- every landed item has green verify_run evidence on the commit that landed;
- the full test and vet command of each touched module passes on the merged
  base;
- no ignored warning, no skipped test and no lint bypass was added to pass;
- the union of landed scopes matches the wave plan and nothing landed outside
  its scopePaths;
- the shared contract still compiles and no duplicate helper was left behind;
- every remaining item has a verdict: landed, requeued with its reason (failed
  verify, a stuck run, a loop breaker trip), or blocked with a handoff note for
  a human;
- no reviewer approved its own diff.
`

// SwarmDecomposeSkill returns the builtin skill that teaches high fan out
// decomposition: lock the Wave 0 contract, slice horizontally with disjoint
// scopePaths, prove the wave with one canary, fan out through
// start_swarm_batch and collect with wait_tasks.
func SwarmDecomposeSkill() BuiltinSkill {
	return BuiltinSkill{
		Name:        SwarmDecomposeSkillName,
		Description: "Split a wide task into 10-20 disjoint WorkBee items: lock the Wave 0 contract, slice by directory with scopePaths, send one canary, then fan out one start_swarm_batch wave and collect it with wait_tasks.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"swarm", "decompose", "split", "parallel", "workbee", "scopepaths", "canary", "wave", "batch", "fanout"},
		Roles:       []string{protocol.RunRoleLead},
		Path:        "builtin/" + SwarmDecomposeSkillName + ".md",
		Content:     swarmDecomposeSkillBody,
	}
}

// WaveMergeReviewSkill returns the builtin skill that teaches how a finished
// wave of worktrees is reviewed, requeued and landed: batch diff review, a
// reviewer that never reviews its own work, local requeue for stuck items and a
// closing verification checklist.
func WaveMergeReviewSkill() BuiltinSkill {
	return BuiltinSkill{
		Name:        WaveMergeReviewSkillName,
		Description: "Review and land a wave of worktrees: read the batch diff as a set, never self review, requeue only the stuck item on a loop breaker or merge conflict, and close the wave against one base.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"review", "merge", "rebase", "conflict", "worktree", "pull request", "requeue", "loop breaker", "wave", "verify"},
		Roles:       []string{protocol.RunRoleLead, protocol.RunRoleReviewer},
		Path:        "builtin/" + WaveMergeReviewSkillName + ".md",
		Content:     waveMergeReviewSkillBody,
	}
}
