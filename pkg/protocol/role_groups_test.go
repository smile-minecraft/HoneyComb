package protocol

import (
	"slices"
	"testing"
)

func TestCapDecisionEnumAccessors(t *testing.T) {
	assertEnumAccessors(t, capDecisions, CapDecisionValues, CapDecision.IsValid, CapDecision.Validate)
}

func TestCapDecisionRankOrdersTheThreeStates(t *testing.T) {
	if !(CapDecisionAllow.Rank() > CapDecisionAsk.Rank()) {
		t.Fatalf("allow ranks %d, ask ranks %d, want allow above ask", CapDecisionAllow.Rank(), CapDecisionAsk.Rank())
	}
	if !(CapDecisionAsk.Rank() > CapDecisionDeny.Rank()) {
		t.Fatalf("ask ranks %d, deny ranks %d, want ask above deny", CapDecisionAsk.Rank(), CapDecisionDeny.Rank())
	}
	if got := CapDecision("").Rank(); got != CapDecisionDeny.Rank() {
		t.Fatalf("an unset decision ranks %d, want the rank of deny (%d)", got, CapDecisionDeny.Rank())
	}
}

func TestCapDecisionCapOnlyNarrows(t *testing.T) {
	cases := []struct {
		name    string
		value   CapDecision
		ceiling CapDecision
		want    CapDecision
	}{
		{"allow under allow", CapDecisionAllow, CapDecisionAllow, CapDecisionAllow},
		{"allow under ask", CapDecisionAllow, CapDecisionAsk, CapDecisionAsk},
		{"allow under deny", CapDecisionAllow, CapDecisionDeny, CapDecisionDeny},
		{"ask under allow", CapDecisionAsk, CapDecisionAllow, CapDecisionAsk},
		{"ask under deny", CapDecisionAsk, CapDecisionDeny, CapDecisionDeny},
		{"deny under allow", CapDecisionDeny, CapDecisionAllow, CapDecisionDeny},
		{"unset value under allow", "", CapDecisionAllow, CapDecisionDeny},
		{"allow under an unset ceiling", CapDecisionAllow, "", CapDecisionDeny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.value.Cap(tc.ceiling); got != tc.want {
				t.Fatalf("%q capped by %q = %q, want %q", tc.value, tc.ceiling, got, tc.want)
			}
		})
	}
}

func TestRoleCeilingAcceptsAValidCeiling(t *testing.T) {
	ceiling := RoleCeiling{
		Capabilities: map[string]CapDecision{"fs.write": CapDecisionAsk, "net.outbound": CapDecisionAllow},
		MaxTier:      TierLead,
	}
	requireValid(t, ceiling.Validate())

	back := assertJSONRoundTrip(t, ceiling)
	if back.Capabilities["fs.write"] != CapDecisionAsk || back.MaxTier != TierLead {
		t.Fatalf("round trip = %+v, want the ceiling kept", back)
	}

	// A ceiling that names no capability and no tier is silent, not invalid.
	requireValid(t, RoleCeiling{}.Validate())
}

func TestRoleCeilingRejectsInvalidFields(t *testing.T) {
	requireFieldViolation(t, RoleCeiling{Capabilities: map[string]CapDecision{" ": CapDecisionAllow}}.Validate(), `capabilities[" "]`)
	requireFieldViolation(t, RoleCeiling{Capabilities: map[string]CapDecision{"fs write": CapDecisionAllow}}.Validate(), `capabilities["fs write"]`)
	requireFieldViolation(t, RoleCeiling{Capabilities: map[string]CapDecision{"fs.write": "maybe"}}.Validate(), `capabilities["fs.write"]`)
	requireFieldViolation(t, RoleCeiling{MaxTier: "intern"}.Validate(), "maxTier")
}

func TestRoleGroupSpecRoundTrip(t *testing.T) {
	group := RoleGroupSpec{
		Name:        "implementation",
		Description: "the roles that write code",
		Roles:       []string{RunRoleWorker, RunRoleReviewer},
		Ceiling: RoleCeiling{
			Capabilities: map[string]CapDecision{"fs.write": CapDecisionAsk},
			MaxTier:      TierSubagent,
		},
		UpdatedAt: refTimePtr(),
	}
	requireValid(t, group.Validate())

	back := assertJSONRoundTrip(t, group)
	if back.Name != group.Name || !slices.Equal(back.Roles, group.Roles) {
		t.Fatalf("round trip = %+v, want the group kept", back)
	}
	if back.UpdatedAt == nil || !back.UpdatedAt.Equal(*group.UpdatedAt) {
		t.Fatalf("round trip updatedAt = %v, want %v", back.UpdatedAt, group.UpdatedAt)
	}
	if back.Ceiling.Capabilities["fs.write"] != CapDecisionAsk {
		t.Fatalf("round trip ceiling = %+v, want the capabilities kept", back.Ceiling)
	}
}

func TestRoleGroupSpecRejectsInvalidFields(t *testing.T) {
	base := func() RoleGroupSpec {
		return RoleGroupSpec{Name: "implementation", Roles: []string{RunRoleWorker}}
	}

	missing := base()
	missing.Name = ""
	requireFieldViolation(t, missing.Validate(), "name")

	spaced := base()
	spaced.Name = "implement ation"
	requireFieldViolation(t, spaced.Validate(), "name")

	unknownRole := base()
	unknownRole.Roles = []string{RunRoleWorker, "intern"}
	requireFieldViolation(t, unknownRole.Validate(), "roles[1]")

	repeatedRole := base()
	repeatedRole.Roles = []string{RunRoleWorker, RunRoleWorker}
	requireFieldViolation(t, repeatedRole.Validate(), "roles[1]")

	badCeiling := base()
	badCeiling.Ceiling = RoleCeiling{MaxTier: "intern"}
	requireFieldViolation(t, badCeiling.Validate(), "ceiling.maxTier")

	requireValid(t, base().Validate())
}

func TestDispatchRoleDefaultsValidate(t *testing.T) {
	defaults := DispatchRoleDefaults{Role: RunRoleWorker, RoleGroup: "implementation", Tier: TierSubagent}
	requireValid(t, defaults.Validate())

	back := assertJSONRoundTrip(t, defaults)
	if back.Role != defaults.Role || back.RoleGroup != defaults.RoleGroup || back.Tier != defaults.Tier {
		t.Fatalf("round trip = %+v, want the defaults kept", back)
	}

	noGroup := DispatchRoleDefaults{Role: RunRoleLead, Tier: TierLead}
	requireValid(t, noGroup.Validate())

	badRole := DispatchRoleDefaults{Role: "intern", Tier: TierLead}
	requireFieldViolation(t, badRole.Validate(), "role")

	badTier := DispatchRoleDefaults{Role: RunRoleLead, Tier: "intern"}
	requireFieldViolation(t, badTier.Validate(), "tier")

	blankGroup := DispatchRoleDefaults{Role: RunRoleLead, RoleGroup: "   ", Tier: TierLead}
	requireFieldViolation(t, blankGroup.Validate(), "roleGroup")
}

func TestCapabilityProvenanceValidate(t *testing.T) {
	provenance := CapabilityProvenance{
		Capability: "fs.write",
		Decision:   CapDecisionDeny,
		Role:       RunRoleWorker,
		RoleGroup:  "implementation",
		Source:     "group ceiling",
		Reason:     "the group caps writes at deny",
	}
	requireValid(t, provenance.Validate())

	back := assertJSONRoundTrip(t, provenance)
	if back != provenance {
		t.Fatalf("round trip = %+v, want %+v", back, provenance)
	}

	withoutRole := CapabilityProvenance{Capability: "fs.write", Decision: CapDecisionAllow}
	requireValid(t, withoutRole.Validate())

	missingCapability := CapabilityProvenance{Capability: "", Decision: CapDecisionAllow}
	requireFieldViolation(t, missingCapability.Validate(), "capability")

	spacedCapability := CapabilityProvenance{Capability: "fs write", Decision: CapDecisionAllow}
	requireFieldViolation(t, spacedCapability.Validate(), "capability")

	badDecision := CapabilityProvenance{Capability: "fs.write", Decision: "maybe"}
	requireFieldViolation(t, badDecision.Validate(), "decision")

	badRole := CapabilityProvenance{Capability: "fs.write", Decision: CapDecisionAllow, Role: "intern"}
	requireFieldViolation(t, badRole.Validate(), "role")
}

func TestRoleGroupMethodNames(t *testing.T) {
	methods := map[string]string{
		RoleGroupMethodList:     "role.list",
		RoleGroupMethodUpsert:   "role.upsert",
		RoleGroupMethodRemove:   "role.remove",
		CapabilityMethodExplain: "capability.explain",
	}
	for got, want := range methods {
		if got != want {
			t.Fatalf("method = %q, want %q", got, want)
		}
	}
}
