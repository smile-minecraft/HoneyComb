package work

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Detection reads project files from a worktree, which is untrusted input, so
// the walk is bounded in depth and file count and every read is size capped. A
// project file that cannot be read or parsed never fails verification; it only
// yields fewer suggestions.
const (
	// maxProjectScanDepth is how many directory levels below the worktree root
	// are inspected.
	maxProjectScanDepth = 4
	// maxProjectScanFiles bounds how many paths the walk collects.
	maxProjectScanFiles = 4000
	// maxProjectFileBytes bounds the size of a project file that is read.
	maxProjectFileBytes = 256 * 1024
)

// projectScanSkipDirs lists directory names the walk never descends into:
// dependency trees, build output and local tool state that cannot declare a
// project of its own.
var projectScanSkipDirs = map[string]bool{
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	".git":          true,
	"build":         true,
	"dist":          true,
	"out":           true,
	"bin":           true,
	"obj":           true,
	"tmp":           true,
	"coverage":      true,
	"DerivedData":   true,
	".build":        true,
	".next":         true,
	".nuxt":         true,
	".cache":        true,
	".venv":         true,
	".tox":          true,
	".yarn":         true,
	".pnpm-store":   true,
	".gradle":       true,
	".idea":         true,
	".terraform":    true,
	".hivework":     true,
	".smilework":    true,
	".project-doc":  true,
	"Pods":          true,
	"__pycache__":   true,
	"site-packages": true,
	".mypy_cache":   true,
	".pytest_cache": true,
	".ruff_cache":   true,
	".ultrawork":    true,
}

// projectTree is the read only view of one worktree that project detection
// inspects. Detection is a pure function of the tree, so tests hand it a map
// instead of a directory.
type projectTree struct {
	// paths are slash separated paths relative to the root, sorted.
	paths []string
	// root is the directory the walk started from, empty for a synthetic tree.
	root string
	// files holds the contents of a synthetic tree.
	files map[string]string
}

// has reports whether one collected path exists.
func (t projectTree) has(rel string) bool {
	if rel == "" {
		return false
	}
	index := sort.SearchStrings(t.paths, rel)
	return index < len(t.paths) && t.paths[index] == rel
}

// hasPrefix reports whether a collected path starts with prefix, which is how
// a nested directory such as "spec/" is detected.
func (t projectTree) hasPrefix(prefix string) bool {
	index := sort.SearchStrings(t.paths, prefix)
	return prefix != "" && index < len(t.paths) && strings.HasPrefix(t.paths[index], prefix)
}

// read returns the contents of one collected path. Missing, oversized and
// unreadable files read as absent.
func (t projectTree) read(rel string) (string, bool) {
	if !t.has(rel) {
		return "", false
	}
	if t.files != nil {
		content, ok := t.files[rel]
		return content, ok
	}
	if t.root == "" {
		return "", false
	}
	full := filepath.Join(t.root, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > maxProjectFileBytes {
		return "", false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// dirFiles lists the file names directly inside one directory, sorted.
func (t projectTree) dirFiles(dir string) []string {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	names := make([]string, 0, 8)
	for _, path := range t.paths {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		rest := path[len(prefix):]
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}
		names = append(names, rest)
	}
	return names
}

// directories lists every directory that holds a collected path, the root
// first, then sorted.
func (t projectTree) directories() []string {
	seen := map[string]bool{"": true}
	dirs := make([]string, 0, 4)
	dirs = append(dirs, "")
	for _, path := range t.paths {
		for index := 0; index < len(path); index++ {
			if path[index] != '/' {
				continue
			}
			if dir := path[:index]; !seen[dir] {
				seen[dir] = true
				if !ignoredProjectDir(dir) {
					dirs = append(dirs, dir)
				}
			}
		}
	}
	sort.Strings(dirs)
	return dirs
}

// ignoredProjectDir reports whether any segment of a relative directory is a
// directory project detection skips, so a tree that was not built by the walk
// is filtered the same way.
func ignoredProjectDir(dir string) bool {
	for _, segment := range strings.Split(dir, "/") {
		if projectScanSkipDirs[segment] {
			return true
		}
	}
	return false
}

// scanProjectTree walks a worktree and collects the paths detection needs.
// Symbolic links are never followed, so the scan cannot leave the worktree,
// and the walk stops once the depth or the file budget is exhausted.
func scanProjectTree(root string) projectTree {
	tree := projectTree{paths: []string{}, root: root}
	if strings.TrimSpace(root) == "" {
		return tree
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return tree
	}
	var walk func(dir, prefix string, depth int)
	walk = func(dir, prefix string, depth int) {
		if depth > maxProjectScanDepth || len(tree.paths) >= maxProjectScanFiles {
			return
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			if len(tree.paths) >= maxProjectScanFiles {
				return
			}
			// A symlink is skipped rather than followed: the walk must stay
			// inside the worktree it was given.
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if entry.IsDir() {
				if projectScanSkipDirs[name] {
					continue
				}
				walk(filepath.Join(dir, name), rel, depth+1)
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			tree.paths = append(tree.paths, rel)
		}
	}
	walk(root, "", 0)
	sort.Strings(tree.paths)
	return tree
}

// projectContext is one directory of a tree together with the tree itself.
type projectContext struct {
	tree projectTree
	dir  string
}

// path joins the inspected directory and a name inside it.
func (c projectContext) path(name string) string {
	if c.dir == "" {
		return name
	}
	return c.dir + "/" + name
}

// has reports whether any of the named files exists in the directory.
func (c projectContext) has(names ...string) bool {
	for _, name := range names {
		if c.tree.has(c.path(name)) {
			return true
		}
	}
	return false
}

// glob reports whether a file matching the pattern exists in the directory.
func (c projectContext) glob(pattern string) bool {
	for _, name := range c.tree.dirFiles(c.dir) {
		if matchFileGlob(pattern, name) {
			return true
		}
	}
	return false
}

// text returns the contents of the first existing file among names, or the
// empty string when none of them can be read.
func (c projectContext) text(names ...string) string {
	for _, name := range names {
		if content, ok := c.tree.read(c.path(name)); ok {
			return content
		}
	}
	return ""
}

// files lists the file names directly inside the directory.
func (c projectContext) files() []string {
	return c.tree.dirFiles(c.dir)
}

// hasDir reports whether the directory holds a nested directory of that name.
func (c projectContext) hasDir(name string) bool {
	return c.tree.hasPrefix(c.path(name) + "/")
}

// projectContract is one suggested contract before it gets its id, its path
// scope and its directory.
type projectContract struct {
	id      string
	name    string
	command []string
}

// projectKind is one row of the detection table: the markers that identify a
// project file and the function that turns it into suggestions. A marker is a
// file name inside the directory, optionally holding one "*" wildcard, or a
// path below the directory when it contains a slash.
type projectKind struct {
	markers []string
	suggest func(projectContext) []projectContract
}

// projectKinds is the detection table. Detection is suggest only: nothing in
// the table runs a command or writes a file.
var projectKinds = []projectKind{
	{markers: []string{"package.json"}, suggest: suggestNode},
	{markers: []string{"deno.json", "deno.jsonc"}, suggest: suggestDeno},
	{markers: []string{"go.mod"}, suggest: suggestGo},
	{markers: []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements*.txt"}, suggest: suggestPython},
	{markers: []string{"Cargo.toml"}, suggest: suggestRust},
	{markers: []string{"build.gradle", "build.gradle.kts"}, suggest: suggestGradle},
	{markers: []string{"pom.xml"}, suggest: suggestMaven},
	{markers: []string{"Package.swift"}, suggest: suggestSwift},
	{markers: []string{"*.csproj", "*.sln"}, suggest: suggestDotnet},
	{markers: []string{"CMakeLists.txt"}, suggest: suggestCMake},
	{markers: []string{"Makefile", "makefile", "GNUmakefile"}, suggest: suggestMake},
	{markers: []string{"Gemfile"}, suggest: suggestRuby},
	{markers: []string{"composer.json"}, suggest: suggestComposer},
	{markers: []string{"pubspec.yaml"}, suggest: suggestDart},
	{markers: []string{"mix.exs"}, suggest: suggestElixir},
	{markers: []string{"build.sbt"}, suggest: suggestSbt},
	{markers: []string{"build.zig"}, suggest: suggestZig},
	{markers: []string{"stack.yaml", "*.cabal"}, suggest: suggestHaskell},
	{markers: []string{"package.blood"}, suggest: suggestBlood},
	{markers: []string{"scripts/check.sh", "scripts/test.sh", "scripts/verify.sh"}, suggest: suggestScripts},
}

// matches reports whether one marker of the row is present for a directory.
func (k projectKind) matches(c projectContext) bool {
	for _, marker := range k.markers {
		switch {
		case strings.Contains(marker, "/"):
			if c.tree.has(c.path(marker)) {
				return true
			}
		case strings.Contains(marker, "*"):
			if c.glob(marker) {
				return true
			}
		default:
			if c.has(marker) {
				return true
			}
		}
	}
	return false
}

// suggestGo suggests the standard Go checks for a module.
func suggestGo(projectContext) []projectContract {
	return []projectContract{
		{id: "go-test", name: "go test", command: []string{"go", "test", "./..."}},
		{id: "go-vet", name: "go vet", command: []string{"go", "vet", "./..."}},
	}
}

// suggestNode suggests the package.json scripts that actually exist, run with
// the package manager the lockfile names.
func suggestNode(c projectContext) []projectContract {
	scripts, ok := packageScripts(c.text("package.json"))
	if !ok {
		return nil
	}
	runner := nodeScriptRunner(c)
	contracts := make([]projectContract, 0, 3)
	for _, script := range []string{"test", "lint", "typecheck"} {
		if strings.TrimSpace(scripts[script]) == "" {
			continue
		}
		contracts = append(contracts, projectContract{
			id:      "node-" + script,
			name:    "package.json " + script + " script",
			command: append(append([]string{}, runner...), script),
		})
	}
	return contracts
}

// nodeScriptRunner picks the command prefix that runs a package.json script.
func nodeScriptRunner(c projectContext) []string {
	switch {
	case c.has("bun.lock", "bun.lockb"):
		return []string{"bun", "run"}
	case c.has("pnpm-lock.yaml"):
		return []string{"pnpm", "run"}
	case c.has("yarn.lock"):
		return []string{"yarn", "run"}
	default:
		return []string{"npm", "run"}
	}
}

// packageScripts decodes the scripts block of a package.json. Malformed JSON
// yields no scripts, so a broken manifest only produces fewer suggestions.
func packageScripts(content string) (map[string]string, bool) {
	if strings.TrimSpace(content) == "" {
		return nil, false
	}
	var document struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(content), &document); err != nil {
		return nil, false
	}
	if document.Scripts == nil {
		return nil, false
	}
	return document.Scripts, true
}

// suggestDeno suggests the Deno checks.
func suggestDeno(projectContext) []projectContract {
	return []projectContract{
		{id: "deno-test", name: "deno test", command: []string{"deno", "test"}},
		{id: "deno-lint", name: "deno lint", command: []string{"deno", "lint"}},
	}
}

// suggestPython suggests the Python tools the configuration actually names,
// run through uv when the project pins a uv lockfile.
func suggestPython(c projectContext) []projectContract {
	prefix := []string{}
	if c.has("uv.lock") {
		prefix = []string{"uv", "run"}
	}
	configured := strings.ToLower(pythonConfigText(c))
	contracts := make([]projectContract, 0, 3)
	for _, tool := range pythonTools {
		if !strings.Contains(configured, tool.name) && !c.has(tool.configFiles...) {
			continue
		}
		contracts = append(contracts, projectContract{
			id:      "python-" + tool.name,
			name:    tool.name,
			command: append(append([]string{}, prefix...), tool.command...),
		})
	}
	return contracts
}

// pythonTool is one Python checker and the dedicated config files that imply
// it even when the shared configuration never names it.
type pythonTool struct {
	name        string
	command     []string
	configFiles []string
}

// pythonTools is the table of Python checks the detector knows.
var pythonTools = []pythonTool{
	{name: "pytest", command: []string{"pytest"}, configFiles: []string{"pytest.ini", ".pytest.ini", "conftest.py"}},
	{name: "ruff", command: []string{"ruff", "check", "."}, configFiles: []string{"ruff.toml", ".ruff.toml"}},
	{name: "mypy", command: []string{"mypy", "."}, configFiles: []string{"mypy.ini", ".mypy.ini"}},
}

// pythonConfigText concatenates the Python configuration files of a directory.
func pythonConfigText(c projectContext) string {
	var builder strings.Builder
	for _, name := range c.files() {
		if !pythonConfigFile(name) {
			continue
		}
		content, ok := c.tree.read(c.path(name))
		if !ok {
			continue
		}
		builder.WriteString(content)
		builder.WriteString("\n")
	}
	return builder.String()
}

// pythonConfigFile reports whether a file name carries Python tool
// configuration.
func pythonConfigFile(name string) bool {
	switch {
	case name == "pyproject.toml", name == "setup.py", name == "setup.cfg", name == "tox.ini":
		return true
	case strings.HasPrefix(name, "requirements") && strings.HasSuffix(name, ".txt"):
		return true
	default:
		return false
	}
}

// suggestRust suggests the Cargo checks.
func suggestRust(projectContext) []projectContract {
	return []projectContract{
		{id: "cargo-test", name: "cargo test", command: []string{"cargo", "test"}},
		{id: "cargo-clippy", name: "cargo clippy", command: []string{"cargo", "clippy", "--all-targets"}},
	}
}

// suggestGradle suggests the Gradle test task, through the wrapper when the
// project ships one.
func suggestGradle(c projectContext) []projectContract {
	runner := "gradle"
	if c.has("gradlew") {
		runner = "./gradlew"
	}
	return []projectContract{{id: "gradle-test", name: "gradle test", command: []string{runner, "test"}}}
}

// suggestMaven suggests the Maven test phase, through the wrapper when the
// project ships one.
func suggestMaven(c projectContext) []projectContract {
	runner := "mvn"
	if c.has("mvnw") {
		runner = "./mvnw"
	}
	return []projectContract{{id: "maven-test", name: "maven test", command: []string{runner, "test"}}}
}

// suggestSwift suggests the Swift package test run.
func suggestSwift(projectContext) []projectContract {
	return []projectContract{{id: "swift-test", name: "swift test", command: []string{"swift", "test"}}}
}

// suggestDotnet suggests the dotnet test run for a project or a solution.
func suggestDotnet(projectContext) []projectContract {
	return []projectContract{{id: "dotnet-test", name: "dotnet test", command: []string{"dotnet", "test"}}}
}

// suggestCMake suggests running the tests of an existing build directory.
func suggestCMake(projectContext) []projectContract {
	return []projectContract{{
		id:      "cmake-test",
		name:    "ctest",
		command: []string{"ctest", "--test-dir", "build", "--output-on-failure"},
	}}
}

// suggestMake suggests the test target, but only when the Makefile defines it.
func suggestMake(c projectContext) []projectContract {
	for _, name := range []string{"GNUmakefile", "Makefile", "makefile"} {
		if !c.has(name) {
			continue
		}
		if makeHasTarget(c.text(name), "test") {
			return []projectContract{{id: "make-test", name: "make test", command: []string{"make", "test"}}}
		}
	}
	return nil
}

// makeHasTarget reports whether a Makefile defines the target at the start of
// a line, so a mention inside a recipe or a variable is not mistaken for one.
func makeHasTarget(content, target string) bool {
	for _, raw := range strings.Split(content, "\n") {
		if strings.HasPrefix(raw, "\t") {
			continue
		}
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, target) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(line, target)), ":") {
			return true
		}
	}
	return false
}

// suggestRuby suggests the Ruby checks the project ships.
func suggestRuby(c projectContext) []projectContract {
	contracts := make([]projectContract, 0, 2)
	switch {
	case c.has("Rakefile"):
		contracts = append(contracts, projectContract{id: "ruby-rake", name: "rake", command: []string{"bundle", "exec", "rake"}})
	case c.has(".rspec") || c.hasDir("spec"):
		contracts = append(contracts, projectContract{id: "ruby-rspec", name: "rspec", command: []string{"bundle", "exec", "rspec"}})
	}
	if c.has(".rubocop.yml") {
		contracts = append(contracts, projectContract{id: "ruby-rubocop", name: "rubocop", command: []string{"bundle", "exec", "rubocop"}})
	}
	return contracts
}

// suggestComposer suggests the composer test script and phpunit when the
// project ships either of them.
func suggestComposer(c projectContext) []projectContract {
	contracts := make([]projectContract, 0, 2)
	if composerHasScript(c.text("composer.json"), "test") {
		contracts = append(contracts, projectContract{id: "composer-test", name: "composer test", command: []string{"composer", "test"}})
	}
	if c.has("phpunit.xml", "phpunit.xml.dist") {
		contracts = append(contracts, projectContract{id: "phpunit", name: "phpunit", command: []string{"vendor/bin/phpunit"}})
	}
	return contracts
}

// composerHasScript reports whether composer.json declares a script.
func composerHasScript(content, script string) bool {
	if strings.TrimSpace(content) == "" {
		return false
	}
	var document struct {
		Scripts map[string]json.RawMessage `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(content), &document); err != nil {
		return false
	}
	_, ok := document.Scripts[script]
	return ok
}

// suggestDart suggests the Dart test run, or the Flutter one for a Flutter
// package.
func suggestDart(c projectContext) []projectContract {
	runner := "dart"
	if strings.Contains(c.text("pubspec.yaml"), "flutter") {
		runner = "flutter"
	}
	return []projectContract{{id: "dart-test", name: runner + " test", command: []string{runner, "test"}}}
}

// suggestElixir suggests the Mix test run.
func suggestElixir(projectContext) []projectContract {
	return []projectContract{{id: "mix-test", name: "mix test", command: []string{"mix", "test"}}}
}

// suggestSbt suggests the sbt test run.
func suggestSbt(projectContext) []projectContract {
	return []projectContract{{id: "sbt-test", name: "sbt test", command: []string{"sbt", "test"}}}
}

// suggestZig suggests the Zig build test step.
func suggestZig(projectContext) []projectContract {
	return []projectContract{{id: "zig-test", name: "zig build test", command: []string{"zig", "build", "test"}}}
}

// suggestHaskell suggests the Haskell test run of the build tool the project
// ships.
func suggestHaskell(c projectContext) []projectContract {
	switch {
	case c.has("stack.yaml"):
		return []projectContract{{id: "stack-test", name: "stack test", command: []string{"stack", "test"}}}
	case c.glob("*.cabal"):
		return []projectContract{{id: "cabal-test", name: "cabal test", command: []string{"cabal", "test"}}}
	default:
		return nil
	}
}

// suggestBlood suggests the Blood checks. The language is in early
// development, so only the documented entry points are suggested: check,
// test and lint, the last of which the tool provides and reports on without
// rewriting the sources.
func suggestBlood(projectContext) []projectContract {
	return []projectContract{
		{id: "blood-check", name: "blood check", command: []string{"blood", "check"}},
		{id: "blood-test", name: "blood test", command: []string{"blood", "test"}},
		{id: "blood-lint", name: "blood lint", command: []string{"blood", "lint"}},
	}
}

// suggestScripts suggests the repository verification scripts that exist.
func suggestScripts(c projectContext) []projectContract {
	scripts := []struct {
		name string
		id   string
	}{
		{name: "scripts/check.sh", id: "script-check"},
		{name: "scripts/test.sh", id: "script-test"},
		{name: "scripts/verify.sh", id: "script-verify"},
	}
	contracts := make([]projectContract, 0, len(scripts))
	for _, script := range scripts {
		if !c.has(script.name) {
			continue
		}
		contracts = append(contracts, projectContract{
			id:      script.id,
			name:    script.name,
			command: []string{"bash", script.name},
		})
	}
	return contracts
}

// matchFileGlob compares a file name with a pattern that may hold one "*".
func matchFileGlob(pattern, name string) bool {
	if pattern == "" {
		return false
	}
	prefix, suffix, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return pattern == name
	}
	return len(name) >= len(prefix)+len(suffix) && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix)
}

// contract fills in the id, the path scope and the directory of a suggestion.
// The id is qualified with the directory so a repository holding several
// projects never produces duplicate ids.
func (c projectContext) contract(suggestion projectContract) VerifyContract {
	paths := []string{wildcardSegment}
	if c.dir != "" {
		paths = []string{c.dir + "/" + wildcardSegment}
	}
	return VerifyContract{
		ID:      qualifyContractID(c.dir, suggestion.id),
		Name:    suggestion.name,
		Paths:   paths,
		Command: append([]string{}, suggestion.command...),
		Dir:     c.dir,
	}
}

// qualifyContractID prefixes a contract id with its directory.
func qualifyContractID(dir, id string) string {
	if dir == "" {
		return id
	}
	return strings.ReplaceAll(dir, "/", "-") + "-" + id
}

// detectVerifyContracts turns a scanned tree into suggested contracts. It is a
// pure function of the tree: nothing is executed and nothing is written.
func detectVerifyContracts(tree projectTree) []VerifyContract {
	contracts := make([]VerifyContract, 0, 8)
	seen := map[string]bool{}
	for _, dir := range tree.directories() {
		context := projectContext{tree: tree, dir: dir}
		for _, kind := range projectKinds {
			if !kind.matches(context) {
				continue
			}
			for _, suggestion := range kind.suggest(context) {
				contract := context.contract(suggestion)
				if seen[contract.ID] {
					continue
				}
				seen[contract.ID] = true
				contracts = append(contracts, contract)
			}
		}
	}
	return contracts
}

// DetectVerifyContracts scans a worktree for project files and returns the
// verification contracts it can suggest for them. It never runs a command and
// never writes the contract file.
func DetectVerifyContracts(worktreePath string) []VerifyContract {
	return detectVerifyContracts(scanProjectTree(worktreePath))
}

// SuggestedVerifyContracts returns the suggestion document in the shape of
// .hivework/verify-contracts.json, ready to be saved as that file.
func SuggestedVerifyContracts(worktreePath string) VerifyContractDocument {
	return VerifyContractDocument{
		Version:   verifyContractDocumentVersion,
		Contracts: DetectVerifyContracts(worktreePath),
	}
}
