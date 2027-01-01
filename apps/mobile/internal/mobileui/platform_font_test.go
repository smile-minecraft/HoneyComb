package mobileui

import (
	"runtime"
	"strings"
	"testing"
)

// appleRoundedStack is the companion stack Apple platforms resolve: the system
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
		{"android", roundedFontFallback},
		{"windows", roundedFontFallback},
		{"linux", roundedFontFallback},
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
	for _, goos := range []string{"darwin", "ios", "android", "windows", "linux"} {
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
			if !strings.Contains(stack, "PingFang TC") {
				t.Errorf("roundedFontFamilies(%q) = %q, want the Traditional Chinese face named", goos, stack)
			}
		}
	}
}

// TestMobileRoundedFontFamilyFollowsHostPlatform keeps the companion default
// stack tied to the platform it runs on.
func TestMobileRoundedFontFamilyFollowsHostPlatform(t *testing.T) {
	if want := roundedFontFamilies(runtime.GOOS); mobileRoundedFontFamily != want {
		t.Errorf("mobileRoundedFontFamily = %q, want the %s stack %q", mobileRoundedFontFamily, runtime.GOOS, want)
	}
}
