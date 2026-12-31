package protocol

import (
	"testing"
)

// testCapabilityReport returns a report that validates as it stands.
func testCapabilityReport() RuntimeCapabilityReport {
	return RuntimeCapabilityReport{
		ProviderID:      "claude-code",
		Transport:       ProviderTransportACP,
		ProtocolVersion: DefaultACPProtocolVersion,
		Capabilities: []CapabilityNegotiation{
			{ID: CapabilitySessionLoad, Supported: true, Source: CapabilitySourceNegotiated},
			{ID: CapabilitySessionSteer, Supported: true, Source: CapabilitySourceNegotiated},
			{ID: CapabilityDynamicMCP, Supported: false, Source: CapabilitySourceNegotiated},
			{ID: CapabilityQuotaProbe, Supported: true, Source: CapabilitySourceNegotiated},
		},
		ProbedAt: refTime(),
	}
}

func TestNegotiationEnums(t *testing.T) {
	t.Run("CapabilityID", func(t *testing.T) {
		assertEnumAccessors(t, capabilityIDs, CapabilityIDValues, CapabilityID.IsValid, CapabilityID.Validate)
	})
	t.Run("CapabilitySource", func(t *testing.T) {
		assertEnumAccessors(t, capabilitySources, CapabilitySourceValues, CapabilitySource.IsValid, CapabilitySource.Validate)
	})
	t.Run("ProviderTransport", func(t *testing.T) {
		assertEnumAccessors(t, providerTransports, ProviderTransportValues, ProviderTransport.IsValid, ProviderTransport.Validate)
	})
}

func TestRuntimeCapabilityReportValidate(t *testing.T) {
	t.Run("a negotiated report validates", func(t *testing.T) {
		requireValid(t, testCapabilityReport().Validate())
	})

	t.Run("an acp report needs a protocol version", func(t *testing.T) {
		report := testCapabilityReport()
		report.ProtocolVersion = 0
		requireFieldViolation(t, report.Validate(), "protocolVersion")
	})

	t.Run("a native report carries no protocol version", func(t *testing.T) {
		report := testCapabilityReport()
		report.Transport = ProviderTransportNative
		report.ProtocolVersion = 0
		requireValid(t, report.Validate())
		report.ProtocolVersion = 2
		requireFieldViolation(t, report.Validate(), "protocolVersion")
	})

	t.Run("a duplicated capability is refused", func(t *testing.T) {
		report := testCapabilityReport()
		report.Capabilities = append(report.Capabilities, CapabilityNegotiation{
			ID: CapabilitySessionLoad, Supported: false, Source: CapabilitySourceNegotiated,
		})
		requireFieldViolation(t, report.Validate(), "capabilities[4].id")
	})

	t.Run("an answer without a source is refused", func(t *testing.T) {
		report := testCapabilityReport()
		report.Capabilities[0].Source = ""
		requireFieldViolation(t, report.Validate(), "capabilities[0].source")
	})

	t.Run("an override of an unanswered capability is refused", func(t *testing.T) {
		report := testCapabilityReport()
		report.Overrides = CapabilityOverrides{CapabilityAuthStatus: true}
		requireFieldViolation(t, report.Validate(), "overrides.auth.status")
	})

	t.Run("an unknown capability override is refused", func(t *testing.T) {
		report := testCapabilityReport()
		report.Overrides = CapabilityOverrides{CapabilityID("session.teleport"): true}
		requireFieldViolation(t, report.Validate(), "overrides.session.teleport")
	})

	t.Run("a report without a provider is refused", func(t *testing.T) {
		report := testCapabilityReport()
		report.ProviderID = ""
		requireFieldViolation(t, report.Validate(), "providerId")
	})
}

func TestRuntimeCapabilityReportSupports(t *testing.T) {
	report := testCapabilityReport()

	t.Run("the negotiated answer stands without an override", func(t *testing.T) {
		if !report.Supports(CapabilitySessionLoad) {
			t.Fatalf("session.load should be supported")
		}
		if report.Supports(CapabilityDynamicMCP) {
			t.Fatalf("mcp.dynamic should not be supported")
		}
	})

	t.Run("an unanswered capability is unsupported", func(t *testing.T) {
		if report.Supports(CapabilityAuthStatus) {
			t.Fatalf("an unanswered capability must not be assumed")
		}
	})

	t.Run("an override wins in both directions", func(t *testing.T) {
		applied := report.Apply(CapabilityOverrides{
			CapabilitySessionLoad: false,
			CapabilityDynamicMCP:  true,
		})
		if applied.Supports(CapabilitySessionLoad) {
			t.Fatalf("the operator turned session.load off")
		}
		if !applied.Supports(CapabilityDynamicMCP) {
			t.Fatalf("the operator turned mcp.dynamic on")
		}
		resolved, ok := applied.Resolve(CapabilitySessionLoad)
		if !ok || resolved.Source != CapabilitySourceOverride || resolved.Supported {
			t.Fatalf("unexpected resolved capability %+v", resolved)
		}
		requireValid(t, applied.Validate())
	})

	t.Run("apply keeps the negotiated report intact", func(t *testing.T) {
		applied := report.Apply(CapabilityOverrides{CapabilitySessionLoad: false})
		if report.Supports(CapabilitySessionLoad) != true {
			t.Fatalf("Apply mutated the receiver")
		}
		if len(applied.Overrides) != 1 {
			t.Fatalf("unexpected overrides %+v", applied.Overrides)
		}
	})

	t.Run("an override of an unanswered capability is added", func(t *testing.T) {
		applied := report.Apply(CapabilityOverrides{CapabilityAuthStatus: true})
		resolved, ok := applied.Resolve(CapabilityAuthStatus)
		if !ok || !resolved.Supported || resolved.Source != CapabilitySourceOverride {
			t.Fatalf("unexpected resolved capability %+v", resolved)
		}
		requireValid(t, applied.Validate())
	})

	t.Run("apply ignores an unknown capability", func(t *testing.T) {
		applied := report.Apply(CapabilityOverrides{CapabilityID("session.teleport"): true})
		if _, ok := applied.Overrides[CapabilityID("session.teleport")]; ok {
			t.Fatalf("an unknown capability should be ignored")
		}
	})

	t.Run("an applied report sorts its capabilities", func(t *testing.T) {
		applied := report.Apply(CapabilityOverrides{CapabilityAuthStatus: true})
		for i := 1; i < len(applied.Capabilities); i++ {
			if applied.Capabilities[i-1].ID > applied.Capabilities[i].ID {
				t.Fatalf("capabilities are not sorted: %+v", applied.Capabilities)
			}
		}
	})
}

func TestCapabilityOverridesJSONRoundTrip(t *testing.T) {
	overrides := CapabilityOverrides{CapabilitySessionLoad: false, CapabilityDynamicMCP: true}
	out := assertJSONRoundTrip(t, overrides)
	if out[CapabilitySessionLoad] != false {
		t.Fatalf("a false override must survive the round trip, got %+v", out)
	}
	if _, present := out[CapabilitySessionLoad]; !present {
		t.Fatalf("a false override must stay present: an absent key means no override")
	}
	if out[CapabilityDynamicMCP] != true {
		t.Fatalf("unexpected round trip %+v", out)
	}
}

func TestCapabilityReportJSONRoundTrip(t *testing.T) {
	report := testCapabilityReport().Apply(CapabilityOverrides{CapabilityDynamicMCP: true})
	out := assertJSONRoundTrip(t, report)
	if len(out.Capabilities) != len(report.Capabilities) {
		t.Fatalf("round trip lost capabilities: %+v", out.Capabilities)
	}
	if !out.Supports(CapabilityDynamicMCP) {
		t.Fatalf("round trip lost the override")
	}
}
