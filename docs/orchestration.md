# Orchestration: Who Places Work, and Who Decides Concurrency

HoneyComb runs no central scheduler. No daemon component decides which task runs next, which working copy it uses, or how many run at once. The agent that plans the work — the Lead — decides placement and concurrency, and `honeycombd` does two things about it: it enforces the quota a person set, and it refuses a wave that cannot be handed out safely.

This document states that boundary, and names the place each limit lives, so every statement here can be checked in the source.

## Who decides what

| Decision | Who makes it | Where it is enforced |
| --- | --- | --- |
| Which work items exist, and in what order | The Lead, through HiveWork | `hivework_work_create`, `hivework_work_ready` |
| Which of them may run together | The Lead, from the `disjointBatch` answer | `hivework/internal/work/ready.go` |
| Which working copy a task uses | The Lead, per task (`own_copy`), or the copy of the conversation it belongs to | `honeycomb/cmd/honeycombd/dispatch_swarm.go` |
| How many tasks run at once | The Lead, bounded by the dispatch quota | `honeycomb/cmd/honeycombd/dispatch_swarm.go`, `pkg/protocol` |
| When a landed pull request reaches the base branch | The Lead, through the merge train | `honeycomb/cmd/honeycombd/mergetrain_rpc.go` |
| When a working copy is taken back | The storage governor, on the rules below | `honeycomb/internal/storagegov/worktree.go` |

## `disjointBatch` only rejects overlapping declared scopes

`hivework_work_ready` with `disjointBatch: true` answers with the work items whose declared `scope_paths` overlap neither each other nor an active task of the same project, together with the largest mutually disjoint batch. It reads declarations, not the disk: two items that declare no `scope_paths` at all are not proven disjoint by it, and two items whose declarations overlap never land in the same batch.

`start_swarm_batch` applies the same check at hand-out time, and it is the only thing that refuses a wave as a whole. A batch is refused before any task of it starts when two of its tasks could write the same file, or when the wave does not fit into the concurrency quota of its pool. A batch is also refused whole when it holds more than 20 tasks (`maxBatchTasks` in `honeycomb/cmd/honeycombd/dispatch_swarm.go`): a larger wave is two waves. A task that only reads passes `read_only`, needs no scope paths, and costs no working copy.

Nothing else in HoneyComb keeps two agents off the same files. Two conversations, or two Leads, can work in one folder at the same time: HoneyComb does not lock files, does not merge concurrent edits, and does not see the conflict until Git does.

## Dispatch quota

The quota is the concurrency number a person owns. It is stored in `<data-dir>/settings.json`, read and changed with `hc dispatch quota` (`show`, `set`), and applies to subsequent dispatches without a restart. Two pools are counted apart:

| Pool | Per conversation | Overall | Hard ceiling |
| --- | --- | --- | --- |
| `workbee` workers | 16 | 24 | 32 |
| Heavy peer agents | 4 | 8 | 16 |

A task that does not fit is refused with the number that already work; it is not queued. Per-conversation cannot be set above overall within one pool, and neither can be set above its hard ceiling. The defaults and the ceilings are `protocol.DefaultSwarmConcurrencyPolicy()`, `protocol.MaxWorkBeeConcurrency`, and `protocol.MaxPeerConcurrency`.

## Working copies

- A conversation you give `Own working copy` owns a Git worktree and branch at `<data-dir>/worktrees/sessions/<sessionID>`, and keeps it until you delete the conversation.
- A dispatched task gets a working copy of its own when the Lead asks for one (`own_copy`), and runs read-only in the project folder when the task only reads.
- A clean copy of a dispatched task is given back after `clean-worktree-ttl-seconds` (two minutes by default); a copy that holds anything uncommitted, untracked, ignored, or unpushed is kept. See [docs/resource-architecture.md](./resource-architecture.md) section 6.2 for the full rule.

## The merge train

`hc pr train enqueue <pull-request>...` (or the `honeycomb_pr_train_enqueue` tool) puts pull requests from any Lead session into one queue per base branch. One train owns each base branch, so two Leads do not land two batches into the same branch at once. The train batches pull requests whose changed files do not overlap, verifies the required checks are green, merges them one by one, and pushes the batch once; a pull request whose head moved, whose base branch changed, that conflicts with the batch, that leaves its declared scope, that fails a check, or that was closed is rejected on its own while the rest of the batch continues. When a batch lands, the train gives back the clean working copies of the tasks whose pull requests merged.

## Storage governor reclamation

One storage governor per daemon keeps the reclaimable part of the data directory on one schedule — the walk of the resource governor ticks it, so no part of it runs a timer of its own. `hc storage status` reports usage per class, the quotas in force, and the last collection; `hc storage gc` is a dry run unless `--apply` is passed.

A working copy is collected only when all of this holds (`honeycomb/internal/storagegov/worktree.go`):

- it is not the main checkout, no agent session is active in it, no terminal of this computer sits in it, and it holds no change no commit stored;
- it is not protected, and it is not on the sleep-safe list — `.ssh`, `.gnupg`, `.aws`, `.config`, `.kube`, and `.docker` of the home directory, and `secretstore` and `.honeycomb-secrets` of the data directory;
- it was not used more recently than the idle limit, which the daemon sets to `clean-worktree-ttl-seconds` (two minutes by default); and
- one of the four conditions holds: `on-merge` (its pull request landed), `on-delete` (its branch was deleted or its pull request closed), `unchanged` (it stayed unchanged past its lifetime), or `after-days` (it stayed idle past its lifetime, where `storagegov.DefaultWorktreePolicy()` uses 14 days).

## What this does not do

- It does not schedule work. No component picks the next task, balances load across projects, or retries a failed task on its own.
- It does not lock files or merge concurrent edits between conversations.
- It does not bound how many conversations a person opens by hand; the dispatch quota counts dispatched tasks.
- It does not queue a dispatched task that does not fit the quota: the call is refused, and the Lead decides what to do next.
