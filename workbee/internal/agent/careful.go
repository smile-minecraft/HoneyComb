package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// ToolSubmitRiskList records what can go wrong with a change. It exists in
// careful mode only.
const ToolSubmitRiskList = "submitRiskList"

// Bounds of a risk list.
const (
	maxRisks          = 50
	maxRiskTextBytes  = 2000
	minRiskReasonRune = 12
	maxCommandArgs    = 64
)

// CarefulConfig turns on careful mode for a worker. The zero value is off and
// changes nothing about a run.
type CarefulConfig struct {
	// Enabled makes the worker submit a risk list before it may change files,
	// prove the listed tests, and pass an independent review before it may
	// publish.
	Enabled bool
	// MaxReviewRounds is how many reviews may send the change back, and how
	// many may fail to run, before the run stops. Zero uses
	// DefaultMaxReviewRounds.
	MaxReviewRounds int
	// ReviewTimeout and ReviewMaxSteps bound one review. Zero uses the
	// defaults. The budget the run has left bounds it as well.
	ReviewTimeout  time.Duration
	ReviewMaxSteps int64
}

// Defaults of CarefulConfig.
const (
	DefaultMaxReviewRounds       = 3
	DefaultReviewTimeout         = 15 * time.Minute
	DefaultReviewMaxSteps  int64 = 60
)

func (c CarefulConfig) normalized() CarefulConfig {
	if c.MaxReviewRounds <= 0 {
		c.MaxReviewRounds = DefaultMaxReviewRounds
	}
	if c.ReviewTimeout <= 0 {
		c.ReviewTimeout = DefaultReviewTimeout
	}
	if c.ReviewMaxSteps <= 0 {
		c.ReviewMaxSteps = DefaultReviewMaxSteps
	}
	return c
}

// riskTest is the test that covers a risk: one exact command and the name the
// runner prints for the test.
type riskTest struct {
	Command []string          `json:"command"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Name    string            `json:"name"`
}

// commandKey identifies a command run. The environment is part of it, so a
// variable that breaks the program on purpose makes it another command.
func commandKey(args []string, dir string, env map[string]string) string {
	if len(env) == 0 {
		env = nil
	}
	// The encoder sorts the keys of a map.
	key, _ := json.Marshal([]any{args, dir, env})
	return string(key)
}

func (t riskTest) key() string { return commandKey(t.Command, t.Dir, t.Env) }

// risk is one thing that can go wrong and how it is settled: by a test or, when
// no test can cover it, by a reason.
type risk struct {
	ID     string    `json:"id"`
	Risk   string    `json:"risk"`
	Test   *riskTest `json:"test,omitempty"`
	Reason string    `json:"reason,omitempty"`
	// History keeps what the item was settled by before, and why that changed.
	History []string `json:"history,omitempty"`
}

func (r risk) settlement() string {
	if r.Test == nil {
		return "reason: " + r.Reason
	}
	return "test " + r.Test.Name + " in " + r.Test.key()
}

// proof is what the harness saw of one listed test.
type proof struct {
	// red is the content the test last failed on, waiting for the pass that
	// completes the proof. A new failure ends the proof before it.
	red *worktree.FileSnapshot
	// green is the content of the first pass after a failure with the same test
	// files, and fixedBy the product files that changed in between.
	green   *worktree.FileSnapshot
	fixedBy []string
	// definitions says which files define the test, as of red and green, which
	// agree on that. It is empty for a name that no file holds, such as a
	// generated one.
	definitions testDefinitions
	// The last run of the test, whatever it said.
	lastStatus      testStatus
	lastDetail      string
	lastFingerprint string
}

// carefulMode is the whole state of careful mode. A nil value is a run without
// it: every method then leaves the run as it was.
type carefulMode struct {
	cfg CarefulConfig
	// readOnly runs the commands that must not change the worktree.
	readOnly *sandbox.Runner
	snapshot func(ctx context.Context) (*worktree.FileSnapshot, error)
	readFile func(rel string) ([]byte, error)
	// defined remembers what testDefinition said, by test, path and content, and
	// embedded the go:embed patterns, by path and content.
	defined  map[string]string
	embedded map[string][]string

	mu    sync.Mutex
	risks []risk
	// proofs is keyed by the command and the name of the test, so an item that
	// moves to another test starts without evidence.
	proofs map[string]*proof
	// approved names the candidate the last approval is good for.
	approved string
	// notes are the findings of an approval that came with concerns.
	notes []Finding
	// rejected and failed count the reviews that sent the change back and the
	// ones that never came to a verdict.
	rejected int
	failed   int
	// halted says why the run has to stop, empty while it may go on.
	halted string
	// settled is the content that needs no closing note: the one the first risk
	// list was submitted for, before which nothing could change, and after a
	// publish the published one.
	settled string
}

// newCarefulMode builds the state for a worker that asked for it, else nil. A
// reviewer changes nothing, so there is nothing to be careful about.
func newCarefulMode(cfg Config) (*carefulMode, error) {
	if !cfg.Careful.Enabled || cfg.Role != protocol.RoleWorker {
		return nil, nil
	}
	readOnly, err := readOnlyRunner(cfg.Sandbox)
	if err != nil {
		return nil, err
	}
	root := cfg.WorktreePath
	return &carefulMode{
		cfg:      cfg.Careful.normalized(),
		readOnly: readOnly,
		snapshot: func(ctx context.Context) (*worktree.FileSnapshot, error) {
			return worktree.SnapshotFiles(ctx, cfg.Git, root)
		},
		readFile: func(rel string) ([]byte, error) { return worktree.ReadSnapshotFile(root, rel) },
		defined:  map[string]string{},
		embedded: map[string][]string{},
		proofs:   map[string]*proof{},
	}, nil
}

func (c *carefulMode) close() error {
	if c == nil {
		return nil
	}
	return c.readOnly.Close()
}

func (c *carefulMode) spillCount() int64 {
	if c == nil {
		return 0
	}
	return c.readOnly.SpillCount()
}

// carefulSystemPrompt tells the worker what the harness enforces. The rules are
// checks in the code; the text only spares the worker from finding out.
const carefulSystemPrompt = `

Careful mode is on. The harness enforces the following and does not take your word for any of it:
- Before you change anything, call submitRiskList with every way this change can go wrong: boundary values, empty and huge input, wrong order, concurrency, cancellation, partial failure, other platforms, and test doubles that behave differently from the real thing. Until then file changes, syncBase and publishPr are refused and commands run read-only.
- Each risk names one test (the exact runPreset command and the test name the runner prints) or a concrete reason why no test can cover it. You can add risks at any time. A submitted risk can not be removed, only settled differently with a changeNote.
- A listed test counts once the harness saw it fail and then pass through runPreset with exactly the listed command: write the test first and run it, then change the product code without touching any test file, then run it again. A failure to compile is not a failing test, so add a stub first. Let the command select that one test in the one package that has it: a cached, skipped or unselected test anywhere in the output makes the run worthless. Use the verbose flag, and -count=1 for go test. If the behaviour is already correct, break the product code for a moment to see the test fail, then restore it.
- Write all tests of a file before you prove any of them. A proof belongs to the test as it was: when anything in its file changes later, except for other functions in a Go file, prove it again by breaking the product code for a moment.
- After your last change, run every listed test again. Only the content they passed on can be published.
- publishPr then hands the task, the risk list and the exact change to an independent reviewer that sees nothing else you wrote. A rejection comes back with findings and publishes nothing. The number of rounds is limited. A change that the reviewer can not read in full, such as a binary file or a submodule, is refused.
- Commit, push and merge with publishPr and syncBase only, and call publishPr directly, not from codemode. In runPreset a git command is read-only and gh is refused. That check reads the command you give and can not see what a program starts by itself, so do not reach git or gh through another program either.`

// gate refuses a tool that may change something before the risk list is in.
func (c *carefulMode) gate(tool *Tool) error {
	if c == nil || tool.ReadOnly {
		return nil
	}
	switch tool.Name {
	case ToolRunPreset, ToolCodemode:
		// Commands run read-only until then, and a script only reaches tools
		// that pass through here themselves.
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.risks) > 0 {
		return nil
	}
	return &PolicyDenyError{Tool: tool.Name, Reason: "careful mode is on and there is no risk list yet; " + submitFirst}
}

const submitFirst = "call submitRiskList with every way the change can go wrong and the test or the reason that settles it, then try again. Reading, searching and read-only commands work before that"

// runnerFor picks the runner of a command: read-only before the risk list is in
// and always for git, whose changes belong to the publish and sync tools.
//
// It judges the command line. A program that starts git on its own, such as one
// run with go run, is not seen here; what it may do is up to the sandbox. What
// it commits to the branch still reaches the reviewer, who gets the whole
// difference to the base branch.
func (c *carefulMode) runnerFor(args []string, env map[string]string, normal *sandbox.Runner) (*sandbox.Runner, error) {
	if c == nil {
		return normal, nil
	}
	if word := launchedCommand(args); word != "" {
		return nil, &PolicyDenyError{Tool: ToolRunPreset, Reason: fmt.Sprintf(
			"careful mode refuses %s as an argument of %s, because %[2]s can start other programs and only publishPr and syncBase may change the repository; call git directly to read. If this is not about running %[1]s, such as a test filter, word the argument differently",
			word, commandName(args[0]))}
	}
	switch commandName(args[0]) {
	case "gh":
		return nil, &PolicyDenyError{Tool: ToolRunPreset, Reason: "careful mode publishes through publishPr only"}
	case "git":
		// The sandbox refuses the options that set a configuration.
		if len(env) > 0 || opensPager(args) {
			return nil, &PolicyDenyError{Tool: ToolRunPreset, Reason: "careful mode runs git without extra environment variables and without the pager option of git grep, because those can start other programs"}
		}
		return c.readOnly, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.risks) == 0 {
		return c.readOnly, nil
	}
	return normal, nil
}

// commandName is a program without its folder and extension.
func commandName(program string) string {
	name := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(program), `\`, "/")))
	return strings.TrimSuffix(name, ".exe")
}

// opensPager reports whether a git grep hands its matches to a program: -O, also
// in a group of short flags, or any abbreviation of --open-files-in-pager.
func opensPager(args []string) bool {
	return slices.Contains(args, "grep") && slices.ContainsFunc(args, func(arg string) bool {
		return strings.HasPrefix(arg, "--op") || strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "O")
	})
}

// launchers are programs that run the command in their arguments. The sandbox
// refuses env, nice, xargs and the like for every worker; these are the ones a
// project may need.
var launchers = func() map[string]bool {
	known := map[string]bool{}
	for _, name := range strings.Fields(`
		uv uvx pipx poetry pipenv pdm hatch rye pixi conda mamba micromamba npx bunx npm pnpm pnpx yarn bun deno corepack volta fnm
		mise asdf rtx bundle direnv dotenv dotenvx cross-env time arch ionice taskset flock caffeinate script unbuffer busybox toybox
		parallel watchexec entr hyperfine strace ltrace`) {
		known[name] = true
	}
	return known
}()

// launchedCommand reports whether a launcher may be told to run git or gh. It
// does not work out which argument is the command, because that takes knowing
// every flag of every launcher: the bare word anywhere in the arguments is
// enough. It returns the word, empty when there is none.
func launchedCommand(args []string) string {
	if !launchers[commandName(args[0])] {
		return ""
	}
	for _, arg := range args[1:] {
		for _, word := range strings.FieldsFunc(arg, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`=;|&()<>{}"'`+"`$,", r) }) {
			word = commandName(word)
			if at := strings.Index(word, "@"); at > 0 {
				word = word[:at] // A package with its version.
			}
			switch word = strings.TrimSuffix(word, path.Ext(word)); word {
			case "git", "gh":
				return word
			}
		}
	}
	return ""
}

// readOnlyNote explains a command that ran, or was refused, read-only.
func (c *carefulMode) readOnlyNote(runner *sandbox.Runner, args []string) string {
	if c == nil || runner != c.readOnly {
		return ""
	}
	if commandName(args[0]) == "git" {
		return "careful mode runs git read-only; use publishPr and syncBase to commit, push and merge"
	}
	return "careful mode runs commands read-only until there is a risk list; " + submitFirst
}

// watchedRun is one run of a listed test command.
type watchedRun struct {
	key    string
	before *worktree.FileSnapshot
	err    error
}

// watch reads the content of the worktree before a listed test command runs. It
// returns nil for every other command.
func (c *carefulMode) watch(ctx context.Context, args []string, dir string, env map[string]string) *watchedRun {
	if c == nil {
		return nil
	}
	key := commandKey(args, dir, env)
	c.mu.Lock()
	listed := slices.ContainsFunc(c.risks, func(r risk) bool { return r.Test != nil && r.Test.key() == key })
	c.mu.Unlock()
	if !listed {
		return nil
	}
	run := &watchedRun{key: key}
	run.before, run.err = c.snapshot(ctx)
	return run
}

// record takes over what a finished command proves about the listed tests it
// runs, and returns the lines that tell the worker.
func (c *carefulMode) record(ctx context.Context, run *watchedRun, outcome sandbox.CommandResult) string {
	if run == nil {
		return ""
	}
	after, err := run.before, run.err
	if err == nil {
		after, err = c.snapshot(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out strings.Builder
	seen := map[string]bool{}
	for _, item := range c.risks {
		if item.Test == nil || item.Test.key() != run.key || seen[item.Test.Name] {
			continue
		}
		seen[item.Test.Name] = true
		status, detail := readTest(item.Test.Name, outcome)
		switch {
		case err != nil:
			status, detail = testUnproven, "the files of the worktree could not be read: "+err.Error()
			after = &worktree.FileSnapshot{}
		case after.Fingerprint != run.before.Fingerprint:
			status, detail = testUnproven, "the command changed files while it ran ("+joinCapped(after.ChangedSince(run.before), 5)+"), so it is unclear what it tested"
		}
		fmt.Fprintf(&out, "[careful mode] %s: %s\n", item.Test.Name, c.take(*item.Test, status, detail, after))
	}
	return out.String()
}

// take folds one observation into the proof of a test. c.mu must be held.
func (c *carefulMode) take(test riskTest, status testStatus, detail string, now *worktree.FileSnapshot) string {
	key := test.key() + "\x00" + test.Name
	seen := c.proofs[key]
	if seen == nil {
		seen = &proof{}
		c.proofs[key] = seen
	}
	seen.lastStatus, seen.lastDetail, seen.lastFingerprint = status, detail, now.Fingerprint
	switch status {
	case testFailed:
		// Whatever made it fail may be mended in the test, so an earlier pass no
		// longer speaks for it.
		seen.red, seen.definitions = now, c.definitions(now, test.Name)
		seen.green, seen.fixedBy = nil, nil
		return "failed, recorded. Change the product code without touching test files, then run the same command again."
	case testUnproven:
		return "this run does not count: " + detail + "."
	}
	if seen.red == nil {
		if seen.green == nil {
			return "passed, but the harness has not seen it fail yet. Break the behaviour in the product code for a moment, run this command, restore the code and run it again."
		}
		if stale := c.staleSince(seen, now, test.Name); len(stale) > 0 {
			return "passed, but the test may have changed since its proof (" + joinCapped(stale, 5) + "), so the proof is void." + goFileNote(stale) + " Break the behaviour in the product code for a moment, run this command to see it fail, restore the code and run it again. Nothing else has to be redone."
		}
		return "passed on the current content."
	}
	changed := now.ChangedSince(seen.red)
	if len(changed) == 0 {
		seen.lastStatus, seen.lastDetail = testUnproven, "it failed and passed on the same files, so its result is not stable"
		return "this run does not count: " + seen.lastDetail + "."
	}
	tests := differentDefinitions(seen.definitions, c.definitions(now, test.Name))
	var product []string
	for _, file := range changed {
		switch {
		case slices.Contains(tests, file):
		case isTestPath(file) || seen.definitions[file] != "":
			tests = append(tests, file)
		default:
			product = append(product, file)
		}
	}
	if len(tests) > 0 {
		return "passed, but the test files changed since it failed (" + joinCapped(tests, 5) + "), so it may only pass because of that. With the tests as they are now, undo the product change for a moment, run this command to see it fail, restore the product code and run it again."
	}
	// The files that define the test did not change, so the definitions of the
	// failure are the ones of the pass.
	seen.green, seen.fixedBy, seen.red = now, product, nil
	return "failed before and passes now with unchanged tests, recorded."
}

// definition says how one file of a snapshot defines a test, empty when it does
// not. Content that can not be read never equals an earlier definition.
func (c *carefulMode) definition(now *worktree.FileSnapshot, file, name string) string {
	content, ok := now.Files[file]
	if !ok {
		return ""
	}
	key := name + "\x00" + file + "\x00" + content
	if known, ok := c.defined[key]; ok {
		return known
	}
	source, err := c.readFile(file)
	if err != nil {
		return "unreadable: " + content
	}
	c.defined[key] = testDefinition(file, source, name)
	return c.defined[key]
}

// definitions finds every file that defines a test. What a Go file embeds is
// part of what it defines.
func (c *carefulMode) definitions(now *worktree.FileSnapshot, name string) testDefinitions {
	found := testDefinitions{}
	for file := range now.Files {
		digest := c.definition(now, file, name)
		if digest == "" {
			continue
		}
		if patterns := c.embedsOf(now, file); len(patterns) > 0 {
			parts := []string{digest}
			for _, other := range slices.Sorted(maps.Keys(now.Files)) {
				if embeds(patterns, path.Dir(file), other) {
					parts = append(parts, other, now.Files[other])
				}
			}
			digest = digestOf(parts...)
		}
		found[file] = digest
	}
	return found
}

func (c *carefulMode) embedsOf(now *worktree.FileSnapshot, file string) []string {
	if !strings.EqualFold(path.Ext(file), ".go") {
		return nil
	}
	key := file + "\x00" + now.Files[file]
	patterns, ok := c.embedded[key]
	if !ok {
		// A file that can not be read has a definition that never matches.
		source, _ := c.readFile(file)
		patterns = goEmbeds(source)
		c.embedded[key] = patterns
	}
	return patterns
}

// differentDefinitions lists the files that define a test differently, or in
// only one of the two states. A renamed file is a different one: its name can
// decide whether it is built.
func differentDefinitions(before, after testDefinitions) []string {
	var files []string
	for file, digest := range after {
		if before[file] != digest {
			files = append(files, file)
		}
	}
	for file := range before {
		if after[file] == "" {
			files = append(files, file)
		}
	}
	slices.Sort(files)
	return files
}

// staleSince lists the files whose change voids a proof: the ones that define
// the test differently now, and any test file when nobody knows where the test
// is defined. Other test files only get reported to the reviewer.
func (c *carefulMode) staleSince(seen *proof, now *worktree.FileSnapshot, name string) []string {
	stale := differentDefinitions(seen.definitions, c.definitions(now, name))
	if len(seen.definitions) > 0 {
		return stale
	}
	for _, file := range now.ChangedSince(seen.green) {
		if isTestPath(file) && !slices.Contains(stale, file) {
			stale = append(stale, file)
		}
	}
	return stale
}

// goFileNote explains why a proof ended that seems untouched.
func goFileNote(stale []string) string {
	if !slices.ContainsFunc(stale, func(file string) bool { return strings.EqualFold(path.Ext(file), ".go") }) {
		return ""
	}
	return " In a Go file everything but the other functions counts, including imports, build constraints and embedded files."
}

// outstanding lists what still keeps the content from being published. c.mu
// must be held.
func (c *carefulMode) outstanding(now *worktree.FileSnapshot) []string {
	if len(c.risks) == 0 {
		return []string{"there is no risk list; " + submitFirst}
	}
	var open []string
	for _, item := range c.risks {
		if item.Test == nil {
			continue
		}
		seen := c.proofs[item.Test.key()+"\x00"+item.Test.Name]
		problem := ""
		var stale []string
		if seen != nil && seen.green != nil {
			stale = c.staleSince(seen, now, item.Test.Name)
		}
		switch {
		case seen == nil:
			problem = "the harness never saw it run"
		case seen.green == nil && seen.lastStatus == testUnproven:
			problem = "its last run does not count: " + seen.lastDetail
		case seen.green == nil:
			problem = "the harness has not seen it fail and then pass with unchanged test files"
		case len(stale) > 0:
			problem = "the test may have changed since its proof (" + joinCapped(stale, 5) + "), so break the product code for a moment, run it to see it fail, restore the code and run it again." + goFileNote(stale)
		case seen.lastFingerprint != now.Fingerprint:
			problem = "files changed since it last ran, so run it again"
		case seen.lastStatus == testFailed:
			problem = "it fails"
		case seen.lastStatus == testUnproven:
			problem = "its last run does not count: " + seen.lastDetail
		default:
			continue
		}
		open = append(open, fmt.Sprintf("%s: test %s in %s: %s", item.ID, item.Test.Name, describeCommand(*item.Test), problem))
	}
	return open
}

// read takes a snapshot of the worktree.
func (c *carefulMode) read(ctx context.Context) (*worktree.FileSnapshot, error) {
	now, err := c.snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("careful mode needs a git worktree whose files it can read: %w", err)
	}
	return now, nil
}

// check reads the worktree and lists what keeps it from being published.
func (c *carefulMode) check(ctx context.Context) ([]string, error) {
	now, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outstanding(now), nil
}

// beforePublish refuses a publish that can not succeed, before any of its own
// checks run.
func (c *carefulMode) beforePublish(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if reason := c.haltReason(); reason != "" {
		return errors.New(reason)
	}
	open, err := c.check(ctx)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return errors.New("careful mode found risks that are not settled:\n- " + strings.Join(open, "\n- "))
	}
	return nil
}

func (c *carefulMode) haltReason() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.halted
}

// notePublished remembers the published content and hands over the findings of
// an approval that came with concerns.
func (c *carefulMode) notePublished(ctx context.Context) []Finding {
	if c == nil {
		return nil
	}
	now, err := c.snapshot(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.settled = now.Fingerprint
	}
	return c.notes
}

// closingNote is what the harness adds to the last message of a run that ends
// with work nobody checked, so a claim of the worker never stands alone.
func (c *carefulMode) closingNote(ctx context.Context) string {
	if c == nil {
		return ""
	}
	now, err := c.snapshot(ctx)
	if err != nil {
		return "[careful mode] The files of the worktree could not be read, so nothing about this change is verified."
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.risks) == 0 || c.settled == now.Fingerprint {
		return ""
	}
	note := "[careful mode] The worktree holds changes that were not published, so no independent review looked at them."
	if open := openNote(c.outstanding(now)); open != "" {
		note += " " + open
	}
	return note
}

// haltedNote closes a run that the reviews stopped: why, and what else is open.
func (c *carefulMode) haltedNote(ctx context.Context) string {
	open, err := c.check(ctx)
	if err != nil {
		open = []string{err.Error()}
	}
	return strings.TrimSpace(c.haltReason() + "\n\n" + openNote(open))
}

func openNote(open []string) string {
	if len(open) == 0 {
		return ""
	}
	return "Not verified by the harness:\n- " + strings.Join(open, "\n- ")
}

// riskInput is one item of a submitRiskList call.
type riskInput struct {
	ID         string    `json:"id"`
	Risk       string    `json:"risk"`
	Test       *riskTest `json:"test"`
	Reason     string    `json:"reason"`
	ChangeNote string    `json:"changeNote"`
}

var submitRiskListSchema = json.RawMessage(`{"type":"object","properties":{"risks":{"type":"array","description":"New risks, or submitted ones that are settled differently now. Items left out stay as they are. An empty list reports the current state.","items":{"type":"object","properties":{"id":{"type":"string","description":"Short stable id, such as R1."},"risk":{"type":"string","description":"What goes wrong, under which input or sequence, and what breaks. It can not change once submitted."},"test":{"type":"object","description":"The one test that fails when the risk is real. Give either test or reason.","properties":{"command":{"type":"array","items":{"type":"string"},"description":"The exact runPreset args. Select this one test in the one package that has it, with the verbose flag of the runner so that its output names the test."},"dir":{"type":"string","description":"The runPreset dir, when it is not the worktree root."},"env":{"type":"object","additionalProperties":{"type":"string"},"description":"The runPreset env, when the command needs one."},"name":{"type":"string","description":"The test name exactly as the runner prints it."}},"required":["command","name"]},"reason":{"type":"string","description":"Concrete reason why no test can cover the risk. The reviewer judges it."},"changeNote":{"type":"string","description":"Why a submitted risk is settled differently now. Required for that, and shown to the reviewer."}},"required":["id"]}}},"required":["risks"]}`)

// riskListTool is the model facing definition of submitRiskList. It changes no
// file, which is why it works before there is a list.
func (s *Session) riskListTool() *Tool {
	return &Tool{
		Name:        ToolSubmitRiskList,
		Description: "Careful mode: submit or extend the list of ways this change can go wrong, each settled by one test or a concrete reason. Files can not be changed before the first list, and submitted risks can not be removed.",
		Parameters:  submitRiskListSchema,
		ReadOnly:    true,
		handler:     s.toolSubmitRiskList,
	}
}

func (s *Session) toolSubmitRiskList(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Risks []riskInput `json:"risks"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	for i := range args.Risks {
		if test := args.Risks[i].Test; test != nil {
			if err := s.normalizeRiskTest(test); err != nil {
				return Result{Text: fmt.Sprintf("submitRiskList rejected, nothing was recorded: risk %q: %v", args.Risks[i].ID, err), IsError: true}, nil
			}
		}
	}
	// The content is read first: a folder that can not be read could never be
	// published, so the list does not open it for changes either.
	now, err := s.careful.read(ctx)
	if err != nil {
		return Result{Text: "submitRiskList rejected, nothing was recorded: " + err.Error(), IsError: true}, nil
	}
	kept, err := s.careful.merge(args.Risks)
	if err != nil {
		return Result{Text: "submitRiskList rejected, nothing was recorded: " + err.Error(), IsError: true}, nil
	}
	s.careful.mu.Lock()
	if s.careful.settled == "" {
		s.careful.settled = now.Fingerprint
	}
	total, open := len(s.careful.risks), s.careful.outstanding(now)
	s.careful.mu.Unlock()
	s.emit(ctx, EventRunRiskList, map[string]any{"risks": total, "submitted": len(args.Risks), "open": len(open)})
	text := fmt.Sprintf("risk list: %d risks", total)
	if len(kept) > 0 {
		text += "; kept unchanged: " + strings.Join(kept, ", ")
	}
	if len(open) == 0 {
		return Result{Text: text + ". Every risk is settled for the current content."}, nil
	}
	return Result{Text: text + ". Files can be changed now. Still open:\n- " + strings.Join(open, "\n- ")}, nil
}

// normalizeRiskTest checks that a listed command is one runPreset would accept,
// and names its folder the way toolRunPreset does.
func (s *Session) normalizeRiskTest(test *riskTest) error {
	test.Name = strings.TrimSpace(test.Name)
	switch {
	case len(test.Command) == 0 || strings.TrimSpace(test.Command[0]) == "":
		return errors.New("test.command must be the args of a runPreset call")
	case len(test.Command) > maxCommandArgs || len(strings.Join(test.Command, " ")) > maxRiskTextBytes:
		return errors.New("test.command is too long")
	case len(test.Name) < 3 || len(test.Name) > 300 || strings.ContainsAny(test.Name, "\r\n"):
		return errors.New("test.name must be the name the runner prints, on one line of 3 to 300 bytes")
	}
	dir, err := s.presetDir(test.Dir)
	if err != nil {
		return err
	}
	test.Dir = dir
	if err := s.sandbox.Policy().CheckCommand(test.Command); err != nil {
		return fmt.Errorf("test.command would be refused: %w", err)
	}
	return nil
}

var riskID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// merge adds new risks and settles submitted ones differently, all or nothing.
// It returns the ids of the submitted risks the call did not mention.
func (c *carefulMode) merge(inputs []riskInput) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := slices.Clone(c.risks)
	mentioned := map[string]bool{}
	for _, input := range inputs {
		id := strings.TrimSpace(input.ID)
		if !riskID.MatchString(id) {
			return nil, fmt.Errorf("id %q must be 1 to 40 letters, digits, dots, dashes or underscores", input.ID)
		}
		if mentioned[id] {
			return nil, fmt.Errorf("risk %s is listed twice", id)
		}
		mentioned[id] = true
		at := slices.IndexFunc(next, func(r risk) bool { return r.ID == id })
		item := risk{ID: id, Risk: strings.TrimSpace(input.Risk), Test: input.Test, Reason: strings.TrimSpace(input.Reason)}
		note := strings.TrimSpace(input.ChangeNote)
		if at >= 0 && item.Risk == "" {
			item.Risk = next[at].Risk
		}
		if err := item.validate(); err != nil {
			return nil, err
		}
		if at < 0 {
			next = append(next, item)
			continue
		}
		previous := next[at]
		if item.Risk != previous.Risk {
			return nil, fmt.Errorf("the text of risk %s can not change once submitted; add a new risk instead", id)
		}
		item.History = previous.History
		if item.settlement() != previous.settlement() {
			if !concrete(note) || len(note) > maxRiskTextBytes {
				return nil, fmt.Errorf("risk %s is already submitted with %s; settling it differently needs a changeNote that says why", id, previous.settlement())
			}
			item.History = append(slices.Clone(previous.History), fmt.Sprintf("was settled by %s; changed because: %s", previous.settlement(), note))
		}
		next[at] = item
	}
	if len(next) == 0 {
		return nil, errors.New("the list is empty; name at least one way this change can go wrong")
	}
	if len(next) > maxRisks {
		return nil, fmt.Errorf("more than %d risks; merge the ones one test can cover", maxRisks)
	}
	c.risks = next
	var kept []string
	for _, item := range next {
		if !mentioned[item.ID] {
			kept = append(kept, item.ID)
		}
	}
	return kept, nil
}

func (r risk) validate() error {
	switch {
	case !concrete(r.Risk):
		return fmt.Errorf("risk %s must say what goes wrong and when", r.ID)
	case len(r.Risk) > maxRiskTextBytes || len(r.Reason) > maxRiskTextBytes:
		return fmt.Errorf("risk %s is longer than %d bytes", r.ID, maxRiskTextBytes)
	case (r.Test == nil) == (r.Reason == ""):
		return fmt.Errorf("risk %s needs either a test or a reason", r.ID)
	case r.Test == nil && !concrete(r.Reason):
		return fmt.Errorf("the reason of risk %s must say concretely why no test can cover it", r.ID)
	}
	return nil
}

// concrete rejects the shortest ways of saying nothing. Whether a longer text
// holds is for the reviewer to judge.
func concrete(text string) bool { return utf8.RuneCountInString(text) >= minRiskReasonRune }

// digest identifies the risk list an approval was given for. c.mu must be held.
func (c *carefulMode) digest() string {
	encoded, _ := json.Marshal(c.risks)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func describeCommand(test riskTest) string {
	text := strings.Join(test.Command, " ")
	if test.Dir != "" {
		text += " (dir " + test.Dir + ")"
	}
	for _, name := range slices.Sorted(maps.Keys(test.Env)) {
		text += " " + name + "=" + test.Env[name]
	}
	return "`" + text + "`"
}

// joinCapped lists the first limit entries and how many are left.
func joinCapped(values []string, limit int) string {
	if len(values) <= limit {
		return strings.Join(values, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(values[:limit], ", "), len(values)-limit)
}
