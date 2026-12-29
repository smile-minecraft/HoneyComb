package protocol

import (
	"math"
	"reflect"
	"testing"
)

// resourcePolicyDefault is the policy every test compares against.
func resourcePolicyDefault() ResourceBudgetPolicy {
	return ResourceBudgetPolicy{
		UpstreamMCPIdleSeconds:  300,
		MaxToolResultBytes:      32768,
		LeadIdleSeconds:         600,
		SubagentIdleSeconds:     30,
		EphemeralIdleSeconds:    10,
		GlobalHeavyExecSlots:    4,
		ToolchainJobsPerAgent:   2,
		MinFreeMemoryRatio:      0.15,
		CleanWorktreeTTLSeconds: 120,
		ShareToolchainCache:     boolPointer(true),
		PreferHTTPVirtualMCP:    boolPointer(true),
		InProcessWorkBee:        boolPointer(true),
	}
}

func TestResourceBudgetPolicyDefaults(t *testing.T) {
	t.Run("default policy", func(t *testing.T) {
		got := DefaultResourceBudgetPolicy()
		want := resourcePolicyDefault()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DefaultResourceBudgetPolicy() = %+v, want %+v", got, want)
		}
		if !got.ShareToolchainCacheEnabled() {
			t.Fatal("ShareToolchainCacheEnabled() = false, want true")
		}
		if !got.PreferHTTPVirtualMCPEnabled() {
			t.Fatal("PreferHTTPVirtualMCPEnabled() = false, want true")
		}
		if !got.InProcessWorkBeeEnabled() {
			t.Fatal("InProcessWorkBeeEnabled() = false, want true")
		}
		requireValid(t, got.Validate())
	})

	t.Run("zero value resolves to the defaults", func(t *testing.T) {
		var p ResourceBudgetPolicy
		if !p.ShareToolchainCacheEnabled() || !p.PreferHTTPVirtualMCPEnabled() || !p.InProcessWorkBeeEnabled() {
			t.Fatal("zero value flags must resolve to true")
		}
		requireValid(t, p.Validate())

		n := p.Normalize()
		want := resourcePolicyDefault()
		if !reflect.DeepEqual(n, want) {
			t.Fatalf("Normalize() = %+v, want %+v", n, want)
		}
		if p.UpstreamMCPIdleSeconds != 0 || p.ShareToolchainCache != nil {
			t.Fatal("Normalize() must not mutate the receiver")
		}
	})

	t.Run("declared constants", func(t *testing.T) {
		checks := []struct {
			name string
			got  float64
			want float64
		}{
			{"DefaultUpstreamMCPIdleSeconds", DefaultUpstreamMCPIdleSeconds, 300},
			{"DefaultMaxToolResultBytes", DefaultMaxToolResultBytes, 32768},
			{"MaxToolResultBytesCeiling", MaxToolResultBytesCeiling, 1048576},
			{"DefaultLeadIdleSeconds", DefaultLeadIdleSeconds, 600},
			{"DefaultSubagentIdleSeconds", DefaultSubagentIdleSeconds, 30},
			{"DefaultEphemeralIdleSeconds", DefaultEphemeralIdleSeconds, 10},
			{"DefaultGlobalHeavyExecSlots", DefaultGlobalHeavyExecSlots, 4},
			{"MinGlobalHeavyExecSlots", MinGlobalHeavyExecSlots, 1},
			{"MaxGlobalHeavyExecSlots", MaxGlobalHeavyExecSlots, 32},
			{"DefaultToolchainJobsPerAgent", DefaultToolchainJobsPerAgent, 2},
			{"MinToolchainJobsPerAgent", MinToolchainJobsPerAgent, 1},
			{"MaxToolchainJobsPerAgent", MaxToolchainJobsPerAgent, 16},
			{"DefaultMinFreeMemoryRatio", DefaultMinFreeMemoryRatio, 0.15},
			{"MinFreeMemoryRatio", MinFreeMemoryRatio, 0.05},
			{"MaxFreeMemoryRatio", MaxFreeMemoryRatio, 0.50},
			{"DefaultCleanWorktreeTTLSeconds", DefaultCleanWorktreeTTLSeconds, 120},
		}
		for _, tc := range checks {
			if tc.got != tc.want {
				t.Errorf("%s = %g, want %g", tc.name, tc.got, tc.want)
			}
		}
	})
}

func TestResourceBudgetPolicyJSONDefaults(t *testing.T) {
	t.Run("empty object decodes to the defaults", func(t *testing.T) {
		var p ResourceBudgetPolicy
		if err := unmarshalJSON(t, `{}`, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !p.ShareToolchainCacheEnabled() || !p.PreferHTTPVirtualMCPEnabled() || !p.InProcessWorkBeeEnabled() {
			t.Fatal("omitted flags must resolve to true")
		}
		n := p.Normalize()
		want := resourcePolicyDefault()
		if !reflect.DeepEqual(n, want) {
			t.Fatalf("Normalize() after {} = %+v, want %+v", n, want)
		}
		requireValid(t, n.Validate())
	})

	t.Run("explicit false is distinguishable from unset", func(t *testing.T) {
		var p ResourceBudgetPolicy
		data := `{"shareToolchainCache":false,"preferHttpVirtualMcp":false,"inProcessWorkBee":false}`
		if err := unmarshalJSON(t, data, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if p.ShareToolchainCache == nil || p.PreferHTTPVirtualMCP == nil || p.InProcessWorkBee == nil {
			t.Fatal("flags = nil, want explicit false pointers")
		}
		if p.ShareToolchainCacheEnabled() || p.PreferHTTPVirtualMCPEnabled() || p.InProcessWorkBeeEnabled() {
			t.Fatal("explicit false must stay false")
		}
		n := p.Normalize()
		if n.ShareToolchainCacheEnabled() || n.PreferHTTPVirtualMCPEnabled() || n.InProcessWorkBeeEnabled() {
			t.Fatal("Normalize() must keep an explicit false")
		}
		requireValid(t, n.Validate())
	})

	t.Run("partial object keeps the omitted defaults", func(t *testing.T) {
		var p ResourceBudgetPolicy
		if err := unmarshalJSON(t, `{"globalHeavyExecSlots":8}`, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		n := p.Normalize()
		if n.GlobalHeavyExecSlots != 8 {
			t.Fatalf("GlobalHeavyExecSlots = %d, want 8", n.GlobalHeavyExecSlots)
		}
		want := resourcePolicyDefault()
		want.GlobalHeavyExecSlots = 8
		if !reflect.DeepEqual(n, want) {
			t.Fatalf("Normalize() = %+v, want %+v", n, want)
		}
	})

	t.Run("round trip", func(t *testing.T) {
		in := ResourceBudgetPolicy{
			UpstreamMCPIdleSeconds:  120,
			MaxToolResultBytes:      4096,
			LeadIdleSeconds:         900,
			SubagentIdleSeconds:     45,
			EphemeralIdleSeconds:    15,
			GlobalHeavyExecSlots:    2,
			ToolchainJobsPerAgent:   1,
			MinFreeMemoryRatio:      0.25,
			CleanWorktreeTTLSeconds: 60,
			ShareToolchainCache:     boolPointer(false),
			PreferHTTPVirtualMCP:    boolPointer(true),
			InProcessWorkBee:        boolPointer(false),
		}
		out := assertJSONRoundTrip(t, in)
		if !reflect.DeepEqual(in, out) {
			t.Fatalf("round trip = %#v, want %#v", out, in)
		}
	})
}

func TestResourceBudgetPolicyNormalize(t *testing.T) {
	t.Run("set values survive normalization", func(t *testing.T) {
		in := ResourceBudgetPolicy{
			UpstreamMCPIdleSeconds:  120,
			MaxToolResultBytes:      4096,
			LeadIdleSeconds:         900,
			SubagentIdleSeconds:     45,
			EphemeralIdleSeconds:    15,
			GlobalHeavyExecSlots:    8,
			ToolchainJobsPerAgent:   4,
			MinFreeMemoryRatio:      0.3,
			CleanWorktreeTTLSeconds: 60,
			ShareToolchainCache:     boolPointer(false),
		}
		got := in.Normalize()
		if got.UpstreamMCPIdleSeconds != 120 ||
			got.MaxToolResultBytes != 4096 ||
			got.LeadIdleSeconds != 900 ||
			got.SubagentIdleSeconds != 45 ||
			got.EphemeralIdleSeconds != 15 ||
			got.GlobalHeavyExecSlots != 8 ||
			got.ToolchainJobsPerAgent != 4 ||
			got.MinFreeMemoryRatio != 0.3 ||
			got.CleanWorktreeTTLSeconds != 60 {
			t.Fatalf("Normalize() changed a configured budget: %+v", got)
		}
		if got.ShareToolchainCacheEnabled() {
			t.Fatal("Normalize() must keep an explicit false")
		}
		if !got.PreferHTTPVirtualMCPEnabled() || !got.InProcessWorkBeeEnabled() {
			t.Fatal("Normalize() must resolve the unset flags to true")
		}
		if again := got.Normalize(); !reflect.DeepEqual(again, got) {
			t.Fatalf("Normalize() is not idempotent: %+v then %+v", got, again)
		}
	})

	t.Run("out of range values are not repaired", func(t *testing.T) {
		big := ResourceBudgetPolicy{
			UpstreamMCPIdleSeconds:  -1,
			MaxToolResultBytes:      MaxToolResultBytesCeiling + 1,
			GlobalHeavyExecSlots:    MaxGlobalHeavyExecSlots + 1,
			ToolchainJobsPerAgent:   MaxToolchainJobsPerAgent + 1,
			MinFreeMemoryRatio:      0.9,
			CleanWorktreeTTLSeconds: MaxResourceSeconds + 1,
		}
		n := big.Normalize()
		if n.UpstreamMCPIdleSeconds != -1 ||
			n.MaxToolResultBytes != MaxToolResultBytesCeiling+1 ||
			n.GlobalHeavyExecSlots != MaxGlobalHeavyExecSlots+1 ||
			n.ToolchainJobsPerAgent != MaxToolchainJobsPerAgent+1 ||
			n.MinFreeMemoryRatio != 0.9 ||
			n.CleanWorktreeTTLSeconds != MaxResourceSeconds+1 {
			t.Fatalf("Normalize() repaired out of range values: %+v", n)
		}
	})

	t.Run("normalized flags are not aliased to the receiver", func(t *testing.T) {
		enabled := false
		p := ResourceBudgetPolicy{InProcessWorkBee: &enabled}
		n := p.Normalize()
		enabled = true
		if n.InProcessWorkBeeEnabled() {
			t.Fatal("Normalize() must copy the flag instead of aliasing it")
		}
	})
}

func TestResourceBudgetPolicyValidate(t *testing.T) {
	t.Run("accepts the boundaries", func(t *testing.T) {
		cases := []struct {
			name string
			in   ResourceBudgetPolicy
		}{
			{
				name: "lowest accepted values",
				in: ResourceBudgetPolicy{
					UpstreamMCPIdleSeconds:  MinResourceSeconds,
					MaxToolResultBytes:      MinToolResultBytes,
					LeadIdleSeconds:         MinResourceSeconds,
					SubagentIdleSeconds:     MinResourceSeconds,
					EphemeralIdleSeconds:    MinResourceSeconds,
					GlobalHeavyExecSlots:    MinGlobalHeavyExecSlots,
					ToolchainJobsPerAgent:   MinToolchainJobsPerAgent,
					MinFreeMemoryRatio:      MinFreeMemoryRatio,
					CleanWorktreeTTLSeconds: MinResourceSeconds,
				},
			},
			{
				name: "highest accepted values",
				in: ResourceBudgetPolicy{
					UpstreamMCPIdleSeconds:  MaxResourceSeconds,
					MaxToolResultBytes:      MaxToolResultBytesCeiling,
					LeadIdleSeconds:         MaxResourceSeconds,
					SubagentIdleSeconds:     MaxResourceSeconds,
					EphemeralIdleSeconds:    MaxResourceSeconds,
					GlobalHeavyExecSlots:    MaxGlobalHeavyExecSlots,
					ToolchainJobsPerAgent:   MaxToolchainJobsPerAgent,
					MinFreeMemoryRatio:      MaxFreeMemoryRatio,
					CleanWorktreeTTLSeconds: MaxResourceSeconds,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				requireValid(t, tc.in.Validate())
			})
		}
	})

	invalid := []struct {
		name  string
		in    ResourceBudgetPolicy
		field string
	}{
		{
			name:  "negative upstream MCP idle seconds",
			in:    ResourceBudgetPolicy{UpstreamMCPIdleSeconds: -1},
			field: "upstreamMcpIdleSeconds",
		},
		{
			name:  "upstream MCP idle seconds above the ceiling",
			in:    ResourceBudgetPolicy{UpstreamMCPIdleSeconds: MaxResourceSeconds + 1},
			field: "upstreamMcpIdleSeconds",
		},
		{
			name:  "negative max tool result bytes",
			in:    ResourceBudgetPolicy{MaxToolResultBytes: -1},
			field: "maxToolResultBytes",
		},
		{
			name:  "max tool result bytes above 1 MiB",
			in:    ResourceBudgetPolicy{MaxToolResultBytes: 1048577},
			field: "maxToolResultBytes",
		},
		{
			name:  "negative lead idle seconds",
			in:    ResourceBudgetPolicy{LeadIdleSeconds: -600},
			field: "leadIdleSeconds",
		},
		{
			name:  "negative subagent idle seconds",
			in:    ResourceBudgetPolicy{SubagentIdleSeconds: -30},
			field: "subagentIdleSeconds",
		},
		{
			name:  "negative ephemeral idle seconds",
			in:    ResourceBudgetPolicy{EphemeralIdleSeconds: -10},
			field: "ephemeralIdleSeconds",
		},
		{
			name:  "negative heavy exec slots",
			in:    ResourceBudgetPolicy{GlobalHeavyExecSlots: -4},
			field: "globalHeavyExecSlots",
		},
		{
			name:  "heavy exec slots above the ceiling",
			in:    ResourceBudgetPolicy{GlobalHeavyExecSlots: 33},
			field: "globalHeavyExecSlots",
		},
		{
			name:  "negative toolchain jobs per agent",
			in:    ResourceBudgetPolicy{ToolchainJobsPerAgent: -2},
			field: "toolchainJobsPerAgent",
		},
		{
			name:  "toolchain jobs per agent above the ceiling",
			in:    ResourceBudgetPolicy{ToolchainJobsPerAgent: 17},
			field: "toolchainJobsPerAgent",
		},
		{
			name:  "free memory ratio below the floor",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: 0.04},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "negative free memory ratio",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: -0.2},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "free memory ratio above the ceiling",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: 0.51},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "free memory ratio of one",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: 1},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "free memory ratio that is not a number",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: math.NaN()},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "infinite free memory ratio",
			in:    ResourceBudgetPolicy{MinFreeMemoryRatio: math.Inf(1)},
			field: "minFreeMemoryRatio",
		},
		{
			name:  "negative clean worktree TTL",
			in:    ResourceBudgetPolicy{CleanWorktreeTTLSeconds: -1},
			field: "cleanWorktreeTtlSeconds",
		},
		{
			name:  "clean worktree TTL above the ceiling",
			in:    ResourceBudgetPolicy{CleanWorktreeTTLSeconds: MaxResourceSeconds + 1},
			field: "cleanWorktreeTtlSeconds",
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, tc.in.Validate(), tc.field)
		})
	}

	t.Run("reports every invalid field at once", func(t *testing.T) {
		in := ResourceBudgetPolicy{
			GlobalHeavyExecSlots:  64,
			ToolchainJobsPerAgent: 64,
			MinFreeMemoryRatio:    0.9,
		}
		ve := requireFieldViolation(t, in.Validate(), "globalHeavyExecSlots")
		for _, field := range []string{"globalHeavyExecSlots", "toolchainJobsPerAgent", "minFreeMemoryRatio"} {
			if !ve.Has(field) {
				t.Fatalf("expected a violation for %q, got: %v", field, ve.Fields)
			}
		}
	})
}

func TestResourceBudgetPolicyBoolAccessors(t *testing.T) {
	cases := []struct {
		name string
		flag *bool
		want bool
	}{
		{name: "unset", flag: nil, want: true},
		{name: "explicit true", flag: boolPointer(true), want: true},
		{name: "explicit false", flag: boolPointer(false), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ResourceBudgetPolicy{
				ShareToolchainCache:  tc.flag,
				PreferHTTPVirtualMCP: tc.flag,
				InProcessWorkBee:     tc.flag,
			}
			if got := p.ShareToolchainCacheEnabled(); got != tc.want {
				t.Errorf("ShareToolchainCacheEnabled() = %t, want %t", got, tc.want)
			}
			if got := p.PreferHTTPVirtualMCPEnabled(); got != tc.want {
				t.Errorf("PreferHTTPVirtualMCPEnabled() = %t, want %t", got, tc.want)
			}
			if got := p.InProcessWorkBeeEnabled(); got != tc.want {
				t.Errorf("InProcessWorkBeeEnabled() = %t, want %t", got, tc.want)
			}
		})
	}
}
