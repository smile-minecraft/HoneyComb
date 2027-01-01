package app

// The emergency recovery shortcut of the appearance settings.
//
// The appearance settings an agent may change through the L1 rail take effect at
// once, so a value that scaled the interface to the edge or shrank the text to
// nothing could leave the person in front of the window unable to reach the
// control that undoes it. One chord restores the defaults of every appearance
// setting that can do that, and it works while a text input owns the keyboard,
// so the recovery never depends on the interface it recovers.

// EmergencyAppearanceReset restores the interface scale, typography and
// interface font family to the defaults of a fresh install. It leaves the theme,
// the accent and the window geometry alone: those cannot scale a control out of
// reach, and the person keeps the look they chose.
func (s *SettingsController) EmergencyAppearanceReset() (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.uiScale = DefaultUIScale
		state.uiFontFamily = DefaultUIFontFamily
		state.codeFontFamily = DefaultCodeFontFamily
		state.terminalFontFamily = DefaultTerminalFontFamily
		state.uiFontSize = DefaultUIFontSize
		state.codeFontSize = DefaultCodeFontSize
		state.terminalFontSize = DefaultTerminalFontSize
		state.codeLigatures = DefaultCodeLigatures
	}), nil
}

// EmergencyAppearanceReset is the emergency recovery shortcut of the shell: it
// restores the appearance defaults, re-lays the panes out at the resting zoom
// factor and persists the result, so the recovery survives a restart.
func (s *Shell) EmergencyAppearanceReset() (AppearanceUpdate, error) {
	return s.applyAppearance(s.settings.EmergencyAppearanceReset)
}
