// Package swarm implements the WorkBee 2.0 execution engine: a concurrent bee
// broker with resource throttling and pluggable observability sinks.
//
// A broker runs worker and reviewer bees inside the calling process. Every bee
// is bounded by a concurrency slot (MaxConcurrentBees, 32 by default), every
// heavy command is bounded by an exec gate (MaxHeavyExec, 8 permits by default)
// and new bees are held back while the free host memory sits below a low
// watermark. Both waits are observable: the exec queue wait is reported per run
// as RunStatus.ExecQueueWaitMs and RunTelemetry.ExecQueueWaitMs, and the memory
// throttle wait as RAMThrottleMs.
//
// Observability is dual mode. An embedded caller hands its own
// protocol.TelemetrySink and protocol.EventSink to a RunSpec, which are written
// directly with no intermediate copy. A standalone caller leaves them empty and
// the broker appends to <dataDir>/telemetry.jsonl and to one transcript per
// session under <dataDir>/transcripts.
package swarm

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// Info describes the standalone or embedded WorkBee execution engine.
type Info struct {
	Name            string
	ProtocolVersion string
	SupportedRoles  []protocol.SubagentRole
}

// Describe returns basic runtime metadata for WorkBee.
func Describe() Info {
	return Info{
		Name:            "workbee",
		ProtocolVersion: protocol.Version,
		SupportedRoles:  []protocol.SubagentRole{protocol.RoleWorker, protocol.RoleReviewer},
	}
}
