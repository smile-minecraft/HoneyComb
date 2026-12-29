//go:build !linux && !darwin && !windows

package swarm

// defaultMemoryProbe reports that this platform exposes no cgo free memory
// probe, which disables the low watermark throttle.
func defaultMemoryProbe() (uint64, error) {
	return 0, ErrMemoryProbeUnsupported
}
