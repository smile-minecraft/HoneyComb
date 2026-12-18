package theme

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Limits and readability floors applied while parsing a theme.
const (
	// defaultMaxIncludeDepth caps how deep an include chain may nest.
	defaultMaxIncludeDepth = 16
	// contrastPrimaryMin is the WCAG AA floor for primary text.
	contrastPrimaryMin = 4.5
	// contrastSecondaryMin is the WCAG AA floor for secondary text.
	contrastSecondaryMin = 4.5
	// contrastMutedMin is the large-text AA floor for muted metadata.
	contrastMutedMin = 3.0
)

// ParseOptions configures theme parsing.
type ParseOptions struct {
	// Root bounds where include chains may resolve. An empty value means the
	// directory that holds the parsed theme file.
	Root string
	// PreserveHoneyAccent pins AccentHoney to the baseline amber regardless of
	// what the theme declares.
	PreserveHoneyAccent bool
	// MaxIncludeDepth caps the include chain length; zero selects the default.
	MaxIncludeDepth int
}

// ParseResult is the outcome of parsing one VS Code colour theme file.
type ParseResult struct {
	Name                string
	Kind                Kind
	Path                string
	IncludeChain        []string
	SemanticTokenColors map[string]TokenStyleSettings
	Palette             *Palette
}

// rawTheme mirrors the on-disk VS Code colour theme schema. Colour dictionaries
// and token rules stay raw so that a single malformed value cannot sink the
// whole theme.
type rawTheme struct {
	Name                string                     `json:"name"`
	Type                string                     `json:"type"`
	Include             string                     `json:"include"`
	Colors              map[string]json.RawMessage `json:"colors"`
	TokenColors         json.RawMessage            `json:"tokenColors"`
	SemanticTokenColors map[string]json.RawMessage `json:"semanticTokenColors"`
}

// rawTokenColor is one entry of the tokenColors array.
type rawTokenColor struct {
	Name     string           `json:"name"`
	Scope    json.RawMessage  `json:"scope"`
	Settings rawTokenSettings `json:"settings"`
}

// rawTokenSettings is the settings block of a token rule.
type rawTokenSettings struct {
	Foreground string `json:"foreground"`
	Background string `json:"background"`
	FontStyle  string `json:"fontStyle"`
}

// themeDocument is a fully merged theme after its include chain is resolved.
type themeDocument struct {
	Name        string
	Type        string
	Colors      map[string]string
	TokenColors []TokenColorRule
	Semantic    map[string]TokenStyleSettings
}

// ParseFile reads a VS Code colour theme, resolves its include chain and maps
// it onto a HoneyComb Palette.
func ParseFile(path string, opts ParseOptions) (*ParseResult, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("theme: empty theme path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("theme: resolve %q: %w", path, err)
	}
	root := opts.Root
	if strings.TrimSpace(root) == "" {
		root = filepath.Dir(abs)
	} else {
		root, err = filepath.Abs(root)
		if err != nil {
			return nil, fmt.Errorf("theme: resolve root %q: %w", opts.Root, err)
		}
	}
	maxDepth := opts.MaxIncludeDepth
	if maxDepth <= 0 {
		maxDepth = defaultMaxIncludeDepth
	}

	var chain []string
	doc, err := loadThemeFile(abs, root, map[string]bool{}, maxDepth, 0, &chain)
	if err != nil {
		return nil, err
	}
	kind := doc.kind()
	return &ParseResult{
		Name:                doc.Name,
		Kind:                kind,
		Path:                abs,
		IncludeChain:        chain,
		SemanticTokenColors: copySemantic(doc.Semantic),
		Palette:             doc.buildPalette(kind, opts.PreserveHoneyAccent),
	}, nil
}

// ParseBytes parses theme source held in memory. baseDir anchors include
// resolution; an empty baseDir means includes cannot be resolved and are
// rejected.
func ParseBytes(src []byte, baseDir string, opts ParseOptions) (*ParseResult, error) {
	var raw rawTheme
	if err := ParseJSONC(src, &raw); err != nil {
		return nil, fmt.Errorf("theme: parse inline theme: %w", err)
	}
	doc := newThemeDocument()
	if strings.TrimSpace(raw.Include) != "" {
		if strings.TrimSpace(baseDir) == "" {
			return nil, errors.New("theme: include requires a base directory")
		}
		root := opts.Root
		if strings.TrimSpace(root) == "" {
			root = baseDir
		}
		maxDepth := opts.MaxIncludeDepth
		if maxDepth <= 0 {
			maxDepth = defaultMaxIncludeDepth
		}
		var chain []string
		basePath := filepath.Join(baseDir, raw.Include)
		if !filepath.IsAbs(raw.Include) && withinRoot(root, filepath.Clean(basePath)) {
			baseDoc, err := loadThemeFile(filepath.Clean(basePath), root, map[string]bool{}, maxDepth, 1, &chain)
			if err != nil {
				return nil, err
			}
			doc.absorb(baseDoc)
		} else {
			return nil, fmt.Errorf("theme: include %q escapes the theme root", raw.Include)
		}
	}
	doc.applyOverlay(raw)
	kind := doc.kind()
	return &ParseResult{
		Name:                doc.Name,
		Kind:                kind,
		Path:                "",
		IncludeChain:        nil,
		SemanticTokenColors: copySemantic(doc.Semantic),
		Palette:             doc.buildPalette(kind, opts.PreserveHoneyAccent),
	}, nil
}

func newThemeDocument() *themeDocument {
	return &themeDocument{
		Colors:   map[string]string{},
		Semantic: map[string]TokenStyleSettings{},
	}
}

// loadThemeFile parses path and, when it declares an include, merges the base
// theme underneath the local definitions.
func loadThemeFile(path, root string, stack map[string]bool, maxDepth, depth int, chain *[]string) (*themeDocument, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("theme: include chain deeper than %d at %s", maxDepth, path)
	}
	if stack[path] {
		return nil, fmt.Errorf("theme: include cycle detected at %s", path)
	}
	stack[path] = true
	defer delete(stack, path)

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("theme: read %s: %w", path, err)
	}
	var raw rawTheme
	if err := ParseJSONC(data, &raw); err != nil {
		return nil, fmt.Errorf("theme: parse %s: %w", path, err)
	}

	doc := newThemeDocument()
	if include := strings.TrimSpace(raw.Include); include != "" {
		includePath, err := resolveInclude(path, root, include)
		if err != nil {
			return nil, err
		}
		baseDoc, err := loadThemeFile(includePath, root, stack, maxDepth, depth+1, chain)
		if err != nil {
			return nil, err
		}
		doc.absorb(baseDoc)
	}
	doc.applyOverlay(raw)
	if chain != nil {
		*chain = append(*chain, path)
	}
	return doc, nil
}

// absorb merges a base document underneath the receiver.
func (d *themeDocument) absorb(base *themeDocument) {
	if base == nil {
		return
	}
	if base.Name != "" {
		d.Name = base.Name
	}
	if base.Type != "" {
		d.Type = base.Type
	}
	for key, value := range base.Colors {
		d.Colors[key] = value
	}
	d.TokenColors = mergeTokenRules(base.TokenColors, nil)
	for key, value := range base.Semantic {
		d.Semantic[key] = value
	}
}

// applyOverlay layers one raw theme file on top of the accumulated document.
func (d *themeDocument) applyOverlay(raw rawTheme) {
	if name := strings.TrimSpace(raw.Name); name != "" {
		d.Name = name
	}
	if kind := strings.TrimSpace(raw.Type); kind != "" {
		d.Type = kind
	}
	for key, value := range raw.colorMap() {
		d.Colors[key] = value
	}
	d.TokenColors = mergeTokenRules(d.TokenColors, raw.tokenRules())
	for key, value := range raw.semanticMap() {
		d.Semantic[key] = value
	}
}

// colorMap decodes the Workbench colour dictionary, skipping non-string values.
func (r rawTheme) colorMap() map[string]string {
	out := make(map[string]string, len(r.Colors))
	for key, value := range r.Colors {
		decoded, ok := decodeJSONString(value)
		if !ok {
			continue
		}
		if _, ok := normalizeColor(decoded); !ok {
			continue
		}
		out[key] = decoded
	}
	return out
}

// tokenRules decodes the tokenColors array. VS Code allows either an inline
// array or a path to a tmTheme file; only the inline array form is mapped.
func (r rawTheme) tokenRules() []TokenColorRule {
	trimmed := strings.TrimSpace(string(r.TokenColors))
	if trimmed == "" || !strings.HasPrefix(trimmed, "[") {
		return nil
	}
	var raws []rawTokenColor
	if err := json.Unmarshal(r.TokenColors, &raws); err != nil {
		return nil
	}
	rules := make([]TokenColorRule, 0, len(raws))
	for _, item := range raws {
		rule := item.toRule()
		if rule.Settings.Foreground == "" && rule.Settings.Background == "" && rule.Settings.FontStyle == "" {
			continue
		}
		rules = append(rules, rule)
	}
	return rules
}

func (r rawTokenColor) toRule() TokenColorRule {
	return TokenColorRule{
		Name:  strings.TrimSpace(r.Name),
		Scope: decodeScope(r.Scope),
		Settings: TokenStyleSettings{
			Foreground: r.Settings.Foreground,
			Background: r.Settings.Background,
			FontStyle:  strings.TrimSpace(r.Settings.FontStyle),
		},
	}
}

// decodeScope normalises the scope field, which VS Code writes either as a
// single string (comma separated) or as an array of strings.
func decodeScope(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil
		}
		return cleanScopes(list)
	}
	single, ok := decodeJSONString(raw)
	if !ok {
		return nil
	}
	return cleanScopes(strings.Split(single, ","))
}

func cleanScopes(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// semanticMap decodes semanticTokenColors, whose values are either a bare
// colour string or a style object.
func (r rawTheme) semanticMap() map[string]TokenStyleSettings {
	out := make(map[string]TokenStyleSettings, len(r.SemanticTokenColors))
	for key, value := range r.SemanticTokenColors {
		selector := strings.TrimSpace(key)
		if selector == "" {
			continue
		}
		style, ok := decodeSemanticStyle(value)
		if !ok {
			continue
		}
		out[selector] = style
	}
	return out
}

func decodeSemanticStyle(raw json.RawMessage) (TokenStyleSettings, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return TokenStyleSettings{}, false
	}
	if strings.HasPrefix(trimmed, "{") {
		var block struct {
			Foreground string `json:"foreground"`
			Background string `json:"background"`
			Bold       bool   `json:"bold"`
			Italic     bool   `json:"italic"`
			Underline  bool   `json:"underline"`
		}
		if err := json.Unmarshal(raw, &block); err != nil {
			return TokenStyleSettings{}, false
		}
		styles := make([]string, 0, 3)
		if block.Bold {
			styles = append(styles, "bold")
		}
		if block.Italic {
			styles = append(styles, "italic")
		}
		if block.Underline {
			styles = append(styles, "underline")
		}
		return TokenStyleSettings{
			Foreground: block.Foreground,
			Background: block.Background,
			FontStyle:  strings.Join(styles, " "),
		}, true
	}
	color, ok := decodeJSONString(raw)
	if !ok {
		return TokenStyleSettings{}, false
	}
	return TokenStyleSettings{Foreground: color}, true
}

func decodeJSONString(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || !strings.HasPrefix(trimmed, "\"") {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func copySemantic(src map[string]TokenStyleSettings) map[string]TokenStyleSettings {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]TokenStyleSettings, len(src))
	for key, value := range src {
		out[key] = value
	}
	return out
}

// mergeTokenRules layers child rules over base rules. A child rule replaces the
// base rule with the same scope set in place; unseen scopes are appended.
func mergeTokenRules(base, child []TokenColorRule) []TokenColorRule {
	out := make([]TokenColorRule, 0, len(base)+len(child))
	position := make(map[string]int, len(base)+len(child))
	for _, rule := range base {
		key := rule.scopeKey()
		if existing, ok := position[key]; ok {
			out[existing] = rule.Clone()
			continue
		}
		position[key] = len(out)
		out = append(out, rule.Clone())
	}
	for _, rule := range child {
		key := rule.scopeKey()
		if existing, ok := position[key]; ok {
			out[existing] = rule.Clone()
			continue
		}
		position[key] = len(out)
		out = append(out, rule.Clone())
	}
	return out
}

// resolveInclude turns a relative include reference into a contained path.
func resolveInclude(fromPath, root, include string) (string, error) {
	reference := strings.TrimSpace(include)
	if reference == "" {
		return "", errors.New("theme: empty include reference")
	}
	if filepath.IsAbs(reference) || strings.HasPrefix(reference, "/") || strings.HasPrefix(reference, "\\") {
		return "", fmt.Errorf("theme: include %q must be a relative path", include)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(fromPath), filepath.FromSlash(reference)))
	if !withinRoot(root, resolved) {
		return "", fmt.Errorf("theme: include %q escapes the theme root", include)
	}
	return resolved, nil
}

// withinRoot reports whether candidate stays inside root.
func withinRoot(root, candidate string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// kind classifies the document, preferring the declared type and falling back
// to the canvas luminance.
func (d *themeDocument) kind() Kind {
	if kind, ok := kindFromType(d.Type); ok {
		return kind
	}
	if kind, ok := kindFromCanvas(d.Colors["editor.background"]); ok {
		return kind
	}
	return KindDark
}

// kindFromType maps a VS Code theme type string onto a Kind.
func kindFromType(typeName string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(typeName)) {
	case "dark", "vs-dark":
		return KindDark, true
	case "light", "vs":
		return KindLight, true
	case "hc", "hc-black", "hcblack", "high contrast", "high-contrast":
		return KindHCDark, true
	case "hc-light", "hclight", "high-contrast-light":
		return KindHCLight, true
	default:
		return "", false
	}
}

// kindFromCanvas infers a Kind from a canvas colour's luminance.
func kindFromCanvas(canvas string) (Kind, bool) {
	parsed, ok := parseColor(canvas)
	if !ok {
		return "", false
	}
	if relativeLuminance(parsed) < 0.5 {
		return KindDark, true
	}
	return KindLight, true
}

// picked returns the first resolvable colour among the given Workbench keys.
func picked(colors map[string]string, keys ...string) string {
	for _, key := range keys {
		value, ok := colors[key]
		if !ok {
			continue
		}
		if normalized, ok := normalizeColor(value); ok {
			return normalized
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// buildPalette maps the merged Workbench colours onto the twenty HoneyComb
// design tokens, filling gaps with an HSL lightness ladder and correcting text
// contrast to the WCAG AA floors.
func (d *themeDocument) buildPalette(kind Kind, preserveHoney bool) *Palette {
	base := paletteForKind(kind)
	colors := d.Colors

	canvasText := firstNonEmpty(picked(colors, "editor.background"), base.BgCanvas)
	canvas, _ := parseColor(canvasText)
	direction := 1.0
	if !kind.IsDark() {
		direction = -1
	}

	palette := &Palette{BgCanvas: formatColor(canvas)}

	sidebarText := firstNonEmpty(picked(colors, "sideBar.background"), formatColor(shiftLightness(canvas, direction*0.02)))
	sidebar, _ := parseColor(sidebarText)
	palette.BgSidebar = sidebarText

	palette.BgRail = firstNonEmpty(picked(colors, "activityBar.background"), formatColor(shiftLightness(sidebar, -0.03)))
	palette.BgDeck = firstNonEmpty(picked(colors, "panel.background"), palette.BgSidebar)
	palette.BgSurface = firstNonEmpty(
		picked(colors, "editorWidget.background", "sideBarSectionHeader.background"),
		formatColor(shiftLightness(canvas, direction*0.05)),
	)
	palette.BgElevated = firstNonEmpty(
		picked(colors, "menu.background", "quickInput.background", "editorWidget.background"),
		formatColor(shiftLightness(canvas, direction*0.09)),
	)

	ink := pickInk(canvas)
	primary := firstNonEmpty(
		picked(colors, "editor.foreground", "foreground"),
		formatColor(mixColors(canvas, ink, 0.92)),
	)
	secondary := firstNonEmpty(
		picked(colors, "sideBar.foreground", "descriptionForeground"),
		formatColor(mixColors(canvas, ink, 0.70)),
	)
	muted := firstNonEmpty(
		picked(colors, "editorLineNumber.foreground", "disabledForeground"),
		formatColor(mixColors(canvas, ink, 0.48)),
	)

	surfaces := make([]rgba, 0, 4)
	for _, surface := range []string{palette.BgCanvas, palette.BgSidebar, palette.BgSurface, palette.BgElevated} {
		if parsed, ok := parseColor(surface); ok {
			surfaces = append(surfaces, parsed)
		}
	}
	palette.TextPrimary = enforceContrastLadder(primary, contrastPrimaryMin, surfaces)
	palette.TextSecondary = enforceContrastLadder(secondary, contrastSecondaryMin, surfaces)
	palette.TextMuted = enforceContrastLadder(muted, contrastMutedMin, surfaces)

	palette.BgHover = firstNonEmpty(picked(colors, "list.hoverBackground"), alphaString(palette.TextSecondary, 0.06))
	palette.BgActive = firstNonEmpty(picked(colors, "list.activeSelectionBackground"), alphaString(palette.TextSecondary, 0.11))
	palette.BorderHairline = firstNonEmpty(
		picked(colors, "sideBar.border", "panel.border", "contrastBorder"),
		alphaString(palette.TextSecondary, 0.07),
	)
	palette.BorderDefault = firstNonEmpty(
		picked(colors, "widget.border", "input.border"),
		alphaString(palette.TextSecondary, 0.14),
	)

	if preserveHoney {
		palette.AccentHoney = baselineHoney
	} else {
		palette.AccentHoney = firstNonEmpty(picked(colors, "honeycomb.amber"), picked(colors, "focusBorder"), baselineHoney)
	}
	palette.AccentBot = firstNonEmpty(picked(colors, "button.background"), picked(colors, "focusBorder"), base.AccentBot)
	palette.SignalRed = firstNonEmpty(picked(colors, "errorForeground", "editorError.foreground"), base.SignalRed)
	palette.StatusSuccess = firstNonEmpty(
		picked(colors, "gitDecoration.addedResourceForeground", "terminal.ansiGreen"),
		base.StatusSuccess,
	)
	palette.StatusReview = firstNonEmpty(picked(colors, "editorInfo.foreground"), base.StatusReview)
	palette.TrackBg = firstNonEmpty(picked(colors, "scrollbarSlider.background"), alphaString(palette.TextSecondary, 0.18))
	palette.TrackFill = firstNonEmpty(picked(colors, "progressBar.background"), palette.TextSecondary)

	palette.ANSI = buildANSI(colors, base.ANSI)
	palette.TokenColors = mergeTokenRules(d.TokenColors, nil)
	palette.PreserveHoneyAccent = preserveHoney
	return palette
}

// buildANSI maps the terminal.ansi* colours, falling back to the baseline.
func buildANSI(colors map[string]string, base ANSIPalette) ANSIPalette {
	pick := func(key, fallback string) string {
		return firstNonEmpty(picked(colors, key), fallback)
	}
	return ANSIPalette{
		Black:         pick("terminal.ansiBlack", base.Black),
		Red:           pick("terminal.ansiRed", base.Red),
		Green:         pick("terminal.ansiGreen", base.Green),
		Yellow:        pick("terminal.ansiYellow", base.Yellow),
		Blue:          pick("terminal.ansiBlue", base.Blue),
		Magenta:       pick("terminal.ansiMagenta", base.Magenta),
		Cyan:          pick("terminal.ansiCyan", base.Cyan),
		White:         pick("terminal.ansiWhite", base.White),
		BrightBlack:   pick("terminal.ansiBrightBlack", base.BrightBlack),
		BrightRed:     pick("terminal.ansiBrightRed", base.BrightRed),
		BrightGreen:   pick("terminal.ansiBrightGreen", base.BrightGreen),
		BrightYellow:  pick("terminal.ansiBrightYellow", base.BrightYellow),
		BrightBlue:    pick("terminal.ansiBrightBlue", base.BrightBlue),
		BrightMagenta: pick("terminal.ansiBrightMagenta", base.BrightMagenta),
		BrightCyan:    pick("terminal.ansiBrightCyan", base.BrightCyan),
		BrightWhite:   pick("terminal.ansiBrightWhite", base.BrightWhite),
	}
}
