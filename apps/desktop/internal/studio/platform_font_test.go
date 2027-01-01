package studio

import (
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// TestBundledFontsRegisterAndStayWithinBudget confirms the embedded Latin TTFs
// register with MyGo and stay well under the 600 KB combined size ceiling.
func TestBundledFontsRegisterAndStayWithinBudget(t *testing.T) {
	if err := registerBundledFonts(); err != nil {
		t.Fatalf("registerBundledFonts: %v", err)
	}
	total := len(assets.InterFontTTF()) + len(assets.FiraCodeFontTTF())
	if total == 0 {
		t.Fatal("bundled font bytes are empty")
	}
	if total > 600*1024 {
		t.Fatalf("bundled fonts total %d bytes, want <= 614400 bytes", total)
	}
}

// TestNativeCJKAndEmojiFallbackOrdering checks that all four built-in locales
// and major operating systems keep native CJK scripts in locale order followed
// by the platform Emoji font.
func TestNativeCJKAndEmojiFallbackOrdering(t *testing.T) {
	cases := []struct {
		goos   string
		locale string
		first  string
		emoji  string
	}{
		{"darwin", "zh-TW", "PingFang TC", "Apple Color Emoji"},
		{"darwin", "zh-CN", "PingFang SC", "Apple Color Emoji"},
		{"darwin", "ja", "Hiragino Sans", "Apple Color Emoji"},
		{"darwin", "en", "PingFang TC", "Apple Color Emoji"},
		{"ios", "zh-TW", "PingFang TC", "Apple Color Emoji"},
		{"windows", "zh-TW", "Microsoft JhengHei UI", "Segoe UI Emoji"},
		{"windows", "zh-CN", "Microsoft YaHei UI", "Segoe UI Emoji"},
		{"windows", "ja", "Yu Gothic UI", "Segoe UI Emoji"},
		{"linux", "zh-TW", "Noto Sans CJK TC", "Noto Color Emoji"},
		{"linux", "zh-CN", "Noto Sans CJK SC", "Noto Color Emoji"},
		{"linux", "ja", "Noto Sans CJK JP", "Noto Color Emoji"},
	}
	for _, tc := range cases {
		got := nativeCJKAndEmojiFallback(tc.goos, tc.locale)
		if len(got) != 4 {
			t.Fatalf("nativeCJKAndEmojiFallback(%q, %q) returned %d entries, want 4: %v", tc.goos, tc.locale, len(got), got)
		}
		if got[0] != tc.first {
			t.Errorf("nativeCJKAndEmojiFallback(%q, %q)[0] = %q, want %q", tc.goos, tc.locale, got[0], tc.first)
		}
		if got[3] != tc.emoji {
			t.Errorf("nativeCJKAndEmojiFallback(%q, %q)[3] = %q, want %q", tc.goos, tc.locale, got[3], tc.emoji)
		}
		stack := bundledFontStack("Inter", systemUIFallback, tc.goos, tc.locale)
		if !strings.HasPrefix(stack, "Inter, ") || !strings.HasSuffix(stack, ", "+systemUIFallback) {
			t.Errorf("bundledFontStack(%q, %q) = %q", tc.goos, tc.locale, stack)
		}
	}
}

// TestBundledDefaultsSystemRevertAndLigatures checks the full wiring: fresh
// windows use Inter + Fira Code with locale-ordered CJK+Emoji fallback,
// system-ui / monospace revert cleanly, custom fonts still win, terminal
// disables ligatures, and code/diff respects the ligature toggle.
func TestBundledDefaultsSystemRevertAndLigatures(t *testing.T) {
	model, tt := newTestWindow(t)
	if _, err := model.Shell().SetLocale(string(i18n.LocaleZhCN)); err != nil {
		t.Fatalf("SetLocale: %v", err)
	}
	model.refresh()

	wantUI := bundledFontStack(assets.BundledUIFontFamily, systemUIFallback, runtime.GOOS, string(i18n.LocaleZhCN))
	if got := model.uiFontFamily(); got != wantUI {
		t.Errorf("default uiFontFamily = %q, want %q", got, wantUI)
	}
	wantMono := bundledFontStack(assets.BundledMonoFontFamily, monospaceFamily, runtime.GOOS, string(i18n.LocaleZhCN))
	if got := model.codeFontFamily(); got != wantMono {
		t.Errorf("default codeFontFamily = %q, want %q", got, wantMono)
	}
	if got := model.terminalFontFamily(); got != wantMono {
		t.Errorf("default terminalFontFamily = %q, want %q", got, wantMono)
	}
	if got := model.editorFont().Features; got != codeLigaturesOnFeatures {
		t.Errorf("default editorFont().Features = %q, want %q", got, codeLigaturesOnFeatures)
	}
	if terminalFontFeatures != "calt=0,liga=0" {
		t.Errorf("terminalFontFeatures = %q, want calt=0,liga=0", terminalFontFeatures)
	}

	if _, err := model.Shell().SetCodeLigatures(false); err != nil {
		t.Fatalf("SetCodeLigatures(false): %v", err)
	}
	model.refresh()
	if got := model.editorFont().Features; got != codeLigaturesOffFeatures {
		t.Errorf("editorFont().Features after disabling = %q, want %q", got, codeLigaturesOffFeatures)
	}

	// One-click revert to system defaults.
	sysFonts := app.FontSettings{
		UIFontFamily:       systemUIFallback,
		CodeFontFamily:     monospaceFamily,
		TerminalFontFamily: monospaceFamily,
		UIFontSize:         app.DefaultUIFontSize,
		CodeFontSize:       app.DefaultCodeFontSize,
		TerminalFontSize:   app.DefaultTerminalFontSize,
	}
	if _, err := model.Shell().SetFonts(sysFonts); err != nil {
		t.Fatalf("SetFonts system defaults: %v", err)
	}
	model.refresh()
	if got := model.uiFontFamily(); got != systemUIFallback {
		t.Errorf("system default uiFontFamily = %q, want %q", got, systemUIFallback)
	}
	if got := model.codeFontFamily(); got != monospaceFamily {
		t.Errorf("system default codeFontFamily = %q, want %q", got, monospaceFamily)
	}
	if got := model.terminalFontFamily(); got != monospaceFamily {
		t.Errorf("system default terminalFontFamily = %q, want %q", got, monospaceFamily)
	}

	// Explicit custom fonts still win.
	custom := app.FontSettings{
		UIFontFamily:       "Avenir Next",
		CodeFontFamily:     "JetBrains Mono",
		TerminalFontFamily: "Menlo",
		UIFontSize:         app.DefaultUIFontSize,
		CodeFontSize:       app.DefaultCodeFontSize,
		TerminalFontSize:   app.DefaultTerminalFontSize,
	}
	if _, err := model.Shell().SetFonts(custom); err != nil {
		t.Fatalf("SetFonts custom: %v", err)
	}
	model.refresh()
	if got := model.uiFontFamily(); got != custom.UIFontFamily {
		t.Errorf("custom uiFontFamily = %q, want %q", got, custom.UIFontFamily)
	}
	if got := model.codeFontFamily(); got != "JetBrains Mono, monospace" {
		t.Errorf("codeFontFamily = %q, want %q", got, "JetBrains Mono, monospace")
	}
	if got := model.terminalFontFamily(); got != "Menlo, monospace" {
		t.Errorf("terminalFontFamily = %q, want %q", got, "Menlo, monospace")
	}
	tt.Frame()
	if tt.Image().Bounds().Dx() == 0 {
		t.Error("demo window failed to render with bundled/custom fonts")
	}
}
