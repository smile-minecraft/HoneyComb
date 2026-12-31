package protocol

import (
	"context"
	"testing"
	"time"
)

// zeroRefTime is the unset timestamp a required time field is tested against.
func zeroRefTime() time.Time { return time.Time{} }

// testProviderDescriptor returns a descriptor that validates as it stands: a
// native driver with an opt-in ACP fallback.
func testProviderDescriptor() ProviderRuntimeDescriptor {
	return ProviderRuntimeDescriptor{
		ProviderID:   "claude",
		DisplayName:  "Claude",
		Transport:    ProviderTransportNative,
		Protocol:     ACPProtocolSpec{Min: 1, Max: 1, Preferred: 1},
		Capabilities: []CapabilityID{CapabilitySessionLoad, CapabilityQuotaProbe, CapabilityAuthStatus},
		Fallback: &ProviderACPFallback{
			RegistryID: "claude-code-acp",
			Protocol:   ACPProtocolSpec{Min: 1, Max: 2, Preferred: 1},
		},
		EnvOverrides: EnvOverrides{
			"CLAUDE_CONFIG_DIR": {Value: "/data/claude"},
			"GITHUB_TOKEN":      {SecretRef: "github.pat"},
		},
	}
}

func TestProviderRuntimeEnums(t *testing.T) {
	t.Run("ProviderAuthState", func(t *testing.T) {
		assertEnumAccessors(t, providerAuthStates, ProviderAuthStateValues,
			ProviderAuthState.IsValid, ProviderAuthState.Validate)
	})
	t.Run("ProviderAuthChallengeKind", func(t *testing.T) {
		assertEnumAccessors(t, providerAuthChallengeKinds, ProviderAuthChallengeKindValues,
			ProviderAuthChallengeKind.IsValid, ProviderAuthChallengeKind.Validate)
	})
}

func TestProviderRuntimeDescriptorValidate(t *testing.T) {
	t.Run("a native driver with an opt-in fallback validates", func(t *testing.T) {
		requireValid(t, testProviderDescriptor().Validate())
	})

	t.Run("the fallback is off unless a person enables it", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		if descriptor.ActiveTransport() != ProviderTransportNative {
			t.Fatalf("transport = %q, want native", descriptor.ActiveTransport())
		}
		descriptor.Fallback.Enabled = true
		if descriptor.ActiveTransport() != ProviderTransportACP {
			t.Fatalf("transport = %q, want acp", descriptor.ActiveTransport())
		}
		requireValid(t, descriptor.Validate())
	})

	t.Run("an acp provider carries a protocol range", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Transport = ProviderTransportACP
		descriptor.Fallback = nil
		descriptor.Protocol = ACPProtocolSpec{}
		requireFieldViolation(t, descriptor.Validate(), "protocol")
		descriptor.Protocol = ACPProtocolSpec{Min: 1}
		requireValid(t, descriptor.Validate())
	})

	t.Run("a fallback belongs to a native driver", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Transport = ProviderTransportACP
		requireFieldViolation(t, descriptor.Validate(), "fallback")
	})

	t.Run("a fallback must not point at the provider itself", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Fallback.RegistryID = descriptor.ProviderID
		requireFieldViolation(t, descriptor.Validate(), "fallback.registryId")
	})

	t.Run("a fallback without a registry entry is refused", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Fallback.RegistryID = ""
		requireFieldViolation(t, descriptor.Validate(), "fallback.registryId")
	})

	t.Run("a duplicated capability is refused", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Capabilities = append(descriptor.Capabilities, CapabilitySessionLoad)
		requireFieldViolation(t, descriptor.Validate(), "capabilities[3]")
	})

	t.Run("an unknown capability is refused", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.Capabilities = append(descriptor.Capabilities, CapabilityID("quota.teleport"))
		requireFieldViolation(t, descriptor.Validate(), "capabilities[3]")
	})

	t.Run("an augmented env override is caught", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.EnvOverrides["GITHUB_TOKEN"] = EnvOverride{Value: "ghp_123"}
		requireFieldViolation(t, descriptor.Validate(), "envOverrides.GITHUB_TOKEN.value")
	})

	t.Run("a descriptor without a provider is refused", func(t *testing.T) {
		descriptor := testProviderDescriptor()
		descriptor.ProviderID = ""
		requireFieldViolation(t, descriptor.Validate(), "providerId")
	})
}

func TestProviderAuthStatusValidate(t *testing.T) {
	status := ProviderAuthStatus{
		ProviderID: "claude",
		Transport:  ProviderTransportNative,
		State:      ProviderAuthAuthenticated,
		Method:     "oauth",
		Account:    "work account",
		ExpiresAt:  refTimePtr(),
		CheckedAt:  refTime(),
	}

	t.Run("an authenticated status validates", func(t *testing.T) {
		requireValid(t, status.Validate())
		if !status.SignedIn() {
			t.Fatalf("authenticated status should be signed in")
		}
	})

	t.Run("a status names its state and time", func(t *testing.T) {
		broken := status
		broken.State = ""
		requireFieldViolation(t, broken.Validate(), "state")
		unset := status
		unset.CheckedAt = zeroRefTime()
		requireFieldViolation(t, unset.Validate(), "checkedAt")
	})

	t.Run("an expired or unsupported state is not signed in", func(t *testing.T) {
		for _, state := range []ProviderAuthState{ProviderAuthExpired, ProviderAuthUnsupported, ProviderAuthUnauthenticated, ProviderAuthUnknown} {
			other := status
			other.State = state
			requireValid(t, other.Validate())
			if other.SignedIn() {
				t.Fatalf("state %q should not be signed in", state)
			}
		}
	})
}

func TestProviderAuthChallengeValidate(t *testing.T) {
	challenge := ProviderAuthChallenge{
		ProviderID: "claude",
		Transport:  ProviderTransportACP,
		Kind:       ProviderAuthChallengeDeviceCode,
		URL:        "https://example.test/device",
		Code:       "ABCD-1234",
		Hint:       "Open the link and confirm the code.",
		ExpiresAt:  refTimePtr(),
	}

	t.Run("a device code challenge validates", func(t *testing.T) {
		requireValid(t, challenge.Validate())
	})

	t.Run("a device code challenge needs a link and a code", func(t *testing.T) {
		broken := challenge
		broken.URL = ""
		requireFieldViolation(t, broken.Validate(), "url")
		broken = challenge
		broken.Code = ""
		requireFieldViolation(t, broken.Validate(), "code")
	})

	t.Run("a paste token challenge needs neither", func(t *testing.T) {
		paste := challenge
		paste.Kind = ProviderAuthChallengePasteToken
		paste.URL = ""
		paste.Code = ""
		requireValid(t, paste.Validate())
	})

	t.Run("an unknown kind is refused", func(t *testing.T) {
		unknown := challenge
		unknown.Kind = "sms"
		requireFieldViolation(t, unknown.Validate(), "kind")
	})
}

func TestProviderQuotaReport(t *testing.T) {
	available := ProviderQuotaReport{
		ProviderID: "claude",
		Transport:  ProviderTransportNative,
		Buckets:    []QuotaBucket{testQuotaBucket()},
		ProbedAt:   refTime(),
	}

	t.Run("an available report carries buckets", func(t *testing.T) {
		requireValid(t, available.Validate())
	})

	t.Run("normalize fills the bucket identifiers", func(t *testing.T) {
		report := available
		bucket := testQuotaBucket()
		bucket.ID = ""
		report.Buckets = []QuotaBucket{bucket}
		normalized := report.Normalize()
		if normalized.Buckets[0].ID != "claude:5h" {
			t.Fatalf("identifier = %q", normalized.Buckets[0].ID)
		}
		requireValid(t, normalized.Validate())
		if report.Buckets[0].ID != "" {
			t.Fatalf("Normalize mutated the receiver")
		}
	})

	t.Run("an unavailable report names why and carries no bucket", func(t *testing.T) {
		unavailable := ProviderQuotaReport{
			ProviderID:        "claude",
			Transport:         ProviderTransportNative,
			Availability:      QuotaAvailabilityUnavailable,
			UnavailableReason: QuotaUnavailableUnsupported,
			UnavailableDetail: "API key accounts have no window",
			ProbedAt:          refTime(),
		}
		requireValid(t, unavailable.Validate())

		broken := unavailable
		broken.UnavailableReason = ""
		requireFieldViolation(t, broken.Validate(), "unavailableReason")

		broken = unavailable
		broken.Buckets = []QuotaBucket{testQuotaBucket()}
		requireFieldViolation(t, broken.Validate(), "buckets")
	})

	t.Run("an available report without a bucket is refused", func(t *testing.T) {
		broken := available
		broken.Buckets = nil
		requireFieldViolation(t, broken.Validate(), "buckets")
	})

	t.Run("an available report carries no unavailable reason", func(t *testing.T) {
		broken := available
		broken.UnavailableReason = QuotaUnavailableProbeFailed
		requireFieldViolation(t, broken.Validate(), "unavailableReason")
	})

	t.Run("duplicate bucket identifiers are refused", func(t *testing.T) {
		broken := available
		broken.Buckets = []QuotaBucket{testQuotaBucket(), testQuotaBucket()}
		requireFieldViolation(t, broken.Validate(), "buckets")
	})

	t.Run("a report without a probe time is refused", func(t *testing.T) {
		broken := available
		broken.ProbedAt = zeroRefTime()
		requireFieldViolation(t, broken.Validate(), "probedAt")
	})

	t.Run("a report survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, available)
		if len(out.Buckets) != 1 || out.Buckets[0].StableID() != "claude:5h" {
			t.Fatalf("round trip lost the bucket: %+v", out.Buckets)
		}
	})
}

// fakeProviderRuntime is a native driver used to pin the interface shape: a
// provider implementation answers descriptor, capabilities, auth and quota
// without the caller knowing which transport answered.
type fakeProviderRuntime struct {
	descriptor   ProviderRuntimeDescriptor
	capabilities RuntimeCapabilityReport
	auth         ProviderAuthStatus
	challenge    ProviderAuthChallenge
	quota        ProviderQuotaReport
}

var _ ProviderRuntime = fakeProviderRuntime{}

func (f fakeProviderRuntime) Descriptor() ProviderRuntimeDescriptor { return f.descriptor }

func (f fakeProviderRuntime) Capabilities(context.Context) (RuntimeCapabilityReport, error) {
	return f.capabilities, nil
}

func (f fakeProviderRuntime) AuthStatus(context.Context) (ProviderAuthStatus, error) {
	return f.auth, nil
}

func (f fakeProviderRuntime) BeginAuth(context.Context) (ProviderAuthChallenge, error) {
	return f.challenge, nil
}

func (f fakeProviderRuntime) QuotaReport(context.Context) (ProviderQuotaReport, error) {
	return f.quota, nil
}

func TestProviderRuntimeInterface(t *testing.T) {
	runtime := fakeProviderRuntime{
		descriptor: testProviderDescriptor(),
		capabilities: RuntimeCapabilityReport{
			ProviderID:      "claude",
			Transport:       ProviderTransportACP,
			ProtocolVersion: DefaultACPProtocolVersion,
			ProbedAt:        refTime(),
		},
		auth: ProviderAuthStatus{
			ProviderID: "claude",
			Transport:  ProviderTransportNative,
			State:      ProviderAuthUnauthenticated,
			CheckedAt:  refTime(),
		},
		challenge: ProviderAuthChallenge{
			ProviderID: "claude",
			Transport:  ProviderTransportNative,
			Kind:       ProviderAuthChallengeBrowser,
			URL:        "https://example.test/login",
		},
		quota: ProviderQuotaReport{
			ProviderID:        "claude",
			Transport:         ProviderTransportNative,
			Availability:      QuotaAvailabilityUnavailable,
			UnavailableReason: QuotaUnavailableProbeFailed,
			UnavailableDetail: "usage endpoint timed out",
			ProbedAt:          refTime(),
		},
	}

	ctx := context.Background()
	descriptor := runtime.Descriptor()
	requireValid(t, descriptor.Validate())
	if descriptor.ActiveTransport() != ProviderTransportNative {
		t.Fatalf("transport = %q", descriptor.ActiveTransport())
	}
	capabilities, err := runtime.Capabilities(ctx)
	requireValid(t, err)
	requireValid(t, capabilities.Validate())
	auth, err := runtime.AuthStatus(ctx)
	requireValid(t, err)
	requireValid(t, auth.Validate())
	if auth.SignedIn() {
		t.Fatalf("signed in = true")
	}
	challenge, err := runtime.BeginAuth(ctx)
	requireValid(t, err)
	requireValid(t, challenge.Validate())
	quota, err := runtime.QuotaReport(ctx)
	requireValid(t, err)
	requireValid(t, quota.Validate())
	if quota.Availability != QuotaAvailabilityUnavailable ||
		quota.UnavailableReason != QuotaUnavailableProbeFailed {
		t.Fatalf("unexpected quota report %+v", quota)
	}
}
