package swarm

import "errors"

// ErrMemoryProbeUnsupported reports a platform whose free memory cannot be read
// without a cgo dependency. A broker with an unsupported probe never throttles.
var ErrMemoryProbeUnsupported = errors.New("swarm: memory probe is not supported on this platform")

// MemoryProbe reports the free memory of the host in bytes.
//
// A probe is injected through Config.MemoryProbe so tests can drive the low
// watermark without depending on a real out-of-memory condition. A probe error
// disables throttling for that observation instead of failing a run.
type MemoryProbe func() (uint64, error)

// DefaultMemoryProbe returns the platform probe that reads the free memory of
// the host.
func DefaultMemoryProbe() MemoryProbe { return defaultMemoryProbe }
