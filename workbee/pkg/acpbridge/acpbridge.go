// Package acpbridge exposes the WorkBee ACP server to hosts outside the
// workbee module.
//
// The Agent Client Protocol server of WorkBee lives in
// workbee/internal/acpserver, which Go only lets packages of the workbee
// module import. An embedding host such as HoneyComb drives the same server
// inside its own process instead of spawning a workbee child process, so it
// needs the server, its configuration and its documented defaults without
// forking the protocol implementation.
//
// The package is a thin public facade: it forwards the server types, the
// constants and the constructor of the internal package and adds no behaviour
// of its own. A host wires it to an in-memory pipe pair by handing the server
// the reading end of one pipe as Config.In and the writing end of the other as
// Config.Out, which is exactly how the standalone workbee acp command runs the
// server over its stdio streams.
package acpbridge

import (
	"github.com/smile-minecraft/HoneyComb/workbee/internal/acpserver"
)

// Config configures one ACP server. It is acpserver.Config of the internal
// package, so In and Out are the JSON-RPC byte streams the server reads and
// writes; an embedder passes the two ends of an in-memory pipe pair.
type Config = acpserver.Config

// RunDefaults seeds the runs of a server whose session and prompt carry no
// value of their own.
type RunDefaults = acpserver.RunDefaults

// Server is the ACP endpoint of one connection. It reads newline delimited
// JSON-RPC 2.0 messages, dispatches every request on its own goroutine and
// writes responses and session/update notifications back in one serialized
// stream.
type Server = acpserver.Server

// Defaults of a server.
const (
	// DefaultProtocolVersion is the ACP protocol revision reported by
	// initialize.
	DefaultProtocolVersion = acpserver.DefaultProtocolVersion
	// DefaultMaxMessageBytes bounds one JSON-RPC message read from Config.In.
	DefaultMaxMessageBytes = acpserver.DefaultMaxMessageBytes
	// DefaultShutdownTimeout bounds how long Close waits for the runs of an
	// in-flight prompt to settle.
	DefaultShutdownTimeout = acpserver.DefaultShutdownTimeout
)

// ACP stop reasons reported in the result of session/prompt.
const (
	StopEndTurn         = acpserver.StopEndTurn
	StopMaxTurnRequests = acpserver.StopMaxTurnRequests
	StopCancelled       = acpserver.StopCancelled
)

// SessionDirName is the directory below Config.DataDir that holds the session
// snapshots.
const SessionDirName = acpserver.SessionDirName

// New validates cfg and builds a server. A missing broker or a missing input
// or output stream is reported as an error wrapping swarm.ErrInvalidSpec; a
// data directory that cannot be created is reported as well.
func New(cfg Config) (*Server, error) { return acpserver.New(cfg) }
