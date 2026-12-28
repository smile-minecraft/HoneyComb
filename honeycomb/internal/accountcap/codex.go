package accountcap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Codex keeps its sign-in, the lock that guards it and the cache of the models
// the account may use in the folder CODEX_HOME names. An account is such a
// folder, and a host that starts an isolated Codex with one of them must know
// that these files are the account's own and nobody else's.
var codexPrivateEntries = []string{
	// auth.json holds the credential of the sign-in of the account.
	"auth.json",
	// auth.lock is the lock the writers of auth.json take.
	"auth.lock",
	// models_cache.json is the model list the account fetched for itself.
	"models_cache.json",
}

// CodexPrivateEntries returns the names of the private files of a Codex home,
// relative to it. The result is a copy.
func CodexPrivateEntries() []string {
	return slices.Clone(codexPrivateEntries)
}

// ErrCodexPrivateSymlink reports a private file of a Codex home that is a
// symbolic link. A link would let a file of the host answer for the account, or
// let the account write into a file of the host, so an isolated Codex is not
// started on such a folder at all.
var ErrCodexPrivateSymlink = errors.New("accountcap: codex private entry is a symbolic link")

// ValidateCodexPrivateEntries refuses a Codex home whose private files are
// symbolic links.
//
// A file that is not there yet is allowed: an account that was just added has
// not signed in, so it has no auth.json, no auth.lock and no model cache. Only
// a file that is there and is a link is refused, and the check is made on the
// entry itself with Lstat, so a link is seen as a link and never followed.
func ValidateCodexPrivateEntries(codexHome string) error {
	if strings.TrimSpace(codexHome) == "" {
		return errors.New("accountcap: codex home is empty")
	}
	for _, name := range codexPrivateEntries {
		path := filepath.Join(codexHome, name)
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("accountcap: inspect codex private entry %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrCodexPrivateSymlink, path)
		}
	}
	return nil
}

// The block of a Codex config.toml that HoneyComb owns. Everything between the
// two markers belongs to HoneyComb and is replaced or removed as one thing;
// everything outside them belongs to the person and is left as it was.
const (
	codexManagedMCPBegin   = "# BEGIN HONEYCOMB MANAGED MCP"
	codexManagedMCPEnd     = "# END HONEYCOMB MANAGED MCP"
	codexManagedMCPSection = "[mcp_servers.honeycomb]"
)

// The file HoneyComb edits in a Codex home, and the modes it uses for it. The
// file is only readable by the person whose account it is, because a Codex home
// holds the sign-in beside its configuration.
const (
	codexConfigFileName = "config.toml"
	codexConfigFileMode = 0o600
	codexHomeDirMode    = 0o700
)

// ErrCodexManagedBlock reports a config.toml whose HoneyComb block is damaged:
// a beginning without an end, an end without a beginning, or more than one of
// either. HoneyComb will not guess which lines it wrote, so nothing is edited.
var ErrCodexManagedBlock = errors.New("accountcap: codex config.toml managed MCP block is malformed")

// ErrCodexMCPConfigConflict reports a config.toml that already names
// [mcp_servers.honeycomb] of its own, outside the block HoneyComb owns. Two
// tables of one name would make the file invalid TOML and codex would read none
// of it, so the edit is refused instead of overwriting what the person wrote.
var ErrCodexMCPConfigConflict = errors.New("accountcap: codex config.toml declares [mcp_servers.honeycomb] outside the managed block")

// ErrCodexMCPEntrySecret reports an MCP entry that could carry a credential or
// reach a server over the network. The entry HoneyComb writes is stdio only and
// holds no secret: the broker is reached through the environment the host sets,
// and codex-acp drops HTTP MCP servers anyway, so an entry that names a URL or a
// token would either do nothing or put a secret in a file on disk.
var ErrCodexMCPEntrySecret = errors.New("accountcap: codex mcp entry carries a credential or a URL")

// codexSecretMarkers are the words a credential travels under in an argument of
// a command line. A value that holds one of them is refused: the one entry
// HoneyComb writes is a program and its subcommand, and neither holds a secret.
var codexSecretMarkers = []string{
	"token",
	"secret",
	"password",
	"passwd",
	"api_key",
	"api-key",
	"apikey",
	"credential",
	"authorization",
	"bearer",
	"oauth",
	"private_key",
	"privatekey",
}

// CodexMCPEntry is the one MCP server HoneyComb adds to the config.toml of a
// Codex home: the stdio command that reaches the capability broker.
//
// It holds a program and its arguments and nothing else. There is no field for
// an environment, a header, a URL or a credential, and a value that looks like
// one of them is refused, so no secret can be written into the configuration of
// an account even by mistake.
type CodexMCPEntry struct {
	// Command is the program codex starts.
	Command string
	// Args are the arguments it is started with.
	Args []string
}

// validate refuses an entry that HoneyComb must not write into a config.toml.
func (e CodexMCPEntry) validate() error {
	if strings.TrimSpace(e.Command) == "" {
		return errors.New("accountcap: codex mcp entry has no command")
	}
	for _, value := range append([]string{e.Command}, e.Args...) {
		if value == "" {
			return errors.New("accountcap: codex mcp entry holds an empty value")
		}
		for _, r := range value {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("%w: a value holds a control character", ErrCodexMCPEntrySecret)
			}
		}
		if strings.Contains(value, "://") {
			return fmt.Errorf("%w: a value is a URL", ErrCodexMCPEntrySecret)
		}
		lower := strings.ToLower(value)
		for _, marker := range codexSecretMarkers {
			if strings.Contains(lower, marker) {
				return fmt.Errorf("%w: a value holds %q", ErrCodexMCPEntrySecret, marker)
			}
		}
	}
	return nil
}

// SyncCodexMCPConfig makes the config.toml of codexHome carry the one stdio MCP
// server HoneyComb adds, inside the block HoneyComb owns, and leaves the rest
// of the file exactly as it was: the sections of the person, their comments,
// their order, their spacing and their line endings.
//
// Calling it again with the same entry changes nothing on disk, and calling it
// with another entry replaces the block in place, so a config.toml never holds
// two of them. The file is written through a temp file in the same folder that
// is synced before it is renamed into place: a reader sees the file it was or
// the whole of the new one, and a crash in the middle leaves the old one.
func SyncCodexMCPConfig(codexHome string, entry CodexMCPEntry) error {
	if strings.TrimSpace(codexHome) == "" {
		return errors.New("accountcap: codex home is empty")
	}
	if err := entry.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(codexHome, codexHomeDirMode); err != nil {
		return fmt.Errorf("accountcap: create codex home: %w", err)
	}
	path := filepath.Join(codexHome, codexConfigFileName)
	existing, err := readOptionalFile(path)
	if err != nil {
		return err
	}
	lines := splitTextLines(existing)
	start, end, found, err := managedBlockSpan(lines)
	if err != nil {
		return fmt.Errorf("%w: %s", err, path)
	}
	if hasUnmanagedHoneycombTable(lines, start, end) {
		return fmt.Errorf("%w: %s", ErrCodexMCPConfigConflict, path)
	}
	term := textLineTerm(lines)
	block := renderCodexMCPBlock(entry, term)
	var updated []textLine
	if found {
		updated = make([]textLine, 0, len(lines)-(end-start+1)+len(block))
		updated = append(updated, lines[:start]...)
		updated = append(updated, block...)
		updated = append(updated, lines[end+1:]...)
	} else {
		updated = slices.Clone(lines)
		if n := len(updated); n > 0 && updated[n-1].term == "" {
			// The file ended without a line ending: the block needs one of its
			// own to begin on a line of its own.
			updated[n-1].term = term
		}
		updated = append(updated, block...)
	}
	content := joinTextLines(updated)
	if content == existing {
		return nil
	}
	if err := writeFileAtomic(path, []byte(content), codexConfigFileMode); err != nil {
		return fmt.Errorf("accountcap: write %s: %w", path, err)
	}
	return nil
}

// RemoveCodexMCPConfig takes the block HoneyComb owns out of the config.toml of
// codexHome and leaves everything else as it was. A file that holds nothing but
// that block is removed with it, so a home that never had a config.toml has none
// again.
//
// A home without a config.toml, or a config.toml without the block, is already
// what this function makes, so nothing is written and no error is returned.
func RemoveCodexMCPConfig(codexHome string) error {
	if strings.TrimSpace(codexHome) == "" {
		return errors.New("accountcap: codex home is empty")
	}
	path := filepath.Join(codexHome, codexConfigFileName)
	existing, err := readOptionalFile(path)
	if err != nil {
		return err
	}
	lines := splitTextLines(existing)
	start, end, found, err := managedBlockSpan(lines)
	if err != nil {
		return fmt.Errorf("%w: %s", err, path)
	}
	if !found {
		return nil
	}
	remaining := make([]textLine, 0, len(lines)-(end-start+1))
	remaining = append(remaining, lines[:start]...)
	remaining = append(remaining, lines[end+1:]...)
	if !hasTextContent(remaining) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("accountcap: remove %s: %w", path, err)
		}
		return nil
	}
	content := joinTextLines(remaining)
	if content == existing {
		return nil
	}
	if err := writeFileAtomic(path, []byte(content), codexConfigFileMode); err != nil {
		return fmt.Errorf("accountcap: write %s: %w", path, err)
	}
	return nil
}

// textLine is one line of a text together with the line ending it was written
// with, so a file that uses CRLF keeps using it after HoneyComb edited it.
type textLine struct {
	text string
	term string
}

// splitTextLines cuts text into its lines. The last line has no ending when the
// text did not end with one.
func splitTextLines(text string) []textLine {
	if text == "" {
		return nil
	}
	lines := make([]textLine, 0, strings.Count(text, "\n")+1)
	for len(text) > 0 {
		nl := strings.IndexByte(text, '\n')
		if nl < 0 {
			lines = append(lines, textLine{text: text})
			break
		}
		line, term := text[:nl], "\n"
		if strings.HasSuffix(line, "\r") {
			line, term = line[:len(line)-1], "\r\n"
		}
		lines = append(lines, textLine{text: line, term: term})
		text = text[nl+1:]
	}
	return lines
}

// joinTextLines is the inverse of splitTextLines.
func joinTextLines(lines []textLine) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line.text)
		b.WriteString(line.term)
	}
	return b.String()
}

// textLineTerm is the line ending a text is written with, which is the one the
// lines HoneyComb adds use as well. A text without a line ending yet gets the
// one of every file HoneyComb writes.
func textLineTerm(lines []textLine) string {
	for _, line := range lines {
		if line.term != "" {
			return line.term
		}
	}
	return "\n"
}

// managedBlockSpan finds the lines HoneyComb owns. It reports the index of the
// beginning and the end marker, and whether the block is there at all.
//
// A marker that stands alone, or a second one, is damage HoneyComb will not
// guess its way out of: the file is reported and left alone.
func managedBlockSpan(lines []textLine) (start, end int, found bool, err error) {
	start, end = -1, -1
	for i, line := range lines {
		switch strings.TrimSpace(line.text) {
		case codexManagedMCPBegin:
			if start >= 0 {
				return 0, 0, false, fmt.Errorf("%w: more than one %q", ErrCodexManagedBlock, codexManagedMCPBegin)
			}
			start = i
		case codexManagedMCPEnd:
			if start < 0 {
				return 0, 0, false, fmt.Errorf("%w: %q without %q", ErrCodexManagedBlock, codexManagedMCPEnd, codexManagedMCPBegin)
			}
			if end >= 0 {
				return 0, 0, false, fmt.Errorf("%w: more than one %q", ErrCodexManagedBlock, codexManagedMCPEnd)
			}
			end = i
		}
	}
	if start < 0 {
		return 0, 0, false, nil
	}
	if end < 0 {
		return 0, 0, false, fmt.Errorf("%w: %q without %q", ErrCodexManagedBlock, codexManagedMCPBegin, codexManagedMCPEnd)
	}
	return start, end, true, nil
}

// hasUnmanagedHoneycombTable reports a [mcp_servers.honeycomb] table of the
// person's own, written outside the block HoneyComb owns. The block spans the
// lines start through end when found is true; a caller that found no block
// passes -1 for both.
func hasUnmanagedHoneycombTable(lines []textLine, start, end int) bool {
	for i, line := range lines {
		if start >= 0 && i >= start && i <= end {
			continue
		}
		header := strings.TrimSpace(line.text)
		if !strings.HasPrefix(header, "[") {
			continue
		}
		if cut := strings.IndexByte(header, '#'); cut >= 0 {
			header = strings.TrimSpace(header[:cut])
		}
		// A table is one bracket, an array of tables is two: both are cut down
		// to the name inside them, with the spacing TOML allows taken out.
		header = strings.Trim(header, "[]")
		header = strings.NewReplacer(" ", "", "\\t", "").Replace(header)
		if header == "mcp_servers.honeycomb" || strings.HasPrefix(header, "mcp_servers.honeycomb.") {
			return true
		}
	}
	return false
}

// hasTextContent reports whether any line of lines holds something other than
// spacing.
func hasTextContent(lines []textLine) bool {
	for _, line := range lines {
		if strings.TrimSpace(line.text) != "" {
			return true
		}
	}
	return false
}

// renderCodexMCPBlock renders the lines HoneyComb owns for entry.
func renderCodexMCPBlock(entry CodexMCPEntry, term string) []textLine {
	args := make([]string, 0, len(entry.Args))
	for _, arg := range entry.Args {
		args = append(args, tomlString(arg))
	}
	lines := []string{
		codexManagedMCPBegin,
		codexManagedMCPSection,
		"command = " + tomlString(entry.Command),
		"args = [" + strings.Join(args, ", ") + "]",
		codexManagedMCPEnd,
	}
	block := make([]textLine, 0, len(lines))
	for _, line := range lines {
		block = append(block, textLine{text: line, term: term})
	}
	return block
}

// tomlString renders value as the basic string of TOML. The two characters a
// basic string cannot hold as they are are escaped; a control character never
// reaches this point, because the entry was refused before.
func tomlString(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString("\\" + "\"")
		case '\\':
			b.WriteString("\\\\")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// readOptionalFile reads a file that may not be there yet. A file that is not
// there reads as the empty text, which is what every caller wants: a config that
// was never written holds nothing to keep.
func readOptionalFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("accountcap: read %s: %w", path, err)
	}
	return string(data), nil
}

// writeFileAtomic writes content to path through a temp file in the same folder.
// The bytes are on disk and synced before the name points at them, so a reader
// of the file sees the file it was or the whole of the new one, and a crash in
// the middle leaves the old file where it was.
func writeFileAtomic(path string, content []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	renamed = true
	return nil
}
