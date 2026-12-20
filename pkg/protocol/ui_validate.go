package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// forbiddenUIPropKeys are prop names that would smuggle markup, scripts or
// inline styles past the declarative renderer. Matching is case-insensitive.
var forbiddenUIPropKeys = map[string]string{
	"html":                    "raw markup is not part of the declarative schema",
	"innerhtml":               "raw markup is not part of the declarative schema",
	"outerhtml":               "raw markup is not part of the declarative schema",
	"dangerouslysetinnerhtml": "raw markup is not part of the declarative schema",
	"script":                  "scripts are not part of the declarative schema",
	"scripts":                 "scripts are not part of the declarative schema",
	"javascript":              "scripts are not part of the declarative schema",
	"js":                      "scripts are not part of the declarative schema",
	"jsx":                     "scripts are not part of the declarative schema",
	"eval":                    "scripts are not part of the declarative schema",
	"iframe":                  "embedded frames are not part of the declarative schema",
	"style":                   "inline styles are not part of the declarative schema",
	"css":                     "inline styles are not part of the declarative schema",
	"template":                "raw templates are not part of the declarative schema",
}

// forbiddenUIMarkupMarkers are substrings that would turn ordinary text into
// markup or a script URL.
var forbiddenUIMarkupMarkers = []string{
	"<script", "</script", "<iframe", "<object", "<embed", "<style", "<link",
	"javascript:", "data:text/html", "vbscript:",
}

// uiInlineEventHandlerPattern matches an inline event handler such as onclick=.
// The handler name must start a word: a word such as condition= carries the
// letters "on" inside it and is ordinary text, not a handler.
var uiInlineEventHandlerPattern = regexp.MustCompile("(?i)(?:^|[^a-z])on[a-z]+[[:space:]]*=")

// uiAssetPropKeys are the prop names that carry a plugin-relative asset path.
var uiAssetPropKeys = map[string]struct{}{
	"assetpath": {},
	"iconpath":  {},
	"icon":      {},
}

// uiLeafNodeTypes are the primitives that carry their content in props and must
// not own children.
var uiLeafNodeTypes = map[UINodeType]struct{}{
	UINodeMarkdown: {},
	UINodeMetric:   {},
	UINodeProgress: {},
	UINodeDiffView: {},
	UINodeApproval: {},
}

// forbiddenEmojiRanges lists the code point ranges of system emoji the contract
// refuses in declarative UI text. It matches the repository-wide zero-emoji
// guard so a producer can never ship UI that the clients would reject.
var forbiddenEmojiRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// forbiddenEmojiCodePoints lists the isolated emoji code points outside those
// ranges.
var forbiddenEmojiCodePoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {},
	0xFE0F: {},
}

// ContainsSystemEmoji reports whether value carries any code point the
// repository zero-emoji rule forbids. Hosts use it to screen user-supplied text
// that never passes through a declarative tree, such as action values.
func ContainsSystemEmoji(value string) bool {
	for _, r := range value {
		if _, forbidden := forbiddenEmojiCodePoints[r]; forbidden {
			return true
		}
		for _, span := range forbiddenEmojiRanges {
			if r >= span[0] && r <= span[1] {
				return true
			}
		}
	}
	return false
}

// ValidateUITree is the single source of truth for declarative UI safety. It
// validates root and every node below it against the unified GenUI contract:
//
//   - node ids carry at most MaxUINodeIDBytes bytes, carry no surrounding
//     whitespace, follow the strict text rules and are unique inside the tree
//   - depth is capped at MaxUITreeDepth, node count at MaxUITreeNodes and the
//     summed text and props size at MaxUITreeBytes
//   - visible text and ordinary props reject control characters, system emoji,
//     markup and script markers, inline event handlers, dangerous URL schemes,
//     forbidden prop keys and asset paths that escape their root
//   - literal code and diff sections (codeView lines, diffView oldText and
//     newText, markdown fenced code blocks) keep their literal content: they are
//     checked for valid UTF-8, size, control characters and system emoji only,
//     so source code may legally contain markup such as a script tag
//   - the seven GenUI primitives validate their typed props, including required
//     keys, enum domains, percentage ranges and the tabs child count
//   - a button node must name the action id it dispatches
//
// Violations are reported as a *ValidationError keyed by node path. Asset path
// containment is lexical only: resolving symlinks belongs to the host that owns
// the filesystem.
func ValidateUITree(root DeclarativeUINode) error {
	c := &uiTreeValidator{ids: make(map[string]string, 16)}
	c.node(&root, "node", 1)
	return c.err()
}

// uiTreeValidator walks one declarative tree and accumulates every violation.
type uiTreeValidator struct {
	v          ValidationError
	ids        map[string]string
	nodes      int
	weight     int
	suppressed bool
}

// add records one violation while the reporting budget lasts.
func (c *uiTreeValidator) add(field, message string) {
	if c.suppressed {
		return
	}
	if len(c.v.Fields) >= MaxUIReportedViolations-1 {
		c.suppressed = true
		c.v.add("tree", fmt.Sprintf("further violations are suppressed after %d findings", MaxUIReportedViolations))
		return
	}
	c.v.add(field, message)
}

// absorb merges the violations of a nested Validate call under prefix.
func (c *uiTreeValidator) absorb(prefix string, err error) {
	if err == nil {
		return
	}
	var nested *ValidationError
	if errors.As(err, &nested) {
		for _, f := range nested.Fields {
			c.add(prefix+"."+f.Field, f.Message)
		}
		return
	}
	c.add(prefix, err.Error())
}

// err returns nil when the walk recorded no violation.
func (c *uiTreeValidator) err() error { return c.v.err() }

// node validates one node and recurses into its children while the depth, node
// and size budgets last.
func (c *uiTreeValidator) node(n *DeclarativeUINode, path string, depth int) {
	if depth > MaxUITreeDepth {
		c.add(path, fmt.Sprintf("exceeds the maximum nesting depth of %d", MaxUITreeDepth))
		return
	}
	c.nodes++
	if c.nodes > MaxUITreeNodes {
		c.add(path, fmt.Sprintf("tree exceeds the maximum of %d nodes", MaxUITreeNodes))
		return
	}
	c.weight += len(n.Text) + len(n.Props)
	if c.weight > MaxUITreeBytes {
		c.add(path, fmt.Sprintf("tree exceeds the maximum of %d bytes", MaxUITreeBytes))
		return
	}
	if err := nodeIDError(n.ID); err != nil {
		c.add(path+".id", err.Error())
	} else if first, taken := c.ids[n.ID]; taken {
		c.add(path+".id", fmt.Sprintf("duplicates the node id of %s (got %q)", first, n.ID))
	} else {
		c.ids[n.ID] = path
	}
	if !n.Type.IsValid() {
		c.add(path+".type", invalidEnumMessage(uiNodeTypes, n.Type))
	}
	if len(n.Text) > MaxUITextBytes {
		c.add(path+".text", fmt.Sprintf("is longer than %d bytes", MaxUITextBytes))
	} else if err := strictTextError(n.Text); err != nil {
		c.add(path+".text", err.Error())
	}
	if n.Type == UINodeButton && strings.TrimSpace(n.ActionID) == "" {
		c.add(path+".actionId", "is required for button nodes")
	} else if err := strictTextError(n.ActionID); err != nil {
		c.add(path+".actionId", err.Error())
	}
	if _, leaf := uiLeafNodeTypes[n.Type]; leaf && len(n.Children) > 0 {
		c.add(path+".children", fmt.Sprintf("must be empty for %s nodes", n.Type))
	}
	c.props(n.Type, n.Props, path+".props")
	c.typedProps(n, path)
	for i := range n.Children {
		c.node(&n.Children[i], fmt.Sprintf("%s.children[%d]", path, i), depth+1)
	}
}

// invalidEnumMessage describes an out-of-domain enum value the same way the
// enum helpers do.
func invalidEnumMessage[T ~string](set enumSet[T], value T) string {
	allowed := make([]string, 0, len(set.Values()))
	for _, candidate := range set.Values() {
		allowed = append(allowed, string(candidate))
	}
	return fmt.Sprintf("must be one of [%s] (got %q)", strings.Join(allowed, ", "), string(value))
}

// props screens the props object of one node.
func (c *uiTreeValidator) props(nodeType UINodeType, raw json.RawMessage, path string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isJSONNull(trimmed) {
		return
	}
	if len(trimmed) > MaxUIPropsBytes {
		c.add(path, fmt.Sprintf("is larger than %d bytes", MaxUIPropsBytes))
		return
	}
	var bag map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &bag); err != nil {
		c.add(path, "must be a JSON object")
		return
	}
	c.propObject(nodeType, bag, path, true)
}

// propObject screens every key of a props object and recurses into its values.
func (c *uiTreeValidator) propObject(nodeType UINodeType, bag map[string]json.RawMessage, path string, topLevel bool) {
	keys := make([]string, 0, len(bag))
	for key := range bag {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		lowered := strings.ToLower(strings.TrimSpace(key))
		if reason, banned := forbiddenUIPropKeys[lowered]; banned {
			c.add(path+"."+key, reason)
			continue
		}
		if isInlineEventHandlerKey(lowered) {
			c.add(path+"."+key, "inline event handlers are not part of the declarative schema")
			continue
		}
		c.propValue(nodeType, lowered, bag[key], path+"."+key, topLevel, 0)
	}
}

// propValue screens one prop value. Strings follow the split text rules,
// objects recurse, and arrays screen every element with the rules of the key
// they belong to. arrayDepth counts the arrays enclosing the value, so only the
// elements of a single top level array keep the literal identity of a code or
// diff prop: anything nested deeper is plain data again.
func (c *uiTreeValidator) propValue(nodeType UINodeType, key string, raw json.RawMessage, path string, topLevel bool, arrayDepth int) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			c.add(path, "must be a valid JSON string")
			return
		}
		c.propString(nodeType, key, value, path, topLevel, arrayDepth)
	case '{':
		var bag map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &bag); err != nil {
			c.add(path, "must be a JSON object")
			return
		}
		c.propObject(nodeType, bag, path, false)
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			c.add(path, "must be a JSON array")
			return
		}
		nested := arrayDepth + 1
		if nested > 2 {
			nested = 2
		}
		for i, item := range items {
			c.propValue(nodeType, key, item, fmt.Sprintf("%s[%d]", path, i), topLevel, nested)
		}
	default:
		// Numbers, booleans and null carry no renderable text.
	}
}

// propString applies the split text rules to one string prop value. Asset keys
// are screened at every depth, so a nested asset path can never escape its root
// either.
func (c *uiTreeValidator) propString(nodeType UINodeType, key, value, path string, topLevel bool, arrayDepth int) {
	if isUIAssetPropKey(key) {
		if err := strictTextError(value); err != nil {
			c.add(path, err.Error())
		}
		if err := relativePathError(value); err != nil {
			c.add(path, err.Error())
		}
		return
	}
	if topLevel && arrayDepth <= 1 && isUILiteralPropKey(nodeType, key) {
		if len(value) > MaxUILiteralTextBytes {
			c.add(path, fmt.Sprintf("is longer than %d bytes", MaxUILiteralTextBytes))
			return
		}
		if err := literalTextError(value); err != nil {
			c.add(path, err.Error())
		}
		return
	}
	if topLevel && nodeType == UINodeMarkdown && key == "content" {
		c.markdown(value, path)
		return
	}
	if err := strictTextError(value); err != nil {
		c.add(path, err.Error())
	}
}

// isInlineEventHandlerKey reports whether a lowered prop key names an inline
// event handler such as onclick.
func isInlineEventHandlerKey(lowered string) bool {
	if len(lowered) <= 2 || !strings.HasPrefix(lowered, "on") {
		return false
	}
	next := lowered[2]
	return (next >= 'a' && next <= 'z') || (next >= '0' && next <= '9')
}

// isUIAssetPropKey reports whether a lowered prop key carries an asset path.
func isUIAssetPropKey(lowered string) bool {
	_, ok := uiAssetPropKeys[lowered]
	return ok
}

// isUILiteralPropKey reports whether a lowered prop key of nodeType holds
// literal code or diff text that keeps its markup.
func isUILiteralPropKey(nodeType UINodeType, lowered string) bool {
	switch nodeType {
	case UINodeCodeView:
		return lowered == "lines"
	case UINodeDiffView:
		return lowered == "oldtext" || lowered == "newtext"
	default:
		return false
	}
}

// markdown screens one markdown document. The document as a whole is capped by
// MaxUIMarkdownBytes no matter how it splits into segments, every fence line is
// screened by the strict text rules, fenced code bodies stay literal and the
// prose around the fences follows the strict text rules.
func (c *uiTreeValidator) markdown(value, path string) {
	if len(value) > MaxUIMarkdownBytes {
		c.add(path, fmt.Sprintf("is longer than %d bytes", MaxUIMarkdownBytes))
		return
	}
	for _, segment := range SplitMarkdownFences(value) {
		if !segment.Literal {
			if err := strictTextError(segment.Text); err != nil {
				c.add(path+".prose", err.Error())
			}
			continue
		}
		if err := markdownFenceLineError(segment.Info); err != nil {
			c.add(path+".fence.info", err.Error())
		}
		if err := markdownFenceLineError(segment.Closing); err != nil {
			c.add(path+".fence.closing", err.Error())
		}
		if len(segment.Text) > MaxUILiteralTextBytes {
			c.add(path+".fence", fmt.Sprintf("is longer than %d bytes", MaxUILiteralTextBytes))
			continue
		}
		if err := literalTextError(segment.Text); err != nil {
			c.add(path+".fence", err.Error())
		}
	}
}

// markdownFenceLineError screens the text that follows the backticks of a
// fence line: the info string of an opening fence or the residual text of a
// closing one. Both are short labels of at most MaxUIFenceInfoBytes bytes and
// both follow the strict text rules, so no markup or script marker can ride
// along on a fence line that a renderer would otherwise discard.
func markdownFenceLineError(value string) error {
	if len(value) > MaxUIFenceInfoBytes {
		return fmt.Errorf("is longer than %d bytes", MaxUIFenceInfoBytes)
	}
	return strictTextError(value)
}

// MarkdownSegment is one slice of a markdown document that shares a single
// screening rule: a fenced code block keeps its literal content, the prose
// around it follows the strict text rules.
type MarkdownSegment struct {
	// Literal reports whether the segment is a fenced code block.
	Literal bool
	// Text holds the body lines of a fenced code block or the prose lines
	// joined by a newline. The fence lines themselves never belong to Text.
	Text string
	// Info holds the trimmed text that follows the leading backticks of the
	// fence line that opens the block, the value a renderer shows as the
	// language label. It is empty for prose segments.
	Info string
	// Closing holds the trimmed residual text of the fence line that closes
	// the block, after its leading backticks. It is empty for prose segments
	// and for a block that never closes.
	Closing string
}

// SplitMarkdownFences splits markdown into fenced code blocks and the prose
// around them. Clients that render markdown use it as the single source of
// truth for where literal code starts and ends, so the contract and every
// renderer agree on what a fence is; a renderer that keeps a private copy of
// the rules drifts from the contract, so apps/desktop should call this helper
// instead.
//
// The state machine is deliberately isomorphic to the shipped renderer in
// apps/desktop/internal/studio/markdown.go, line for line, so a producer can
// never hide markup inside a block that one client would render as prose:
//
//   - CRLF is normalized to LF before splitting, exactly as the renderer does;
//     a lone CR stays in the text and the strict and literal screens reject it
//     as a control character
//   - a fence line is any line whose trimmed text starts with three backticks,
//     with any indentation (spaces, tabs or Unicode spaces) and any number of
//     extra backticks; the renderer uses that same trimmed prefix test both
//     for the line that opens a block and for the line that closes it
//   - that single test is the whole state machine: outside a block such a line
//     opens one, inside a block the next such line closes it, whatever the
//     tick count and whatever follows the backticks; a closing line carrying
//     an info string therefore still closes the block and a longer fence never
//     swallows a shorter one
//   - an unclosed fence keeps every remaining line of the document literal,
//     which matches the renderer that reads to the end of the input
//   - a block with an empty body still yields a literal segment, so the fence
//     lines of an empty block stay visible to the caller
//
// The trimmed text after the opening backticks is exposed as Info and the
// trimmed text after the closing backticks as Closing; callers screen both.
//
// Only backtick fences are recognised. A tilde fence stays prose and is
// therefore screened by the strict text rules.
func SplitMarkdownFences(value string) []MarkdownSegment {
	lines := strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	segments := make([]MarkdownSegment, 0, 3)
	prose := make([]string, 0, len(lines))
	code := make([]string, 0, len(lines))
	open := false
	info := ""
	emitProse := func() {
		if len(prose) == 0 {
			return
		}
		segments = append(segments, MarkdownSegment{Text: strings.Join(prose, "\n")})
		prose = prose[:0]
	}
	emitCode := func(closing string) {
		segments = append(segments, MarkdownSegment{
			Literal: true,
			Text:    strings.Join(code, "\n"),
			Info:    info,
			Closing: closing,
		})
		code = code[:0]
		info = ""
	}
	for _, line := range lines {
		rest, fence := markdownFenceLine(line)
		switch {
		case fence && !open:
			emitProse()
			open = true
			info = rest
		case fence && open:
			emitCode(rest)
			open = false
		case open:
			code = append(code, line)
		default:
			prose = append(prose, line)
		}
	}
	if open {
		emitCode("")
	}
	emitProse()
	return segments
}

// markdownFenceLine reports whether line is a fence line, which is exactly when
// its trimmed text starts with three backticks: the predicate every shipped
// renderer uses both to open and to close a fenced block. It returns the
// trimmed text that follows the leading backticks, the info string of an
// opening fence or the residual text of a closing one.
func markdownFenceLine(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "```") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, "```")), true
}

// typedProps validates the props contract of the seven GenUI primitives and
// records a violation for every missing required key.
func (c *uiTreeValidator) typedProps(n *DeclarativeUINode, path string) {
	propsPath := path + ".props"
	bag := uiPropBag(n.Props)
	switch n.Type {
	case UINodeMarkdown:
		var props MarkdownProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		if !hasUIPropKey(bag, "content") {
			c.add(propsPath+".content", "is required")
		}
		c.absorb(propsPath, props.Validate())
	case UINodeCallout:
		var props CalloutProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		c.absorb(propsPath, props.Validate())
	case UINodeMetric:
		var props MetricProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		c.absorb(propsPath, props.Validate())
	case UINodeProgress:
		var props ProgressProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		if !hasUIPropKey(bag, "percent") {
			c.add(propsPath+".percent", "is required")
		}
		c.absorb(propsPath, props.Validate())
	case UINodeDiffView:
		var props DiffViewProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		for _, key := range []string{"oldText", "newText"} {
			if !hasUIPropKey(bag, key) {
				c.add(propsPath+"."+key, "is required")
			}
		}
		c.absorb(propsPath, props.Validate())
	case UINodeApproval:
		var props ApprovalProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		c.absorb(propsPath, props.Validate())
	case UINodeTabs:
		var props TabsProps
		if !c.decodeProps(n.Props, propsPath, &props) {
			return
		}
		if !hasUIPropKey(bag, "activeIndex") {
			c.add(propsPath+".activeIndex", "is required")
		}
		c.absorb(propsPath, props.Validate())
		if len(props.Labels) != len(n.Children) {
			c.add(propsPath+".labels", fmt.Sprintf(
				"must carry one label per child (got %d labels for %d children)",
				len(props.Labels), len(n.Children)))
		}
	}
}

// decodeProps decodes raw props into dst and reports whether further checks
// still make sense.
func (c *uiTreeValidator) decodeProps(raw json.RawMessage, path string, dst any) bool {
	ok, err := decodeUIProps(raw, dst)
	if err != nil {
		c.add(path, err.Error())
	}
	return ok
}

// isJSONNull reports whether a trimmed raw message is the JSON null literal.
// Legacy trees may spell absent props as null, which carries no fields.
func isJSONNull(trimmed []byte) bool {
	return len(trimmed) == 4 && string(trimmed) == "null"
}

// uiPropBag decodes raw props into a key map and returns nil when the props are
// absent or not an object.
func uiPropBag(raw json.RawMessage) map[string]json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isJSONNull(trimmed) {
		return nil
	}
	var bag map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &bag); err != nil {
		return nil
	}
	return bag
}

// hasUIPropKey reports whether bag carries key, matching the way encoding/json
// matches struct tags.
func hasUIPropKey(bag map[string]json.RawMessage, key string) bool {
	for candidate := range bag {
		if strings.EqualFold(strings.TrimSpace(candidate), key) {
			return true
		}
	}
	return false
}

// nodeIDError reports why id is not a usable node id handle. A node id is the
// handle a UIPatch, a UIPatchOperation and a UIActionEvent address a node by,
// so it must be required, carry no surrounding whitespace, stay within
// MaxUINodeIDBytes and be plain text.
func nodeIDError(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("is required")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("must not have surrounding whitespace")
	}
	if len(id) > MaxUINodeIDBytes {
		return fmt.Errorf("is longer than %d bytes", MaxUINodeIDBytes)
	}
	return strictTextError(id)
}

// strictTextError screens visible text: control characters, system emoji,
// markup and script markers, and inline event handlers.
//
// Markers are searched twice: in the lowercased text and in the lowercased text
// with every character up to and including a space removed, so a newline or a
// tab can never split a forbidden scheme such as "javascript:" in half.
//
// The screen refuses markers only, so prose that merely looks like a tag stays
// legal. A client must therefore still escape every string it renders instead
// of relying on this check alone.
func strictTextError(value string) error {
	if err := controlCharacterError(value); err != nil {
		return err
	}
	if ContainsSystemEmoji(value) {
		return errors.New("must not contain system emoji")
	}
	for _, candidate := range []string{
		strings.ToLower(value),
		strings.ToLower(stripControlCharacters(value)),
	} {
		for _, marker := range forbiddenUIMarkupMarkers {
			if strings.Contains(candidate, marker) {
				return fmt.Errorf("must not contain %q", marker)
			}
		}
	}
	if uiInlineEventHandlerPattern.MatchString(value) {
		return errors.New("must not contain an inline event handler")
	}
	return nil
}

// stripControlCharacters returns value without any character up to and
// including a space, so control characters and whitespace can no longer hide a
// forbidden marker.
func stripControlCharacters(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if r <= 0x20 {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// literalTextError screens a literal code or diff section. Only the checks that
// stay meaningful for source code apply: valid UTF-8, control characters and
// system emoji. Markup markers are legal here.
func literalTextError(value string) error {
	if err := controlCharacterError(value); err != nil {
		return err
	}
	if ContainsSystemEmoji(value) {
		return errors.New("must not contain system emoji")
	}
	return nil
}

// controlCharacterError rejects text that is not valid UTF-8 or that carries
// control characters other than newline and tab.
func controlCharacterError(value string) error {
	if !utf8.ValidString(value) {
		return errors.New("must be valid UTF-8")
	}
	for _, r := range value {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return errors.New("must not contain control characters")
		}
	}
	return nil
}

// relativePathError rejects a path that would escape the directory it resolves
// against or that names a URL, an absolute location or a drive. It serves both
// plugin asset props and diffView paths, so a producer can never point a client
// outside the tree it owns. The check is purely lexical: resolving symlinks
// belongs to the host that owns the filesystem.
func relativePathError(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("is required")
	}
	if strings.TrimSpace(value) != value {
		return errors.New("must not have surrounding whitespace")
	}
	if strings.Contains(value, "://") {
		return errors.New("must not be a URL")
	}
	if strings.Contains(value, "\\") {
		return errors.New("must use forward slashes")
	}
	if strings.HasPrefix(value, "/") {
		return errors.New("must be a relative path")
	}
	if strings.Contains(value, ":") {
		return errors.New("must not carry a scheme or drive prefix")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return errors.New("must not contain control characters")
		}
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return errors.New("must not escape its root directory")
		}
	}
	return nil
}
