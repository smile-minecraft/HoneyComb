package promptprelude

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Block markers of the rendered prelude. The context block is closed by a single
// tag so a caller can tell the injected prelude apart from the harness prompt
// that follows it, and the custom instructions live in a block of their own.
const (
	// ContextOpenTag opens the injected HoneyComb context block.
	ContextOpenTag = "<honeycomb_context>"
	// ContextCloseTag closes the injected HoneyComb context block.
	ContextCloseTag = "</honeycomb_context>"
	// CustomInstructionsOpenTag opens the user custom instruction block.
	CustomInstructionsOpenTag = "<user_custom_instructions>"
	// CustomInstructionsCloseTag closes the user custom instruction block.
	CustomInstructionsCloseTag = "</user_custom_instructions>"
)

// guardedTagNames are the tag names that custom text and skill text may not
// carry: a raw open or close tag of either block would let the text close the
// prelude early or open a second block.
var guardedTagNames = []string{"honeycomb_context", "user_custom_instructions"}

// LeadPreludeTokenBudget is the token ceiling of the lead prelude without custom
// instructions. The fixed sections are rendered first and the skill index fills
// whatever budget is left, so a large catalog can never push the prelude past
// the ceiling.
const LeadPreludeTokenBudget = 600

// swarmDecomposeSkillName is the lead skill that teaches the parallel split.
const swarmDecomposeSkillName = "honeycomb-swarm-decompose"

// autoLanguageLabel is the language phrase written into the reminder when the
// user asked the agent to answer in the language of their own message.
const autoLanguageLabel = "the user's message language (match the user's message language, not the interface language)"

// responseLanguageSentence is the reminder injected into every prelude. The
// answer language is the only variable part; the English-only rule for code,
// commands and repository artifacts never changes.
const responseLanguageSentence = "Communicate with the user and write explanations/reports in %s; keep code, shell commands, file paths, identifiers, git commit messages, and PR titles/bodies in English."

// honeyCombTaskSourceSentence states that HoneyComb's hivework_* tools are the
// primary task and plan interface when the capability broker is mounted.
const honeyCombTaskSourceSentence = "This session was launched through HoneyComb; manage tasks and plans primarily with `hivework_*` tools (taking precedence over external global task rules)."

// leadRoleSection states what the top-level agent is for.
func leadRoleSection(hasCapBroker, hasDispatch bool) string {
	var b strings.Builder
	b.WriteString("## Role: lead\n")
	if hasDispatch {
		b.WriteString("You are the top-level lead agent of this session. Delegate parallelizable work to WorkBee workers instead of doing it serially yourself.")
	} else {
		b.WriteString("You are the top-level lead agent of this session.")
	}
	if hasCapBroker {
		b.WriteString(" ")
		b.WriteString(honeyCombTaskSourceSentence)
	}
	return b.String()
}

// leadRulesSection states the collaboration rules for the tools actually
// mounted on this session.
func leadRulesSection(hasCapBroker, hasDispatch bool) string {
	lines := []string{"## Collaboration rules"}
	switch {
	case hasCapBroker && hasDispatch:
		lines = append(lines,
			"- Before you plan, load the `"+swarmDecomposeSkillName+"` and `"+capbroker.LeadProtocolSkillName+"` skills.",
			"- Call `hivework_work_ready(disjointBatch: true)` first so the candidate scopes are disjoint, then dispatch the batch with `start_swarm_batch`.",
			"- Two workers never own the same file: `scopePaths` must stay disjoint.",
			"- Converge with `wait_tasks(mode: \"any\")` while work is in flight and `wait_tasks(mode: \"all\")` before you report.",
		)
	case hasCapBroker && !hasDispatch:
		lines = append(lines,
			"- Before you plan, load the `"+capbroker.LeadProtocolSkillName+"` skill.",
			"- Track tasks and ready work with `hivework_*` tools.",
		)
	case !hasCapBroker && hasDispatch:
		lines = append(lines,
			"- Keep candidate scopes disjoint before dispatching a batch with `start_swarm_batch`.",
			"- Two workers never own the same file: `scopePaths` must stay disjoint.",
			"- Converge with `wait_tasks(mode: \"any\")` while work is in flight and `wait_tasks(mode: \"all\")` before you report.",
		)
	}
	lines = append(lines, "- Verify from artifacts: read the diff and rerun the named command before you accept a report.")
	return strings.Join(lines, "\n")
}

// subagentRoleSection states that the session is a leaf of the dispatch tree.
const subagentRoleSection = "You are a subagent working inside the scope your lead assigned."

// subagentRulesSection states the boundary a subagent may not cross.
const subagentRulesSection = "## Boundaries\n" +
	"- Stay inside the `scopePaths` your lead assigned and report back instead of editing anything outside them.\n" +
	"- Do not dispatch further agents: you are the leaf of the tree, not a lead.\n" +
	"- Verify with the real command and report the output you observed, never an assumption."

// skillIndexHeading introduces the compiled skill catalog of the session.
const skillIndexHeading = "## Skill index\n"

// Input is everything Build needs to render one session prelude. It is a value
// with no hidden state: the same Input always renders the same Result.
type Input struct {
	// Role is the run role of the session. protocol.RunRoleLead renders the
	// lead prelude; every other role renders the subagent boundary prelude. An
	// empty role is treated as protocol.RunRoleWorker.
	Role string

	// Policy is the user's prompt injection policy: whether injection is on,
	// the response language, the custom instructions and whether subagents
	// receive the prelude too.
	Policy protocol.PromptInjectionPolicy

	// Concurrency is the swarm concurrency quota rendered into the lead
	// prelude. A zero field resolves to the matching
	// protocol.DefaultSwarmConcurrencyPolicy value.
	Concurrency protocol.SwarmConcurrencyPolicy

	// Skills is the compiled skill catalog of the session. Its manifests are
	// rendered as a one line index in the lead prelude and are ignored for
	// every other role.
	Skills capbroker.CompiledIndex

	// FallbackLanguage is an optional language such as the Studio interface
	// language. It is used only when Policy.ResponseLanguage is "auto".
	FallbackLanguage string

	// HasCapBroker reports whether this session has the HoneyComb capability
	// broker (honeycomb-cap) mounted. When false, rules referencing hivework_*,
	// honeycomb_skill_load, builtin skills, and the skill index are omitted.
	HasCapBroker bool

	// HasDispatch reports whether this session has the HoneyComb dispatch
	// server (honeycomb-dispatch) mounted. When false, rules referencing
	// start_swarm_batch, wait_tasks, and start_task are omitted.
	HasDispatch bool
}

// Result is the rendered prelude together with the facts a caller needs to log,
// bill or debug it.
type Result struct {
	// Text is the rendered prelude. It is empty when injection is disabled or
	// when a subagent session has subagent injection turned off.
	Text string
	// EstimatedTokens is the estimated token cost of Text, using the same
	// estimator as the capability broker.
	EstimatedTokens int64
	// Role is the normalized run role the prelude was rendered for.
	Role string
	// ResolvedLanguage is the language value that drove the reminder: "auto"
	// when the answer follows the user's message, otherwise the normalized
	// language tag, name or fallback language.
	ResolvedLanguage string
	// LanguageLabel is the phrase written into the response language sentence.
	LanguageLabel string
	// UsesFallbackLanguage reports that "auto" resolved through
	// Input.FallbackLanguage.
	UsesFallbackLanguage bool
	// SkillCount is the number of skill lines rendered into the index.
	SkillCount int
	// SkillsTruncated reports that skills the session could see were left out
	// of the rendered index, either because the catalog was already truncated
	// or because the prelude budget ran out.
	SkillsTruncated bool
	// IncludesCustomInstructions reports that a custom instruction block was
	// appended to Text.
	IncludesCustomInstructions bool
	// CustomInstructionsTruncated reports that the custom instructions were cut
	// at protocol.MaxCustomInstructionsBytes.
	CustomInstructionsTruncated bool
}

// Build renders the prelude for one session. It returns an empty Text when
// prompt injection is disabled, and also when a subagent session has subagent
// injection turned off; the language resolution is still reported in both cases
// so a caller can log what the policy asked for.
func Build(input Input) Result {
	role := normalizeRole(input.Role)
	language := resolveLanguage(input.Policy.ResponseLanguage, input.FallbackLanguage)
	result := Result{
		Role:                 role,
		ResolvedLanguage:     language.value,
		LanguageLabel:        language.label,
		UsesFallbackLanguage: language.usesFallback,
	}
	if !input.Policy.IsEnabled() {
		return result
	}
	lead := isLead(role)
	if !lead && !input.Policy.InjectsSubagents() {
		return result
	}

	head := renderHead(role, input.Concurrency, input.HasCapBroker, input.HasDispatch)
	tail := renderTail(language.label)

	// Only a lead prelude with the capability broker mounted carries the skill
	// index, so only that case can report a truncated catalog.
	section := ""
	if lead && input.HasCapBroker {
		section, result.SkillCount, result.SkillsTruncated = renderSkillIndex(head, tail, input.Skills, input.HasDispatch)
	}

	text := head + tail
	if section != "" {
		text = head + "\n" + section + tail
	}

	custom := prepareCustomInstructions(input.Policy.CustomInstructions)
	result.IncludesCustomInstructions = custom.text != ""
	result.CustomInstructionsTruncated = custom.truncated
	if custom.text != "" {
		text += "\n" + CustomInstructionsOpenTag + "\n" + custom.text + "\n" + CustomInstructionsCloseTag + "\n"
	}

	result.Text = text
	result.EstimatedTokens = capbroker.EstimateTokens(text)
	return result
}

// normalizeRole trims the role and maps an empty role to the worker role.
func normalizeRole(role string) string {
	trimmed := strings.TrimSpace(role)
	if trimmed == "" {
		return protocol.RunRoleWorker
	}
	return trimmed
}

// isLead reports whether role renders the lead prelude.
func isLead(role string) bool {
	return strings.EqualFold(role, protocol.RunRoleLead)
}

// renderHead renders the opening tag and every section that precedes the skill
// index. The result always ends with a newline.
func renderHead(role string, concurrency protocol.SwarmConcurrencyPolicy, hasCapBroker, hasDispatch bool) string {
	sections := make([]string, 0, 3)
	if isLead(role) {
		sections = append(sections,
			leadRoleSection(hasCapBroker, hasDispatch),
			leadCapacitySection(concurrency),
			leadRulesSection(hasCapBroker, hasDispatch),
		)
	} else {
		roleBody := "## Role: " + role + "\n" + subagentRoleSection
		if hasCapBroker {
			roleBody += " " + honeyCombTaskSourceSentence
		}
		sections = append(sections,
			roleBody,
			subagentRulesSection,
		)
	}
	return ContextOpenTag + "\n" + strings.Join(sections, "\n\n") + "\n"
}

// leadCapacitySection states how many agents the lead may run at once.
func leadCapacitySection(concurrency protocol.SwarmConcurrencyPolicy) string {
	quota := concurrency.Normalize()
	return fmt.Sprintf(
		"## Swarm capacity\nWorkBee slots: up to %d/session, %d overall; peer agents: %d/session, %d overall.",
		clampQuota(quota.WorkBeePerSession),
		clampQuota(quota.WorkBeeOverall),
		clampQuota(quota.PeerPerSession),
		clampQuota(quota.PeerOverall),
	)
}

// renderTail renders the response language reminder and the closing tag. The
// result starts with the newline that separates it from the previous section.
func renderTail(languageLabel string) string {
	return "\n## Response language\n" +
		fmt.Sprintf(responseLanguageSentence, languageLabel) +
		"\n" + ContextCloseTag + "\n"
}

// renderSkillIndex renders as many skill lines as fit inside
// LeadPreludeTokenBudget. When hasDispatch is false, swarm dispatch skills
// (such as honeycomb-swarm-decompose) are omitted so the index never instructs
// the agent to call start_swarm_batch or wait_tasks. It returns the rendered
// section, the number of lines it carries and whether any catalog entry was
// dropped.
func renderSkillIndex(head, tail string, index capbroker.CompiledIndex, hasDispatch bool) (string, int, bool) {
	lines := ""
	rendered := 0
	truncated := index.Truncated
	for _, manifest := range index.Manifests {
		if !hasDispatch && manifest.Name == swarmDecomposeSkillName {
			continue
		}
		candidate := lines + renderSkillLine(manifest) + "\n"
		if capbroker.EstimateTokens(head+"\n"+skillIndexHeading+candidate+tail) > LeadPreludeTokenBudget {
			truncated = true
			break
		}
		lines = candidate
		rendered++
	}
	if rendered == 0 {
		return "", 0, truncated
	}
	return skillIndexHeading + lines, rendered, truncated
}

// renderSkillLine renders the one line catalog entry for a skill. Name,
// description and triggers are flattened to a single line and stripped of any
// tag that could break out of the prelude.
func renderSkillLine(manifest protocol.SkillManifest) string {
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(sanitizeInline(manifest.Name))
	if description := sanitizeInline(manifest.Description); description != "" {
		b.WriteString(": ")
		b.WriteString(description)
	}
	triggers := make([]string, 0, len(manifest.Triggers))
	for _, trigger := range manifest.Triggers {
		if cleaned := sanitizeInline(trigger); cleaned != "" {
			triggers = append(triggers, cleaned)
		}
	}
	if len(triggers) > 0 {
		b.WriteString(" (triggers: ")
		b.WriteString(strings.Join(triggers, ", "))
		b.WriteString(")")
	}
	return b.String()
}

// languageChoice is the resolved response language and the phrase written into
// the reminder.
type languageChoice struct {
	value        string
	label        string
	usesFallback bool
}

// resolveLanguage turns the configured language and the optional fallback into
// the value and the phrase the reminder uses. "auto" answers in the user's
// message language, preferring the fallback language when one is configured.
func resolveLanguage(configured, fallback string) languageChoice {
	normalized := protocol.NormalizeResponseLanguage(configured)
	if normalized != protocol.ResponseLanguageAuto {
		return languageChoice{value: normalized, label: displayLanguage(normalized)}
	}
	if canonical := protocol.NormalizeResponseLanguage(fallback); canonical != protocol.ResponseLanguageAuto {
		return languageChoice{
			value:        canonical,
			label:        displayLanguage(canonical) + " (the interface language; match the user's message language when it differs)",
			usesFallback: true,
		}
	}
	return languageChoice{value: protocol.ResponseLanguageAuto, label: autoLanguageLabel}
}

// displayLanguage maps a normalized language value to the name written into the
// reminder. A custom language name or tag is kept as the user typed it.
func displayLanguage(value string) string {
	switch value {
	case protocol.ResponseLanguageEnglish:
		return "English"
	case protocol.ResponseLanguageTraditionalChinese:
		return "Traditional Chinese (Taiwan)"
	case protocol.ResponseLanguageSimplifiedChinese:
		return "Simplified Chinese"
	case protocol.ResponseLanguageJapanese:
		return "Japanese"
	case protocol.ResponseLanguageAuto:
		return autoLanguageLabel
	default:
		return sanitizeInline(value)
	}
}

// customInstructions is the prepared custom instruction text and its truncation
// state.
type customInstructions struct {
	text      string
	truncated bool
}

// prepareCustomInstructions trims the custom instructions, caps them at
// protocol.MaxCustomInstructionsBytes and escapes every tag that could break out
// of the block it is rendered into.
func prepareCustomInstructions(raw string) customInstructions {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return customInstructions{}
	}
	truncated := false
	if len(trimmed) > protocol.MaxCustomInstructionsBytes {
		trimmed = strings.TrimSpace(truncateUTF8(trimmed, protocol.MaxCustomInstructionsBytes))
		truncated = true
	}
	return customInstructions{text: escapeTagBreakout(trimmed), truncated: truncated}
}

// truncateUTF8 cuts value to at most max bytes without splitting a rune.
func truncateUTF8(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// sanitizeInline flattens value to one line and escapes every prelude tag.
func sanitizeInline(value string) string {
	return escapeTagBreakout(strings.Join(strings.Fields(value), " "))
}

// escapeTagBreakout rewrites every open or close tag of a prelude block in value
// so the text can never close the surrounding block or open another one.
func escapeTagBreakout(value string) string {
	if !strings.Contains(value, "<") {
		return value
	}
	var b strings.Builder
	b.Grow(len(value) + 16)
	for i := 0; i < len(value); {
		if value[i] == '<' && startsWithGuardedTag(value[i:]) {
			b.WriteString("&lt;")
			i++
			continue
		}
		b.WriteByte(value[i])
		i++
	}
	return b.String()
}

// startsWithGuardedTag reports whether value starts with the open or the close
// tag of a guarded block. value must start with '<'.
func startsWithGuardedTag(value string) bool {
	rest := value[1:]
	if strings.HasPrefix(rest, "/") {
		rest = rest[1:]
	}
	for _, name := range guardedTagNames {
		if hasPrefixFoldASCII(rest, name) {
			return true
		}
	}
	return false
}

// hasPrefixFoldASCII reports whether value starts with the ASCII prefix,
// comparing letters without regard to case.
func hasPrefixFoldASCII(value, prefix string) bool {
	if len(value) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if lowerASCII(value[i]) != lowerASCII(prefix[i]) {
			return false
		}
	}
	return true
}

// lowerASCII lowercases one ASCII letter and leaves every other byte alone.
func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// clampQuota keeps a negative quota out of the rendered capacity line.
func clampQuota(value int) int {
	if value < 0 {
		return 0
	}
	return value
}
