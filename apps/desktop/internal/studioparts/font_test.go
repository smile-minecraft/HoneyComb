package studioparts

import (
	"runtime"
	"strings"
	"testing"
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
		{"windows", RoundedFontFallback},
		{"linux", RoundedFontFallback},
		{"android", RoundedFontFallback},
		{"freebsd", RoundedFontFallback},
		{"", RoundedFontFallback},
	}
	for _, c := range cases {
		if got := RoundedFontFamilies(c.goos); got != c.want {
			t.Errorf("RoundedFontFamilies(%q) = %q, want %q", c.goos, got, c.want)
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
		stack := RoundedFontFamilies(goos)
		families := strings.Split(stack, ", ")
		if got := families[len(families)-1]; got != RoundedFontFallback {
			t.Errorf("RoundedFontFamilies(%q) ends in %q, want the generic fallback %q", goos, got, RoundedFontFallback)
		}
		lowered := strings.ToLower(stack)
		for _, banned := range append(thirdParty, japanese...) {
			if strings.Contains(lowered, banned) {
				t.Errorf("RoundedFontFamilies(%q) = %q, want no %q", goos, stack, banned)
			}
		}
		if goos == "darwin" || goos == "ios" {
			if families[0] != "SF Pro Rounded" {
				t.Errorf("RoundedFontFamilies(%q) starts with %q, want the built-in rounded face", goos, families[0])
			}
			if chinese := strings.Index(stack, "PingFang TC"); chinese < 0 {
				t.Errorf("RoundedFontFamilies(%q) = %q, want the Traditional Chinese face named", goos, stack)
			}
		}
	}
}

// TestJellyRoundedFontFamilyFollowsHostPlatform keeps the default stack tied to
// the host the window is running on.
func TestJellyRoundedFontFamilyFollowsHostPlatform(t *testing.T) {
	if want := RoundedFontFamilies(runtime.GOOS); JellyRoundedFontFamily != want {
		t.Errorf("JellyRoundedFontFamily = %q, want the %s stack %q", JellyRoundedFontFamily, runtime.GOOS, want)
	}
	if JellyRoundedFontFamily != RoundedFontFamilies(runtime.GOOS) {
		t.Errorf("JellyRoundedFontFamily = %q is not resolved from the host platform", JellyRoundedFontFamily)
	}
}
