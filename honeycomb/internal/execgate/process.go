package execgate

import "sync/atomic"

// processGate is the gate this process published for the heavy commands of the
// machine it runs on.
var processGate atomic.Pointer[Gate]

// Process returns the process wide gate: the one the daemon built for every
// heavy build or test command of this machine. It is what a component that is
// handed no gate of its own queues behind, such as the embedded WorkBee bridge,
// which has to share the slots of hivework_verify_run.
//
// A process that never built a gate reports nil, which tells the caller to queue
// behind nothing rather than behind a limit nobody asked for.
func Process() *Gate {
	return processGate.Load()
}

// PublishProcess makes g the process wide gate and returns the gate it replaced,
// so a caller that publishes only for a while can put the previous one back. A
// nil g clears the process wide gate.
//
// The daemon publishes the one gate it builds at boot, and New publishes the gate
// it builds, so a host that keeps a single gate needs no call of its own.
func PublishProcess(g *Gate) *Gate {
	return processGate.Swap(g)
}
