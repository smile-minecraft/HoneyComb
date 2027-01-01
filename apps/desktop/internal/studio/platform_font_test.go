package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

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
