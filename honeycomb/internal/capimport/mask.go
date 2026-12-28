package capimport

import (
	"regexp"
	"sort"
	"strings"
)

// MaskedValue replaces every credential value in a preview.
const MaskedValue = "***"

// The masking rules mirror the ones Orca applies before an imported MCP server
// is shown to a user: a value is treated as a credential when its key names a
// credential slot, or when the value itself has the shape of a known access
// token.
var (
	// secretKeyPattern matches env or header names that carry a credential.
	secretKeyPattern = regexp.MustCompile(`(?i)(api[_-]?key|auth|bearer|cookie|credential|password|private[_-]?key|secret|session|token)`)
	// secretValuePattern matches the literal shapes of common access tokens.
	secretValuePattern = regexp.MustCompile(`(sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{12,}|xox[baprs]-[A-Za-z0-9-]{12,})`)
)

// MaskedMap is the result of masking one env or header map.
type MaskedMap struct {
	// Preview holds every key of the input: credential values are replaced by
	// MaskedValue, every other value is passed through unchanged.
	Preview map[string]string
	// Secrets holds the raw value of every masked key. Apply time code writes
	// these into the secret store instead of a capabilities file.
	Secrets map[string]string
	// SecretKeys names the masked keys in sorted order.
	SecretKeys []string
}

// MaskEnv masks the values of an MCP server env map.
func MaskEnv(env map[string]string) MaskedMap { return maskMap(env) }

// MaskHeaders masks the values of an MCP server header map.
func MaskHeaders(headers map[string]string) MaskedMap { return maskMap(headers) }

// IsSecretKey reports whether key names a credential slot.
func IsSecretKey(key string) bool {
	return secretKeyPattern.MatchString(key)
}

// IsSecretValue reports whether value has the shape of a known access token.
func IsSecretValue(value string) bool {
	return secretValuePattern.MatchString(value)
}

// maskMap splits a key/value map into a preview safe to display and the raw
// values that belong in the secret store. A key is masked when its name matches
// the credential key pattern or when its value matches the token pattern. A
// key whose value is empty carries no secret, so it stays visible as an empty
// string and is not reported as a secret key.
func maskMap(in map[string]string) MaskedMap {
	if len(in) == 0 {
		return MaskedMap{}
	}
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := MaskedMap{
		Preview: make(map[string]string, len(in)),
	}
	for _, key := range keys {
		value := in[key]
		if strings.TrimSpace(value) == "" || (!IsSecretKey(key) && !IsSecretValue(value)) {
			out.Preview[key] = value
			continue
		}
		out.Preview[key] = MaskedValue
		if out.Secrets == nil {
			out.Secrets = make(map[string]string)
		}
		out.Secrets[key] = value
		out.SecretKeys = append(out.SecretKeys, key)
	}
	return out
}
