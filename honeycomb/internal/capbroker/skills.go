package capbroker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// IndexTokenBudget is the hard budget for a compiled skill index. The compiler
// never emits an index estimated above this many tokens, which keeps the
// injected catalog strictly below 500 tokens.
const IndexTokenBudget = 499

// maxSkillFileBytes caps how large a single skill file may be.
const maxSkillFileBytes = 1 << 20

// maxSkillScanDepth and maxSkillScanEntries bound how deep and how wide a single
// source directory may be. They mirror the canonical skill placement limits, so
// a source that an agent cannot have placed can also never stall the compiler.
const (
	maxSkillScanDepth   = skillplacement.MaxScanDepth
	maxSkillScanEntries = skillplacement.MaxScanEntries
)

// Errors reported by the skill compiler.
var (
	// ErrSkillNotFound is returned when no indexed skill matches.
	ErrSkillNotFound = errors.New("capbroker: skill not found")
	// ErrSkillNameInvalid is returned for a name that is not a safe identifier.
	ErrSkillNameInvalid = errors.New("capbroker: invalid skill name")
	// ErrSkillPathEscape is returned when a skill path leaves its source root.
	ErrSkillPathEscape = errors.New("capbroker: skill path escapes its source root")
)

// SkillSource is one directory that holds skill markdown files and the
// knowledge layer its skills belong to.
type SkillSource struct {
	Root  string
	Layer protocol.KnowledgeLayer
}

// DefaultSkillLayerOrder lists layers from least to most specific. A skill name
// present in several layers resolves to the most specific one.
func layerRank(layer protocol.KnowledgeLayer) int {
	switch layer {
	case protocol.KnowledgeLayerProject:
		return 3
	case protocol.KnowledgeLayerDomain:
		return 2
	case protocol.KnowledgeLayerGlobal:
		return 1
	default:
		return 0
	}
}

// DefaultSkillSources resolves the layered skill directories for a domain and
// project. Configured paths come first at the global layer, followed by the
// conventional ~/.honeycomb layout: global skills, domain skills, and project
// skills. Directories that do not exist are skipped during a scan.
func DefaultSkillSources(cfg SkillsConfig, baseDir, domainID, projectID string) ([]SkillSource, error) {
	sources := make([]SkillSource, 0, len(cfg.Paths)+3)
	for _, path := range cfg.Paths {
		expanded, err := expandPath(path)
		if err != nil {
			return nil, err
		}
		sources = append(sources, SkillSource{Root: expanded, Layer: protocol.KnowledgeLayerGlobal})
	}
	if strings.TrimSpace(baseDir) != "" {
		sources = append(sources, SkillSource{
			Root:  filepath.Join(baseDir, ".honeycomb", "skills"),
			Layer: protocol.KnowledgeLayerGlobal,
		})
		if strings.TrimSpace(domainID) != "" {
			sources = append(sources, SkillSource{
				Root:  filepath.Join(baseDir, ".honeycomb", "domains", domainID, "skills"),
				Layer: protocol.KnowledgeLayerDomain,
			})
		}
		if strings.TrimSpace(projectID) != "" {
			sources = append(sources, SkillSource{
				Root:  filepath.Join(baseDir, ".honeycomb", "projects", projectID, "skills"),
				Layer: protocol.KnowledgeLayerProject,
			})
		}
	}
	return sources, nil
}

func expandPath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("capbroker: skill path is empty")
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("capbroker: resolve home directory: %w", err)
		}
		return filepath.Join(home, strings.TrimPrefix(trimmed, "~")), nil
	}
	return trimmed, nil
}

// SkillCompiler scans skill directories and compiles per-session catalogs.
type SkillCompiler struct {
	mu       sync.RWMutex
	sources  []SkillSource
	budget   int64
	estimate func(string) int64
	builtins []*compiledSkill
	compiled []*compiledSkill
	scanned  bool
}

// compiledSkill is one indexed skill: either a file on disk or a builtin whose
// body is compiled into the broker binary.
type compiledSkill struct {
	manifest protocol.SkillManifest
	root     string
	filePath string
	inline   string
	builtin  bool
}

// BuiltinSkill is a skill compiled into the broker binary instead of living in
// a skills directory. A builtin is indexed like a disk skill but always ranks
// below the disk: any file with the same skill name replaces it, so an operator
// can override a builtin without a code change.
type BuiltinSkill struct {
	Name        string
	Description string
	Layer       protocol.KnowledgeLayer
	Triggers    []string
	StackTags   []string
	Roles       []string
	Path        string
	Content     string
}

// WithBuiltinSkills adds builtin skills to the compiled index. A skill that
// fails manifest validation is skipped so one bad builtin can never empty the
// catalog.
func WithBuiltinSkills(skills ...BuiltinSkill) SkillOption {
	return func(c *SkillCompiler) {
		for _, spec := range skills {
			compiled, ok := compileBuiltinSkill(spec, c.estimate)
			if !ok {
				continue
			}
			c.builtins = append(c.builtins, compiled)
		}
	}
}

// compileBuiltinSkill turns a BuiltinSkill into an indexed record.
func compileBuiltinSkill(spec BuiltinSkill, estimate func(string) int64) (*compiledSkill, bool) {
	name := strings.TrimSpace(spec.Name)
	if err := validateSkillName(name); err != nil {
		return nil, false
	}
	content := spec.Content
	if strings.TrimSpace(content) == "" || len(content) > maxSkillFileBytes {
		return nil, false
	}
	layer := spec.Layer
	if !layer.IsValid() {
		layer = protocol.KnowledgeLayerGlobal
	}
	path := strings.TrimSpace(spec.Path)
	if path == "" {
		path = "builtin/" + name + ".md"
	}
	manifest := protocol.SkillManifest{
		Name:        name,
		Description: strings.TrimSpace(spec.Description),
		Triggers:    append([]string(nil), spec.Triggers...),
		StackTags:   append([]string(nil), spec.StackTags...),
		Roles:       append([]string(nil), spec.Roles...),
		Path:        path,
		Layer:       layer,
		BodyTokens:  estimate(content),
		LazyLoad:    true,
	}
	if err := manifest.Validate(); err != nil {
		return nil, false
	}
	return &compiledSkill{manifest: manifest, inline: content, builtin: true}, true
}

// SkillOption customizes a SkillCompiler.
type SkillOption func(*SkillCompiler)

// WithIndexTokenBudget overrides the compiled index budget.
func WithIndexTokenBudget(tokens int64) SkillOption {
	return func(c *SkillCompiler) {
		if tokens > 0 {
			c.budget = tokens
		}
	}
}

// WithSkillEstimator overrides the token estimator used for budgets and sizes.
func WithSkillEstimator(fn func(string) int64) SkillOption {
	return func(c *SkillCompiler) {
		if fn != nil {
			c.estimate = fn
		}
	}
}

// NewSkillCompiler builds a compiler over the given sources.
func NewSkillCompiler(sources []SkillSource, opts ...SkillOption) *SkillCompiler {
	c := &SkillCompiler{
		sources:  append([]SkillSource(nil), sources...),
		budget:   IndexTokenBudget,
		estimate: EstimateTokens,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.budget <= 0 {
		c.budget = IndexTokenBudget
	}
	if c.estimate == nil {
		c.estimate = EstimateTokens
	}
	return c
}

// EstimateTokens is the dependency-free token estimate the compiler uses for
// budgets. It is deliberately conservative: four bytes per token.
func EstimateTokens(text string) int64 {
	if text == "" {
		return 0
	}
	return int64((len(text) + 3) / 4)
}

// ScanResult reports one scan pass.
type ScanResult struct {
	// Indexed is the number of skill files that entered the index.
	Indexed int
	// Skipped lists files that were rejected, each with its reason.
	Skipped []string
}

// Scan re-reads every source directory and rebuilds the in-memory index.
func (c *SkillCompiler) Scan() (ScanResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scanLocked(), nil
}

// SetSources replaces the directories the compiler indexes and marks the index
// stale, so the next read rebuilds it from the new list. The list is copied, so
// a caller that keeps changing its own slice never changes the compiler.
func (c *SkillCompiler) SetSources(sources []SkillSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sources = append([]SkillSource(nil), sources...)
	c.scanned = false
}

// Reload re-reads every source directory and rebuilds the in-memory index, so a
// skill a host wrote or removed is served by the next load call without a
// restart. The scan runs under the write lock, so a concurrent read waits for
// the rebuilt index instead of reading a half-rebuilt one. Reload is safe on a
// nil compiler: a host without one has nothing to re-index.
func (c *SkillCompiler) Reload() ScanResult {
	if c == nil {
		return ScanResult{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scanLocked()
}

func (c *SkillCompiler) scanLocked() ScanResult {
	result := ScanResult{}
	compiled := make([]*compiledSkill, 0, len(c.compiled)+len(c.builtins))
	seen := make(map[string]bool, len(c.compiled)+len(c.builtins))
	diskNames := make(map[string]bool, len(c.compiled))
	for _, source := range c.sources {
		root := strings.TrimSpace(source.Root)
		if root == "" {
			continue
		}
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: resolve root: %v", root, err))
			continue
		}
		info, err := os.Stat(rootAbs)
		if err != nil || !info.IsDir() {
			continue
		}
		layer := source.Layer
		if !layer.IsValid() {
			layer = protocol.KnowledgeLayerGlobal
		}
		entries := 0
		walkErr := filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", path, err))
				return nil
			}
			if path != rootAbs {
				entries++
				if entries > maxSkillScanEntries {
					result.Skipped = append(result.Skipped, fmt.Sprintf("%s: scan entry limit (%d) reached", rootAbs, maxSkillScanEntries))
					return fs.SkipAll
				}
				if rel, relErr := filepath.Rel(rootAbs, path); relErr == nil {
					depth := strings.Count(filepath.ToSlash(rel), "/") + 1
					if entry.IsDir() && depth >= maxSkillScanDepth {
						result.Skipped = append(result.Skipped, fmt.Sprintf("%s: scan depth limit (%d) reached", path, maxSkillScanDepth))
						return filepath.SkipDir
					}
					if depth > maxSkillScanDepth {
						result.Skipped = append(result.Skipped, fmt.Sprintf("%s: scan depth limit (%d) reached", path, maxSkillScanDepth))
						return nil
					}
				}
			}
			if entry.Type()&os.ModeSymlink != 0 {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: symlinks are not allowed", path))
				return nil
			}
			if entry.IsDir() {
				if path != rootAbs && strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			defaultName, ok := skillDefaultName(path)
			if !ok {
				return nil
			}
			skill, reason := compileSkillFile(rootAbs, path, defaultName, layer, c.estimate)
			if reason != "" {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %s", path, reason))
				return nil
			}
			if dup := seen[compiledKey(skill.manifest)]; dup {
				result.Skipped = append(result.Skipped, fmt.Sprintf("%s: duplicate skill %q in the same layer", path, skill.manifest.Name))
				return nil
			}
			seen[compiledKey(skill.manifest)] = true
			diskNames[skill.manifest.Name] = true
			compiled = append(compiled, skill)
			result.Indexed++
			return nil
		})
		if walkErr != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", rootAbs, walkErr))
		}
	}
	// Builtins rank below every disk skill: a file with the same skill name wins
	// even when it lives in a different layer.
	for _, skill := range c.builtins {
		if diskNames[skill.manifest.Name] || seen[compiledKey(skill.manifest)] {
			continue
		}
		seen[compiledKey(skill.manifest)] = true
		compiled = append(compiled, skill)
		result.Indexed++
	}
	sort.SliceStable(compiled, func(i, j int) bool {
		if compiled[i].manifest.Name != compiled[j].manifest.Name {
			return compiled[i].manifest.Name < compiled[j].manifest.Name
		}
		return layerRank(compiled[i].manifest.Layer) < layerRank(compiled[j].manifest.Layer)
	})
	c.compiled = compiled
	c.scanned = true
	return result
}

func compiledKey(manifest protocol.SkillManifest) string {
	return string(manifest.Layer) + "|" + manifest.Name
}

// skillDefaultName returns the name a file would take when its frontmatter has
// no name key, and whether the file is a skill candidate at all.
func skillDefaultName(path string) (string, bool) {
	base := filepath.Base(path)
	if !strings.HasSuffix(strings.ToLower(base), ".md") {
		return "", false
	}
	if strings.EqualFold(base, "SKILL.md") {
		return filepath.Base(filepath.Dir(path)), true
	}
	return strings.TrimSuffix(base, filepath.Ext(base)), true
}

func compileSkillFile(root, path, defaultName string, layer protocol.KnowledgeLayer, estimate func(string) int64) (*compiledSkill, string) {
	if err := ensureInsideRoot(root, path); err != nil {
		return nil, err.Error()
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err.Error()
	}
	if !info.Mode().IsRegular() {
		return nil, "not a regular file"
	}
	if info.Size() > maxSkillFileBytes {
		return nil, fmt.Sprintf("exceeds %d bytes", maxSkillFileBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err.Error()
	}
	front, _, err := parseSkillMarkdown(string(raw))
	if err != nil {
		return nil, err.Error()
	}
	name := strings.TrimSpace(front.Name)
	if name == "" {
		name = strings.TrimSpace(defaultName)
	}
	if err := validateSkillName(name); err != nil {
		return nil, err.Error()
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err.Error()
	}
	manifest := protocol.SkillManifest{
		Name:        name,
		Description: strings.TrimSpace(front.Description),
		Triggers:    front.Triggers,
		StackTags:   front.StackTags,
		Roles:       front.Roles,
		Path:        filepath.ToSlash(rel),
		Layer:       layer,
		BodyTokens:  estimate(string(raw)),
		LazyLoad:    true,
	}
	if err := manifest.Validate(); err != nil {
		return nil, err.Error()
	}
	return &compiledSkill{manifest: manifest, root: root, filePath: path}, ""
}

// CompiledIndex is the rendered skill catalog for one session together with its
// token accounting.
type CompiledIndex struct {
	Manifests []protocol.SkillManifest `json:"manifests"`
	Tokens    int64                    `json:"tokens"`
	Budget    int64                    `json:"budget"`
	Truncated bool                     `json:"truncated"`
}

// CompileIndex returns the skill catalog for one session. It is role filtered,
// priority ordered, and hard truncated to the index token budget.
func (c *SkillCompiler) CompileIndex(sess SessionContext) []protocol.SkillManifest {
	return c.CompiledIndex(sess).Manifests
}

// CompiledIndex renders the session catalog and reports its token cost.
func (c *SkillCompiler) CompiledIndex(sess SessionContext) CompiledIndex {
	c.mu.Lock()
	if !c.scanned {
		c.scanLocked()
	}
	snapshot := append([]*compiledSkill(nil), c.compiled...)
	budget := c.budget
	estimate := c.estimate
	c.mu.Unlock()

	haystack := skillHaystack(sess)
	type scored struct {
		skill *compiledSkill
		score int
	}
	candidates := make([]scored, 0, len(snapshot))
	for _, skill := range snapshot {
		if !skillMatchesRole(skill.manifest, sess.Role) {
			continue
		}
		candidates = append(candidates, scored{skill: skill, score: skillScore(skill.manifest, sess.Role, haystack)})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		li, lj := layerRank(candidates[i].skill.manifest.Layer), layerRank(candidates[j].skill.manifest.Layer)
		if li != lj {
			return li > lj
		}
		return candidates[i].skill.manifest.Name < candidates[j].skill.manifest.Name
	})

	out := CompiledIndex{Manifests: make([]protocol.SkillManifest, 0, len(candidates)), Budget: budget}
	used := map[string]bool{}
	for _, candidate := range candidates {
		manifest := candidate.skill.manifest
		if used[manifest.Name] {
			continue
		}
		cost := estimate(renderSkillLine(manifest) + "\n")
		if out.Tokens+cost > budget {
			out.Truncated = true
			break
		}
		out.Tokens += cost
		used[manifest.Name] = true
		out.Manifests = append(out.Manifests, manifest)
	}
	return out
}

func skillHaystack(sess SessionContext) string {
	parts := []string{sess.DomainID, sess.ProjectID, sess.WorkID, sess.Actor}
	parts = append(parts, sess.ScopePaths...)
	return strings.ToLower(strings.Join(parts, " "))
}

func skillMatchesRole(manifest protocol.SkillManifest, role string) bool {
	if len(manifest.Roles) == 0 {
		return true
	}
	for _, allowed := range manifest.Roles {
		if allowed == role {
			return true
		}
	}
	return false
}

// skillScore ranks a skill for one session. A role hit outweighs stack tags,
// which outweigh trigger words.
func skillScore(manifest protocol.SkillManifest, role, haystack string) int {
	score := 0
	if len(manifest.Roles) == 0 {
		score++
	}
	for _, allowed := range manifest.Roles {
		if allowed == role {
			score += 4
			break
		}
	}
	for _, tag := range manifest.StackTags {
		if containsToken(haystack, tag) {
			score += 2
		}
	}
	for _, trigger := range manifest.Triggers {
		if containsToken(haystack, trigger) {
			score++
		}
	}
	return score
}

func containsToken(haystack, needle string) bool {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" {
		return false
	}
	return strings.Contains(haystack, needle)
}

// renderSkillLine renders the one line catalog entry for a skill.
func renderSkillLine(manifest protocol.SkillManifest) string {
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(manifest.Name)
	if manifest.Description != "" {
		b.WriteString(": ")
		b.WriteString(manifest.Description)
	}
	if len(manifest.Triggers) > 0 {
		b.WriteString(" (triggers: ")
		b.WriteString(strings.Join(manifest.Triggers, ", "))
		b.WriteString(")")
	}
	if len(manifest.StackTags) > 0 {
		b.WriteString(" (stack: ")
		b.WriteString(strings.Join(manifest.StackTags, ", "))
		b.WriteString(")")
	}
	return b.String()
}

// LoadSkill returns the full skill file body for a name and layer. An empty
// layer resolves to the most specific layer that provides the skill.
func (c *SkillCompiler) LoadSkill(name string, layer protocol.KnowledgeLayer) (string, error) {
	skill, err := c.locate(name, layer)
	if err != nil {
		return "", err
	}
	return c.loadLocated(skill)
}

// locate resolves a skill name and layer to its indexed record. An empty layer
// resolves to the most specific layer that provides the skill.
func (c *SkillCompiler) locate(name string, layer protocol.KnowledgeLayer) (*compiledSkill, error) {
	if err := validateSkillName(name); err != nil {
		return nil, err
	}
	if layer != "" && !layer.IsValid() {
		return nil, fmt.Errorf("%w: unknown layer %q", ErrSkillNotFound, layer)
	}
	c.mu.Lock()
	if !c.scanned {
		c.scanLocked()
	}
	snapshot := append([]*compiledSkill(nil), c.compiled...)
	c.mu.Unlock()

	var chosen *compiledSkill
	for _, skill := range snapshot {
		if skill.manifest.Name != name {
			continue
		}
		if layer != "" && skill.manifest.Layer != layer {
			continue
		}
		if chosen == nil || layerRank(skill.manifest.Layer) > layerRank(chosen.manifest.Layer) {
			chosen = skill
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("%w: %s", ErrSkillNotFound, name)
	}
	return chosen, nil
}

// loadLocated re-verifies that a skill file stays inside its source root before
// reading it.
func (c *SkillCompiler) loadLocated(skill *compiledSkill) (string, error) {
	if skill.builtin {
		return skill.inline, nil
	}
	if err := ensureInsideRoot(skill.root, skill.filePath); err != nil {
		return "", err
	}
	data, err := readSkillFile(skill.filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// validateSkillName rejects anything that is not a plain identifier, which also
// rejects every path traversal attempt.
func validateSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrSkillNameInvalid)
	}
	if len(name) > 128 {
		return fmt.Errorf("%w: %q is too long", ErrSkillNameInvalid, name)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("%w: %q is not a valid skill name", ErrSkillNameInvalid, name)
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		alnum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
		if alnum || ch == '_' || ch == '-' || ch == '.' {
			continue
		}
		return fmt.Errorf("%w: %q contains %q", ErrSkillNameInvalid, name, string(ch))
	}
	if strings.HasPrefix(name, ".") {
		return fmt.Errorf("%w: %q must not start with a dot", ErrSkillNameInvalid, name)
	}
	return nil
}

// ensureInsideRoot verifies that a skill path stays inside its source root,
// both lexically and after symbolic links are resolved.
func ensureInsideRoot(root, path string) error {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("capbroker: resolve skill root: %w", err)
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("capbroker: resolve skill path: %w", err)
	}
	if !withinRoot(rootAbs, pathAbs) {
		return fmt.Errorf("%w: %s", ErrSkillPathEscape, pathAbs)
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return fmt.Errorf("capbroker: resolve skill root: %w", err)
	}
	resolvedPath, err := filepath.EvalSymlinks(pathAbs)
	if err != nil {
		return fmt.Errorf("capbroker: resolve skill path: %w", err)
	}
	if !withinRoot(resolvedRoot, resolvedPath) {
		return fmt.Errorf("%w: %s", ErrSkillPathEscape, resolvedPath)
	}
	return nil
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func readSkillFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("capbroker: read skill: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("capbroker: %s is not a regular file", filepath.Base(path))
	}
	if info.Size() > maxSkillFileBytes {
		return nil, fmt.Errorf("capbroker: %s exceeds %d bytes", filepath.Base(path), maxSkillFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("capbroker: read skill: %w", err)
	}
	return data, nil
}

// skillFrontmatter is the YAML frontmatter subset a skill file may declare.
type skillFrontmatter struct {
	Name        string
	Description string
	Triggers    []string
	StackTags   []string
	Roles       []string
}

// parseSkillMarkdown splits the YAML frontmatter from the markdown body.
func parseSkillMarkdown(content string) (skillFrontmatter, string, error) {
	var front skillFrontmatter
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return front, normalized, nil
	}
	rest := strings.TrimPrefix(normalized, "---\n")
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		// An empty frontmatter block: the body starts after the closing fence.
		return front, strings.TrimPrefix(rest, "---\n"), nil
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return front, normalized, errors.New("unterminated frontmatter block")
	}
	header := rest[:end]
	body := rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\n")

	currentList := ""
	for i, raw := range strings.Split(header, "\n") {
		line := strings.TrimSpace(stripYAMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "-") {
			item := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(line, "-")))
			switch currentList {
			case "triggers":
				if item != "" {
					front.Triggers = append(front.Triggers, item)
				}
			case "stack_tags":
				if item != "" {
					front.StackTags = append(front.StackTags, item)
				}
			case "roles":
				if item != "" {
					front.Roles = append(front.Roles, item)
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return front, body, fmt.Errorf("frontmatter line %d: expected key: value", i+1)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		currentList = ""
		if value == "" {
			switch key {
			case "triggers", "stack_tags", "roles":
				currentList = key
			}
			continue
		}
		switch key {
		case "name":
			front.Name = unquoteYAML(value)
		case "description":
			front.Description = unquoteYAML(value)
		case "triggers":
			front.Triggers = append(front.Triggers, parseYAMLList(value)...)
		case "stack_tags", "stack-tags", "stacktags":
			front.StackTags = append(front.StackTags, parseYAMLList(value)...)
		case "roles":
			front.Roles = append(front.Roles, parseYAMLList(value)...)
		}
	}
	return front, body, nil
}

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
		case '"', '\'':
			quote = ch
		case '#':
			return line[:i]
		}
	}
	return line
}

func unquoteYAML(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// parseYAMLList accepts both an inline "[a, b]" list and a single scalar.
func parseYAMLList(value string) []string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		if scalar := unquoteYAML(value); scalar != "" {
			return []string{scalar}
		}
		return nil
	}
	inner := strings.TrimSpace(value[1 : len(value)-1])
	if inner == "" {
		return nil
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if item := unquoteYAML(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// GenUIAuthoringSkillName is the name of the builtin GenUI authoring guide.
const GenUIAuthoringSkillName = "genui-authoring"

// genuiAuthoringSkillBody is the builtin guide. It stays short on purpose: the
// index shows one line per skill and the body loads on demand. It carries no
// emoji and no markup so it passes the same authoring rules it teaches.
const genuiAuthoringSkillBody = `# GenUI authoring

Use GenUI when a picture answers faster than prose: a comparison of two or more
options, a decision a human must sign off, a diff preview before a change
lands, or the progress of running work. When a sentence or a short list says it
just as well, stay in plain text. Never render a card to decorate a reply.

Surfaces:
- inline: a short card inside the conversation
- spot_widget: a compact widget pinned near the work
- hex_popover: a detail popover for one work item
- kanban_inspector: the inspector of the kanban board
- ephemeral_surface: a temporary surface that expires, so set ttlSeconds
- notification_action: a notification that carries one action

Contract the host enforces on every render and patch:
- Every clickable action id in the tree (a button or form actionId, and an
  approval approveActionId and rejectActionId) must be listed in
  resolvedActions with the target that handles it: agent_reply,
  approval_decision or ui_navigate. An action id missing from resolvedActions
  is rejected.
- The host overwrites projectId, sessionId, workId, ownerActor and ownerTier
  from the calling session. Naming another project, work item or session is
  denied.
- Roles bound what may be presented: bots present inline cards and spot
  widgets, workers present hex popovers tied to their own work item, reviewers
  present inline review summaries and approval cards, leads present any
  surface.
- You can never sign off an approval. A new approval card starts pending and
  only a human decision handled by the host may move it to approved or rejected.
  A render or patch that sets that status is rejected.
- Keep trees small and literal: text belongs to the node that shows it, props
  belong to the node that reads them, and no raw markup, scripts, inline styles
  or emoji anywhere.

Prefer patch over a full redraw. After the first render, send a nodeId
addressed UIPatch with the baseRevision you were given so the client updates
only what changed; a stale baseRevision is refused and nothing changes. Call
render again only when the artifact is new or the whole presentation changes.
`

// GenUIAuthoringSkill returns the builtin skill that teaches an agent when a
// GenUI artifact beats prose and which contract the presentation tools enforce.
func GenUIAuthoringSkill() BuiltinSkill {
	return BuiltinSkill{
		Name:        GenUIAuthoringSkillName,
		Description: "When and how to author GenUI artifacts: pick a surface, bind every clickable action in resolvedActions, prefer patch over a full redraw.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"genui", "ui", "render", "patch", "approval", "diff", "progress", "comparison"},
		Roles: []string{
			protocol.RunRoleBot, protocol.RunRoleLead,
			protocol.RunRoleWorker, protocol.RunRoleReviewer,
		},
		Path:    "builtin/" + GenUIAuthoringSkillName + ".md",
		Content: genuiAuthoringSkillBody,
	}
}

// DefaultBuiltinSkills returns the builtin skills a broker indexes by default:
// the GenUI authoring guide every role sees, the Lead protocol and the swarm
// decomposition guide for planning a high fan-out wave, the wave merge review
// guide for landing it, and the repro-first bugfix guide.
//
// A host passes these to WithBuiltinSkills when it builds the SkillCompiler for
// the run roles. A skill of the same name on disk still wins, and the compiled
// index of every role stays inside IndexTokenBudget (499 tokens) even when the
// Lead index carries all five entries.
func DefaultBuiltinSkills() []BuiltinSkill {
	return []BuiltinSkill{
		GenUIAuthoringSkill(),
		LeadProtocolSkill(),
		SwarmDecomposeSkill(),
		WaveMergeReviewSkill(),
		BugfixReproSkill(),
	}
}
