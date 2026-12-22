// Package sessionworkspace gives every agent session its own copy of a
// project and keeps the project itself untouched until the user approves.
//
// A copy is a detached git worktree under the daemon data directory. It starts
// from a snapshot of what the project holds right now, uncommitted edits and
// untracked files included, so an agent sees what the user sees. Files git
// ignores (build output, dependencies, local secrets) are not copied.
//
// Everything is compared as git trees that are written through private index
// files. The index, the HEAD and the branches of the project never change, and
// hooks of the project never run.
//
// Two things are git's to decide. A submodule is an empty directory in the
// copy, and work inside one, or inside a repository the agent created, can be
// discarded but not applied. And a change git itself would not record, such as
// nothing but line endings that the attributes of the project normalise, is not
// reported as one.
//
// The executable bit follows the setting of the project: where core.fileMode is
// off, a changed bit alone is not reported. A file outside a sparse checkout can
// be changed but not deleted, because only the index could record that.
//
// The copy keeps an honest agent's work apart; it is not a sandbox. An agent
// process runs as the user and can still write elsewhere by absolute path.
package sessionworkspace
