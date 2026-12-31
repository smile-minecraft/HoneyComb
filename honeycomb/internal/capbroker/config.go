package capbroker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Capability scope keys accepted in MCPServerSpec.Scopes. A server scope list
// is a conjunction: every entry must match the session for the server to be
// visible to that session. An empty scope list marks the server as global.
const (
	scopeDomain  = "domain"
	scopeProject = "project"
	scopeRole    = "role"
	scopeWork    = "work"
	scopeActor   = "actor"
)

const (
	tableMCP     = "mcp"
	tableSkills  = "skills"
	tableEnv     = "env"
	tableHeaders = "headers"
)

// SkillsConfig is the [skills] section of ~/.honeycomb/capabilities.toml.
type SkillsConfig struct {
	// Paths are extra skill directories scanned by the skill compiler. A
	// leading "~/" is expanded to the user home directory.
	Paths []string `json:"paths,omitempty"`
	// LazyLoad keeps skill bodies out of the prompt prefix and loads them on
	// demand through honeycomb_skill_load. Lazy loading is the default.
	LazyLoad bool `json:"lazyLoad"`
	// LazyLoadSet reports whether lazy_load appeared in the file. It lets the
	// parser distinguish "absent" from an explicit false.
	LazyLoadSet bool `json:"-"`
}

// Capabilities is the parsed capabilities.toml document.
type Capabilities struct {
	// Servers are the configured MCP servers in declaration order.
	Servers []protocol.MCPServerSpec `json:"servers"`
	// Skills holds the skill compiler settings.
	Skills SkillsConfig `json:"skills"`
}

// DefaultCapabilitiesPath returns ~/.honeycomb/capabilities.toml.
func DefaultCapabilitiesPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("capbroker: resolve home directory: %w", err)
	}
	return filepath.Join(home, ".honeycomb", "capabilities.toml"), nil
}

// LoadCapabilities reads and parses the capabilities file at path.
func LoadCapabilities(path string) (*Capabilities, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("capbroker: read capabilities: %w", err)
	}
	caps, err := ParseCapabilities(data)
	if err != nil {
		return nil, fmt.Errorf("capbroker: %s: %w", path, err)
	}
	return caps, nil
}

// ParseCapabilities parses the TOML subset used by capabilities.toml:
//
//   - [mcp.<name>] with command, args, url, scopes, read_only
//   - [mcp.<name>.env] and [mcp.<name>.headers] string maps
//   - [skills] with paths and lazy_load
//   - basic and literal strings, booleans, and single or multi line string arrays
//
// Every other table, key, or value shape is rejected with a line-numbered
// error so that a typo never silently widens a capability filter.
func ParseCapabilities(data []byte) (*Capabilities, error) {
	p := &capabilityParser{servers: make(map[string]*serverDraft)}
	if err := p.parse(string(data)); err != nil {
		return nil, err
	}
	return p.build()
}

// serverDraft accumulates the keys of one [mcp.<name>] table.
type serverDraft struct {
	name     string
	command  string
	url      string
	args     []string
	scopes   []string
	readOnly bool
	env      map[string]string
	headers  map[string]string
	seen     map[string]int
}

type capabilityParser struct {
	order     []string
	servers   map[string]*serverDraft
	skills    SkillsConfig
	table     []string
	tableLine int
}

func (p *capabilityParser) parse(text string) error {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if err := p.enterTable(line, lineNo); err != nil {
				return err
			}
			continue
		}
		key, rest, ok := splitTOMLAssignment(line)
		if !ok {
			return fmt.Errorf("line %d: expected key = value, found %q", lineNo, line)
		}
		value, consumed, err := parseTOMLValue(rest, lines, i, lineNo)
		if err != nil {
			return err
		}
		i += consumed
		if err := p.assign(key, value, lineNo); err != nil {
			return err
		}
	}
	return nil
}

func (p *capabilityParser) enterTable(line string, lineNo int) error {
	if !strings.HasSuffix(line, "]") {
		return fmt.Errorf("line %d: malformed table header %q", lineNo, line)
	}
	inner := strings.TrimSpace(line[1 : len(line)-1])
	if inner == "" {
		return fmt.Errorf("line %d: empty table header", lineNo)
	}
	parts := strings.Split(inner, ".")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
		if !validTOMLKey(parts[i]) {
			return fmt.Errorf("line %d: invalid table name %q", lineNo, inner)
		}
	}
	switch {
	case len(parts) == 1 && parts[0] == tableSkills:
		p.table = []string{tableSkills}
	case len(parts) == 1 && parts[0] == tableMCP:
		return fmt.Errorf("line %d: table [mcp] must name a server, for example [mcp.context7]", lineNo)
	case len(parts) == 2 && parts[0] == tableMCP:
		if _, err := p.ensureServer(parts[1]); err != nil {
			return fmt.Errorf("line %d: %w", lineNo, err)
		}
		p.table = []string{tableMCP, parts[1]}
	case len(parts) == 3 && parts[0] == tableMCP && (parts[2] == tableEnv || parts[2] == tableHeaders):
		if _, err := p.ensureServer(parts[1]); err != nil {
			return fmt.Errorf("line %d: %w", lineNo, err)
		}
		p.table = []string{tableMCP, parts[1], parts[2]}
	default:
		return fmt.Errorf("line %d: unknown table [%s]", lineNo, inner)
	}
	p.tableLine = lineNo
	return nil
}

func (p *capabilityParser) ensureServer(name string) (*serverDraft, error) {
	if !validTOMLKey(name) {
		return nil, fmt.Errorf("invalid mcp server name %q", name)
	}
	if d, ok := p.servers[name]; ok {
		return d, nil
	}
	d := &serverDraft{
		name:    name,
		env:     make(map[string]string),
		headers: make(map[string]string),
		seen:    make(map[string]int),
	}
	p.servers[name] = d
	p.order = append(p.order, name)
	return d, nil
}

func (p *capabilityParser) assign(key string, value tomlValue, lineNo int) error {
	if len(p.table) == 0 {
		return fmt.Errorf("line %d: key %q must appear inside a table", lineNo, key)
	}
	switch p.table[0] {
	case tableSkills:
		return p.assignSkills(key, value, lineNo)
	case tableMCP:
		switch len(p.table) {
		case 2:
			return p.assignServer(p.table[1], key, value, lineNo)
		case 3:
			return p.assignServerMap(p.table[1], p.table[2], key, value, lineNo)
		}
	}
	return fmt.Errorf("line %d: key %q is not valid in table [%s]", lineNo, key, strings.Join(p.table, "."))
}

func (p *capabilityParser) assignSkills(key string, value tomlValue, lineNo int) error {
	switch key {
	case "paths":
		switch value.kind {
		case tomlStringList:
			p.skills.Paths = append(p.skills.Paths, value.list...)
		case tomlString:
			p.skills.Paths = append(p.skills.Paths, value.str)
		default:
			return fmt.Errorf("line %d: skills.paths must be a list of strings", lineNo)
		}
	case "lazy_load":
		if value.kind != tomlBool {
			return fmt.Errorf("line %d: skills.lazy_load must be a boolean", lineNo)
		}
		p.skills.LazyLoad = value.flag
		p.skills.LazyLoadSet = true
	default:
		return fmt.Errorf("line %d: unknown key %q in table [skills]", lineNo, key)
	}
	return nil
}

func (p *capabilityParser) assignServer(name, key string, value tomlValue, lineNo int) error {
	d, err := p.ensureServer(name)
	if err != nil {
		return fmt.Errorf("line %d: %w", lineNo, err)
	}
	trackKey := key
	if prev, dup := d.seen[trackKey]; dup {
		return fmt.Errorf("line %d: duplicate key %q for server %q (first set on line %d)", lineNo, key, name, prev)
	}
	switch key {
	case "command":
		if value.kind != tomlString {
			return fmt.Errorf("line %d: mcp.%s.command must be a string", lineNo, name)
		}
		d.command = value.str
	case "url":
		if value.kind != tomlString {
			return fmt.Errorf("line %d: mcp.%s.url must be a string", lineNo, name)
		}
		d.url = value.str
	case "args":
		if value.kind != tomlStringList {
			return fmt.Errorf("line %d: mcp.%s.args must be a list of strings", lineNo, name)
		}
		d.args = append([]string(nil), value.list...)
	case "scopes":
		if value.kind != tomlStringList {
			return fmt.Errorf("line %d: mcp.%s.scopes must be a list of strings", lineNo, name)
		}
		d.scopes = append([]string(nil), value.list...)
	case "read_only":
		if value.kind != tomlBool {
			return fmt.Errorf("line %d: mcp.%s.read_only must be a boolean", lineNo, name)
		}
		d.readOnly = value.flag
	case tableEnv, tableHeaders:
		return fmt.Errorf("line %d: mcp.%s.%s must be declared as its own table, for example [mcp.%s.%s]", lineNo, name, key, name, key)
	default:
		return fmt.Errorf("line %d: unknown key %q in table [mcp.%s]", lineNo, key, name)
	}
	d.seen[trackKey] = lineNo
	return nil
}

func (p *capabilityParser) assignServerMap(name, section, key string, value tomlValue, lineNo int) error {
	d, err := p.ensureServer(name)
	if err != nil {
		return fmt.Errorf("line %d: %w", lineNo, err)
	}
	if value.kind != tomlString {
		return fmt.Errorf("line %d: mcp.%s.%s.%s must be a string", lineNo, name, section, key)
	}
	trackKey := section + "." + key
	if prev, dup := d.seen[trackKey]; dup {
		return fmt.Errorf("line %d: duplicate key %q for server %q (first set on line %d)", lineNo, key, name, prev)
	}
	d.seen[trackKey] = lineNo
	if section == tableEnv {
		d.env[key] = value.str
		return nil
	}
	d.headers[key] = value.str
	return nil
}

func (p *capabilityParser) build() (*Capabilities, error) {
	caps := &Capabilities{Skills: p.skills}
	if !caps.Skills.LazyLoadSet {
		caps.Skills.LazyLoad = true
	}
	for _, name := range p.order {
		d := p.servers[name]
		spec := protocol.MCPServerSpec{
			Name:     d.name,
			Command:  d.command,
			Args:     d.args,
			URL:      d.url,
			Env:      nonEmptyMap(d.env),
			Scopes:   d.scopes,
			ReadOnly: d.readOnly,
			Headers:  nonEmptyMap(d.headers),
		}
		if err := spec.Validate(); err != nil {
			return nil, fmt.Errorf("server %q: %w", name, err)
		}
		for _, scope := range spec.Scopes {
			if err := validateScope(scope); err != nil {
				return nil, fmt.Errorf("server %q: scope %q: %w", name, scope, err)
			}
		}
		caps.Servers = append(caps.Servers, spec)
	}
	for _, path := range caps.Skills.Paths {
		if strings.TrimSpace(path) == "" {
			return nil, errors.New("skills: paths must not contain an empty entry")
		}
	}
	return caps, nil
}

// ValidateScope checks that a scope entry is a known key with a usable value.
// It is the check the pool runs when it reconciles a server, exported so the
// control plane can refuse a scope before a single byte of the document is
// written instead of failing the pool after the file already holds it.
func ValidateScope(scope string) error { return validateScope(scope) }

// validateScope checks that a scope entry is a known key with a usable value.
func validateScope(scope string) error {
	key, value, ok := strings.Cut(scope, ":")
	if !ok {
		return errors.New("must have the form `key:value`")
	}
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t") {
		return errors.New("value must be a non-empty token")
	}
	switch key {
	case scopeDomain, scopeProject, scopeWork, scopeActor:
		return nil
	case scopeRole:
		if err := protocol.ValidateRunRole(value); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unknown scope key %q", key)
	}
}

func nonEmptyMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// --- TOML subset helpers -------------------------------------------------

type tomlKind int

const (
	tomlString tomlKind = iota
	tomlBool
	tomlNumber
	tomlStringList
)

type tomlValue struct {
	kind tomlKind
	str  string
	flag bool
	list []string
}

// stripTOMLComment removes a trailing # comment that is outside of a string.
func stripTOMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '#':
			return line[:i]
		}
	}
	return line
}

func splitTOMLAssignment(line string) (key, value string, ok bool) {
	k, v, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}
	key = strings.TrimSpace(k)
	if !validTOMLKey(key) {
		return "", "", false
	}
	value = strings.TrimSpace(v)
	if value == "" {
		return "", "", false
	}
	return key, value, true
}

func validTOMLKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if alnum || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// parseTOMLValue parses one value and reports how many trailing lines it ate.
func parseTOMLValue(raw string, lines []string, idx, lineNo int) (tomlValue, int, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return tomlValue{}, 0, fmt.Errorf("line %d: missing value", lineNo)
	}
	if strings.HasPrefix(text, "[") {
		consumed := 0
		acc := text
		for !arrayClosed(acc) {
			if idx+consumed+1 >= len(lines) {
				return tomlValue{}, consumed, fmt.Errorf("line %d: unterminated array", lineNo)
			}
			consumed++
			acc += "\n" + strings.TrimSpace(stripTOMLComment(lines[idx+consumed]))
		}
		list, err := parseTOMLStringList(acc, lineNo)
		if err != nil {
			return tomlValue{}, consumed, err
		}
		return tomlValue{kind: tomlStringList, list: list}, consumed, nil
	}
	switch text {
	case "true":
		return tomlValue{kind: tomlBool, flag: true}, 0, nil
	case "false":
		return tomlValue{kind: tomlBool}, 0, nil
	}
	if numericLiteral(text) {
		return tomlValue{kind: tomlNumber, str: text}, 0, nil
	}
	s, err := parseTOMLString(text, lineNo)
	if err != nil {
		return tomlValue{}, 0, err
	}
	return tomlValue{kind: tomlString, str: s}, 0, nil
}

// arrayClosed reports whether every bracket opened at or after the leading [
// has been closed.
func arrayClosed(acc string) bool {
	depth := 0
	var quote byte
	for i := 0; i < len(acc); i++ {
		c := acc[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func parseTOMLStringList(text string, lineNo int) ([]string, error) {
	if !strings.HasPrefix(text, "[") || !strings.HasSuffix(text, "]") {
		return nil, fmt.Errorf("line %d: expected a bracketed array", lineNo)
	}
	inner := strings.TrimSpace(text[1 : len(text)-1])
	if inner == "" {
		return nil, nil
	}
	// A trailing comma before the closing bracket is valid TOML.
	inner = strings.TrimSpace(strings.TrimSuffix(inner, ","))
	if inner == "" {
		return nil, nil
	}
	parts, err := splitTopLevelCommas(inner)
	if err != nil {
		return nil, fmt.Errorf("line %d: %w", lineNo, err)
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			return nil, fmt.Errorf("line %d: empty array element", lineNo)
		}
		s, err := parseTOMLString(trimmed, lineNo)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func splitTopLevelCommas(inner string) ([]string, error) {
	var (
		parts []string
		start int
		quote byte
	)
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case ',':
			parts = append(parts, inner[start:i])
			start = i + 1
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated string in array")
	}
	parts = append(parts, inner[start:])
	return parts, nil
}

// numericLiteral reports whether text is a bare TOML integer or float. The
// parser keeps the token so assign can report a precise type error instead of
// a confusing syntax error.
func numericLiteral(text string) bool {
	if text == "" {
		return false
	}
	i := 0
	if text[0] == '-' || text[0] == '+' {
		i++
	}
	digits := false
	seenDot := false
	for ; i < len(text); i++ {
		ch := text[i]
		if ch >= '0' && ch <= '9' {
			digits = true
			continue
		}
		if ch == '.' && !seenDot {
			seenDot = true
			continue
		}
		return false
	}
	return digits
}

func parseTOMLString(text string, lineNo int) (string, error) {
	if len(text) < 2 {
		return "", fmt.Errorf("line %d: expected a quoted string, found %q", lineNo, text)
	}
	switch text[0] {
	case '\'':
		if text[len(text)-1] != '\'' {
			return "", fmt.Errorf("line %d: unterminated literal string", lineNo)
		}
		return text[1 : len(text)-1], nil
	case '"':
		if text[len(text)-1] != '"' {
			return "", fmt.Errorf("line %d: unterminated string", lineNo)
		}
		return unescapeTOMLString(text[1:len(text)-1], lineNo)
	default:
		return "", fmt.Errorf("line %d: expected a quoted string or boolean, found %q", lineNo, text)
	}
}

func unescapeTOMLString(body string, lineNo int) (string, error) {
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(body) {
			return "", fmt.Errorf("line %d: trailing escape in string", lineNo)
		}
		switch body[i] {
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		default:
			return "", fmt.Errorf("line %d: unsupported escape \\%c in string", lineNo, body[i])
		}
	}
	return b.String(), nil
}
