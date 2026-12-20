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
var uiInlineEventHandlerPattern = regexp.MustCompile("(?i)on[a-z]+[[:space:]]*=")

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
//   - node ids are required and unique inside the tree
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
	if id := strings.TrimSpace(n.ID); id == "" {
		c.add(path+".id", "is required")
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
		c.propValue(nodeType, lowered, bag[key], path+"."+key, topLevel)
	}
}

// propValue screens one prop value. Strings follow the split text rules,
// objects recurse, and arrays screen every element with the rules of the key
// they belong to.
func (c *uiTreeValidator) propValue(nodeType UINodeType, key string, raw json.RawMessage, path string, topLevel bool) {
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
		c.propString(nodeType, key, value, path, topLevel)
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
		for i, item := range items {
			c.propValue(nodeType, key, item, fmt.Sprintf("%s[%d]", path, i), topLevel)
		}
	default:
		// Numbers, booleans and null carry no renderable text.
	}
}

// propString applies the split text rules to one string prop value.
func (c *uiTreeValidator) propString(nodeType UINodeType, key, value, path string, topLevel bool) {
	if topLevel && isUIAssetPropKey(key) {
		if err := strictTextError(value); err != nil {
			c.add(path, err.Error())
		}
		if err := assetPathError(value); err != nil {
			c.add(path, err.Error())
		}
		return
	}
	if topLevel && isUILiteralPropKey(nodeType, key) {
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

// markdown splits markdown prose into fenced code blocks, which stay literal,
// and the prose around them, which follows the strict text rules.
func (c *uiTreeValidator) markdown(value, path string) {
	for _, segment := range splitMarkdownFences(value) {
		label := "prose"
		if segment.literal {
			label = "fence"
		}
		segmentPath := path + "." + label
		if !segment.literal {
			if err := strictTextError(segment.text); err != nil {
				c.add(segmentPath, err.Error())
			}
			continue
		}
		if len(segment.text) > MaxUILiteralTextBytes {
			c.add(segmentPath, fmt.Sprintf("is longer than %d bytes", MaxUILiteralTextBytes))
			continue
		}
		if err := literalTextError(segment.text); err != nil {
			c.add(segmentPath, err.Error())
		}
	}
}

// markdownSegment is one slice of markdown that shares a screening rule.
type markdownSegment struct {
	literal bool
	text    string
}

// splitMarkdownFences splits markdown into fenced code blocks and the prose
// around them. A fence opens on a line whose first non-space characters are
// three or more backticks and closes on a line holding at least as many
// backticks and nothing else. Text after an unclosed fence stays literal until
// the end of the document, which is how markdown renderers display it.
func splitMarkdownFences(value string) []markdownSegment {
	lines := strings.Split(value, "\n")
	segments := make([]markdownSegment, 0, 3)
	prose := make([]string, 0, len(lines))
	code := make([]string, 0, len(lines))
	fence := 0
	emit := func(literal bool, buffer *[]string) {
		if len(*buffer) == 0 {
			return
		}
		segments = append(segments, markdownSegment{literal: literal, text: strings.Join(*buffer, "\n")})
		*buffer = (*buffer)[:0]
	}
	for _, line := range lines {
		ticks, bare := fenceRun(line)
		switch {
		case fence == 0 && ticks >= 3:
			emit(false, &prose)
			fence = ticks
		case fence > 0 && ticks >= fence && bare:
			emit(true, &code)
			fence = 0
		case fence > 0:
			code = append(code, line)
		default:
			prose = append(prose, line)
		}
	}
	emit(true, &code)
	emit(false, &prose)
	return segments
}

// fenceRun returns how many backticks line starts with after its indentation and
// whether the rest of the line holds nothing but whitespace.
func fenceRun(line string) (ticks int, bare bool) {
	trimmed := strings.TrimLeft(line, " \t")
	for ticks < len(trimmed) && trimmed[ticks] == '`' {
		ticks++
	}
	return ticks, strings.TrimSpace(trimmed[ticks:]) == ""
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

// strictTextError screens visible text: control characters, system emoji,
// markup and script markers, and inline event handlers.
func strictTextError(value string) error {
	if err := controlCharacterError(value); err != nil {
		return err
	}
	if ContainsSystemEmoji(value) {
		return errors.New("must not contain system emoji")
	}
	lowered := strings.ToLower(value)
	for _, marker := range forbiddenUIMarkupMarkers {
		if strings.Contains(lowered, marker) {
			return fmt.Errorf("must not contain %q", marker)
		}
	}
	if uiInlineEventHandlerPattern.MatchString(value) {
		return errors.New("must not contain an inline event handler")
	}
	return nil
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

// assetPathError rejects asset paths that would escape the directory they
// resolve against. The check is purely lexical.
func assetPathError(value string) error {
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
