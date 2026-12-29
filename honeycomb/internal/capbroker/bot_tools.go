package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The broker-owned L1 bot tools.
const (
	// BotToolListProjects lists the projects an L1 bot may observe.
	BotToolListProjects = "honeycomb_bot_list_projects"
	// BotToolProjectSummary reads the read-only summary of one project.
	BotToolProjectSummary = "honeycomb_bot_project_summary"
	// BotToolEscalatePlan drafts a plan for a human to confirm.
	BotToolEscalatePlan = "honeycomb_bot_escalate_plan"
)

// BotPlanDraftPendingHuman is the only status an escalation draft ever carries.
// A bot escalation is a proposal: it creates no executable task and dispatches
// nothing until a human confirms it outside the broker.
const BotPlanDraftPendingHuman = "pending_human_confirmation"

// The observation scope a project listing reports back to the caller.
const (
	// BotProjectScopeAll is the scope of a session with no domain binding: the
	// zero-domain default observes every project the host exposes.
	BotProjectScopeAll = "all"
	// BotProjectScopeDomain is the scope of a session bound to one domain.
	BotProjectScopeDomain = "domain"
)

// --- injected backend -----------------------------------------------------

// BotProject is one project an L1 bot may observe.
type BotProject struct {
	ProjectID string `json:"projectId"`
	DomainID  string `json:"domainId,omitempty"`
	Name      string `json:"name,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// BotProjectSummary is the read-only observation view of one project. DomainID
// is the field the domain scope is enforced against, so a backend that serves
// domain-scoped sessions must populate it: an empty value is refused for a
// session bound to a domain, which keeps an unknown domain failing closed.
type BotProjectSummary struct {
	ProjectID  string `json:"projectId"`
	DomainID   string `json:"domainId,omitempty"`
	Name       string `json:"name,omitempty"`
	Summary    string `json:"summary,omitempty"`
	OpenWork   int    `json:"openWork"`
	ActiveWork int    `json:"activeWork"`
	ReviewWork int    `json:"reviewWork"`
}

// BotPlanDraft is a plan a bot proposes and a human must confirm. Status is
// always BotPlanDraftPendingHuman: the broker never stores an approved draft.
type BotPlanDraft struct {
	DraftID     string   `json:"draftId"`
	ProjectID   string   `json:"projectId"`
	DomainID    string   `json:"domainId,omitempty"`
	Title       string   `json:"title"`
	Rationale   string   `json:"rationale,omitempty"`
	Steps       []string `json:"steps,omitempty"`
	RequestedBy string   `json:"requestedBy"`
	Status      string   `json:"status"`
}

// BotToolBackend is the host surface the broker-owned bot tools read and draft
// through. The broker owns identity and authorization; the backend owns the data
// and is only ever called with values the broker resolved from the session
// context rather than from agent arguments.
type BotToolBackend interface {
	// ListProjects returns the projects the host exposes. An empty domainID
	// means every domain, which is the zero-domain default.
	ListProjects(ctx context.Context, domainID string) ([]BotProject, error)
	// ProjectSummary returns the read-only summary of one project.
	ProjectSummary(ctx context.Context, projectID string) (BotProjectSummary, error)
	// CreatePlanDraft records a plan draft a human must confirm. It must not
	// create an executable task, dispatch work, or approve the draft.
	CreatePlanDraft(ctx context.Context, draft BotPlanDraft) (BotPlanDraft, error)
}

// --- tool surface ---------------------------------------------------------

// botToolset runs the bot tools against one backend.
type botToolset struct {
	backend BotToolBackend
}

// BotTools returns the builtin descriptions of the broker-owned L1 bot tools,
// ready to be registered on a firewall with WithBuiltin.
func BotTools() []BuiltinTool { return botToolSpecs() }

// botToolSpecs returns the builtin descriptions of the bot tools.
//
// honeycomb_bot_escalate_plan is registered with ReadOnly set on purpose. A bot
// runs as protocol.RunRoleBot, which IsReadOnlyRole treats as read-only, and the
// firewall refuses every builtin whose ReadOnly is false for a read-only role.
// The escalation tool therefore has to be a non-writing tool to be reachable at
// all, which is what it is: it writes no product state, it only records a draft
// a human must confirm, and its handler refuses every caller whose role is not
// protocol.RunRoleBot. The read-only gate over the ordinary write tools is
// untouched: those keep ReadOnly false and stay refused for a bot.
//
// Because the catalog filter is a ReadOnly filter, a non-bot role still sees the
// escalation tool in its catalog. Catalog visibility is not authorization: the
// role gate in the handler is what refuses those calls, with a policy denial.
func botToolSpecs() []BuiltinTool {
	return []BuiltinTool{
		{
			Name:        BotToolListProjects,
			Description: "List the projects this bot session may observe. Identity comes from the session context; an empty domain binding observes every project.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		{
			Name:        BotToolProjectSummary,
			Description: "Read the read-only summary of one project inside this session scope.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"projectId":{"type":"string"}},"required":["projectId"]}`),
		},
		{
			Name:        BotToolEscalatePlan,
			Description: "Draft a plan for a human to confirm. Bot sessions only; the broker never approves, schedules or dispatches the draft.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"projectId":{"type":"string"},"title":{"type":"string"},"rationale":{"type":"string"},"steps":{"type":"array","items":{"type":"string"}}},"required":["title"]}`),
		},
	}
}

// handler returns the BuiltinHandler of one bot tool name.
func (b *botToolset) handler(name string) BuiltinHandler {
	switch name {
	case BotToolListProjects:
		return b.listProjects
	case BotToolProjectSummary:
		return b.projectSummary
	case BotToolEscalatePlan:
		return b.escalatePlan
	default:
		return func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
		}
	}
}

// RegisterBotTools installs the three broker-owned L1 bot tools on fw.
func RegisterBotTools(fw *Firewall, backend BotToolBackend) error {
	if fw == nil {
		return errors.New("capbroker: bot tools require a firewall")
	}
	if backend == nil {
		return errors.New("capbroker: bot tools require a backend")
	}
	toolset := &botToolset{backend: backend}
	for _, tool := range botToolSpecs() {
		if err := fw.RegisterBuiltin(tool, toolset.handler(tool.Name)); err != nil {
			return err
		}
	}
	return nil
}

// deny builds the policy error of one refused bot call.
func (b *botToolset) deny(tool string, sess SessionContext, format string, args ...any) error {
	return &PolicyError{
		Tool:   tool,
		Server: BuiltinServer,
		Role:   sess.Role,
		Reason: fmt.Sprintf(format, args...),
	}
}

// --- authorization --------------------------------------------------------

// botProjectVisible reports whether a project listing entry belongs to the
// session scope. A session with no domain binding observes every project, which
// is the zero-domain default.
func botProjectVisible(sess SessionContext, project BotProject) bool {
	domain := strings.TrimSpace(sess.DomainID)
	if domain == "" {
		return true
	}
	return strings.TrimSpace(project.DomainID) == domain
}

// botProjectBindingDenial refuses a project outside the session project
// binding. A session without a project binding passes.
func (b *botToolset) botProjectBindingDenial(tool string, sess SessionContext, projectID string) error {
	bound := strings.TrimSpace(sess.ProjectID)
	if bound == "" || projectID == bound {
		return nil
	}
	return b.deny(tool, sess, "project %q is outside the session project %q", projectID, bound)
}

// botDomainDenial refuses a project outside the session domain binding. A
// session with no domain binding passes; a project whose domain the host did
// not report is refused for a domain-bound session, so an unknown domain fails
// closed.
func (b *botToolset) botDomainDenial(tool string, sess SessionContext, projectID, projectDomain string) error {
	domain := strings.TrimSpace(sess.DomainID)
	if domain == "" {
		return nil
	}
	if strings.TrimSpace(projectDomain) == domain {
		return nil
	}
	return b.deny(tool, sess, "project %q is outside the session domain %q", projectID, domain)
}

// --- handlers -------------------------------------------------------------

// botProjectList is the payload honeycomb_bot_list_projects reports.
type botProjectList struct {
	DomainID string       `json:"domainId,omitempty"`
	Scope    string       `json:"scope"`
	Projects []BotProject `json:"projects"`
	Total    int          `json:"total"`
}

// listProjects lists the projects the session may observe. The domain comes
// from the session context only: a domainId, botId or projectId an agent sends
// is ignored, so a forged argument can neither widen nor narrow the scope.
func (b *botToolset) listProjects(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	domain := strings.TrimSpace(sess.DomainID)
	projects, err := b.backend.ListProjects(ctx, domain)
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", BotToolListProjects, err)), nil
	}
	// The listing is filtered again here so a backend that ignores the domain
	// it was handed still cannot leak a project outside the session scope.
	visible := make([]BotProject, 0, len(projects))
	for _, project := range projects {
		if !botProjectVisible(sess, project) {
			continue
		}
		visible = append(visible, project)
	}
	sort.SliceStable(visible, func(i, j int) bool { return visible[i].ProjectID < visible[j].ProjectID })
	scope := BotProjectScopeDomain
	if domain == "" {
		scope = BotProjectScopeAll
	}
	return jsonToolResult(botProjectList{
		DomainID: domain,
		Scope:    scope,
		Projects: visible,
		Total:    len(visible),
	})
}

// projectSummary reads the read-only summary of one project inside the session
// scope. A project outside the session domain, or outside the session project
// binding, is refused with a policy denial.
func (b *botToolset) projectSummary(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	projectID := argString(args, "projectId", "project_id")
	if projectID == "" {
		projectID = strings.TrimSpace(sess.ProjectID)
	}
	if projectID == "" {
		return ErrorResult(fmt.Sprintf("%s: a project id is required", BotToolProjectSummary)), nil
	}
	if err := b.botProjectBindingDenial(BotToolProjectSummary, sess, projectID); err != nil {
		return ToolResult{}, err
	}
	summary, err := b.backend.ProjectSummary(ctx, projectID)
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", BotToolProjectSummary, err)), nil
	}
	if err := b.botDomainDenial(BotToolProjectSummary, sess, projectID, summary.DomainID); err != nil {
		return ToolResult{}, err
	}
	if strings.TrimSpace(summary.ProjectID) == "" {
		summary.ProjectID = projectID
	}
	return jsonToolResult(summary)
}

// escalatePlan drafts a plan a human must confirm. Only a bot session may call
// it, and the draft it produces is always pending human confirmation: the tool
// creates no task, schedules nothing, and reports no status other than
// BotPlanDraftPendingHuman whatever the caller or the backend sends back.
func (b *botToolset) escalatePlan(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if sess.Role != protocol.RunRoleBot {
		return ToolResult{}, b.deny(BotToolEscalatePlan, sess,
			"role %q may not escalate a plan draft; only %q may", sess.Role, protocol.RunRoleBot)
	}
	title := argString(args, "title", "name")
	if title == "" {
		return ErrorResult(fmt.Sprintf("%s: a plan title is required", BotToolEscalatePlan)), nil
	}
	projectID := argString(args, "projectId", "project_id")
	if projectID == "" {
		projectID = strings.TrimSpace(sess.ProjectID)
	}
	if projectID == "" {
		return ErrorResult(fmt.Sprintf("%s: a project id is required", BotToolEscalatePlan)), nil
	}
	if err := b.botProjectBindingDenial(BotToolEscalatePlan, sess, projectID); err != nil {
		return ToolResult{}, err
	}
	// The target project is resolved before anything is drafted, so a plan can
	// never be proposed for a project outside the session scope.
	summary, err := b.backend.ProjectSummary(ctx, projectID)
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", BotToolEscalatePlan, err)), nil
	}
	if err := b.botDomainDenial(BotToolEscalatePlan, sess, projectID, summary.DomainID); err != nil {
		return ToolResult{}, err
	}
	draft, err := b.backend.CreatePlanDraft(ctx, BotPlanDraft{
		ProjectID:   projectID,
		DomainID:    firstNonEmpty(summary.DomainID, strings.TrimSpace(sess.DomainID)),
		Title:       title,
		Rationale:   argString(args, "rationale", "summary", "body"),
		Steps:       botArgStrings(args, "steps"),
		RequestedBy: strings.TrimSpace(sess.Actor),
		Status:      BotPlanDraftPendingHuman,
	})
	if err != nil {
		return ErrorResult(fmt.Sprintf("%s: %v", BotToolEscalatePlan, err)), nil
	}
	if strings.TrimSpace(draft.DraftID) == "" {
		return ErrorResult(fmt.Sprintf("%s: the plan draft was not recorded", BotToolEscalatePlan)), nil
	}
	// A draft is a proposal and nothing else, so the reported status is forced
	// back to pending even if the backend answered with something else.
	draft.Status = BotPlanDraftPendingHuman
	if strings.TrimSpace(draft.ProjectID) == "" {
		draft.ProjectID = projectID
	}
	if strings.TrimSpace(draft.RequestedBy) == "" {
		draft.RequestedBy = strings.TrimSpace(sess.Actor)
	}
	return jsonToolResult(draft)
}

// botArgStrings reads a list argument an agent may send as a JSON array of
// strings. Any other shape is ignored rather than guessed at.
func botArgStrings(args map[string]any, names ...string) []string {
	for _, name := range names {
		raw, ok := args[name]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case []string:
			return trimmedStrings(value)
		case []any:
			out := make([]string, 0, len(value))
			for _, item := range value {
				if text, ok := item.(string); ok {
					out = append(out, text)
				}
			}
			return trimmedStrings(out)
		}
	}
	return nil
}

// trimmedStrings drops blank entries and surrounding space from a list argument.
func trimmedStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
