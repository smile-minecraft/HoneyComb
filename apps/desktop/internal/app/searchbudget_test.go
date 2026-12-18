//go:build !race

package app

import "time"

// paletteSearchBudget is the per-query fuzzy search budget of the command
// palette, measured over a thousand registered commands.
func paletteSearchBudget() time.Duration { return 5 * time.Millisecond }
