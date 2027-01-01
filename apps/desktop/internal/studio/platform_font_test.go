package studio

import (
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// appleRoundedStack is the interface stack Apple platforms resolve: the system
// rounded face for Latin copy, then the Traditional Chinese face, then the
// generic system fallback.
const appleRoundedStack = "SF Pro Rounded, PingFang TC, system-ui"

// TestRoundedFontFamiliesPickPlatformBuiltIns pins the stack each platform
// resolves: Apple hosts use their built-in rounded face, every other host ships
// no reliable rounded family by name and falls back to the system UI font.
func TestRoundedFontFamiliesPickPlatformBuiltIns(t *testing.T) {
	cases := []struct{ goos, want string }{
		{"darwin", appleRoundedStack},
		{"ios", appleRoundedStack},
		{"windows", roundedFontFallback},
		{"linux", roundedFontFallback},
		{"android", roundedFontFallback},
		{"freebsd", roundedFontFallback},
		{"", roundedFontFallback},
	}
	for _, c := range cases {
		if got := roundedFontFamilies(c.goos); got != c.want {
			t.Errorf("roundedFontFamilies(%q) = %q, want %q", c.goos, got, c.want)
		}
	}
}

// TestRoundedFontFamiliesNeedNoFontInstall checks that no platform names a
// family the user would have to install, that every stack ends in the generic
// system fallback, and that no Apple stack lets a Japanese face draw 繁中 text.
func TestRoundedFontFamiliesNeedNoFontInstall(t *testing.T) {
	thirdParty := []string{"jf open", "粉圓", "huninn", "nunito", "quicksand", "plus jakarta", "m plus"}
	japanese := []string{"hiragino", "maru gothic", "yu gothic", "meiryo", "noto sans jp"}
	for _, goos := range []string{"darwin", "ios", "windows", "linux", "android"} {
		stack := roundedFontFamilies(goos)
		families := strings.Split(stack, ", ")
		if got := families[len(families)-1]; got != roundedFontFallback {
			t.Errorf("roundedFontFamilies(%q) ends in %q, want the generic fallback %q", goos, got, roundedFontFallback)
		}
		lowered := strings.ToLower(stack)
		for _, banned := range append(thirdParty, japanese...) {
			if strings.Contains(lowered, banned) {
				t.Errorf("roundedFontFamilies(%q) = %q, want no %q", goos, stack, banned)
			}
		}
		if goos == "darwin" || goos == "ios" {
			if families[0] != "SF Pro Rounded" {
				t.Errorf("roundedFontFamilies(%q) starts with %q, want the built-in rounded face", goos, families[0])
			}
			chinese := strings.Index(stack, "PingFang TC")
			if chinese < 0 {
				t.Errorf("roundedFontFamilies(%q) = %q, want the Traditional Chinese face named", goos, stack)
			}
		}
	}
}

// TestJellyRoundedFontFamilyFollowsHostPlatform keeps the Studio default stack
// tied to the host the window is running on.
func TestJellyRoundedFontFamilyFollowsHostPlatform(t *testing.T) {
	if want := roundedFontFamilies(runtime.GOOS); jellyRoundedFontFamily != want {
		t.Errorf("jellyRoundedFontFamily = %q, want the %s stack %q", jellyRoundedFontFamily, runtime.GOOS, want)
	}
	if jellyRoundedFontFamily != roundedFontFamilies(runtime.GOOS) {
		t.Errorf("jellyRoundedFontFamily = %q is not resolved from the host platform", jellyRoundedFontFamily)
	}
}

// TestDefaultInterfaceFontIsPlatformRoundedAndCustomStillWins checks the wiring
// of the default: a fresh window draws interface copy with the platform rounded
// stack, while an explicit custom family, code font and terminal font keep
// their own settings.
func TestDefaultInterfaceFontIsPlatformRoundedAndCustomStillWins(t *testing.T) {
	model, _ := newTestWindow(t)
	if got := model.uiFontFamily(); got != jellyRoundedFontFamily {
		t.Errorf("default uiFontFamily = %q, want the platform stack %q", got, jellyRoundedFontFamily)
	}
	fonts := app.FontSettings{
		UIFontFamily:       "Avenir Next",
		CodeFontFamily:     "JetBrains Mono",
		TerminalFontFamily: "Menlo",
		UIFontSize:         app.DefaultUIFontSize,
		CodeFontSize:       app.DefaultCodeFontSize,
		TerminalFontSize:   app.DefaultTerminalFontSize,
	}
	if _, err := model.Shell().SetFonts(fonts); err != nil {
		t.Fatalf("SetFonts: %v", err)
	}
	model.refresh()
	if got := model.uiFontFamily(); got != fonts.UIFontFamily {
		t.Errorf("custom uiFontFamily = %q, want %q", got, fonts.UIFontFamily)
	}
	if got := model.codeFontFamily(); got != "JetBrains Mono, monospace" {
		t.Errorf("codeFontFamily = %q, want the configured code family before the system's", got)
	}
	if got := model.terminalFontFamily(); got != "Menlo, monospace" {
		t.Errorf("terminalFontFamily = %q, want the configured terminal family before the system's", got)
	}
}
