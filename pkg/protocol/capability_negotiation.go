package protocol

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// CapabilityID names one runtime capability a provider may offer. The ids are
// the vocabulary the negotiation result and the operator overrides share, so a
// settings screen never invents its own name for a capability.
type CapabilityID string

const (
	// CapabilitySessionLoad is session/load: resuming an existing session in
	// place instead of replaying the transcript into a new one.
	CapabilitySessionLoad CapabilityID = "session.load"
	// CapabilitySessionSteer is session/steer: taking a steering message while
	// a turn is still streaming.
	CapabilitySessionSteer CapabilityID = "session.steer"
	// CapabilityDynamicMCP is sending mcpServers with session/new instead of
	// writing them into a configuration file first.
	CapabilityDynamicMCP CapabilityID = "mcp.dynamic"
	// CapabilityModelSelection is selecting a model per session.
	CapabilityModelSelection CapabilityID = "model.selection"
	// CapabilityThoughtLevel is selecting a reasoning effort per session.
	CapabilityThoughtLevel CapabilityID = "thought.level"
	// CapabilityQuotaProbe is reading the provider quota meters.
	CapabilityQuotaProbe CapabilityID = "quota.probe"
	// CapabilityAuthStatus is reporting the sign-in state of the provider
	// account without opening a session.
	CapabilityAuthStatus CapabilityID = "auth.status"
)

var capabilityIDs = newEnumSet("capability",
	CapabilitySessionLoad, CapabilitySessionSteer, CapabilityDynamicMCP,
	CapabilityModelSelection, CapabilityThoughtLevel, CapabilityQuotaProbe,
	CapabilityAuthStatus)

// CapabilityIDValues returns every defined capability id in a stable order.
func CapabilityIDValues() []CapabilityID { return capabilityIDs.Values() }

// IsValid reports whether id is a defined capability id.
func (id CapabilityID) IsValid() bool { return capabilityIDs.IsValid(id) }

// Validate returns a *ValidationError when id is not a defined capability id.
func (id CapabilityID) Validate() error { return capabilityIDs.Validate(id) }

// CapabilitySource records where a negotiated capability answer came from, so a
// reader can tell a provider that said no from an operator who said no.
type CapabilitySource string

const (
	// CapabilitySourceNegotiated is the answer the provider gave.
	CapabilitySourceNegotiated CapabilitySource = "negotiated"
	// CapabilitySourceOverride is the answer the operator set, which wins over
	// the negotiated one in both directions.
	CapabilitySourceOverride CapabilitySource = "override"
	// CapabilitySourceDefault is the protocol default, used when neither side
	// said anything.
	CapabilitySourceDefault CapabilitySource = "default"
	// CapabilitySourceUnsupported means the transport cannot offer the
	// capability at all, for example a native driver with no quota endpoint.
	CapabilitySourceUnsupported CapabilitySource = "unsupported"
)

var capabilitySources = newEnumSet("source",
	CapabilitySourceNegotiated, CapabilitySourceOverride,
	CapabilitySourceDefault, CapabilitySourceUnsupported)

// CapabilitySourceValues returns every defined capability source.
func CapabilitySourceValues() []CapabilitySource { return capabilitySources.Values() }

// IsValid reports whether s is a defined capability source.
func (s CapabilitySource) IsValid() bool { return capabilitySources.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined capability source.
func (s CapabilitySource) Validate() error { return capabilitySources.Validate(s) }

// CapabilityNegotiation is one answered capability of one provider. A plain
// bool is kept instead of a tri-state: an absent capability is "not answered",
// a present one is answered, and an override is a present answer whose source
// says an operator decided it.
type CapabilityNegotiation struct {
	ID        CapabilityID     `json:"id"`
	Supported bool             `json:"supported"`
	Source    CapabilitySource `json:"source,omitempty"`
	// Detail is the one line a probe added, for example the protocol error
	// that made a capability unavailable.
	Detail string `json:"detail,omitempty"`
}

// Validate returns a *ValidationError describing every invalid answer field.
func (c CapabilityNegotiation) Validate() error {
	var v ValidationError
	capabilityIDs.collect(&v, "id", c.ID)
	if c.Source != "" {
		capabilitySources.collect(&v, "source", c.Source)
	}
	return v.err()
}

// CapabilityOverrides holds the operator's explicit yes or no per capability.
// The value stays a plain bool so a stored override is exactly the decision a
// person made: an absent key means "no override" and the negotiated answer
// stands, while both true and false are real decisions that outlive a probe.
type CapabilityOverrides map[CapabilityID]bool

// Validate returns a *ValidationError when an override names an unknown
// capability. Keys are checked in sorted order for a stable message.
func (o CapabilityOverrides) Validate() error {
	if len(o) == 0 {
		return nil
	}
	var v ValidationError
	ids := make([]string, 0, len(o))
	for id := range o {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	for _, raw := range ids {
		if !capabilityIDs.IsValid(CapabilityID(raw)) {
			v.add("overrides."+raw, fmt.Sprintf("must be one of [%s]",
				strings.Join(capabilityIDNames(), ", ")))
		}
	}
	return v.err()
}

// capabilityIDNames renders the defined capability ids as plain strings.
func capabilityIDNames() []string {
	values := capabilityIDs.Values()
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, string(value))
	}
	return out
}

// Clone returns a deep copy, so a caller can never mutate a shared override set.
func (o CapabilityOverrides) Clone() CapabilityOverrides {
	if len(o) == 0 {
		return nil
	}
	out := make(CapabilityOverrides, len(o))
	for id, allowed := range o {
		out[id] = allowed
	}
	return out
}

// RuntimeCapabilityReport is the negotiation result of one provider: which
// transport answered, which ACP protocol version was negotiated, and every
// capability the runtime knows about. The negotiated answers stay in the report
// even where an override replaced them, so a reader can show both.
type RuntimeCapabilityReport struct {
	ProviderID string            `json:"providerId"`
	Transport  ProviderTransport `json:"transport"`
	// ProtocolVersion is the ACP protocol version the host and the provider
	// agreed on. It is zero when the transport is not ACP.
	ProtocolVersion int `json:"protocolVersion,omitempty"`
	// Capabilities holds one answer per capability. Every defined capability
	// that a probe could answer appears once.
	Capabilities []CapabilityNegotiation `json:"capabilities,omitempty"`
	// Overrides are the operator decisions applied to this report.
	Overrides CapabilityOverrides `json:"overrides,omitempty"`
	// ProbedAt is when the answers were collected.
	ProbedAt time.Time `json:"probedAt"`
}

// Validate returns a *ValidationError describing every invalid report field.
func (r RuntimeCapabilityReport) Validate() error {
	var v ValidationError
	requireField(&v, "providerId", r.ProviderID)
	v.absorb("transport", r.Transport.Validate())
	if r.Transport != ProviderTransportACP && r.ProtocolVersion != 0 {
		v.add("protocolVersion", "must be zero unless the transport is acp")
	}
	if r.Transport == ProviderTransportACP && r.ProtocolVersion <= 0 {
		v.add("protocolVersion", "is required for the acp transport")
	}
	seen := make(map[CapabilityID]struct{}, len(r.Capabilities))
	for i, capability := range r.Capabilities {
		prefix := fmt.Sprintf("capabilities[%d]", i)
		v.absorb(prefix, capability.Validate())
		if _, duplicate := seen[capability.ID]; duplicate {
			v.add(prefix+".id", fmt.Sprintf("duplicate capability %q", capability.ID))
			continue
		}
		seen[capability.ID] = struct{}{}
		if capability.Source == "" {
			v.add(prefix+".source", "is required")
		}
	}
	v.absorb("overrides", r.Overrides.Validate())
	for id := range r.Overrides {
		if _, answered := seen[id]; !answered {
			v.add("overrides."+string(id), "overrides a capability the report does not answer")
		}
	}
	requireTime(&v, "probedAt", r.ProbedAt)
	return v.err()
}

// Resolve returns the answer for one capability together with whether the
// report answers it at all.
func (r RuntimeCapabilityReport) Resolve(id CapabilityID) (CapabilityNegotiation, bool) {
	for _, capability := range r.Capabilities {
		if capability.ID == id {
			return capability, true
		}
	}
	return CapabilityNegotiation{}, false
}

// Supports reports whether the capability may be used. An override wins over
// the negotiated answer in both directions, and an unanswered capability is
// unsupported: a runtime never assumes a capability a provider did not claim.
func (r RuntimeCapabilityReport) Supports(id CapabilityID) bool {
	if allowed, overridden := r.Overrides[id]; overridden {
		return allowed
	}
	capability, ok := r.Resolve(id)
	if !ok {
		return false
	}
	return capability.Supported
}

// Apply returns a copy of the report with overrides applied: every override
// becomes an answer whose source is CapabilitySourceOverride, and a capability
// the report did not answer is added so the reader sees the decision. An
// override that names an unknown capability is left out, because Validate
// rejects it on the incoming request before Apply is reached.
func (r RuntimeCapabilityReport) Apply(overrides CapabilityOverrides) RuntimeCapabilityReport {
	out := r
	out.Capabilities = append([]CapabilityNegotiation(nil), r.Capabilities...)
	out.Overrides = r.Overrides.Clone()
	if len(overrides) == 0 {
		return out
	}
	if out.Overrides == nil {
		out.Overrides = make(CapabilityOverrides, len(overrides))
	}
	ids := make([]string, 0, len(overrides))
	for id := range overrides {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	for _, raw := range ids {
		id := CapabilityID(raw)
		if !id.IsValid() {
			continue
		}
		allowed := overrides[id]
		out.Overrides[id] = allowed
		replaced := false
		for i, capability := range out.Capabilities {
			if capability.ID != id {
				continue
			}
			out.Capabilities[i] = CapabilityNegotiation{
				ID:        id,
				Supported: allowed,
				Source:    CapabilitySourceOverride,
			}
			replaced = true
			break
		}
		if !replaced {
			out.Capabilities = append(out.Capabilities, CapabilityNegotiation{
				ID:        id,
				Supported: allowed,
				Source:    CapabilitySourceOverride,
			})
		}
	}
	sort.Slice(out.Capabilities, func(i, j int) bool {
		return out.Capabilities[i].ID < out.Capabilities[j].ID
	})
	return out
}
