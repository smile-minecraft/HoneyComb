// Package skillplacement keeps one canonical copy of every skill package and
// projects it into the skill directories of isolated agent accounts.
//
// The canonical store is the only writable copy. Each account receives either a
// link back to the store (a relative symbolic link on Unix, a directory junction
// on Windows) or, when a link cannot be created, an atomically renamed copy
// whose SHA-256 package digest is verified against the store before it is
// published.
//
// Every placement is recorded in a receipt and every in-flight change is
// recorded in a journal. Both live under the placement state directory rather
// than inside the account skill directories, so an agent scanning its own
// skills never sees bookkeeping files.
//
// A crash leaves a journal behind. Recover removes the staging directories it
// names so the next sync starts from a clean state.
//
// The engine never overwrites something it did not create. A target path that
// already exists but is neither a link back to the store nor a copy recorded in
// the receipt, and a recorded copy whose digest no longer matches, are both
// reported as conflicts and left untouched.
package skillplacement
