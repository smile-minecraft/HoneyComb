package protocol

import (
	"strings"
	"testing"
)

func TestACPProtocolSpecNormalize(t *testing.T) {
	t.Run("zero value negotiates the default version", func(t *testing.T) {
		spec := ACPProtocolSpec{}
		if !spec.IsZero() {
			t.Fatalf("zero spec should report IsZero")
		}
		normalized := spec.Normalize()
		if normalized.Min != DefaultACPProtocolVersion || normalized.Max != DefaultACPProtocolVersion ||
			normalized.Preferred != DefaultACPProtocolVersion {
			t.Fatalf("unexpected normalization %+v", normalized)
		}
		if !spec.Supports(DefaultACPProtocolVersion) {
			t.Fatalf("an undeclared provider should accept the default version")
		}
		if spec.Supports(DefaultACPProtocolVersion + 1) {
			t.Fatalf("an undeclared provider should not accept another version")
		}
	})

	t.Run("fills max from min and preferred from max", func(t *testing.T) {
		normalized := ACPProtocolSpec{Min: 3}.Normalize()
		if normalized.Max != 3 || normalized.Preferred != 3 {
			t.Fatalf("unexpected normalization %+v", normalized)
		}
	})

	t.Run("range membership", func(t *testing.T) {
		spec := ACPProtocolSpec{Min: 2, Max: 4, Preferred: 3}
		for _, version := range []int{2, 3, 4} {
			if !spec.Supports(version) {
				t.Fatalf("version %d should be supported", version)
			}
		}
		for _, version := range []int{0, 1, 5} {
			if spec.Supports(version) {
				t.Fatalf("version %d should not be supported", version)
			}
		}
	})
}

func TestACPProtocolSpecValidate(t *testing.T) {
	cases := []struct {
		name  string
		spec  ACPProtocolSpec
		field string
	}{
		{name: "negative min", spec: ACPProtocolSpec{Min: -1}, field: "min"},
		{name: "max below min", spec: ACPProtocolSpec{Min: 3, Max: 2}, field: "max"},
		{name: "preferred below min", spec: ACPProtocolSpec{Min: 3, Max: 4, Preferred: 2}, field: "preferred"},
		{name: "preferred above max", spec: ACPProtocolSpec{Min: 3, Max: 4, Preferred: 5}, field: "preferred"},
		{name: "absurd version", spec: ACPProtocolSpec{Min: MaxACPProtocolVersion + 1}, field: "min"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, tc.spec.Validate(), tc.field)
		})
	}
	t.Run("a declared range validates", func(t *testing.T) {
		requireValid(t, ACPProtocolSpec{Min: 1, Max: 3, Preferred: 2}.Validate())
	})
	t.Run("the zero value validates", func(t *testing.T) {
		requireValid(t, ACPProtocolSpec{}.Validate())
	})
}

func TestNegotiateACPProtocol(t *testing.T) {
	host := []int{1, 2, 3}
	t.Run("preferred wins when the host speaks it", func(t *testing.T) {
		version, ok := NegotiateACPProtocol(host, ACPProtocolSpec{Min: 1, Max: 3, Preferred: 2})
		if !ok || version != 2 {
			t.Fatalf("got version=%d ok=%v", version, ok)
		}
	})
	t.Run("newest shared version when the preferred is missing", func(t *testing.T) {
		version, ok := NegotiateACPProtocol([]int{1, 2}, ACPProtocolSpec{Min: 1, Max: 3, Preferred: 3})
		if !ok || version != 2 {
			t.Fatalf("got version=%d ok=%v", version, ok)
		}
	})
	t.Run("an undeclared provider gets the host default", func(t *testing.T) {
		version, ok := NegotiateACPProtocol([]int{1, 4}, ACPProtocolSpec{})
		if !ok || version != DefaultACPProtocolVersion {
			t.Fatalf("got version=%d ok=%v", version, ok)
		}
	})
	t.Run("ranges that do not overlap fail", func(t *testing.T) {
		if _, ok := NegotiateACPProtocol(host, ACPProtocolSpec{Min: 7, Max: 9}); ok {
			t.Fatalf("expected no negotiation")
		}
		if _, ok := NegotiateACPProtocol(nil, ACPProtocolSpec{Min: 1}); ok {
			t.Fatalf("a host that speaks nothing cannot negotiate")
		}
	})
}

func TestClassifyEnvName(t *testing.T) {
	cases := []struct {
		name string
		want DataSensitivity
	}{
		{name: "LANG", want: DataSensitivityPublic},
		{name: "NO_COLOR", want: DataSensitivityPublic},
		{name: "ANTHROPIC_API_KEY", want: DataSensitivitySecret},
		{name: "GITHUB_TOKEN", want: DataSensitivitySecret},
		{name: "DB_PASSWORD", want: DataSensitivitySecret},
		{name: "CLAUDE_CONFIG_DIR", want: DataSensitivitySensitive},
		{name: "OPENAI_BASE_URL", want: DataSensitivitySensitive},
		{name: "", want: DataSensitivitySecret},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyEnvName(tc.name); got != tc.want {
				t.Fatalf("ClassifyEnvName(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestEnvOverridesValidate(t *testing.T) {
	t.Run("a public variable carries a value", func(t *testing.T) {
		overrides := EnvOverrides{"LANG": {Value: "en_US.UTF-8"}}
		requireValid(t, overrides.Validate())
	})
	t.Run("a sensitive variable defaults to L2", func(t *testing.T) {
		overrides := EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: "/data/claude"}}
		requireValid(t, overrides.Validate())
		if got := overrides.EffectiveSensitivity("CLAUDE_CONFIG_DIR"); got != DataSensitivitySensitive {
			t.Fatalf("effective sensitivity = %q", got)
		}
	})
	t.Run("a credential variable must not carry a value", func(t *testing.T) {
		overrides := EnvOverrides{"GITHUB_TOKEN": {Value: "ghp_123"}}
		requireFieldViolation(t, overrides.Validate(), "GITHUB_TOKEN.value")
	})
	t.Run("a credential variable may name its secret", func(t *testing.T) {
		overrides := EnvOverrides{"GITHUB_TOKEN": {SecretRef: "github.pat"}}
		requireValid(t, overrides.Validate())
	})
	t.Run("a credential name cannot be downgraded to L1", func(t *testing.T) {
		overrides := EnvOverrides{"GITHUB_TOKEN": {Sensitivity: DataSensitivityPublic}}
		requireFieldViolation(t, overrides.Validate(), "GITHUB_TOKEN.sensitivity")
		if got := overrides.EffectiveSensitivity("GITHUB_TOKEN"); got != DataSensitivitySecret {
			t.Fatalf("effective sensitivity = %q, a downgrade must not take effect", got)
		}
	})
	t.Run("a sensitive name may be raised to L3", func(t *testing.T) {
		overrides := EnvOverrides{"CLAUDE_CONFIG_DIR": {Sensitivity: DataSensitivitySecret, SecretRef: "claude.dir"}}
		requireValid(t, overrides.Validate())
	})
	t.Run("a secret reference is only for a credential", func(t *testing.T) {
		overrides := EnvOverrides{"CLAUDE_CONFIG_DIR": {SecretRef: "claude.dir"}}
		requireFieldViolation(t, overrides.Validate(), "CLAUDE_CONFIG_DIR.secretRef")
	})
	t.Run("an invalid variable name is refused", func(t *testing.T) {
		for _, name := range []string{"1TOKEN", "WITH SPACE", "WITH-DASH", ""} {
			overrides := EnvOverrides{name: {}}
			requireFieldViolation(t, overrides.Validate(), name)
		}
	})
	t.Run("a multi line value is refused", func(t *testing.T) {
		overrides := EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: "line one\nline two"}}
		requireFieldViolation(t, overrides.Validate(), "CLAUDE_CONFIG_DIR.value")
	})
	t.Run("an oversized value is refused", func(t *testing.T) {
		value := strings.Repeat("a", MaxEnvValueBytes+1)
		overrides := EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: value}}
		requireFieldViolation(t, overrides.Validate(), "CLAUDE_CONFIG_DIR.value")
	})
}

func TestEnvOverridesRedactedAndLiteral(t *testing.T) {
	overrides := EnvOverrides{
		"LANG":              {Value: "en_US.UTF-8"},
		"CLAUDE_CONFIG_DIR": {Value: "/data/claude"},
		"GITHUB_TOKEN":      {SecretRef: "github.pat"},
	}

	t.Run("read model masks L2 and L3 values", func(t *testing.T) {
		redacted := overrides.Redacted()
		if redacted["LANG"].Value != "en_US.UTF-8" {
			t.Fatalf("a public value should stay readable, got %q", redacted["LANG"].Value)
		}
		if redacted["CLAUDE_CONFIG_DIR"].Value != MaskedEnvValue {
			t.Fatalf("a sensitive value should be masked, got %q", redacted["CLAUDE_CONFIG_DIR"].Value)
		}
		if redacted["GITHUB_TOKEN"].Value != "" {
			t.Fatalf("a credential value should stay empty, got %q", redacted["GITHUB_TOKEN"].Value)
		}
		if redacted["GITHUB_TOKEN"].SecretRef != "github.pat" {
			t.Fatalf("the secret reference should stay readable")
		}
		if overrides["CLAUDE_CONFIG_DIR"].Value != "/data/claude" {
			t.Fatalf("Redacted mutated the receiver")
		}
	})

	t.Run("process environment leaves credentials out", func(t *testing.T) {
		literal := overrides.Literal()
		if literal["LANG"] != "en_US.UTF-8" || literal["CLAUDE_CONFIG_DIR"] != "/data/claude" {
			t.Fatalf("unexpected literal environment %+v", literal)
		}
		if _, present := literal["GITHUB_TOKEN"]; present {
			t.Fatalf("a credential variable must never be resolved literally")
		}
	})

	t.Run("clone is independent", func(t *testing.T) {
		clone := overrides.Clone()
		clone["LANG"] = EnvOverride{Value: "de_DE.UTF-8"}
		if overrides["LANG"].Value != "en_US.UTF-8" {
			t.Fatalf("Clone shares the map")
		}
	})

	t.Run("json round trip keeps the declaration", func(t *testing.T) {
		out := assertJSONRoundTrip(t, overrides)
		if out["GITHUB_TOKEN"].SecretRef != "github.pat" {
			t.Fatalf("round trip lost the secret reference: %+v", out)
		}
	})
}

func TestDataSensitivityEnums(t *testing.T) {
	assertEnumAccessors(t, dataSensitivities, DataSensitivityValues, DataSensitivity.IsValid, DataSensitivity.Validate)
}

func TestEnvOverridesErrorSortingIsStable(t *testing.T) {
	overrides := EnvOverrides{
		"ZED_TOKEN":   {Value: "z"},
		"ALPHA_TOKEN": {Value: "a"},
	}
	ve := requireFieldViolation(t, overrides.Validate(), "ALPHA_TOKEN.value")
	if len(ve.Fields) < 2 {
		t.Fatalf("expected both violations, got %+v", ve.Fields)
	}
	if ve.Fields[0].Field != "ALPHA_TOKEN.value" {
		t.Fatalf("violations should be sorted by key, got %q first", ve.Fields[0].Field)
	}
}
