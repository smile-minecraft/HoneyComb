package protocol

import (
	"context"
	"fmt"
	"time"
)

// ProviderTransport is the transport a provider runtime reaches the provider
// over. One runtime abstraction covers both: a native provider driver that
// probes quota and auth in process, and an ACP agent process that answers the
// same questions over the protocol. A provider keeps its native driver as the
// default and falls back to ACP only when a person opts in.
type ProviderTransport string

const (
	// ProviderTransportNative is a native provider driver: the daemon itself
	// speaks the provider API for auth and quota.
	ProviderTransportNative ProviderTransport = "native-driver"
	// ProviderTransportACP is an ACP agent process: auth and quota are asked
	// over the Agent Client Protocol.
	ProviderTransportACP ProviderTransport = "acp"
)

var providerTransports = newEnumSet("transport",
	ProviderTransportNative, ProviderTransportACP)

// ProviderTransportValues returns every defined provider transport.
func ProviderTransportValues() []ProviderTransport { return providerTransports.Values() }

// IsValid reports whether t is a defined provider transport.
func (t ProviderTransport) IsValid() bool { return providerTransports.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined transport.
func (t ProviderTransport) Validate() error { return providerTransports.Validate(t) }

// ProviderACPFallback describes the opt-in ACP backup of a provider that has a
// native driver. It is never used unless Enabled is true: an agent process costs
// a spawn per session and speaks a narrower capability set, so the fallback is a
// deliberate choice a person makes, not something a probe switches on.
type ProviderACPFallback struct {
	// RegistryID is the ACP registry entry that backs the fallback.
	RegistryID string `json:"registryId"`
	// Enabled reports that a person opted into the fallback.
	Enabled bool `json:"enabled"`
	// Protocol is the ACP protocol range the fallback agent speaks.
	Protocol ACPProtocolSpec `json:"protocol,omitzero"`
	// EnvOverrides is the environment the fallback process starts with.
	EnvOverrides EnvOverrides `json:"envOverrides,omitempty"`
}

// Validate returns a *ValidationError describing every invalid fallback field.
func (f ProviderACPFallback) Validate() error {
	var v ValidationError
	requireField(&v, "registryId", f.RegistryID)
	v.absorb("protocol", f.Protocol.Validate())
	v.absorb("envOverrides", f.EnvOverrides.Validate())
	return v.err()
}

// Clone returns a deep copy, so a caller can never mutate a shared descriptor.
func (f *ProviderACPFallback) Clone() *ProviderACPFallback {
	if f == nil {
		return nil
	}
	out := *f
	out.EnvOverrides = f.EnvOverrides.Clone()
	return &out
}

// ProviderRuntimeDescriptor describes one provider the daemon can run: which
// transport it uses by default, which ACP fallback it may opt into, which ACP
// protocol range it speaks and which capabilities it claims.
type ProviderRuntimeDescriptor struct {
	// ProviderID is the stable provider identifier, matching the ACP registry
	// entry and the provider capabilities of the same provider.
	ProviderID string `json:"providerId"`
	// DisplayName is the human readable provider name.
	DisplayName string `json:"displayName"`
	// Transport is the transport used unless a fallback is enabled.
	Transport ProviderTransport `json:"transport"`
	// Fallback is the opt-in ACP backup. It is nil for a provider that only
	// speaks ACP.
	Fallback *ProviderACPFallback `json:"fallback,omitempty"`
	// Protocol is the ACP protocol range of the primary transport. It is empty
	// for a native driver that never speaks ACP.
	Protocol ACPProtocolSpec `json:"protocol,omitzero"`
	// Capabilities lists the capabilities the provider claims before any probe.
	Capabilities []CapabilityID `json:"capabilities,omitempty"`
	// EnvOverrides is the environment the provider process starts with.
	EnvOverrides EnvOverrides `json:"envOverrides,omitempty"`
}

// Validate returns a *ValidationError describing every invalid descriptor field.
func (d ProviderRuntimeDescriptor) Validate() error {
	var v ValidationError
	requireField(&v, "providerId", d.ProviderID)
	requireField(&v, "displayName", d.DisplayName)
	v.absorb("transport", d.Transport.Validate())
	if d.Fallback != nil {
		v.absorb("fallback", d.Fallback.Validate())
		if d.Transport != ProviderTransportNative {
			v.add("fallback", "is only for a provider whose transport is native-driver")
		}
		if d.Fallback.RegistryID == d.ProviderID {
			v.add("fallback.registryId", "must not be the provider itself")
		}
	}
	if d.Transport == ProviderTransportACP && d.Protocol.IsZero() {
		v.add("protocol", "is required for the acp transport")
	}
	seen := make(map[CapabilityID]struct{}, len(d.Capabilities))
	for i, capability := range d.Capabilities {
		field := fmt.Sprintf("capabilities[%d]", i)
		if err := capability.Validate(); err != nil {
			v.absorb(field, err)
			continue
		}
		if _, duplicate := seen[capability]; duplicate {
			v.add(field, fmt.Sprintf("duplicate capability %q", capability))
			continue
		}
		seen[capability] = struct{}{}
	}
	v.absorb("envOverrides", d.EnvOverrides.Validate())
	return v.err()
}

// ActiveTransport reports the transport the descriptor uses right now: the ACP
// fallback when a person enabled it, the primary transport otherwise.
func (d ProviderRuntimeDescriptor) ActiveTransport() ProviderTransport {
	if d.Fallback != nil && d.Fallback.Enabled {
		return ProviderTransportACP
	}
	return d.Transport
}

// ProviderAuthState is the sign-in state of one provider account.
type ProviderAuthState string

const (
	// ProviderAuthUnknown means the state has not been probed yet.
	ProviderAuthUnknown ProviderAuthState = "unknown"
	// ProviderAuthAuthenticated means a turn may start.
	ProviderAuthAuthenticated ProviderAuthState = "authenticated"
	// ProviderAuthUnauthenticated means a person still has to sign in.
	ProviderAuthUnauthenticated ProviderAuthState = "unauthenticated"
	// ProviderAuthExpired means a credential exists but is no longer valid.
	ProviderAuthExpired ProviderAuthState = "expired"
	// ProviderAuthUnsupported means the provider has no sign-in state to report,
	// for example an agent that carries its own credentials on disk.
	ProviderAuthUnsupported ProviderAuthState = "unsupported"
)

var providerAuthStates = newEnumSet("state",
	ProviderAuthUnknown, ProviderAuthAuthenticated, ProviderAuthUnauthenticated,
	ProviderAuthExpired, ProviderAuthUnsupported)

// ProviderAuthStateValues returns every defined auth state.
func ProviderAuthStateValues() []ProviderAuthState { return providerAuthStates.Values() }

// IsValid reports whether s is a defined auth state.
func (s ProviderAuthState) IsValid() bool { return providerAuthStates.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined auth state.
func (s ProviderAuthState) Validate() error { return providerAuthStates.Validate(s) }

// ProviderAuthStatus is the sign-in state of one provider account as a probe
// reports it. It never carries a credential: Account is a display identity and
// Detail is a reason line.
type ProviderAuthStatus struct {
	ProviderID string            `json:"providerId"`
	Transport  ProviderTransport `json:"transport"`
	State      ProviderAuthState `json:"state"`
	// Method is how the account signs in, for example oauth, api-key or
	// cli-login.
	Method string `json:"method,omitempty"`
	// Account is the display identity of the signed in account, never a
	// credential or an email address of a person.
	Account string `json:"account,omitempty"`
	// ExpiresAt is when the credential stops being valid, when the provider
	// publishes it.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// Detail is the one line a probe added, for example the endpoint that
	// refused the credential.
	Detail    string    `json:"detail,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Validate returns a *ValidationError describing every invalid status field.
func (s ProviderAuthStatus) Validate() error {
	var v ValidationError
	requireField(&v, "providerId", s.ProviderID)
	v.absorb("transport", s.Transport.Validate())
	providerAuthStates.collect(&v, "state", s.State)
	requireTime(&v, "checkedAt", s.CheckedAt)
	return v.err()
}

// SignedIn reports whether the state allows a turn to start.
func (s ProviderAuthStatus) SignedIn() bool {
	return s.State == ProviderAuthAuthenticated
}

// ProviderAuthChallengeKind is how a person signs in to a provider.
type ProviderAuthChallengeKind string

const (
	// ProviderAuthChallengeDeviceCode shows a code and a URL to confirm it.
	ProviderAuthChallengeDeviceCode ProviderAuthChallengeKind = "device-code"
	// ProviderAuthChallengeBrowser opens a browser on this computer.
	ProviderAuthChallengeBrowser ProviderAuthChallengeKind = "browser"
	// ProviderAuthChallengePasteToken asks a person to paste a token, which is
	// sent to the secret store and never echoed back.
	ProviderAuthChallengePasteToken ProviderAuthChallengeKind = "paste-token"
	// ProviderAuthChallengeCLILogin runs the provider CLI's own sign-in.
	ProviderAuthChallengeCLILogin ProviderAuthChallengeKind = "cli-login"
)

var providerAuthChallengeKinds = newEnumSet("kind",
	ProviderAuthChallengeDeviceCode, ProviderAuthChallengeBrowser,
	ProviderAuthChallengePasteToken, ProviderAuthChallengeCLILogin)

// ProviderAuthChallengeKindValues returns every defined challenge kind.
func ProviderAuthChallengeKindValues() []ProviderAuthChallengeKind {
	return providerAuthChallengeKinds.Values()
}

// IsValid reports whether k is a defined challenge kind.
func (k ProviderAuthChallengeKind) IsValid() bool {
	return providerAuthChallengeKinds.IsValid(k)
}

// Validate returns a *ValidationError when k is not a defined challenge kind.
func (k ProviderAuthChallengeKind) Validate() error {
	return providerAuthChallengeKinds.Validate(k)
}

// ProviderAuthChallenge is how a person signs in to a provider: what the client
// shows and what the daemon waits for. A challenge never carries a credential;
// a paste-token answer travels as its own request and lands in the secret store.
type ProviderAuthChallenge struct {
	ProviderID string                    `json:"providerId"`
	Transport  ProviderTransport         `json:"transport"`
	Kind       ProviderAuthChallengeKind `json:"kind"`
	// URL is where a person confirms a device code or signs in.
	URL string `json:"url,omitempty"`
	// Code is the code a person confirms, for a device code challenge.
	Code string `json:"code,omitempty"`
	// Hint tells a person what to do in one line.
	Hint string `json:"hint,omitempty"`
	// ExpiresAt is when the challenge stops being accepted.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid challenge field.
func (c ProviderAuthChallenge) Validate() error {
	var v ValidationError
	requireField(&v, "providerId", c.ProviderID)
	v.absorb("transport", c.Transport.Validate())
	providerAuthChallengeKinds.collect(&v, "kind", c.Kind)
	if c.Kind == ProviderAuthChallengeDeviceCode {
		requireField(&v, "url", c.URL)
		requireField(&v, "code", c.Code)
	}
	return v.err()
}

// ProviderQuotaReport is the quota probe answer of one provider. A report with
// no measurement says so at report level, using the same unavailable reason a
// bucket uses, so a caller never has to guess whether an empty list means "no
// quota" or "the probe did not run".
type ProviderQuotaReport struct {
	ProviderID string            `json:"providerId"`
	Transport  ProviderTransport `json:"transport"`
	Buckets    []QuotaBucket     `json:"buckets,omitempty"`
	// Availability is the state of the report as a whole. An empty value means
	// available.
	Availability      QuotaAvailability      `json:"availability,omitempty"`
	UnavailableReason QuotaUnavailableReason `json:"unavailableReason,omitempty"`
	UnavailableDetail string                 `json:"unavailableDetail,omitempty"`
	ProbedAt          time.Time              `json:"probedAt"`
}

// Normalize returns a copy of the report with the stable identifier of every
// bucket filled, so a caller keyed by identifier sees the keys the daemon
// derived.
func (r ProviderQuotaReport) Normalize() ProviderQuotaReport {
	r.Buckets = normalizeQuotaBuckets(r.Buckets)
	return r
}

// Validate returns a *ValidationError describing every invalid report field.
func (r ProviderQuotaReport) Validate() error {
	var v ValidationError
	requireField(&v, "providerId", r.ProviderID)
	v.absorb("transport", r.Transport.Validate())
	if r.Availability != "" {
		v.absorb("availability", r.Availability.Validate())
	}
	unavailable := r.Availability == QuotaAvailabilityUnavailable
	if unavailable {
		if len(r.Buckets) > 0 {
			v.add("buckets", "must be empty when the report is unavailable")
		}
		if r.UnavailableReason == "" {
			v.add("unavailableReason", "is required when the report is unavailable")
		} else {
			v.absorb("unavailableReason", r.UnavailableReason.Validate())
		}
	} else {
		if r.UnavailableReason != "" {
			v.add("unavailableReason", "must be empty when the report is available")
		}
		if len(r.Buckets) == 0 {
			v.add("buckets", "must contain at least one bucket when the report is available")
		}
	}
	for i, bucket := range r.Buckets {
		v.absorb(fmt.Sprintf("buckets[%d]", i), bucket.Validate())
	}
	if id := duplicateQuotaID(r.Buckets); id != "" {
		v.add("buckets", fmt.Sprintf("duplicate stable identifier %q", id))
	}
	requireTime(&v, "probedAt", r.ProbedAt)
	return v.err()
}

// ProviderRuntime is the abstraction one provider implementation satisfies in
// the daemon, whether it is a native provider driver or an opt-in ACP fallback.
// The runtime, the usage panel and the sign-in flow talk to this interface and
// never branch on which transport answered, so adding a provider means adding
// an implementation instead of another switch.
//
// Every method returns a value carrying the transport that answered, so a
// caller that cached a report can tell a stale answer from a fresh one.
type ProviderRuntime interface {
	// Descriptor reports the provider this runtime serves and how it reaches
	// it. It never performs I/O: a settings screen calls it while rendering.
	Descriptor() ProviderRuntimeDescriptor
	// Capabilities negotiates the capability set against the provider and
	// answers the result. A runtime that cannot negotiate answers the set its
	// descriptor claims with CapabilitySourceDefault.
	Capabilities(ctx context.Context) (RuntimeCapabilityReport, error)
	// AuthStatus reports the sign-in state of the provider account.
	AuthStatus(ctx context.Context) (ProviderAuthStatus, error)
	// BeginAuth starts a sign-in and answers the challenge a person completes.
	BeginAuth(ctx context.Context) (ProviderAuthChallenge, error)
	// QuotaReport probes the provider quota meters.
	QuotaReport(ctx context.Context) (ProviderQuotaReport, error)
}
