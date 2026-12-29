package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/promptprelude"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The prompt injection policy, the live Prelude preview and the two-pool swarm
// concurrency quota of honeycombd.
//
// The handlers answer the control-plane methods of honeycomb/pkg/client:
// prompt.settings.get and prompt.settings.set for the policy, prompt.preview for
// the Prelude a session would receive, and dispatch.quota.get and
// dispatch.quota.set for the concurrency quota. The daemon wiring mounts the
// read group on every transport and the write group on the trusted local socket
// alone, so a paired device can read the policy but never change it.
//
// Nothing here holds a credential. A policy is a switch, a language and a block
// of instruction text, and a quota is four counts, so no secret ever reaches
// settings.json through these handlers.

// promptSettingsView renders the prompt injection policy of this daemon the way
// a settings screen needs it: the normalized policy, the built-in language
// presets and the caps the daemon enforces.
func (d *Daemon) promptSettingsView() client.PromptSettingsView {
	return client.PromptSettingsView{
		Policy:            d.settings.promptInjection(),
		ResponseLanguages: protocol.ResponseLanguageValues(),
		Limits: client.PromptSettingsLimits{
			MaxResponseLanguageLength:  protocol.MaxResponseLanguageLength,
			MaxCustomInstructionsBytes: protocol.MaxCustomInstructionsBytes,
		},
	}.Normalized()
}

// dispatchQuotaView renders the two-pool concurrency quota of this daemon with
// the hard ceilings of both pools.
func (d *Daemon) dispatchQuotaView() client.DispatchQuotaView {
	return client.DispatchQuotaView{
		Policy: d.settings.swarmQuota(),
		Limits: client.DispatchQuotaLimits{
			MaxWorkBeeConcurrency: protocol.MaxWorkBeeConcurrency,
			MaxPeerConcurrency:    protocol.MaxPeerConcurrency,
		},
	}.Normalized()
}

// handlePromptSettingsGet answers prompt.settings.get.
func (d *Daemon) handlePromptSettingsGet(_ context.Context, _ json.RawMessage) (any, error) {
	return d.promptSettingsView(), nil
}

// handlePromptSettingsSet answers prompt.settings.set. The payload is the
// policy itself, so a call that carries none is refused instead of quietly
// resetting the stored policy to the defaults. A policy the protocol refuses is
// refused here before anything is written, and a stored policy publishes
// prompt.settings.changed so a client rebuilds the view it caches.
func (d *Daemon) handlePromptSettingsSet(_ context.Context, params json.RawMessage) (any, error) {
	var policy protocol.PromptInjectionPolicy
	if err := decodeSettingsPayload(params, &policy); err != nil {
		return nil, err
	}
	if err := policy.Validate(); err != nil {
		return nil, invalidParams("%s", err.Error())
	}
	if err := d.settings.setPromptInjection(policy); err != nil {
		return nil, internalError(err)
	}
	view := d.promptSettingsView()
	d.publish(client.EventPromptSettingsChanged, view)
	return view, nil
}

// handlePromptPreview answers prompt.preview: it renders the Prelude a session
// would receive without starting an agent. The stored policy and the stored
// quota apply, and a policy the request carries overrides them for this preview
// alone without touching settings.json. An empty role previews the worker
// prompt, and a role the protocol does not know is refused.
//
// The system prompt of the session is accepted and not rendered: the Prelude is
// the block this daemon injects in front of it, and the preview shows that
// block.
func (d *Daemon) handlePromptPreview(_ context.Context, params json.RawMessage) (any, error) {
	var request client.PromptPreviewRequest
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	role := strings.TrimSpace(request.Role)
	if role == "" {
		role = protocol.RunRoleWorker
	}
	if err := protocol.ValidateRunRole(role); err != nil {
		return nil, invalidParams("%s", err.Error())
	}
	policy := d.settings.promptInjection()
	if request.Policy != nil {
		if err := request.Policy.Validate(); err != nil {
			return nil, invalidParams("%s", err.Error())
		}
		policy = request.Policy.Normalize()
	}
	projectID := strings.TrimSpace(request.ProjectID)
	// Only the lead prelude renders the skill index, so a preview of any other
	// role does not scan the catalog.
	var skills capbroker.CompiledIndex
	if strings.EqualFold(role, protocol.RunRoleLead) {
		skills = d.previewSkills(role, projectID)
	}
	result := promptprelude.Build(promptprelude.Input{
		Role:        role,
		Policy:      policy,
		Concurrency: d.settings.swarmQuota(),
		Skills:      skills,
	})
	return client.PromptPreviewResult{
		Role:             result.Role,
		Rendered:         result.Text,
		EstimatedTokens:  int(result.EstimatedTokens),
		ResponseLanguage: result.ResolvedLanguage,
	}, nil
}

// handleDispatchQuotaGet answers dispatch.quota.get.
func (d *Daemon) handleDispatchQuotaGet(_ context.Context, _ json.RawMessage) (any, error) {
	return d.dispatchQuotaView(), nil
}

// handleDispatchQuotaSet answers dispatch.quota.set. The payload is the quota
// itself, so a call that carries none is refused instead of quietly resetting
// both pools to the defaults. A quota outside the hard ceiling of either pool,
// or a per-session quota above the overall quota of the same pool, is refused
// before anything is written, and a stored quota publishes
// dispatch.quota.changed so a client rebuilds the view it caches.
func (d *Daemon) handleDispatchQuotaSet(_ context.Context, params json.RawMessage) (any, error) {
	var quota protocol.SwarmConcurrencyPolicy
	if err := decodeSettingsPayload(params, &quota); err != nil {
		return nil, err
	}
	if err := quota.Validate(); err != nil {
		return nil, invalidParams("%s", err.Error())
	}
	if err := d.settings.setSwarmQuota(quota); err != nil {
		return nil, internalError(err)
	}
	view := d.dispatchQuotaView()
	d.publish(client.EventDispatchQuotaChanged, view)
	return view, nil
}

// previewSkills compiles the skill index a preview session would see: the
// builtin catalog plus the folders the capability store configures. A daemon
// that holds no capability store indexes the builtin catalog alone, so a
// preview never depends on a store this boot did not open.
func (d *Daemon) previewSkills(role, projectID string) capbroker.CompiledIndex {
	var sources []capbroker.SkillSource
	if d.capabilities != nil {
		sources = d.capabilities.skillSources()
	}
	compiler := capbroker.NewSkillCompiler(sources, capbroker.WithBuiltinSkills(capbroker.DefaultBuiltinSkills()...))
	return compiler.CompiledIndex(capbroker.SessionContext{
		ProjectID: projectID,
		Role:      role,
	})
}

// decodeSettingsPayload decodes the payload of a settings write. Absent params
// are an invalid-params answer instead of the zero value, so a write that
// carries no payload never resets a stored setting by accident.
func decodeSettingsPayload(params json.RawMessage, out any) error {
	switch strings.TrimSpace(string(params)) {
	case "", "null":
		return invalidParams("the request payload is required")
	}
	return decodeParams(params, out)
}
