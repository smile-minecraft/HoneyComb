// Package sessionworktree gives a Studio session its own working copy of a
// project: a git worktree of the project on a branch of its own, inside the
// data directory. Two conversations of one project then edit two folders and
// never the same files, while the project folder itself stays as it was.
//
// Every git call runs out of process, without a shell, bounded by a timeout
// and with the hooks of the repository switched off. The package only reads
// the project folder: it never writes the index, the working files or the
// current branch of the user.
package sessionworktree
