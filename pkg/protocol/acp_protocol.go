package protocol

import (
	"fmt"
	"sort"
	"strings"
)

// DefaultACPProtocolVersion is the ACP protocol version this build speaks. A
// provider that declares no range is assumed to speak it, which keeps every
// catalog entry written before the range existed usable.
const DefaultACPProtocolVersion = 1

// MaxACPProtocolVersion bounds the versions a declaration may name, so a
// malformed registry entry cannot claim a version no host will ever speak.
const MaxACPProtocolVersion = 64

// ACPProtocolSpec is the ACP protocol version range one provider speaks. A
// provider states the oldest and newest version it accepts and the version it
// would prefer; the host negotiates against that instead of assuming every
// agent speaks the version it ships with. The zero value means "no declaration"
// and negotiates the host default.
type ACPProtocolSpec struct {
	// Min is the oldest ACP protocol version the provider accepts. Zero means
	// the default version.
	Min int `json:"min,omitempty"`
	// Max is the newest ACP protocol version the provider accepts. Zero means
	// Min, or the default version when Min is zero too.
	Max int `json:"max,omitempty"`
	// Preferred is the version the provider would rather speak. Zero means Max.
	Preferred int `json:"preferred,omitempty"`
}

// IsZero reports whether the spec declares nothing at all.
func (s ACPProtocolSpec) IsZero() bool {
	return s.Min == 0 && s.Max == 0 && s.Preferred == 0
}

// Normalize returns a copy with every hole filled: Min falls back to the
// default version, Max to Min and Preferred to Max. A normalized spec always
// names the three numbers, so a reader never has to know the defaults.
func (s ACPProtocolSpec) Normalize() ACPProtocolSpec {
	out := s
	if out.Min == 0 {
		out.Min = DefaultACPProtocolVersion
	}
	if out.Max == 0 {
		out.Max = out.Min
	}
	if out.Preferred == 0 {
		out.Preferred = out.Max
	}
	return out
}

// Validate returns a *ValidationError when the declared range is impossible:
// a negative or absurdly high version, a Max below Min, or a Preferred outside
// the range. The raw values are checked, so a provider that declares only a
// Preferred still has to declare the range it belongs to.
func (s ACPProtocolSpec) Validate() error {
	var v ValidationError
	for field, value := range map[string]int{"min": s.Min, "max": s.Max, "preferred": s.Preferred} {
		switch {
		case value < 0:
			v.add(field, fmt.Sprintf("must not be negative (got %d)", value))
		case value > MaxACPProtocolVersion:
			v.add(field, fmt.Sprintf("must be at most %d (got %d)", MaxACPProtocolVersion, value))
		}
	}
	if s.Min > 0 && s.Max > 0 && s.Max < s.Min {
		v.add("max", fmt.Sprintf("must not be below min (%d < %d)", s.Max, s.Min))
	}
	if s.Preferred > 0 {
		min := s.Min
		if min == 0 {
			min = DefaultACPProtocolVersion
		}
		max := s.Max
		if max == 0 {
			max = min
		}
		if s.Preferred < min || s.Preferred > max {
			v.add("preferred", fmt.Sprintf("must be between min and max (%d..%d, got %d)", min, max, s.Preferred))
		}
	}
	return v.err()
}

// Supports reports whether the provider accepts the given protocol version.
func (s ACPProtocolSpec) Supports(version int) bool {
	if s.IsZero() {
		return version == DefaultACPProtocolVersion
	}
	n := s.Normalize()
	return version >= n.Min && version <= n.Max
}

// NegotiateACPProtocol selects the ACP protocol version to speak with a
// provider. host lists the versions this host speaks and spec is the provider
// declaration. The provider's preferred version wins when the host speaks it,
// otherwise the newest version both sides accept. ok is false when the ranges
// do not overlap: the caller must surface that instead of starting a session on
// a guessed version, because a wrong protocol version fails on the first
// session/new with an error nobody can act on.
func NegotiateACPProtocol(host []int, spec ACPProtocolSpec) (version int, ok bool) {
	if len(host) == 0 {
		return 0, false
	}
	n := spec.Normalize()
	speaks := func(v int) bool {
		for _, candidate := range host {
			if candidate == v {
				return true
			}
		}
		return false
	}
	if n.Preferred <= n.Max && n.Preferred >= n.Min && speaks(n.Preferred) {
		return n.Preferred, true
	}
	best := 0
	for _, candidate := range host {
		if candidate < n.Min || candidate > n.Max {
			continue
		}
		if candidate > best {
			best = candidate
		}
	}
	if best == 0 {
		return 0, false
	}
	return best, true
}

// DataSensitivity classifies how carefully a value must be handled. The levels
// are the ones the rest of HoneyComb uses: L1 may be shown as it is, L2 stays on
// this computer and is masked in every read model, and L3 is a credential that
// only the secret store may hold.
type DataSensitivity string

const (
	// DataSensitivityPublic is L1: a value that may be displayed and logged.
	DataSensitivityPublic DataSensitivity = "L1"
	// DataSensitivitySensitive is L2: a value that stays on this computer and is
	// masked in read models and events.
	DataSensitivitySensitive DataSensitivity = "L2"
	// DataSensitivitySecret is L3: a credential. It never travels in a
	// declaration, a read model or an event; the secret store holds it.
	DataSensitivitySecret DataSensitivity = "L3"
)

var dataSensitivities = newEnumSet("sensitivity",
	DataSensitivityPublic, DataSensitivitySensitive, DataSensitivitySecret)

// DataSensitivityValues returns every defined data sensitivity.
func DataSensitivityValues() []DataSensitivity { return dataSensitivities.Values() }

// IsValid reports whether l is a defined data sensitivity.
func (l DataSensitivity) IsValid() bool { return dataSensitivities.IsValid(l) }

// Validate returns a *ValidationError when l is not a defined sensitivity.
func (l DataSensitivity) Validate() error { return dataSensitivities.Validate(l) }

// rank orders the levels so a declaration can never claim a level weaker than
// the one a name implies. Unknown values rank lowest.
func (l DataSensitivity) rank() int {
	switch l {
	case DataSensitivityPublic:
		return 1
	case DataSensitivitySensitive:
		return 2
	case DataSensitivitySecret:
		return 3
	default:
		return 0
	}
}

// MaskedEnvValue replaces the value of an L2 or L3 environment variable in a
// read model, so a reader can tell a hidden value from an unset one.
const MaskedEnvValue = "***"

// MaxEnvValueBytes bounds one environment value, so a declaration cannot smuggle
// a payload into the environment of a provider process.
const MaxEnvValueBytes = 4096

// validEnvName reports whether name is a name an environment variable may
// carry in a provider declaration: an ASCII letter or underscore, then letters,
// digits and underscores.
func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// publicEnvNames are the names HoneyComb knows to be harmless, so a declaration
// may show and log them as they are. Every other name is treated as sensitive
// until a person says otherwise, because the cost of masking a harmless value
// is one hidden character while the cost of showing a credential is permanent.
var publicEnvNames = map[string]bool{
	"LANG":           true,
	"LC_ALL":         true,
	"LC_CTYPE":       true,
	"TZ":             true,
	"TERM":           true,
	"NO_COLOR":       true,
	"CI":             true,
	"HONEYCOMB_HOME": true,
}

// envCredentialMarkers are the name fragments that mark a credential. A name
// carrying one of them is L3 whatever its value looks like.
var envCredentialMarkers = []string{
	"TOKEN", "SECRET", "PASSWORD", "PASSWD", "PASSPHRASE", "APIKEY", "API_KEY",
	"KEY", "CREDENTIAL", "AUTH", "COOKIE", "SESSION", "PRIVATE", "SIGNATURE",
	"CERT", "BEARER", "WEBHOOK", "DSN", "CONNECTION",
}

// ClassifyEnvName derives the sensitivity of an environment variable from its
// name: a credential looking name is L3, a name HoneyComb knows to be harmless
// is L1, and everything else is L2 so it is masked by default.
func ClassifyEnvName(name string) DataSensitivity {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return DataSensitivitySecret
	}
	if publicEnvNames[upper] {
		return DataSensitivityPublic
	}
	for _, marker := range envCredentialMarkers {
		if strings.Contains(upper, marker) {
			return DataSensitivitySecret
		}
	}
	return DataSensitivitySensitive
}

// EnvOverride is one environment variable a connector or a provider declaration
// may set. An L3 variable never carries a value: the declaration names the
// variable and the secret store supplies the credential, so a declaration file,
// a read model and an event log never hold one.
type EnvOverride struct {
	// Value is the literal value of an L1 or L2 variable. It must be empty for
	// an L3 variable.
	Value string `json:"value,omitempty"`
	// Sensitivity classifies the variable. An empty value is derived from the
	// name by ClassifyEnvName, and a declared level may never be weaker than
	// the one the name implies.
	Sensitivity DataSensitivity `json:"sensitivity,omitempty"`
	// SecretRef names the secret the store holds for an L3 variable. It is
	// empty when no secret has been stored yet.
	SecretRef string `json:"secretRef,omitempty"`
}

// EnvOverrides is the environment a connector or a provider may set, keyed by
// variable name so a patch addresses one variable instead of an index.
type EnvOverrides map[string]EnvOverride

// EffectiveSensitivity returns the sensitivity the variable is handled with: its
// declared level, or the one its name implies when it declares none. A declared
// level weaker than the name implies is ignored in favour of the stronger one,
// so a bad declaration cannot downgrade a credential to a shown value.
func (o EnvOverrides) EffectiveSensitivity(name string) DataSensitivity {
	declared := o[name].Sensitivity
	derived := ClassifyEnvName(name)
	if declared.rank() > derived.rank() {
		return declared
	}
	return derived
}

// Validate returns a *ValidationError describing every invalid variable. The
// field of a violation is the variable name and its suffix, so a caller absorbs
// the result under the config path that holds the overrides. Keys are checked in
// sorted order so the first violation a caller sees is stable.
func (o EnvOverrides) Validate() error {
	if len(o) == 0 {
		return nil
	}
	var v ValidationError
	names := make([]string, 0, len(o))
	for name := range o {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		prefix := name
		if !validEnvName(name) {
			v.add(name, fmt.Sprintf("%q is not a valid environment variable name", name))
			continue
		}
		override := o[name]
		if override.Sensitivity != "" {
			v.absorb(prefix+".sensitivity", override.Sensitivity.Validate())
		}
		derived := ClassifyEnvName(name)
		effective := o.EffectiveSensitivity(name)
		if override.Sensitivity != "" && override.Sensitivity.rank() < derived.rank() {
			v.add(prefix+".sensitivity", fmt.Sprintf("must not be weaker than %s, which the name implies", derived))
		}
		if strings.ContainsAny(override.Value, "\x00\n\r") {
			v.add(prefix+".value", "must be a single line without control characters")
		}
		if len(override.Value) > MaxEnvValueBytes {
			v.add(prefix+".value", fmt.Sprintf("must be at most %d bytes", MaxEnvValueBytes))
		}
		if effective == DataSensitivitySecret {
			if override.Value != "" {
				v.add(prefix+".value", "a credential variable must not carry a value: store it in the secret store and name it with secretRef")
			}
			if override.SecretRef != "" && strings.ContainsAny(override.SecretRef, " \t\r\n") {
				v.add(prefix+".secretRef", "must not contain whitespace")
			}
		} else if override.SecretRef != "" {
			v.add(prefix+".secretRef", fmt.Sprintf("is only for an %s variable", DataSensitivitySecret))
		}
	}
	return v.err()
}

// Redacted returns a copy where every L2 and L3 value is replaced by
// MaskedEnvValue. The secret reference of an L3 variable is kept, because it
// names where the credential lives without revealing it.
func (o EnvOverrides) Redacted() EnvOverrides {
	if len(o) == 0 {
		return nil
	}
	out := make(EnvOverrides, len(o))
	for name, override := range o {
		effective := o.EffectiveSensitivity(name)
		override.Sensitivity = effective
		if effective != DataSensitivityPublic && override.Value != "" {
			override.Value = MaskedEnvValue
		}
		out[name] = override
	}
	return out
}

// Literal returns the environment a process may start with: every L1 and L2
// value that is set as a literal. An L3 variable is left out, because only the
// secret store may resolve it.
func (o EnvOverrides) Literal() map[string]string {
	if len(o) == 0 {
		return nil
	}
	out := make(map[string]string, len(o))
	for name, override := range o {
		if o.EffectiveSensitivity(name) == DataSensitivitySecret {
			continue
		}
		if override.Value == "" {
			continue
		}
		out[name] = override.Value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Clone returns a deep copy, so a caller can never mutate a shared declaration.
func (o EnvOverrides) Clone() EnvOverrides {
	if len(o) == 0 {
		return nil
	}
	out := make(EnvOverrides, len(o))
	for name, override := range o {
		out[name] = override
	}
	return out
}
