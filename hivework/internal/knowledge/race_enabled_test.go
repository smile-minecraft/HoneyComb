//go:build race

package knowledge

// raceDetectorEnabled reports that the tests run under the race detector, where
// wall-clock latency measurements are not comparable to a normal run.
const raceDetectorEnabled = true
