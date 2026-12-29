package protocol

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// refTime is the fixed timestamp shared by test fixtures.
func refTime() time.Time {
	return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
}

// refTimePtr returns a pointer to the shared reference timestamp.
func refTimePtr() *time.Time {
	ts := refTime()
	return &ts
}

// assertJSONRoundTrip marshals in, unmarshals it back, and requires the
// re-encoded bytes to match, so a contract change cannot silently lose data.
func assertJSONRoundTrip[T any](t *testing.T, in T) T {
	t.Helper()
	first, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out T
	if err := json.Unmarshal(first, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", first, err)
	}
	second, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("json round trip is not stable:\n first: %s\nsecond: %s", first, second)
	}
	return out
}

// requireValid fails the test when err is not nil.
func requireValid(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("expected a valid value, got: %v", err)
	}
}

// requireFieldViolation fails the test unless err is a *ValidationError that
// reports a violation for field.
func requireFieldViolation(t *testing.T, err error, field string) *ValidationError {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected a *ValidationError for %q, got: %v", field, err)
	}
	if !ve.Has(field) {
		t.Fatalf("expected a violation for %q, got: %v", field, ve.Fields)
	}
	return ve
}

// assertEnumAccessors verifies that the exported helpers of an enum type agree
// with its enum set for every declared value and for an undefined value.
func assertEnumAccessors[T ~string](
	t *testing.T,
	set enumSet[T],
	values func() []T,
	isValid func(T) bool,
	validate func(T) error,
) {
	t.Helper()
	declared := set.Values()
	got := values()
	if len(got) != len(declared) {
		t.Fatalf("declared %d values, got %d", len(declared), len(got))
	}
	for i, value := range declared {
		if got[i] != value {
			t.Fatalf("values[%d] = %q, want %q", i, got[i], value)
		}
		if !isValid(value) {
			t.Fatalf("%q should be valid", value)
		}
		requireValid(t, validate(value))
	}
	undefined := T("__undefined__")
	if isValid(undefined) {
		t.Fatalf("%q should not be valid", undefined)
	}
	if validate(undefined) == nil {
		t.Fatalf("expected a validation error for %q", undefined)
	}
}

func TestVersion(t *testing.T) {
	t.Run("frozen at 0.1.0", func(t *testing.T) {
		if Version != "0.1.0" {
			t.Fatalf("Version = %q, want %q", Version, "0.1.0")
		}
	})
}

func TestProtocolEnums(t *testing.T) {
	t.Run("AgentTier", func(t *testing.T) {
		assertEnumAccessors(t, agentTiers, AgentTierValues, AgentTier.IsValid, AgentTier.Validate)
	})
	t.Run("SubagentRole", func(t *testing.T) {
		assertEnumAccessors(t, subagentRoles, SubagentRoleValues, SubagentRole.IsValid, SubagentRole.Validate)
	})
	t.Run("Priority", func(t *testing.T) {
		assertEnumAccessors(t, priorities, PriorityValues, Priority.IsValid, Priority.Validate)
	})
}

func TestProtocolEnumValidationErrors(t *testing.T) {
	cases := []struct {
		name  string
		value string
		field string
	}{
		{name: "empty agent tier", value: "", field: "agentTier"},
		{name: "unknown agent tier", value: "orchestrator", field: "agentTier"},
		{name: "wrong case agent tier", value: "BOT", field: "agentTier"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := AgentTier(tc.value).Validate()
			ve := requireFieldViolation(t, err, tc.field)
			message := err.Error()
			if !strings.Contains(message, "must be one of") {
				t.Fatalf("error should list allowed values, got: %s", message)
			}
			if !strings.Contains(message, "bot") || !strings.Contains(message, "subagent") {
				t.Fatalf("error should name allowed values, got: %s", message)
			}
			if !ve.Has(tc.field) {
				t.Fatalf("Has(%q) = false", tc.field)
			}
			if ve.Has("unrelated") {
				t.Fatalf("Has(unrelated) = true")
			}
		})
	}

	t.Run("subagent role rejects lead", func(t *testing.T) {
		requireFieldViolation(t, SubagentRole("lead").Validate(), "role")
	})

	t.Run("priority accepts every declared value", func(t *testing.T) {
		for _, priority := range PriorityValues() {
			requireValid(t, priority.Validate())
		}
	})

	t.Run("enum json round trip", func(t *testing.T) {
		payload := struct {
			Tier     AgentTier    `json:"tier"`
			Role     SubagentRole `json:"role"`
			Priority Priority     `json:"priority"`
		}{Tier: TierLead, Role: RoleReviewer, Priority: PriorityUrgent}
		out := assertJSONRoundTrip(t, payload)
		if out != payload {
			t.Fatalf("round trip = %+v, want %+v", out, payload)
		}
	})
}

func TestValidationErrorBehaviour(t *testing.T) {
	t.Run("empty accumulator returns nil", func(t *testing.T) {
		var v ValidationError
		if err := v.err(); err != nil {
			t.Fatalf("err() = %v, want nil", err)
		}
		if got := v.Error(); got != "protocol: invalid value" {
			t.Fatalf("Error() = %q", got)
		}
	})

	t.Run("joins field errors", func(t *testing.T) {
		var v ValidationError
		requireField(&v, "id", " ")
		requireField(&v, "name", "bee")
		err := v.err()
		if err == nil {
			t.Fatal("expected an error")
		}
		message := err.Error()
		if !strings.Contains(message, "protocol: id: is required") {
			t.Fatalf("unexpected message: %s", message)
		}
		if strings.Contains(message, "name") {
			t.Fatalf("message should not report a valid field: %s", message)
		}
	})

	t.Run("absorb prefixes nested fields", func(t *testing.T) {
		var v ValidationError
		nested := &ValidationError{}
		nested.add("verdict", "must be one of [approve]")
		v.absorb("review", nested)
		requireFieldViolation(t, v.err(), "review.verdict")
		if !v.Has("review") {
			t.Fatal("Has(review) should match nested fields")
		}
	})

	t.Run("absorb keeps plain errors", func(t *testing.T) {
		var v ValidationError
		v.absorb("review", errors.New("boom"))
		if len(v.Fields) != 1 || v.Fields[0].Field != "review" {
			t.Fatalf("unexpected fields: %v", v.Fields)
		}
	})

	t.Run("absorb ignores nil", func(t *testing.T) {
		var v ValidationError
		v.absorb("review", nil)
		if err := v.err(); err != nil {
			t.Fatalf("err() = %v, want nil", err)
		}
	})

	t.Run("json shape", func(t *testing.T) {
		var v ValidationError
		requireField(&v, "id", "")
		out := assertJSONRoundTrip(t, *v.err().(*ValidationError))
		if len(out.Fields) != 1 || out.Fields[0].Field != "id" {
			t.Fatalf("unexpected round trip: %+v", out)
		}
	})
}

func TestValidationHelpers(t *testing.T) {
	t.Run("requireNonNegative", func(t *testing.T) {
		cases := []struct {
			name string
			in   float64
			bad  bool
		}{
			{name: "zero", in: 0, bad: false},
			{name: "positive", in: 1.5, bad: false},
			{name: "negative", in: -0.1, bad: true},
			{name: "nan", in: math.NaN(), bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requireNonNegative(&v, "value", tc.in)
				if tc.bad {
					requireFieldViolation(t, v.err(), "value")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requirePositive", func(t *testing.T) {
		cases := []struct {
			name string
			in   int64
			bad  bool
		}{
			{name: "one", in: 1, bad: false},
			{name: "zero", in: 0, bad: true},
			{name: "negative", in: -3, bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requirePositive(&v, "value", tc.in)
				if tc.bad {
					requireFieldViolation(t, v.err(), "value")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requireRange", func(t *testing.T) {
		cases := []struct {
			name string
			in   float64
			bad  bool
		}{
			{name: "lower bound", in: 0, bad: false},
			{name: "upper bound", in: 100, bad: false},
			{name: "inside", in: 50, bad: false},
			{name: "below", in: -1, bad: true},
			{name: "above", in: 100.5, bad: true},
			{name: "nan", in: math.NaN(), bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requireRange(&v, "value", tc.in, 0, 100)
				if tc.bad {
					requireFieldViolation(t, v.err(), "value")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requireFinite", func(t *testing.T) {
		cases := []struct {
			name string
			in   float64
			bad  bool
		}{
			{name: "finite", in: 1.25, bad: false},
			{name: "nan", in: math.NaN(), bad: true},
			{name: "positive infinity", in: math.Inf(1), bad: true},
			{name: "negative infinity", in: math.Inf(-1), bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requireFinite(&v, "value", tc.in)
				if tc.bad {
					requireFieldViolation(t, v.err(), "value")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requireEntries", func(t *testing.T) {
		cases := []struct {
			name     string
			values   []string
			required bool
			bad      bool
		}{
			{name: "nil optional", values: nil, required: false, bad: false},
			{name: "nil required", values: nil, required: true, bad: true},
			{name: "empty entry", values: []string{"ok", "   "}, required: false, bad: true},
			{name: "clean entries", values: []string{"ok"}, required: true, bad: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requireEntries(&v, "items", tc.values, tc.required)
				if tc.bad {
					requireFieldViolation(t, v.err(), "items")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requireNotBefore", func(t *testing.T) {
		start := refTime()
		later := start.Add(time.Minute)
		earlier := start.Add(-time.Minute)

		var ok ValidationError
		requireNotBefore(&ok, "endedAt", start, later)
		requireValid(t, ok.err())

		var bad ValidationError
		requireNotBefore(&bad, "endedAt", start, earlier)
		requireFieldViolation(t, bad.err(), "endedAt")
	})

	t.Run("requireJSON", func(t *testing.T) {
		cases := []struct {
			name string
			raw  json.RawMessage
			bad  bool
		}{
			{name: "nil", raw: nil, bad: false},
			{name: "object", raw: json.RawMessage(`{"a":1}`), bad: false},
			{name: "broken", raw: json.RawMessage(`{"a":`), bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var v ValidationError
				requireJSON(&v, "details", tc.raw)
				if tc.bad {
					requireFieldViolation(t, v.err(), "details")
					return
				}
				requireValid(t, v.err())
			})
		}
	})

	t.Run("requireTime", func(t *testing.T) {
		var ok ValidationError
		requireTime(&ok, "createdAt", refTime())
		requireValid(t, ok.err())

		var bad ValidationError
		requireTime(&bad, "createdAt", time.Time{})
		requireFieldViolation(t, bad.err(), "createdAt")
	})
}

func TestParseSemanticVersion(t *testing.T) {
	t.Run("accepts major.minor.patch", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want SemanticVersion
		}{
			{name: "plain", in: "0.1.0", want: SemanticVersion{Major: 0, Minor: 1, Patch: 0}},
			{name: "multi digit", in: "12.345.6789", want: SemanticVersion{Major: 12, Minor: 345, Patch: 6789}},
			{name: "v prefix", in: "v1.2.3", want: SemanticVersion{Major: 1, Minor: 2, Patch: 3}},
			{name: "upper V prefix", in: "V1.2.3", want: SemanticVersion{Major: 1, Minor: 2, Patch: 3}},
			{name: "surrounding space", in: "  0.1.0	", want: SemanticVersion{Major: 0, Minor: 1, Patch: 0}},
			{name: "prerelease suffix", in: "1.4.0-rc.1", want: SemanticVersion{Major: 1, Minor: 4, Patch: 0}},
			{name: "build suffix", in: "1.4.9+build.5", want: SemanticVersion{Major: 1, Minor: 4, Patch: 9}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ParseSemanticVersion(tc.in)
				requireValid(t, err)
				if got != tc.want {
					t.Fatalf("ParseSemanticVersion(%q) = %+v, want %+v", tc.in, got, tc.want)
				}
				if got.String() != tc.want.String() {
					t.Fatalf("String() = %q, want %q", got.String(), tc.want.String())
				}
			})
		}
	})

	t.Run("rejects malformed versions", func(t *testing.T) {
		for _, in := range []string{
			"",
			"   ",
			"v",
			"1",
			"1.2",
			"1.2.3.4",
			"1.2.x",
			"a.b.c",
			"1.-2.3",
			"1.+2.3",
			"-1.2.3",
			"+1.2.3",
			"01.2.3",
			"1.02.3",
			"1.2.03",
			"1..3",
			"1.2.",
			"1 .2.3",
			"1.2.3 rc1",
		} {
			t.Run(in, func(t *testing.T) {
				got, err := ParseSemanticVersion(in)
				if err == nil {
					t.Fatalf("ParseSemanticVersion(%q) = %+v, want an error", in, got)
				}
				if got != (SemanticVersion{}) {
					t.Fatalf("ParseSemanticVersion(%q) = %+v on error, want the zero version", in, got)
				}
				if !strings.Contains(err.Error(), "protocol:") {
					t.Fatalf("error %q should be a protocol error", err)
				}
			})
		}
	})
}

func TestSemanticVersionCompare(t *testing.T) {
	cases := []struct {
		name  string
		left  SemanticVersion
		right SemanticVersion
		want  int
	}{
		{name: "equal", left: SemanticVersion{0, 1, 0}, right: SemanticVersion{0, 1, 0}, want: 0},
		{name: "major wins", left: SemanticVersion{1, 0, 0}, right: SemanticVersion{0, 9, 9}, want: 1},
		{name: "minor wins", left: SemanticVersion{0, 2, 0}, right: SemanticVersion{0, 1, 9}, want: 1},
		{name: "patch wins", left: SemanticVersion{0, 1, 1}, right: SemanticVersion{0, 1, 0}, want: 1},
		{name: "lesser major", left: SemanticVersion{0, 9, 9}, right: SemanticVersion{1, 0, 0}, want: -1},
		{name: "lesser minor", left: SemanticVersion{0, 1, 9}, right: SemanticVersion{0, 2, 0}, want: -1},
		{name: "lesser patch", left: SemanticVersion{0, 1, 0}, right: SemanticVersion{0, 1, 1}, want: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.left.Compare(tc.right); got != tc.want {
				t.Fatalf("%s.Compare(%s) = %d, want %d", tc.left, tc.right, got, tc.want)
			}
			if got := tc.right.Compare(tc.left); got != -tc.want {
				t.Fatalf("%s.Compare(%s) = %d, want %d", tc.right, tc.left, got, -tc.want)
			}
		})
	}
}

func TestCompatibleProtocolVersion(t *testing.T) {
	cases := []struct {
		name   string
		client string
		server string
		want   bool
	}{
		{name: "identical", client: "0.1.0", server: "0.1.0", want: true},
		{name: "old client on new server", client: "0.1.0", server: "0.4.0", want: true},
		{name: "new client on old server", client: "0.4.0", server: "0.1.0", want: false},
		{name: "patch differs", client: "1.2.0", server: "1.2.7", want: true},
		{name: "downgraded patch", client: "1.2.9", server: "1.2.0", want: true},
		{name: "newer major server", client: "0.9.0", server: "1.0.0", want: false},
		{name: "newer major client", client: "1.0.0", server: "0.9.0", want: false},
		{name: "same major same minor suffix", client: "v0.1.0-rc.1", server: "0.1.0+build.7", want: true},
		{name: "invalid client", client: "next", server: "0.1.0", want: false},
		{name: "invalid server", client: "0.1.0", server: "", want: false},
		{name: "both invalid", client: "x", server: "y", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompatibleProtocolVersion(tc.client, tc.server); got != tc.want {
				t.Fatalf("CompatibleProtocolVersion(%q, %q) = %v, want %v", tc.client, tc.server, got, tc.want)
			}
			err := CheckProtocolCompatibility(tc.client, tc.server)
			if tc.want && err != nil {
				t.Fatalf("CheckProtocolCompatibility(%q, %q) = %v, want nil", tc.client, tc.server, err)
			}
			if !tc.want && err == nil {
				t.Fatalf("CheckProtocolCompatibility(%q, %q) = nil, want an error", tc.client, tc.server)
			}
		})
	}
}

func TestCheckProtocolCompatibilityMessages(t *testing.T) {
	t.Run("major mismatch", func(t *testing.T) {
		err := CheckProtocolCompatibility("1.2.0", "0.2.0")
		if err == nil || !strings.Contains(err.Error(), "major") {
			t.Fatalf("error = %v, want a major version mismatch", err)
		}
	})

	t.Run("client newer minor", func(t *testing.T) {
		err := CheckProtocolCompatibility("0.3.0", "0.2.0")
		if err == nil || !strings.Contains(err.Error(), "newer") {
			t.Fatalf("error = %v, want a newer client mismatch", err)
		}
	})

	t.Run("invalid client version", func(t *testing.T) {
		err := CheckProtocolCompatibility("not-a-version", "0.1.0")
		if err == nil || !strings.Contains(err.Error(), "client version") {
			t.Fatalf("error = %v, want an invalid client version", err)
		}
	})

	t.Run("invalid server version", func(t *testing.T) {
		err := CheckProtocolCompatibility("0.1.0", "not-a-version")
		if err == nil || !strings.Contains(err.Error(), "server version") {
			t.Fatalf("error = %v, want an invalid server version", err)
		}
	})
}

func TestCurrentProtocolVersionIsCompatibleWithItself(t *testing.T) {
	parsed, err := ParseSemanticVersion(Version)
	requireValid(t, err)
	if parsed.String() != Version {
		t.Fatalf("ParseSemanticVersion(Version).String() = %q, want %q", parsed.String(), Version)
	}
	if !CompatibleProtocolVersion(Version, Version) {
		t.Fatalf("CompatibleProtocolVersion(%q, %q) = false, want true", Version, Version)
	}
	if err := CheckProtocolCompatibility(Version, Version); err != nil {
		t.Fatalf("CheckProtocolCompatibility(%q, %q) = %v, want nil", Version, Version, err)
	}
}
