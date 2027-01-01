package studio

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

// systemFontFamilies lists the families the system reports, read once: asking
// for them takes a while, and a font menu filters the list as it is typed in.
// A test replaces it with a list of its own.
var systemFontFamilies = sync.OnceValue(func() []ui.FontFamily { return ui.FontFamilies() })

// builtinRoleChoices returns the bundled desktop font and the OS generic
// fallback for a role so both stay selectable even if the system font list
// omits them.
func builtinRoleChoices(role string) []string {
	if role == app.FontRoleUI {
		return []string{assets.BundledUIFontFamily, systemUIFallback}
	}
	return []string{assets.BundledMonoFontFamily, monospaceFamily}
}

// fontChoices are the selectable families one text role can be set in, for a
// search: bundled and system-default choices first when they match, then the
// families the system reports whose name holds the search, with monospaced
// ones first for the code and terminal roles.
func fontChoices(role, search string) []string {
	families := systemFontFamilies()
	needle := strings.ToLower(strings.TrimSpace(search))
	seen := make(map[string]bool, len(families)+2)
	pinned := make([]string, 0, 2)
	fixed := make([]string, 0, len(families))
	other := make([]string, 0, len(families))
	for _, name := range builtinRoleChoices(role) {
		key := strings.ToLower(name)
		if needle != "" && !strings.Contains(key, needle) {
			continue
		}
		seen[key] = true
		pinned = append(pinned, name)
	}
	for _, family := range families {
		name := strings.TrimSpace(family.Name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		if needle != "" && !strings.Contains(key, needle) {
			continue
		}
		seen[key] = true
		if family.Monospaced && role != app.FontRoleUI {
			fixed = append(fixed, name)
			continue
		}
		other = append(other, name)
	}
	out := make([]string, 0, len(pinned)+len(fixed)+len(other))
	out = append(out, pinned...)
	out = append(out, fixed...)
	out = append(out, other...)
	return out
}
