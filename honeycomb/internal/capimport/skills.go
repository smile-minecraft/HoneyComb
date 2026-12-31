package capimport

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
)

// Skill scan limits. Both are hard caps: a scan never descends deeper than
// MaxSkillDepth directory levels below a root and never visits more than
// MaxSkillEntries directory entries across every root of one call.
const (
	// MaxSkillDepth is the deepest level, relative to a skill root, that is
	// scanned for SKILL.md files.
	MaxSkillDepth = 6
	// MaxSkillEntries caps how many directory entries one scan visits.
	MaxSkillEntries = 8192
)

// maxSkillFileBytes caps how large a single SKILL.md may be before it is
// reported as invalid instead of being read into memory.
const maxSkillFileBytes = 1 << 20

// skillScanLimits lets tests exercise the depth and entry caps without building
// a huge tree.
type skillScanLimits struct {
	depth   int
	entries int
}

// defaultSkillScanLimits applies the published caps.
var defaultSkillScanLimits = skillScanLimits{depth: MaxSkillDepth, entries: MaxSkillEntries}

// SkillCandidate is one SKILL.md file discovered in a skill root.
type SkillCandidate struct {
	// Name is the frontmatter name, falling back to the containing directory.
	Name string `json:"name"`
	// Description is the frontmatter description.
	Description string `json:"description,omitempty"`
	// Path is the SKILL.md file that declared the skill.
	Path string `json:"path"`
	// Root is the skill root the file was found under.
	Root string `json:"root"`
	// Source is the root reference the skill came from.
	Source SourceRef `json:"source"`
	// Status is ready, or invalid when the file could not be read or its
	// frontmatter is malformed.
	Status Status `json:"status"`
	// Problem explains StatusInvalid.
	Problem string `json:"problem,omitempty"`
}

// SkillScanResult is the outcome of scanning skill roots.
type SkillScanResult struct {
	// Skills holds one candidate per SKILL.md file, ordered by name then path.
	Skills []SkillCandidate `json:"skills"`
	// Conflicts lists duplicate sources and name collisions.
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// Skipped explains every path that was not scanned, such as a symlink or an
	// unreadable directory.
	Skipped []string `json:"skipped,omitempty"`
	// RootsScanned counts the skill roots that existed and were walked.
	RootsScanned int `json:"rootsScanned"`
	// EntriesVisited counts the directory entries the scan looked at.
	EntriesVisited int `json:"entriesVisited"`
	// Truncated reports that the entry cap stopped the scan early.
	Truncated bool `json:"truncated,omitempty"`
}

// DefaultSkillRoots returns the conventional per-user skill directories of the
// supported agent CLIs under homeDir. It only builds paths: nothing is read from
// disk, and homeDir is always injected by the caller so the real user home is
// never touched. An empty homeDir yields no roots rather than paths relative to
// the working directory.
func DefaultSkillRoots(homeDir string) []SourceRoot {
	if strings.TrimSpace(homeDir) == "" {
		return nil
	}
	entries := []struct {
		label string
		path  string
	}{
		{"agents", filepath.Join(homeDir, ".agents", "skills")},
		{"claude", filepath.Join(homeDir, ".claude", "skills")},
		{"codex", filepath.Join(homeDir, ".codex", "skills")},
		{"pi", filepath.Join(homeDir, ".pi", "agent", "skills")},
		{"gemini", filepath.Join(homeDir, ".gemini", "config", "skills")},
	}
	roots := make([]SourceRoot, 0, len(entries))
	for _, entry := range entries {
		roots = append(roots, SourceRoot{Path: entry.path, Format: FormatSkillDir, Label: entry.label})
	}
	return roots
}

// InspectSkills scans every root in read-only mode for SKILL.md files and
// parses the YAML frontmatter name and description. Roots that do not exist are
// skipped. A file that cannot be read or whose frontmatter is malformed becomes
// an invalid candidate instead of an error, and a file reached twice through
// overlapping roots is reported once with a duplicate-source conflict.
func InspectSkills(roots []SourceRoot) SkillScanResult {
	return inspectSkills(roots, defaultSkillScanLimits)
}

// inspectSkills is InspectSkills with injectable caps.
func inspectSkills(roots []SourceRoot, limits skillScanLimits) SkillScanResult {
	result := SkillScanResult{Skills: []SkillCandidate{}}
	visited := 0
	seenPaths := make(map[string]SourceRef)
	firstByName := make(map[string]SourceRef)

	for _, root := range roots {
		if result.Truncated {
			break
		}
		rootPath := strings.TrimSpace(root.Path)
		if rootPath == "" {
			continue
		}
		info, err := os.Stat(rootPath)
		if err != nil {
			if !os.IsNotExist(err) {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", rootPath, err))
			}
			continue
		}
		if !info.IsDir() {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: not a directory", rootPath))
			continue
		}
		rootAbs, err := filepath.Abs(rootPath)
		if err != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", rootPath, err))
			continue
		}
		result.RootsScanned++

		format := root.Format
		if format == "" {
			format = FormatSkillDir
		}
		walkErr := filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", path, err))
				return nil
			}
			if visited >= limits.entries {
				result.Truncated = true
				return fs.SkipAll
			}
			visited++

			rel, relErr := filepath.Rel(rootAbs, path)
			if relErr != nil {
				return nil
			}
			// A file sits as many levels below the root as it has parent
			// directories; a directory is one level deeper than its own parent.
			levels := strings.Count(filepath.ToSlash(rel), "/")
			if entry.IsDir() {
				if path != rootAbs && strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
				if path != rootAbs && levels+1 > limits.depth {
					return fs.SkipDir
				}
				return nil
			}
			if levels > limits.depth {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if strings.EqualFold(entry.Name(), "SKILL.md") {
					result.Skipped = append(result.Skipped, fmt.Sprintf("%s: symlinks are not followed", path))
				}
				return nil
			}
			if !strings.EqualFold(entry.Name(), "SKILL.md") {
				return nil
			}

			source := SourceRef{Format: format, Path: path, Label: root.Label}
			if first, duplicate := seenPaths[path]; duplicate {
				result.Conflicts = append(result.Conflicts, Conflict{
					Kind:    ConflictDuplicateSource,
					Subject: first.Path,
					Detail:  "skill file reached through more than one scan root",
					Sources: []SourceRef{first, source},
				})
				return nil
			}
			seenPaths[path] = source

			candidate := readSkill(path, rootAbs, source)
			result.Skills = append(result.Skills, candidate)
			if candidate.Status == StatusInvalid {
				return nil
			}
			if first, collision := firstByName[candidate.Name]; collision {
				result.Conflicts = append(result.Conflicts, Conflict{
					Kind:    ConflictNameCollision,
					Subject: candidate.Name,
					Detail:  fmt.Sprintf("skill name declared by %s and %s", first.Path, path),
					Sources: []SourceRef{first, source},
				})
				return nil
			}
			firstByName[candidate.Name] = source
			return nil
		})
		if walkErr != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", rootAbs, walkErr))
		}
	}

	result.EntriesVisited = visited
	sort.SliceStable(result.Skills, func(i, j int) bool {
		if result.Skills[i].Name != result.Skills[j].Name {
			return result.Skills[i].Name < result.Skills[j].Name
		}
		return result.Skills[i].Path < result.Skills[j].Path
	})
	return result
}

// readSkill parses one SKILL.md file. The skill name falls back to the
// containing directory when the frontmatter has no name, which is the
// convention every supported skill root uses.
func readSkill(path, root string, source SourceRef) SkillCandidate {
	// The containing directory always names the candidate, so an invalid file is
	// still identifiable in a report.
	candidate := SkillCandidate{Path: path, Root: root, Source: source, Name: filepath.Base(filepath.Dir(path))}
	info, err := os.Stat(path)
	if err != nil {
		candidate.Status = StatusInvalid
		candidate.Problem = err.Error()
		return candidate
	}
	if !info.Mode().IsRegular() {
		candidate.Status = StatusInvalid
		candidate.Problem = "not a regular file"
		return candidate
	}
	if info.Size() > maxSkillFileBytes {
		candidate.Status = StatusInvalid
		candidate.Problem = fmt.Sprintf("exceeds %d bytes", maxSkillFileBytes)
		return candidate
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		candidate.Status = StatusInvalid
		candidate.Problem = err.Error()
		return candidate
	}
	name, description, err := parseSkillFrontMatter(string(raw))
	if err != nil {
		candidate.Status = StatusInvalid
		candidate.Problem = err.Error()
		return candidate
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(filepath.Dir(path))
	}
	name = strings.TrimSpace(name)
	candidate.Name = name
	candidate.Description = description
	// The name becomes a folder in the canonical store and in every account, so
	// a name the placement engine would refuse is reported here instead of
	// being offered as ready and failing at apply time.
	if err := skillplacement.ValidateSkillName(name); err != nil {
		candidate.Status = StatusInvalid
		candidate.Problem = fmt.Sprintf("skill name %v", err)
		return candidate
	}
	candidate.Status = StatusReady
	return candidate
}

// parseSkillFrontMatter reads the YAML frontmatter subset a SKILL.md may
// declare. A file without a frontmatter block is valid and simply has no name
// or description. Folded and literal block scalars are supported because real
// skill files use them for long descriptions.
func parseSkillFrontMatter(content string) (name, description string, err error) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", nil
	}
	rest := strings.TrimPrefix(normalized, "---\n")
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		return "", "", nil
	}
	lines, err := frontMatterLines(rest)
	if err != nil {
		return "", "", err
	}
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		if indentWidth(raw) > 0 {
			// A nested block belongs to the key above it, so a name below
			// metadata is not the name of the skill.
			continue
		}
		line := strings.TrimSpace(stripYAMLComment(raw))
		if line == "" || strings.HasPrefix(line, "-") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return "", "", fmt.Errorf("frontmatter line %d: expected key: value", i+1)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if _, fold, isBlock := blockScalar(value); isBlock {
			collected, consumed := collectBlockScalar(lines[i+1:], indentWidth(raw), fold)
			i += consumed
			value = collected
		}
		switch key {
		case "name":
			name = unquoteYAML(value)
		case "description":
			description = unquoteYAML(value)
		}
	}
	return name, description, nil
}

// frontMatterLines returns the lines of the frontmatter block of a document
// whose opening fence has already been consumed. The block ends at the first
// line that is a closing fence of its own: a line holding nothing but three
// dashes. A description that contains a dash line therefore stays inside the
// block instead of ending it early.
func frontMatterLines(rest string) ([]string, error) {
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		if strings.TrimRight(line, " \t") == "---" {
			return lines[:i], nil
		}
	}
	return nil, errors.New("unterminated frontmatter block")
}

// blockScalar reports whether value opens a YAML block scalar and whether the
// lines are folded into one line.
func blockScalar(value string) (head byte, fold, ok bool) {
	if value == "" {
		return 0, false, false
	}
	head = value[0]
	if head != '|' && head != '>' {
		return 0, false, false
	}
	if strings.Trim(value[1:], "+-") != "" {
		return 0, false, false
	}
	return head, head == '>', true
}

// indentWidth counts the leading spaces and tabs of a line.
func indentWidth(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// collectBlockScalar gathers the indented lines of a block scalar and reports
// how many input lines it consumed.
func collectBlockScalar(lines []string, parentIndent int, fold bool) (string, int) {
	var collected []string
	consumed := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			collected = append(collected, "")
			consumed++
			continue
		}
		if indentWidth(line) <= parentIndent {
			break
		}
		collected = append(collected, strings.TrimSpace(line))
		consumed++
	}
	for len(collected) > 0 && collected[len(collected)-1] == "" {
		collected = collected[:len(collected)-1]
	}
	separator := "\n"
	if fold {
		separator = " "
	}
	return strings.Join(collected, separator), consumed
}

// stripYAMLComment removes a trailing # comment that is outside of a quote.
func stripYAMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\x27':
			quote = ch
		case '#':
			return line[:i]
		}
	}
	return line
}

// unquoteYAML removes a matching pair of single or double quotes.
func unquoteYAML(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 2 {
		return value
	}
	if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\x27' && value[len(value)-1] == '\x27') {
		return value[1 : len(value)-1]
	}
	return value
}
