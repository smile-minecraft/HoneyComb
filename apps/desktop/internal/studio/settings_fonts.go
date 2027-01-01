package studio

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// systemFontFamilies lists the families the system reports, read once: asking
// for them takes a while, and a font menu filters the list as it is typed in.
// A test replaces it with a list of its own.
var systemFontFamilies = sync.OnceValue(func() []ui.FontFamily { return ui.FontFamilies() })

// fontChoices are the installed families one text role can be set in, for a
// search: the families the system reports whose name holds the search, the
// monospaced ones first for the code and terminal roles, which draw in fixed
// columns.
func fontChoices(role, search string) []string {
	families := systemFontFamilies()
	needle := strings.ToLower(strings.TrimSpace(search))
	seen := make(map[string]bool, len(families))
	fixed := make([]string, 0, len(families))
	other := make([]string, 0, len(families))
	for _, family := range families {
		name := strings.TrimSpace(family.Name)
		if name == "" || seen[name] {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(name), needle) {
			continue
		}
		seen[name] = true
		if family.Monospaced && role != app.FontRoleUI {
			fixed = append(fixed, name)
			continue
		}
		other = append(other, name)
	}
	return append(fixed, other...)
}
