package capimport

import (
	"net/url"
	"regexp"
	"sort"
	"strconv"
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
	// secretValuePattern matches the literal shapes of common access tokens: an
	// sk- style API key, a GitHub token, a fine-grained GitHub personal access
	// token, a Google API key, a Slack token, a JSON Web Token and an AWS access
	// key id.
	secretValuePattern = regexp.MustCompile(`(sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{12,}|github_pat_[A-Za-z0-9_]{20,}|AIza[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{12,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|(?:AKIA|ASIA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA)[0-9A-Z]{16})`)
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

// sensitiveArgFlags name the command line flags whose value is a credential. A
// flag that carries the credential in the same argument (--token=abc) is caught
// by the key rule of maskArg; this list covers the two argument form.
var sensitiveArgFlags = map[string]bool{
	"api-key":       true,
	"api_key":       true,
	"apikey":        true,
	"api-token":     true,
	"token":         true,
	"auth-token":    true,
	"access-token":  true,
	"bearer-token":  true,
	"auth":          true,
	"secret":        true,
	"client-secret": true,
	"password":      true,
	"pass":          true,
	"passwd":        true,
	"authorization": true,
	"bearer":        true,
	"private-key":   true,
}

// MaskedArgs is the result of masking one argument list.
type MaskedArgs struct {
	// Preview holds every argument: a credential value is replaced by
	// MaskedValue and every other argument is passed through unchanged.
	Preview []string
	// Secrets holds the raw argument of every masked position, keyed by the
	// decimal index of that position.
	Secrets map[string]string
	// SecretIndexes names the masked positions in ascending order.
	SecretIndexes []int
}

// MaskArgs masks the credential values of an MCP server argument list. A
// command line is as public as an env map: an argument that has the shape of a
// token, a KEY=VALUE argument whose key names a credential slot and the value
// of a credential flag are all replaced, and the raw argument is kept in
// Secrets so an apply can store it.
func MaskArgs(args []string) MaskedArgs {
	if len(args) == 0 {
		return MaskedArgs{}
	}
	out := MaskedArgs{Preview: make([]string, len(args))}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if masked, ok := maskArg(arg); ok {
			out.Preview[i] = masked
			out.record(i, arg)
			continue
		}
		// A credential flag carries its value in the next argument.
		if i+1 < len(args) && isCredentialFlag(arg) && !isFlagLike(args[i+1]) {
			out.Preview[i] = arg
			out.Preview[i+1] = MaskedValue
			out.record(i+1, args[i+1])
			i++
			continue
		}
		out.Preview[i] = arg
	}
	return out
}

// record keeps the raw value of one masked position.
func (m *MaskedArgs) record(index int, value string) {
	if m.Secrets == nil {
		m.Secrets = make(map[string]string)
	}
	m.Secrets[strconv.Itoa(index)] = value
	m.SecretIndexes = append(m.SecretIndexes, index)
}

// maskArg masks one argument and reports whether it carried a credential. An
// argument is a credential when it has the shape of a token, or when it is a
// KEY=VALUE pair whose key names a credential slot.
func maskArg(arg string) (string, bool) {
	if strings.TrimSpace(arg) == "" {
		return arg, false
	}
	if IsSecretValue(arg) {
		return MaskedValue, true
	}
	key, value, found := strings.Cut(arg, "=")
	if !found || strings.TrimSpace(value) == "" {
		return arg, false
	}
	if IsSecretKey(key) || IsSecretValue(value) {
		return key + "=" + MaskedValue, true
	}
	return arg, false
}

// isCredentialFlag reports whether an argument is a flag that names a
// credential slot, such as --api-key.
func isCredentialFlag(arg string) bool {
	if !isFlagLike(arg) {
		return false
	}
	name := strings.ToLower(strings.TrimLeft(strings.TrimSpace(arg), "-"))
	name = strings.ReplaceAll(name, "_", "-")
	return sensitiveArgFlags[name]
}

// isFlagLike reports whether an argument looks like a command line flag rather
// than a value.
func isFlagLike(arg string) bool {
	trimmed := strings.TrimSpace(arg)
	return len(trimmed) > 1 && strings.HasPrefix(trimmed, "-")
}

// MaskedURL is the result of masking one endpoint URL.
type MaskedURL struct {
	// Preview is the URL a person may see: the userinfo password and the value
	// of every credential query parameter are replaced by MaskedValue.
	Preview string
	// Secret is the raw URL when anything in it was masked, and empty when the
	// URL carries no credential.
	Secret string
	// Masked reports whether a credential was found.
	Masked bool
}

// MaskURL masks the parts of an endpoint URL that carry a credential: the
// password of the userinfo and the value of every query parameter whose name
// names a credential slot or whose value has the shape of a token. Scheme, host
// and path stay visible so a preview still says which endpoint a server talks
// to.
func MaskURL(raw string) MaskedURL {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return MaskedURL{}
	}
	if IsSecretValue(trimmed) {
		return MaskedURL{Preview: MaskedValue, Secret: trimmed, Masked: true}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return MaskedURL{Preview: trimmed}
	}
	masked := false
	if parsed.User != nil {
		if _, hasPassword := parsed.User.Password(); hasPassword {
			parsed.User = url.UserPassword(parsed.User.Username(), MaskedValue)
			masked = true
		}
	}
	if parsed.RawQuery != "" {
		query := parsed.Query()
		for key, values := range query {
			sensitive := IsSecretKey(key)
			changed := false
			for i, value := range values {
				if strings.TrimSpace(value) == "" {
					continue
				}
				if sensitive || IsSecretValue(value) {
					values[i] = MaskedValue
					changed = true
				}
			}
			if !changed {
				continue
			}
			query[key] = values
			masked = true
		}
		parsed.RawQuery = query.Encode()
	}
	if parsed.Fragment != "" {
		if fragment, fragmentMasked := maskFragment(parsed.Fragment); fragmentMasked {
			parsed.Fragment = fragment
			parsed.RawFragment = ""
			masked = true
		}
	}
	if !masked {
		return MaskedURL{Preview: trimmed}
	}
	return MaskedURL{Preview: parsed.String(), Secret: trimmed, Masked: true}
}

// maskFragment masks the credential a URL fragment carries and reports whether
// anything was masked. An OAuth implicit grant returns its token in the
// fragment, so a fragment that is itself a token is replaced whole and a
// fragment that is a key=value list, such as access_token=...&state=1, is
// masked with the same rules as a query string.
func maskFragment(fragment string) (string, bool) {
	trimmed := strings.TrimSpace(fragment)
	if trimmed == "" {
		return fragment, false
	}
	if IsSecretValue(trimmed) {
		return MaskedValue, true
	}
	values, err := url.ParseQuery(trimmed)
	if err != nil || len(values) == 0 {
		return fragment, false
	}
	changed := false
	for key, items := range values {
		sensitive := IsSecretKey(key)
		hit := false
		for i, value := range items {
			if strings.TrimSpace(value) == "" {
				continue
			}
			if sensitive || IsSecretValue(value) {
				items[i] = MaskedValue
				hit = true
			}
		}
		if !hit {
			continue
		}
		values[key] = items
		changed = true
	}
	if !changed {
		return fragment, false
	}
	return values.Encode(), true
}
