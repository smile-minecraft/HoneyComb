package spike

// PresetDarkThemeJSONC is the baseline dark theme of the desktop shell. It is
// written in VS Code theme JSONC on purpose: the probe parser must accept the
// comments and the trailing comma the real theme files carry. Every base colour
// value of the shell lives in this file or in a user theme file, never in a
// component.
const PresetDarkThemeJSONC = `{
  // Baseline dark palette mapped onto the semantic token set.
  "name": "HoneyComb Dark",
  "type": "dark",
  "colors": {
    "editor.background": "#1e1e1e",
    "editor.foreground": "#d4d4d4",
    "sideBar.background": "#20232a",
    "sideBar.border": "#2b2f38",
    "panel.background": "#181a1f",
    "panel.border": "#2b2f38",
    "activityBar.background": "#16181d",
    "activityBar.foreground": "#d4d4d4",
    "activityBarBadge.background": "#e5484d",
    "activityBarBadge.foreground": "#ffffff",
    "editorGroup.border": "#2b2f38",
    "editorWidget.background": "#22252c",
    "editorWidget.border": "#343a44",
    "editorLineNumber.foreground": "#7c8493",
    "descriptionForeground": "#9aa2b1",
    "button.background": "#4c8dff",
    "button.foreground": "#0b1220",
    "button.hoverBackground": "#6aa1ff",
    "focusBorder": "#4c8dff",
    "list.activeSelectionBackground": "#2f3a4d",
    "editor.selectionBackground": "#3a4a63",
    "editorGutter.addedBackground": "#3fb950",
    "editorGutter.deletedBackground": "#f85149",
    "diffEditor.insertedTextBackground": "#1f3d2b",
    "diffEditor.removedTextBackground": "#43222a",
    "menu.background": "#22252c",
  },
  /* Syntax highlighting rules resolved by longest scope prefix. */
  "tokenColors": [
    { "name": "Comment", "scope": ["comment", "punctuation.definition.comment"], "settings": { "foreground": "#6a9955", "fontStyle": "italic" } },
    { "name": "String", "scope": ["string", "string.quoted"], "settings": { "foreground": "#ce9178" } },
    { "name": "Number", "scope": "constant.numeric", "settings": { "foreground": "#b5cea8" } },
    { "name": "Keyword", "scope": ["keyword", "keyword.control"], "settings": { "foreground": "#c586c0" } },
    { "name": "Function", "scope": ["entity.name.function", "support.function"], "settings": { "foreground": "#dcdcaa" } },
    { "name": "Type", "scope": ["entity.name.type", "storage.type"], "settings": { "foreground": "#4ec9b0" } },
    { "name": "Variable", "scope": ["variable", "variable.other"], "settings": { "foreground": "#9cdcfe" } },
  ],
}
`

// PresetLightThemeJSONC is the baseline light theme of the desktop shell.
const PresetLightThemeJSONC = `{
  // Baseline light palette mapped onto the semantic token set.
  "name": "HoneyComb Light",
  "type": "light",
  "colors": {
    "editor.background": "#ffffff",
    "editor.foreground": "#1f2328",
    "sideBar.background": "#f6f7f9",
    "sideBar.border": "#dfe3e8",
    "panel.background": "#fbfbfc",
    "panel.border": "#dfe3e8",
    "activityBar.background": "#eef0f3",
    "activityBar.foreground": "#1f2328",
    "activityBarBadge.background": "#d13438",
    "activityBarBadge.foreground": "#ffffff",
    "editorGroup.border": "#dfe3e8",
    "editorWidget.background": "#f2f4f7",
    "editorWidget.border": "#c9d0d8",
    "editorLineNumber.foreground": "#6b7480",
    "descriptionForeground": "#5c6672",
    "button.background": "#2563eb",
    "button.foreground": "#ffffff",
    "button.hoverBackground": "#3b82f6",
    "focusBorder": "#2563eb",
    "list.activeSelectionBackground": "#dbe6f7",
    "editor.selectionBackground": "#cfe0f7",
    "editorGutter.addedBackground": "#1a7f37",
    "editorGutter.deletedBackground": "#cf222e",
    "diffEditor.insertedTextBackground": "#d7f0dd",
    "diffEditor.removedTextBackground": "#fbdcde",
    "menu.background": "#f2f4f7",
  },
  "tokenColors": [
    { "name": "Comment", "scope": ["comment", "punctuation.definition.comment"], "settings": { "foreground": "#6a737d", "fontStyle": "italic" } },
    { "name": "String", "scope": ["string", "string.quoted"], "settings": { "foreground": "#0a3069" } },
    { "name": "Number", "scope": "constant.numeric", "settings": { "foreground": "#0550ae" } },
    { "name": "Keyword", "scope": ["keyword", "keyword.control"], "settings": { "foreground": "#cf222e" } },
    { "name": "Function", "scope": ["entity.name.function", "support.function"], "settings": { "foreground": "#8250df" } },
    { "name": "Type", "scope": ["entity.name.type", "storage.type"], "settings": { "foreground": "#116329" } },
    { "name": "Variable", "scope": ["variable", "variable.other"], "settings": { "foreground": "#953800" } },
  ],
}
`

// PresetThemeNames lists the built-in theme names in registry order.
func PresetThemeNames() []string {
	return []string{"dark", "light"}
}

// NewRegistryWithPresets loads the two built-in themes into a fresh registry.
func NewRegistryWithPresets() (*Registry, error) {
	registry := NewRegistry()
	if err := registry.Load("dark", []byte(PresetDarkThemeJSONC)); err != nil {
		return nil, err
	}
	if err := registry.Load("light", []byte(PresetLightThemeJSONC)); err != nil {
		return nil, err
	}
	return registry, nil
}
