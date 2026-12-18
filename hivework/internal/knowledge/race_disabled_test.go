//go:build !race

package knowledge

// raceDetectorEnabled reports that the tests run without the race detector, so
// the latency guard of the scale test applies.
const raceDetectorEnabled = false
