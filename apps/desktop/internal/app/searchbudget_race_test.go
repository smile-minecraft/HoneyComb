//go:build race

package app

import "time"

// paletteSearchBudget widens the palette budget under the race detector, whose
// instrumentation multiplies every memory access. The 5ms budget itself is
// measured by the regular build.
func paletteSearchBudget() time.Duration { return 30 * time.Millisecond }
