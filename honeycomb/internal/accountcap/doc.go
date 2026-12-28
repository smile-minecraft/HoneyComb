// Package accountcap holds the parts of running an isolated account of a coding
// agent that do not belong to any one of them.
//
// An account of Claude Code, Codex or Pi is a settings folder that the agent is
// pointed at with the variable its own documentation names. Two things about
// such a folder are the same for every host that runs one, and both live here:
// what the host must take out of the environment before an isolated agent
// starts, and what the host must write into, or keep out of, the folder so the
// agent of the account reaches the capability broker of HoneyComb and nothing
// of the host reaches it.
//
// The package is pure Go with no dependency outside the standard library. It
// starts no process and opens no connection: it reads, validates and writes the
// files an isolated agent reads, and it returns the arguments that point the
// agent at them. The files it touches are the ones the caller names, so every
// caller and every test works inside a folder of its own and never on the home
// folder of the person running it.
//
// Nothing here reads, stores or logs a credential. Where a value could carry
// one, the entry is refused before anything is written.
package accountcap
