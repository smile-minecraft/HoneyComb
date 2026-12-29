package accountcap

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// A person who imported the MCP servers of their machine into the capability
// pool of HoneyComb ends up with two copies of each server: the pool runs one
// for every account, and the settings folder of an isolated account still names
// the same server for the agent to start for itself. The agent then starts a
// second copy of every server, with a second copy of its memory, for nothing.
//
// This file removes the copies. It reads the configuration of one isolated
// account, drops only the entries whose name is one of the servers the pool
// already runs, and writes the file back with everything else of it as it was.

// managedMCPProtectedServers are the entries HoneyComb itself writes into an
// isolated account, and they are never pruned even when a server of the pool
// carries one of their names: they are the one door the account reaches the
// capability broker of HoneyComb through.
var managedMCPProtectedServers = []string{"honeycomb", "honeycomb-cap", "honeycomb-dispatch"}

// The files of an isolated Claude Code account that can name MCP servers. A
// Codex account keeps its servers in the config.toml that codex.go names.
const (
	claudeSettingsFileName = "settings.json"
	claudeMCPFileName      = ".mcp.json"
	accountMCPFileMode     = 0o600
)

// ErrAccountMCPSymlink reports a configuration file of an account that is a
// symbolic link. Such a link would let the account write into a file of the
// host, or let a file of the host answer for the account, so the file is
// refused and nothing is edited.
var ErrAccountMCPSymlink = errors.New("accountcap: account mcp config is a symbolic link")

// ErrAccountMCPMalformed reports a configuration file that cannot be pruned
// without guessing: a JSON file that is not valid, or one that names the same
// object twice. Nothing is written when it is returned.
var ErrAccountMCPMalformed = errors.New("accountcap: account mcp config is malformed")

// PruneReport is what PruneDuplicateAccountMCPs took out of the settings folder
// of an account. Removed names the MCP servers that were dropped, in the order
// the files held them and in the spelling the files used, with no name twice.
type PruneReport struct {
	Removed []string
}

// PruneDuplicateAccountMCPs removes from the settings folder of an isolated
// account every MCP server whose name is one of pooledServers, which are the
// servers the capability pool of HoneyComb already runs for the account.
//
// The agent is named by agentID and the folder by accountDir. A Codex account
// keeps its servers in config.toml; a Claude Code account keeps them in
// settings.json and .mcp.json. An agent that names its servers nowhere, or a
// file that is not there, is already what this function makes: nothing is
// written and no error is returned.
//
// Three things bound the edit. Only an entry whose name matches a server of the
// pool, ignoring case and surrounding space, is dropped, and never one of
// honeycomb, honeycomb-cap or honeycomb-dispatch. Everything else of the file
// stays as it was: the sign-in of the account, the model, the sections of the
// person, their comments, their spacing and their line endings. And the file is
// written through a temp file in its own folder that is synced before it is
// renamed into place, with the mode 0o600 a settings folder of an account is
// kept in, after the file is checked with Lstat to be a file and not a link.
//
// Calling it again on a folder that holds no duplicate writes nothing at all,
// so the mtime of every file it reads stays where it was.
//
// A report returned together with an error names what was removed before the
// failure, so a caller can log the part of the edit that did happen.
func PruneDuplicateAccountMCPs(agentID, accountDir string, pooledServers []string) (PruneReport, error) {
	var report PruneReport
	if strings.TrimSpace(accountDir) == "" {
		return report, errors.New("accountcap: account folder is empty")
	}
	drop := pooledServerMatcher(pooledServers)
	names := managedMCPConfigFiles(agentID)
	if len(drop) == 0 || len(names) == 0 {
		return report, nil
	}
	seen := make(map[string]struct{}, len(names))
	add := func(removed []string) {
		for _, name := range removed {
			key := normalizeMCPServerName(name)
			if _, found := seen[key]; found {
				continue
			}
			seen[key] = struct{}{}
			report.Removed = append(report.Removed, name)
		}
	}
	for _, name := range names {
		removed, err := pruneAccountMCPFile(filepath.Join(accountDir, name), drop)
		add(removed)
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

// managedMCPConfigFiles returns the files of an isolated account of agentID that
// can name an MCP server, relative to the folder of the account. The names the
// hosts of the agents answer to are accepted beside the plain ones, so a caller
// that knows an account as "codex-acp" prunes it all the same.
func managedMCPConfigFiles(agentID string) []string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "codex-acp":
		return []string{codexConfigFileName}
	case "claude", "claude-code", "claude-acp", "claude-agent", "claudecode":
		return []string{claudeSettingsFileName, claudeMCPFileName}
	default:
		return nil
	}
}

// pooledServerMatcher is the set of server names to drop. The protected names
// are taken out here as well as at the point of the match, so a pool that
// carries one of them can never reach them.
func pooledServerMatcher(pooledServers []string) map[string]struct{} {
	drop := make(map[string]struct{}, len(pooledServers))
	for _, name := range pooledServers {
		key := normalizeMCPServerName(name)
		if key == "" || slices.Contains(managedMCPProtectedServers, key) {
			continue
		}
		drop[key] = struct{}{}
	}
	return drop
}

// normalizeMCPServerName is the form a server name is compared in: the hosts
// name a server in whatever case their configuration was written in, and a name
// of the pool carries no surrounding space.
func normalizeMCPServerName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// shouldPruneMCPServer reports whether the entry of a server is one the pool
// already runs.
func shouldPruneMCPServer(name string, drop map[string]struct{}) bool {
	key := normalizeMCPServerName(name)
	if key == "" || slices.Contains(managedMCPProtectedServers, key) {
		return false
	}
	_, found := drop[key]
	return found
}

// pruneAccountMCPFile prunes one configuration file and returns the names it
// removed. A file that is not there is left alone.
func pruneAccountMCPFile(path string, drop map[string]struct{}) ([]string, error) {
	existing, err := readManagedMCPFile(path)
	if err != nil || existing == "" {
		return nil, err
	}
	var (
		updated string
		removed []string
	)
	if strings.HasSuffix(path, ".json") {
		updated, removed, err = pruneMCPJSONText(existing, drop)
	} else {
		updated, removed = pruneMCPTOMLText(existing, drop)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, path)
	}
	if len(removed) == 0 || updated == existing {
		return nil, nil
	}
	if err := writeFileAtomic(path, []byte(updated), accountMCPFileMode); err != nil {
		return nil, fmt.Errorf("accountcap: write %s: %w", path, err)
	}
	return removed, nil
}

// readManagedMCPFile reads a configuration file of an account that may not be
// there, after checking the entry itself with Lstat: a link is refused rather
// than followed, because what it points at is a file of the host.
func readManagedMCPFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("accountcap: inspect %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: %s", ErrAccountMCPSymlink, path)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%w: %s is a folder", ErrAccountMCPMalformed, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("accountcap: read %s: %w", path, err)
	}
	return string(data), nil
}

// pruneMCPTOMLText drops the tables and keys of the servers of drop from the
// text of a Codex config.toml and returns the text that is left. A text without
// a duplicate is returned as it was, which a caller reads as "nothing to write".
//
// The text is cut into lines that keep their own line ending, so a file written
// with CRLF keeps every one of them. A server of Codex is named by a table of
// its own, [mcp_servers.<name>], by any table below it, [mcp_servers.<name>.env]
// and its neighbours, by a key of the [mcp_servers] table, or by a dotted key at
// the root of the file: all four are removed, and a table takes the lines under
// it with it until the next table begins.
func pruneMCPTOMLText(text string, drop map[string]struct{}) (string, []string) {
	lines := splitTextLines(text)
	kept := make([]textLine, 0, len(lines))
	var removed []string
	table := ""
	dropping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line.text)
		if trimmed == codexManagedMCPBegin || trimmed == codexManagedMCPEnd {
			// The markers of the block HoneyComb owns bound every table: the
			// block is never part of a server of the person, and a table that
			// was being dropped ends before it.
			dropping = false
			kept = append(kept, line)
			continue
		}
		if name, isTable := tomlTableName(line.text); isTable {
			table, dropping = name, false
			if server, isMCP := mcpServerOfTOMLPath(name); isMCP && shouldPruneMCPServer(server, drop) {
				removed = append(removed, server)
				dropping = true
				continue
			}
			kept = append(kept, line)
			continue
		}
		if dropping {
			continue
		}
		if key, value, isKey := tomlKeyOfAssignment(line.text); isKey {
			path := key
			if table != "" {
				path = table + "." + key
			}
			if server, isMCP := mcpServerOfTOMLPath(path); isMCP &&
				shouldPruneMCPServer(server, drop) && tomlValueFitsOneLine(value) {
				removed = append(removed, server)
				continue
			}
		}
		kept = append(kept, line)
	}
	if len(removed) == 0 {
		return text, nil
	}
	return joinTextLines(kept), removed
}

// tomlTableName returns the name of the table a line opens, with the spacing
// and the quoting TOML allows taken out of it. An array of tables is named the
// same way as the table it holds.
func tomlTableName(text string) (string, bool) {
	header := strings.TrimSpace(text)
	if !strings.HasPrefix(header, "[") {
		return "", false
	}
	if cut := strings.IndexByte(header, '#'); cut >= 0 {
		header = strings.TrimSpace(header[:cut])
	}
	switch {
	case strings.HasPrefix(header, "[["):
		if !strings.HasSuffix(header, "]]") {
			return "", false
		}
		header = strings.TrimSpace(header[2 : len(header)-2])
	default:
		if !strings.HasSuffix(header, "]") {
			return "", false
		}
		header = strings.TrimSpace(header[1 : len(header)-1])
	}
	parts, ok := splitTOMLKey(header)
	if !ok {
		return "", false
	}
	return strings.Join(parts, "."), true
}

// tomlKeyOfAssignment returns the key and the value a line assigns. A line that
// assigns nothing, a comment and a header are not keys.
func tomlKeyOfAssignment(text string) (string, string, bool) {
	trimmed := strings.TrimLeft(text, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	var quote byte
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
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
		case '=':
			key := strings.TrimSpace(trimmed[:i])
			if key == "" {
				return "", "", false
			}
			return key, trimmed[i+1:], true
		}
	}
	return "", "", false
}

// splitTOMLKey cuts a dotted key into its parts, taking the dots a quoted part
// holds as part of the name and the quoting off every part.
func splitTOMLKey(path string) ([]string, bool) {
	var (
		parts []string
		cur   strings.Builder
		quote byte
	)
	flush := func() bool {
		part := strings.TrimSpace(cur.String())
		cur.Reset()
		if part == "" {
			return false
		}
		if len(part) >= 2 && (part[0] == '"' || part[0] == '\'') && part[len(part)-1] == part[0] {
			if part[0] == '"' {
				unquoted, err := strconv.Unquote(part)
				if err != nil {
					return false
				}
				part = unquoted
			} else {
				part = part[1 : len(part)-1]
			}
		}
		if part == "" {
			return false
		}
		parts = append(parts, part)
		return true
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(path) {
				i++
				cur.WriteByte(path[i])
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
			cur.WriteByte(c)
		case '.':
			if !flush() {
				return nil, false
			}
		default:
			cur.WriteByte(c)
		}
	}
	if quote != 0 || !flush() {
		return nil, false
	}
	return parts, true
}

// mcpServerOfTOMLPath returns the server a dotted key path names, when the path
// is one of the tables of mcp_servers. The path mcp_servers names no server of
// its own, only the table the servers are keys of.
func mcpServerOfTOMLPath(path string) (string, bool) {
	parts := strings.Split(path, ".")
	if len(parts) < 2 || parts[0] != "mcp_servers" {
		return "", false
	}
	name := strings.TrimSpace(parts[1])
	if name == "" {
		return "", false
	}
	return name, true
}

// tomlValueFitsOneLine reports whether a value ends on the line it starts on. A
// value that spans several lines is left alone: the lines under it are not a
// table, and cutting only the first of them would leave a file Codex refuses.
func tomlValueFitsOneLine(value string) bool {
	depth := 0
	var quote byte
	for i := 0; i < len(value); i++ {
		c := value[i]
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
		case '[', '{':
			depth++
		case ']', '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return quote == 0 && depth == 0
}

// jsonTextScanner walks the text of a JSON file to find where its members begin
// and end. The text is not parsed into a value: the bytes outside the members
// that are dropped stay exactly as they were, which is what keeps the spacing,
// the order and the line endings of a file of the person.
type jsonTextScanner struct {
	text string
	at   int
}

// skipSpace steps over the spacing JSON allows between its tokens.
func (s *jsonTextScanner) skipSpace() {
	for s.at < len(s.text) {
		switch s.text[s.at] {
		case ' ', '\t', '\r', '\n':
			s.at++
		default:
			return
		}
	}
}

// scanString reads the string at the position of the scanner and returns its
// value, leaving the scanner just past its closing quote.
func (s *jsonTextScanner) scanString() (string, error) {
	if s.at >= len(s.text) || s.text[s.at] != '"' {
		return "", fmt.Errorf("%w: expected a string at offset %d", ErrAccountMCPMalformed, s.at)
	}
	start := s.at
	s.at++
	for s.at < len(s.text) {
		switch c := s.text[s.at]; {
		case c == '\\':
			s.at += 2
		case c == '"':
			s.at++
			var value string
			if err := json.Unmarshal([]byte(s.text[start:s.at]), &value); err != nil {
				return "", fmt.Errorf("%w: %s", ErrAccountMCPMalformed, err)
			}
			return value, nil
		case c < 0x20:
			return "", fmt.Errorf("%w: a control character stands in a string at offset %d", ErrAccountMCPMalformed, s.at)
		default:
			s.at++
		}
	}
	return "", fmt.Errorf("%w: a string is not closed", ErrAccountMCPMalformed)
}

// skipValue steps over the value at the position of the scanner and returns the
// offset just past it.
func (s *jsonTextScanner) skipValue() (int, error) {
	s.skipSpace()
	if s.at >= len(s.text) {
		return 0, fmt.Errorf("%w: a value is missing", ErrAccountMCPMalformed)
	}
	switch s.text[s.at] {
	case '"':
		if _, err := s.scanString(); err != nil {
			return 0, err
		}
		return s.at, nil
	case '{':
		s.at++
		s.skipSpace()
		if s.at < len(s.text) && s.text[s.at] == '}' {
			s.at++
			return s.at, nil
		}
		for {
			s.skipSpace()
			if _, err := s.scanString(); err != nil {
				return 0, err
			}
			s.skipSpace()
			if s.at >= len(s.text) || s.text[s.at] != ':' {
				return 0, fmt.Errorf("%w: a member has no value", ErrAccountMCPMalformed)
			}
			s.at++
			if _, err := s.skipValue(); err != nil {
				return 0, err
			}
			s.skipSpace()
			if s.at >= len(s.text) {
				return 0, fmt.Errorf("%w: an object is not closed", ErrAccountMCPMalformed)
			}
			switch s.text[s.at] {
			case ',':
				s.at++
			case '}':
				s.at++
				return s.at, nil
			default:
				return 0, fmt.Errorf("%w: an object holds %q between its members", ErrAccountMCPMalformed, s.text[s.at])
			}
		}
	case '[':
		s.at++
		s.skipSpace()
		if s.at < len(s.text) && s.text[s.at] == ']' {
			s.at++
			return s.at, nil
		}
		for {
			if _, err := s.skipValue(); err != nil {
				return 0, err
			}
			s.skipSpace()
			if s.at >= len(s.text) {
				return 0, fmt.Errorf("%w: an array is not closed", ErrAccountMCPMalformed)
			}
			switch s.text[s.at] {
			case ',':
				s.at++
			case ']':
				s.at++
				return s.at, nil
			default:
				return 0, fmt.Errorf("%w: an array holds %q between its values", ErrAccountMCPMalformed, s.text[s.at])
			}
		}
	default:
		start := s.at
		for s.at < len(s.text) {
			switch s.text[s.at] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				if s.at == start {
					return 0, fmt.Errorf("%w: a value is missing at offset %d", ErrAccountMCPMalformed, s.at)
				}
				return s.at, nil
			default:
				s.at++
			}
		}
		if s.at == start {
			return 0, fmt.Errorf("%w: a value is missing at offset %d", ErrAccountMCPMalformed, s.at)
		}
		return s.at, nil
	}
}

// jsonMemberSpan is one member of the object that holds the MCP servers of an
// account, with the bytes it owns: the spacing that comes before its key, the
// value, and the comma that follows the value when another member comes after.
type jsonMemberSpan struct {
	name     string
	wsStart  int
	valueEnd int
	commaPos int
}

// pruneMCPJSONText drops the servers of drop from the mcpServers object of a
// Claude Code settings.json or .mcp.json and returns the text that is left. A
// text without a duplicate is returned as it was, which a caller reads as
// "nothing to write".
//
// Only the bytes of the members that are dropped are cut out, with the comma
// that separates them from the member before or after them, so every other
// byte of the file, its spacing and its line endings included, is the byte it
// was. The text that comes out is parsed before it is returned: a file that
// would not read is refused instead of written.
func pruneMCPJSONText(text string, drop map[string]struct{}) (string, []string, error) {
	if !json.Valid([]byte(text)) {
		return "", nil, fmt.Errorf("%w: the file is not JSON", ErrAccountMCPMalformed)
	}
	sc := &jsonTextScanner{text: text}
	sc.skipSpace()
	if sc.at >= len(text) || text[sc.at] != '{' {
		return "", nil, fmt.Errorf("%w: the file holds no JSON object", ErrAccountMCPMalformed)
	}
	sc.at++
	mcpStart, seen := -1, 0
	for {
		sc.skipSpace()
		if sc.at < len(text) && text[sc.at] == '}' {
			break
		}
		key, err := sc.scanString()
		if err != nil {
			return "", nil, err
		}
		sc.skipSpace()
		if sc.at >= len(text) || text[sc.at] != ':' {
			return "", nil, fmt.Errorf("%w: a member has no value", ErrAccountMCPMalformed)
		}
		sc.at++
		sc.skipSpace()
		valueStart := sc.at
		if _, err := sc.skipValue(); err != nil {
			return "", nil, err
		}
		if key == "mcpServers" && valueStart < len(text) && text[valueStart] == '{' {
			seen++
			mcpStart = valueStart
		}
		sc.skipSpace()
		if sc.at < len(text) && text[sc.at] == ',' {
			sc.at++
			continue
		}
		break
	}
	switch {
	case seen == 0:
		return text, nil, nil
	case seen > 1:
		return "", nil, fmt.Errorf("%w: the file names mcpServers more than once", ErrAccountMCPMalformed)
	}
	inner := &jsonTextScanner{text: text, at: mcpStart + 1}
	var members []jsonMemberSpan
	wsStart := inner.at
	for {
		inner.skipSpace()
		if inner.at < len(text) && text[inner.at] == '}' {
			break
		}
		name, err := inner.scanString()
		if err != nil {
			return "", nil, err
		}
		inner.skipSpace()
		if inner.at >= len(text) || text[inner.at] != ':' {
			return "", nil, fmt.Errorf("%w: a server has no value", ErrAccountMCPMalformed)
		}
		inner.at++
		valueEnd, err := inner.skipValue()
		if err != nil {
			return "", nil, err
		}
		probe := &jsonTextScanner{text: text, at: valueEnd}
		probe.skipSpace()
		commaPos := -1
		if probe.at < len(text) && text[probe.at] == ',' {
			commaPos = probe.at
		}
		members = append(members, jsonMemberSpan{name: name, wsStart: wsStart, valueEnd: valueEnd, commaPos: commaPos})
		if commaPos < 0 {
			break
		}
		wsStart = commaPos + 1
		inner.at = commaPos + 1
	}
	dropped := make([]bool, len(members))
	var removed []string
	for i, member := range members {
		if shouldPruneMCPServer(member.name, drop) {
			dropped[i] = true
			removed = append(removed, member.name)
		}
	}
	if len(removed) == 0 {
		return text, nil, nil
	}
	cuts := make([][2]int, 0, len(removed)+1)
	for i, member := range members {
		if !dropped[i] {
			continue
		}
		if member.commaPos >= 0 {
			cuts = append(cuts, [2]int{member.wsStart, member.commaPos + 1})
			continue
		}
		// The last member has no comma of its own: the comma of the kept member
		// before it would be left standing alone at the end of the object. That
		// member may sit further back, since the members right before this one
		// can be dropped as well, so walk back over all of them.
		cuts = append(cuts, [2]int{member.wsStart, member.valueEnd})
		prev := i - 1
		for prev >= 0 && dropped[prev] {
			prev--
		}
		if prev >= 0 && members[prev].commaPos >= 0 {
			cuts = append(cuts, [2]int{members[prev].commaPos, members[prev].commaPos + 1})
		}
	}
	sort.Slice(cuts, func(a, b int) bool { return cuts[a][0] < cuts[b][0] })
	var b strings.Builder
	kept := 0
	for _, cut := range cuts {
		if cut[0] < kept {
			continue
		}
		b.WriteString(text[kept:cut[0]])
		kept = cut[1]
	}
	b.WriteString(text[kept:])
	updated := b.String()
	if !json.Valid([]byte(updated)) {
		return "", nil, fmt.Errorf("%w: dropping the duplicate servers would leave the file unreadable", ErrAccountMCPMalformed)
	}
	return updated, removed, nil
}
