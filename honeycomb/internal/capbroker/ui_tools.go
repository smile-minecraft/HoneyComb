package capbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The broker-owned GenUI presentation tools.
const (
	// UIToolRender renders or replaces a whole GenUI artifact.
	UIToolRender = "honeycomb_ui_render"
	// UIToolPatch applies one nodeId-addressed UIPatch to an artifact.
	UIToolPatch = "honeycomb_ui_patch"
	// UIToolSurface opens, updates or closes an ephemeral surface.
	UIToolSurface = "honeycomb_ui_surface"
)

// presentationToolNames classifies the GenUI tools as safe presentation tools.
// They carry no product write side effect, so the read-only role gate must not
// block them for bots and reviewers; the presentation role matrix below decides
// what each role may present instead.
var presentationToolNames = map[string]struct{}{
	UIToolRender:  {},
	UIToolPatch:   {},
	UIToolSurface: {},
}

// IsPresentationTool reports whether name is one of the broker-owned GenUI
// presentation tools.
func IsPresentationTool(name string) bool {
	_, ok := presentationToolNames[name]
	return ok
}

// presentationPolicy is the role matrix of the presentation tools: which
// surface kinds, action targets and node types a run role may present.
type presentationPolicy struct {
	surfaceKinds   map[protocol.UISurfaceKind]struct{}
	actionTargets  map[protocol.UIActionTarget]struct{}
	allowForms     bool
	allowApproval  bool
	requireOwnWork bool
}

func newPresentationPolicy(kinds []protocol.UISurfaceKind, targets []protocol.UIActionTarget, allowForms, allowApproval, requireOwnWork bool) presentationPolicy {
	policy := presentationPolicy{
		surfaceKinds:   make(map[protocol.UISurfaceKind]struct{}, len(kinds)),
		actionTargets:  make(map[protocol.UIActionTarget]struct{}, len(targets)),
		allowForms:     allowForms,
		allowApproval:  allowApproval,
		requireOwnWork: requireOwnWork,
	}
	for _, kind := range kinds {
		policy.surfaceKinds[kind] = struct{}{}
	}
	for _, target := range targets {
		policy.actionTargets[target] = struct{}{}
	}
	return policy
}

// presentationPolicyFor returns the matrix row of one run role. An unknown role
// has no row and is refused.
func presentationPolicyFor(role string) (presentationPolicy, bool) {
	switch role {
	case protocol.RunRoleBot:
		return newPresentationPolicy(
			[]protocol.UISurfaceKind{protocol.UISurfaceInline, protocol.UISurfaceSpotWidget},
			[]protocol.UIActionTarget{
				protocol.UIActionTargetAgentReply,
				protocol.UIActionTargetApprovalDecision,
				protocol.UIActionTargetUINavigate,
			},
			false, true, false,
		), true
	case protocol.RunRoleLead:
		return newPresentationPolicy(
			protocol.UISurfaceKindValues(),
			protocol.UIActionTargetValues(),
			true, true, false,
		), true
	case protocol.RunRoleWorker:
		return newPresentationPolicy(
			[]protocol.UISurfaceKind{protocol.UISurfaceHexPopover},
			[]protocol.UIActionTarget{
				protocol.UIActionTargetAgentReply,
				protocol.UIActionTargetUINavigate,
			},
			true, false, true,
		), true
	case protocol.RunRoleReviewer:
		return newPresentationPolicy(
			[]protocol.UISurfaceKind{protocol.UISurfaceInline},
			[]protocol.UIActionTarget{
				protocol.UIActionTargetAgentReply,
				protocol.UIActionTargetApprovalDecision,
				protocol.UIActionTargetUINavigate,
			},
			false, true, true,
		), true
	default:
		return presentationPolicy{}, false
	}
}

// uiOwnerTier maps a run role onto the agent tier stored on the artifact.
func uiOwnerTier(role string) protocol.AgentTier {
	switch role {
	case protocol.RunRoleBot:
		return protocol.TierBot
	case protocol.RunRoleLead:
		return protocol.TierLead
	default:
		return protocol.TierSubagent
	}
}

// uiSessionID derives the GenUI session id of one broker session. The id never
// carries the raw token: it is derived from the session fingerprint the audit
// trail already uses. The actor fallback is hashed and truncated the same way,
// so a session id stays far below genui.MaxSessionIDLength whatever the actor
// name looks like; a session without a token and without an actor has no GenUI
// session at all.
func uiSessionID(sess SessionContext) string {
	if id := sessionFingerprint(sess.Token); id != "" {
		return "sess-" + id
	}
	actor := strings.TrimSpace(sess.Actor)
	if actor == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(actor))
	return "sess-actor-" + hex.EncodeToString(sum[:8])
}

// uiToolset runs the presentation tools against one GenUI runtime.
type uiToolset struct {
	fw *Firewall
	rt *genui.Runtime
}

// uiToolSpecs returns the builtin descriptions of the presentation tools.
func uiToolSpecs() []BuiltinTool {
	const identity = `"projectId":{"type":"string"},"workId":{"type":"string"},"sessionId":{"type":"string"},"ownerActor":{"type":"string"},"ownerTier":{"type":"string"}`
	renderSchema := `{"type":"object","properties":{"artifactId":{"type":"string"},"surfaceKind":{"type":"string"},"title":{"type":"string"},"turnId":{"type":"string"},"ttlSeconds":{"type":"integer"},"tree":{"type":"object"},"resolvedActions":{"type":"array"},` + identity + `},"required":["artifactId","surfaceKind","title","tree"]}`
	patchSchema := `{"type":"object","properties":{"artifactId":{"type":"string"},"baseRevision":{"type":"integer"},"patch":{"type":"object"},` + identity + `},"required":["artifactId","baseRevision","patch"]}`
	surfaceSchema := `{"type":"object","properties":{"op":{"type":"string","enum":["open","update","close"]},"artifactId":{"type":"string"},"title":{"type":"string"},"turnId":{"type":"string"},"ttlSeconds":{"type":"integer"},"tree":{"type":"object"},"resolvedActions":{"type":"array"},"reason":{"type":"string"},` + identity + `},"required":["op","artifactId"]}`
	return []BuiltinTool{
		{
			Name:        UIToolRender,
			Description: "Render or replace a GenUI artifact. Identity fields are overwritten from the session context.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(renderSchema),
		},
		{
			Name:        UIToolPatch,
			Description: "Apply one nodeId-addressed UIPatch to a GenUI artifact at an exact base revision.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(patchSchema),
		},
		{
			Name:        UIToolSurface,
			Description: "Open, update or close an ephemeral GenUI surface.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(surfaceSchema),
		},
	}
}

// handler returns the BuiltinHandler for one presentation tool name.
func (u *uiToolset) handler(name string) BuiltinHandler {
	switch name {
	case UIToolRender:
		return u.render
	case UIToolPatch:
		return u.patch
	case UIToolSurface:
		return u.surface
	default:
		return func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
		}
	}
}

// deny builds the policy error of one refused presentation call.
func (u *uiToolset) deny(tool string, sess SessionContext, format string, args ...any) error {
	return &PolicyError{
		Tool:   tool,
		Server: BuiltinServer,
		Role:   sess.Role,
		Reason: fmt.Sprintf(format, args...),
	}
}

// uiArtifactUnavailableMessage is the one fixed sentence every cross-session
// refusal carries. It discloses neither that the artifact exists nor which
// session holds it, so a refusal can never be used to probe for another
// session's artifacts.
const uiArtifactUnavailableMessage = "the artifact is not available in this session"

// uiRuntimeMessage is the message an agent reads for one GenUI runtime
// failure. Errors that can name another session's artifact collapse to a fixed
// sentence, so a cross-session refusal never discloses the other session; the
// remaining errors describe the caller's own artifact and stay specific.
func uiRuntimeMessage(err error) string {
	switch {
	case errors.Is(err, genui.ErrArtifactConflict), errors.Is(err, genui.ErrSessionMismatch):
		return uiArtifactUnavailableMessage
	case errors.Is(err, genui.ErrSessionIDInvalid):
		return "the session binding is not usable for GenUI"
	default:
		return err.Error()
	}
}

// runtimeFailure turns a GenUI runtime failure into the tool outcome. A forged
// approval status is a policy denial; every other failure is a tool error the
// calling agent reads and fixes.
func (u *uiToolset) runtimeFailure(tool string, sess SessionContext, err error) (ToolResult, error) {
	if errors.Is(err, genui.ErrForgedApproval) {
		return ToolResult{}, u.deny(tool, sess, "%s", uiRuntimeMessage(err))
	}
	return ErrorResult(uiRuntimeMessage(err)), nil
}

// uiArtifactArgs is the argument shape shared by the render and surface tools.
// Identity fields are accepted only so a forged claim can be refused: the
// stored artifact always carries the session identity.
type uiArtifactArgs struct {
	ArtifactID      string                      `json:"artifactId"`
	SurfaceKind     protocol.UISurfaceKind      `json:"surfaceKind"`
	Title           string                      `json:"title"`
	TurnID          string                      `json:"turnId,omitempty"`
	TTLSeconds      int                         `json:"ttlSeconds,omitempty"`
	Tree            json.RawMessage             `json:"tree"`
	ResolvedActions []protocol.UIResolvedAction `json:"resolvedActions,omitempty"`
	ProjectID       string                      `json:"projectId,omitempty"`
	WorkID          string                      `json:"workId,omitempty"`
	SessionID       string                      `json:"sessionId,omitempty"`
	OwnerActor      string                      `json:"ownerActor,omitempty"`
	OwnerTier       protocol.AgentTier          `json:"ownerTier,omitempty"`
}

// checkIdentityClaims refuses an argument that contradicts the session
// identity. A missing claim is normal; a contradicting one is an attempt to
// present across projects, works or sessions, or to impersonate another actor
// or tier.
func (u *uiToolset) checkIdentityClaims(tool string, sess SessionContext, claims uiArtifactArgs) error {
	projectID := strings.TrimSpace(sess.ProjectID)
	if projectID == "" {
		return u.deny(tool, sess, "the session carries no project binding")
	}
	if claimed := strings.TrimSpace(claims.ProjectID); claimed != "" && claimed != projectID {
		return u.deny(tool, sess, "cross-project presentation: project %q is outside the session project %q", claimed, projectID)
	}
	if claimed := strings.TrimSpace(claims.SessionID); claimed != "" && claimed != uiSessionID(sess) {
		return u.deny(tool, sess, "cross-session presentation: session %q is not the calling session", claimed)
	}
	if claimed := strings.TrimSpace(claims.WorkID); claimed != "" && claimed != strings.TrimSpace(sess.WorkID) {
		return u.deny(tool, sess, "cross-work presentation: work %q is outside the session work binding", claimed)
	}
	if claimed := strings.TrimSpace(claims.OwnerActor); claimed != "" && claimed != strings.TrimSpace(sess.Actor) {
		return u.deny(tool, sess, "impersonation: actor %q is not the calling actor", claimed)
	}
	if claimed := claims.OwnerTier; claimed != "" && claimed != uiOwnerTier(sess.Role) {
		return u.deny(tool, sess, "tier escalation: tier %q is not the tier of role %q", claimed, sess.Role)
	}
	return nil
}

// buildArtifact turns validated arguments into an artifact whose identity
// fields are taken from the session context, never from the arguments.
func (u *uiToolset) buildArtifact(sess SessionContext, tool string, args uiArtifactArgs) (protocol.UIArtifact, error) {
	if err := u.checkIdentityClaims(tool, sess, args); err != nil {
		return protocol.UIArtifact{}, err
	}
	artifactID := strings.TrimSpace(args.ArtifactID)
	if artifactID == "" {
		return protocol.UIArtifact{}, u.deny(tool, sess, "artifactId is required")
	}
	var tree protocol.DeclarativeUINode
	if len(args.Tree) > 0 {
		if err := json.Unmarshal(args.Tree, &tree); err != nil {
			return protocol.UIArtifact{}, u.deny(tool, sess, "tree is not a valid declarative UI node: %v", err)
		}
	}
	return protocol.UIArtifact{
		ID:              artifactID,
		SurfaceKind:     args.SurfaceKind,
		ProjectID:       strings.TrimSpace(sess.ProjectID),
		SessionID:       uiSessionID(sess),
		TurnID:          strings.TrimSpace(args.TurnID),
		WorkID:          strings.TrimSpace(sess.WorkID),
		OwnerActor:      strings.TrimSpace(sess.Actor),
		OwnerTier:       uiOwnerTier(sess.Role),
		Title:           args.Title,
		Tree:            tree,
		ResolvedActions: append([]protocol.UIResolvedAction(nil), args.ResolvedActions...),
		TTLSeconds:      args.TTLSeconds,
	}, nil
}

// checkPresentation enforces the role matrix on one artifact that is about to
// be stored.
func (u *uiToolset) checkPresentation(sess SessionContext, tool string, artifact protocol.UIArtifact) error {
	policy, ok := presentationPolicyFor(sess.Role)
	if !ok {
		return u.deny(tool, sess, "role %q may not present GenUI", sess.Role)
	}
	if _, allowed := policy.surfaceKinds[artifact.SurfaceKind]; !allowed {
		return u.deny(tool, sess, "role %q may not present surface kind %q", sess.Role, artifact.SurfaceKind)
	}
	if policy.requireOwnWork {
		workID := strings.TrimSpace(sess.WorkID)
		if workID == "" {
			return u.deny(tool, sess, "role %q may only present UI bound to its own work item", sess.Role)
		}
		if artifact.WorkID != workID {
			return u.deny(tool, sess, "role %q may only present UI bound to work %q", sess.Role, workID)
		}
	}
	for _, action := range artifact.ResolvedActions {
		if _, allowed := policy.actionTargets[action.Target]; !allowed {
			return u.deny(tool, sess, "role %q may not expose actions targeting %q", sess.Role, action.Target)
		}
	}
	return u.checkTreeNodes(sess, tool, policy, artifact.Tree)
}

// checkTreeNodes refuses node types the role may not present: forms for bots
// and reviewers, approval cards for workers.
func (u *uiToolset) checkTreeNodes(sess SessionContext, tool string, policy presentationPolicy, root protocol.DeclarativeUINode) error {
	if root.ID == "" && root.Type == "" && len(root.Children) == 0 {
		return nil
	}
	var walk func(node *protocol.DeclarativeUINode) error
	walk = func(node *protocol.DeclarativeUINode) error {
		switch node.Type {
		case protocol.UINodeForm:
			if !policy.allowForms {
				return u.deny(tool, sess, "role %q may not present form node %q", sess.Role, node.ID)
			}
		case protocol.UINodeApproval:
			if !policy.allowApproval {
				return u.deny(tool, sess, "role %q may not present approval node %q", sess.Role, node.ID)
			}
		}
		for i := range node.Children {
			if err := walk(&node.Children[i]); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(&root)
}

// render implements honeycomb_ui_render.
func (u *uiToolset) render(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if u.rt == nil {
		return ErrorResult("capbroker: the GenUI runtime is not configured on this broker"), nil
	}
	var parsed uiArtifactArgs
	if err := decodeUIArgs(args, &parsed); err != nil {
		return ErrorResult(err.Error()), nil
	}
	artifact, err := u.buildArtifact(sess, UIToolRender, parsed)
	if err != nil {
		return ToolResult{}, err
	}
	if err := u.checkPresentation(sess, UIToolRender, artifact); err != nil {
		return ToolResult{}, err
	}
	stored, err := u.rt.Render(ctx, artifact)
	if err != nil {
		return u.runtimeFailure(UIToolRender, sess, err)
	}
	return jsonToolResult(stored)
}

// uiPatchArgs is the argument shape of honeycomb_ui_patch.
type uiPatchArgs struct {
	ArtifactID   string             `json:"artifactId"`
	BaseRevision int                `json:"baseRevision"`
	Patch        protocol.UIPatch   `json:"patch"`
	ProjectID    string             `json:"projectId,omitempty"`
	WorkID       string             `json:"workId,omitempty"`
	SessionID    string             `json:"sessionId,omitempty"`
	OwnerActor   string             `json:"ownerActor,omitempty"`
	OwnerTier    protocol.AgentTier `json:"ownerTier,omitempty"`
}

// patch implements honeycomb_ui_patch. The role matrix is checked against the
// tree the patch would produce, so a patch can never widen what a role may
// present.
func (u *uiToolset) patch(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if u.rt == nil {
		return ErrorResult("capbroker: the GenUI runtime is not configured on this broker"), nil
	}
	var parsed uiPatchArgs
	if err := decodeUIArgs(args, &parsed); err != nil {
		return ErrorResult(err.Error()), nil
	}
	artifactID := strings.TrimSpace(parsed.ArtifactID)
	if artifactID == "" {
		return ErrorResult("artifactId is required"), nil
	}
	if err := u.checkIdentityClaims(UIToolPatch, sess, uiArtifactArgs{
		ProjectID:  parsed.ProjectID,
		WorkID:     parsed.WorkID,
		SessionID:  parsed.SessionID,
		OwnerActor: parsed.OwnerActor,
		OwnerTier:  parsed.OwnerTier,
	}); err != nil {
		return ToolResult{}, err
	}
	current, found, err := u.rt.Artifact(ctx, artifactID)
	if err != nil {
		return u.runtimeFailure(UIToolPatch, sess, err)
	}
	if !found {
		return ErrorResult(fmt.Sprintf("%s: artifact %q is not open", genui.ErrArtifactNotFound.Error(), artifactID)), nil
	}
	if current.SessionID != uiSessionID(sess) || current.ProjectID != strings.TrimSpace(sess.ProjectID) {
		return ToolResult{}, u.deny(UIToolPatch, sess, "%s", uiArtifactUnavailableMessage)
	}
	nextTree, err := protocol.ApplyUIPatch(current.Tree, parsed.Patch)
	if err != nil {
		return ErrorResult(fmt.Sprintf("invalid ui patch: %v", err)), nil
	}
	next := current
	next.Tree = nextTree
	if err := u.checkPresentation(sess, UIToolPatch, next); err != nil {
		return ToolResult{}, err
	}
	stored, err := u.rt.Patch(ctx, genui.PatchRequest{
		ArtifactID:   artifactID,
		SessionID:    current.SessionID,
		BaseRevision: parsed.BaseRevision,
		Patch:        parsed.Patch,
	})
	if err != nil {
		return u.runtimeFailure(UIToolPatch, sess, err)
	}
	return jsonToolResult(stored)
}

// uiSurfaceArgs is the argument shape of honeycomb_ui_surface.
type uiSurfaceArgs struct {
	Op     string `json:"op"`
	Reason string `json:"reason,omitempty"`
	uiArtifactArgs
}

// surface implements honeycomb_ui_surface: open, update or close an ephemeral
// surface. Every operation is gated by the same role matrix as render.
func (u *uiToolset) surface(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if u.rt == nil {
		return ErrorResult("capbroker: the GenUI runtime is not configured on this broker"), nil
	}
	var parsed uiSurfaceArgs
	if err := decodeUIArgs(args, &parsed); err != nil {
		return ErrorResult(err.Error()), nil
	}
	op := strings.ToLower(strings.TrimSpace(parsed.Op))
	if op == "" {
		op = "open"
	}
	artifactID := strings.TrimSpace(parsed.ArtifactID)
	if artifactID == "" {
		return ToolResult{}, u.deny(UIToolSurface, sess, "artifactId is required")
	}
	switch op {
	case "open", "update":
		parsed.SurfaceKind = protocol.UISurfaceEphemeralSurface
		artifact, err := u.buildArtifact(sess, UIToolSurface, parsed.uiArtifactArgs)
		if err != nil {
			return ToolResult{}, err
		}
		if op == "update" {
			current, found, err := u.rt.Artifact(ctx, artifactID)
			if err != nil {
				return u.runtimeFailure(UIToolSurface, sess, err)
			}
			if !found {
				return ErrorResult(fmt.Sprintf("%s: artifact %q is not open", genui.ErrArtifactNotFound.Error(), artifactID)), nil
			}
			if current.SessionID != uiSessionID(sess) || current.ProjectID != artifact.ProjectID {
				return ToolResult{}, u.deny(UIToolSurface, sess, "%s", uiArtifactUnavailableMessage)
			}
			if current.SurfaceKind != protocol.UISurfaceEphemeralSurface {
				return ErrorResult(fmt.Sprintf("artifact %q is a %s artifact, not an ephemeral surface", artifactID, current.SurfaceKind)), nil
			}
		}
		if err := u.checkPresentation(sess, UIToolSurface, artifact); err != nil {
			return ToolResult{}, err
		}
		stored, err := u.rt.Render(ctx, artifact)
		if err != nil {
			return u.runtimeFailure(UIToolSurface, sess, err)
		}
		return jsonToolResult(stored)
	case "close":
		if err := u.checkIdentityClaims(UIToolSurface, sess, parsed.uiArtifactArgs); err != nil {
			return ToolResult{}, err
		}
		current, found, err := u.rt.Artifact(ctx, artifactID)
		if err != nil {
			return u.runtimeFailure(UIToolSurface, sess, err)
		}
		if !found {
			return jsonToolResult(map[string]any{"artifactId": artifactID, "closed": false})
		}
		if current.SessionID != uiSessionID(sess) || current.ProjectID != strings.TrimSpace(sess.ProjectID) {
			return ToolResult{}, u.deny(UIToolSurface, sess, "%s", uiArtifactUnavailableMessage)
		}
		closed, err := u.rt.Close(ctx, genui.CloseRequest{
			ArtifactID: artifactID,
			SessionID:  current.SessionID,
			Reason:     strings.TrimSpace(parsed.Reason),
		})
		if err != nil {
			return u.runtimeFailure(UIToolSurface, sess, err)
		}
		return jsonToolResult(map[string]any{"artifactId": artifactID, "closed": closed})
	default:
		return ErrorResult(fmt.Sprintf("unknown surface op %q", parsed.Op)), nil
	}
}

// decodeUIArgs decodes tool arguments through JSON so the typed structs stay
// the single source of truth for the argument names.
func decodeUIArgs(args map[string]any, dst any) error {
	if args == nil {
		args = map[string]any{}
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("capbroker: encoding tool arguments: %w", err)
	}
	if err := json.Unmarshal(encoded, dst); err != nil {
		return fmt.Errorf("capbroker: invalid tool arguments: %w", err)
	}
	return nil
}

// jsonToolResult renders one JSON document as the tool result text.
func jsonToolResult(value any) (ToolResult, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ErrorResult(fmt.Sprintf("capbroker: encoding tool result: %v", err)), nil
	}
	return TextResult(string(encoded)), nil
}
