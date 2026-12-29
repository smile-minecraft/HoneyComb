package daemonlink

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods of the prompt injection policy, the live Prelude
// preview and the two-pool swarm concurrency quota of honeycombd.
//
// They extend the control plane without changing any earlier method, so a
// daemon that predates one answers method-not-found, which callers detect with
// IsMethodNotFound instead of treating it as a failure. The read group reports
// the policy and the quota the daemon applies; the write group changes the
// settings of this computer and stays on the trusted local transport alone.
const (
	// MethodPromptSettingsGet returns the prompt injection policy honeycombd
	// applies to agent sessions, with the language presets and the caps a
	// settings screen shows.
	MethodPromptSettingsGet = "prompt.settings.get"
	// MethodPromptSettingsSet replaces the prompt injection policy and returns
	// it as the daemon stores it. The parameter payload is the policy itself.
	MethodPromptSettingsSet = "prompt.settings.set"
	// MethodPromptPreview renders the Prelude prompt a session would receive
	// without starting an agent, so a settings screen can show the injection
	// live.
	MethodPromptPreview = "prompt.preview"
	// MethodDispatchQuotaGet returns the two-pool swarm concurrency quota the
	// daemon enforces, with the hard ceilings of both pools.
	MethodDispatchQuotaGet = "dispatch.quota.get"
	// MethodDispatchQuotaSet replaces the two-pool swarm concurrency quota and
	// returns it as the daemon stores it. The parameter payload is the quota
	// itself.
	MethodDispatchQuotaSet = "dispatch.quota.set"
)

// Events the daemon appends when the prompt settings or the swarm quota change,
// so a window rebuilds the view it caches instead of polling for it.
const (
	// EventPromptSettingsChanged reports that the prompt injection policy
	// changed.
	EventPromptSettingsChanged = "prompt.settings.changed"
	// EventDispatchQuotaChanged reports that the swarm concurrency quota
	// changed.
	EventDispatchQuotaChanged = "dispatch.quota.changed"
)

// IsPromptSettingsEvent reports whether an event type asks for a fresh prompt
// settings view.
func IsPromptSettingsEvent(eventType string) bool {
	return eventType == EventPromptSettingsChanged
}

// IsDispatchQuotaEvent reports whether an event type asks for a fresh swarm
// concurrency quota view.
func IsDispatchQuotaEvent(eventType string) bool {
	return eventType == EventDispatchQuotaChanged
}

// IsPromptOrQuotaEvent reports whether an event type belongs to the prompt
// settings or the swarm concurrency quota surface, so a window reads that
// surface again instead of waiting for the next poll.
func IsPromptOrQuotaEvent(eventType string) bool {
	switch eventType {
	case EventPromptSettingsChanged, EventDispatchQuotaChanged:
		return true
	default:
		return false
	}
}

// PromptSettingsView is the prompt injection policy as honeycombd applies it,
// together with the metadata a settings screen renders the form from: the
// built-in response language presets and the caps the daemon enforces.
//
// Policy holds the normalized policy, so a screen never has to resolve an unset
// flag itself. Normalized fills the metadata from the protocol defaults when a
// daemon answers with a bare policy.
type PromptSettingsView struct {
	// Policy is the prompt injection policy in its normalized form.
	Policy protocol.PromptInjectionPolicy `json:"policy"`
	// ResponseLanguages lists the built-in response language presets in the
	// order the daemon serves them. Any other well-formed language code or
	// language name is accepted as well.
	ResponseLanguages []string `json:"responseLanguages"`
	// Limits are the caps the daemon enforces on the policy.
	Limits PromptSettingsLimits `json:"limits"`
}

// PromptSettingsLimits are the caps honeycombd enforces on the prompt injection
// policy. They mirror the constants of the protocol package, so a settings
// screen can show them without reaching into it.
type PromptSettingsLimits struct {
	// MaxResponseLanguageLength is the longest accepted response language, in
	// runes.
	MaxResponseLanguageLength int `json:"maxResponseLanguageLength"`
	// MaxCustomInstructionsBytes is the largest accepted custom instruction
	// block, in bytes.
	MaxCustomInstructionsBytes int `json:"maxCustomInstructionsBytes"`
}

// DefaultPromptSettingsView returns the view of a daemon that holds no prompt
// settings yet: the default policy, the built-in language presets and the
// protocol caps.
func DefaultPromptSettingsView() PromptSettingsView {
	return PromptSettingsView{
		Policy:            protocol.DefaultPromptInjectionPolicy(),
		ResponseLanguages: protocol.ResponseLanguageValues(),
		Limits: PromptSettingsLimits{
			MaxResponseLanguageLength:  protocol.MaxResponseLanguageLength,
			MaxCustomInstructionsBytes: protocol.MaxCustomInstructionsBytes,
		},
	}
}

// Normalized returns a copy of the view with the policy in its normalized form
// and every piece of metadata the daemon left empty filled from the protocol
// defaults. A daemon that predates a metadata field still yields a complete
// view.
func (v PromptSettingsView) Normalized() PromptSettingsView {
	v.Policy = v.Policy.Normalize()
	if len(v.ResponseLanguages) == 0 {
		v.ResponseLanguages = protocol.ResponseLanguageValues()
	}
	if v.Limits.MaxResponseLanguageLength <= 0 {
		v.Limits.MaxResponseLanguageLength = protocol.MaxResponseLanguageLength
	}
	if v.Limits.MaxCustomInstructionsBytes <= 0 {
		v.Limits.MaxCustomInstructionsBytes = protocol.MaxCustomInstructionsBytes
	}
	return v
}

// PromptPreviewRequest asks the daemon to render the Prelude prompt a session
// would receive. Every field is optional: an empty role previews the default
// worker prompt, an empty project id previews the prompt without a project, and
// a nil policy previews with the stored settings.
type PromptPreviewRequest struct {
	// Role is the agent role the prompt is rendered for, for example "worker"
	// or "reviewer".
	Role string `json:"role,omitempty"`
	// ProjectID narrows the preview to one project, so the project prompt and
	// the project scope rules of that project ride along.
	ProjectID string `json:"projectId,omitempty"`
	// SystemPrompt is the system prompt of the session the preview stands in
	// for.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// Policy overrides the stored prompt settings for this preview alone.
	Policy *protocol.PromptInjectionPolicy `json:"policy,omitempty"`
}

// PromptPreviewResult is the rendered Prelude prompt of one preview request.
type PromptPreviewResult struct {
	// Role is the role the prompt was rendered for, as the daemon resolved it.
	Role string `json:"role"`
	// Rendered is the prompt text the session would receive.
	Rendered string `json:"rendered"`
	// EstimatedTokens is the daemon's estimate of the token count of Rendered.
	EstimatedTokens int `json:"estimatedTokens"`
	// ResponseLanguage is the language the agent would answer in.
	ResponseLanguage string `json:"responseLanguage"`
}

// DispatchQuotaView is the two-pool swarm concurrency quota as honeycombd
// enforces it, together with the hard ceilings of both pools.
//
// Policy holds the quota in its normalized form, so a zero quota is reported as
// the default the daemon applies. Normalized fills the ceilings from the
// protocol constants when a daemon answers without them.
type DispatchQuotaView struct {
	// Policy is the two-pool concurrency quota in its normalized form.
	Policy protocol.SwarmConcurrencyPolicy `json:"policy"`
	// Limits are the hard ceilings of both pools.
	Limits DispatchQuotaLimits `json:"limits"`
}

// DispatchQuotaLimits are the hard ceilings honeycombd enforces on the two
// pools: WorkBee workers and peer agents. They mirror the constants of the
// protocol package.
type DispatchQuotaLimits struct {
	// MaxWorkBeeConcurrency is the ceiling of the WorkBee pool, both per
	// session and overall.
	MaxWorkBeeConcurrency int `json:"maxWorkBeeConcurrency"`
	// MaxPeerConcurrency is the ceiling of the peer pool, both per session and
	// overall.
	MaxPeerConcurrency int `json:"maxPeerConcurrency"`
}

// DefaultDispatchQuotaView returns the view of a daemon that holds no swarm
// quota yet: the default quota and the protocol ceilings.
func DefaultDispatchQuotaView() DispatchQuotaView {
	return DispatchQuotaView{
		Policy: protocol.DefaultSwarmConcurrencyPolicy(),
		Limits: DispatchQuotaLimits{
			MaxWorkBeeConcurrency: protocol.MaxWorkBeeConcurrency,
			MaxPeerConcurrency:    protocol.MaxPeerConcurrency,
		},
	}
}

// Normalized returns a copy of the view with every zero quota replaced by its
// default and every missing ceiling filled from the protocol constants.
func (v DispatchQuotaView) Normalized() DispatchQuotaView {
	v.Policy = v.Policy.Normalize()
	if v.Limits.MaxWorkBeeConcurrency <= 0 {
		v.Limits.MaxWorkBeeConcurrency = protocol.MaxWorkBeeConcurrency
	}
	if v.Limits.MaxPeerConcurrency <= 0 {
		v.Limits.MaxPeerConcurrency = protocol.MaxPeerConcurrency
	}
	return v
}

// PromptSettings returns the prompt injection policy the daemon applies, with
// the language presets and the caps a settings screen shows. The answer is
// normalized, so unset flags and an empty language already carry their default.
// A honeycombd that predates prompt.settings.get answers method-not-found.
func (l *Link) PromptSettings(ctx context.Context) (PromptSettingsView, error) {
	var out PromptSettingsView
	if err := l.Call(ctx, MethodPromptSettingsGet, nil, &out); err != nil {
		return PromptSettingsView{}, err
	}
	return out.Normalized(), nil
}

// SetPromptSettings replaces the prompt injection policy and returns it as the
// daemon stores it. The policy is validated against the protocol rules first,
// so a value the daemon would refuse never reaches it.
func (l *Link) SetPromptSettings(ctx context.Context, policy protocol.PromptInjectionPolicy) (PromptSettingsView, error) {
	if err := policy.Validate(); err != nil {
		return PromptSettingsView{}, fmt.Errorf("daemonlink: prompt settings: %w", err)
	}
	var out PromptSettingsView
	if err := l.Call(ctx, MethodPromptSettingsSet, policy.Normalize(), &out); err != nil {
		return PromptSettingsView{}, err
	}
	return out.Normalized(), nil
}

// PreviewPrompt renders the Prelude prompt a session would receive without
// starting an agent. A policy override is validated against the protocol rules
// first, so an invalid override never reaches the daemon. An answer without a
// response language is reported as the default one.
func (l *Link) PreviewPrompt(ctx context.Context, request PromptPreviewRequest) (PromptPreviewResult, error) {
	if request.Policy != nil {
		if err := request.Policy.Validate(); err != nil {
			return PromptPreviewResult{}, fmt.Errorf("daemonlink: prompt preview: %w", err)
		}
	}
	var out PromptPreviewResult
	if err := l.Call(ctx, MethodPromptPreview, request, &out); err != nil {
		return PromptPreviewResult{}, err
	}
	out.ResponseLanguage = protocol.NormalizeResponseLanguage(out.ResponseLanguage)
	return out, nil
}

// DispatchQuota returns the two-pool swarm concurrency quota the daemon
// enforces, with the hard ceilings of both pools. The answer is normalized, so
// a zero quota already carries the default the daemon applies. A honeycombd
// that predates dispatch.quota.get answers method-not-found.
func (l *Link) DispatchQuota(ctx context.Context) (DispatchQuotaView, error) {
	var out DispatchQuotaView
	if err := l.Call(ctx, MethodDispatchQuotaGet, nil, &out); err != nil {
		return DispatchQuotaView{}, err
	}
	return out.Normalized(), nil
}

// SetDispatchQuota replaces the two-pool swarm concurrency quota and returns it
// as the daemon stores it. The quota is validated against the protocol rules
// first, so a value above a hard ceiling never reaches the daemon.
func (l *Link) SetDispatchQuota(ctx context.Context, quota protocol.SwarmConcurrencyPolicy) (DispatchQuotaView, error) {
	if err := quota.Validate(); err != nil {
		return DispatchQuotaView{}, fmt.Errorf("daemonlink: dispatch quota: %w", err)
	}
	var out DispatchQuotaView
	if err := l.Call(ctx, MethodDispatchQuotaSet, quota.Normalize(), &out); err != nil {
		return DispatchQuotaView{}, err
	}
	return out.Normalized(), nil
}
