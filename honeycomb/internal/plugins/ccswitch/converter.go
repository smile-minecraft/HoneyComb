package ccswitch

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// CredentialKind names what kind of credential a CC Switch provider carries.
type CredentialKind string

// The credential kinds this package recognises.
const (
	// CredentialNone means no credential was found in the record.
	CredentialNone CredentialKind = "none"
	// CredentialAPIKey means an explicit, importable API key.
	CredentialAPIKey CredentialKind = "api_key"
	// CredentialOAuth means a consumer subscription login or OAuth token.
	CredentialOAuth CredentialKind = "oauth"
)

// AuthPolicy is HoneyComb's subscription policy for one provider.
type AuthPolicy string

// The three subscription policies a provider can fall under.
const (
	// AuthPolicyDirectKey providers carry an explicit API key and are importable
	// as a direct HoneyComb credential.
	AuthPolicyDirectKey AuthPolicy = "direct_key"
	// AuthPolicyOAuthDirectAndACP providers are subscription logins that may be
	// used directly and through ACP.
	AuthPolicyOAuthDirectAndACP AuthPolicy = "oauth_direct_and_acp"
	// AuthPolicyACPOnly providers may only be reached through ACP. Their login is
	// never converted into a third-party direct credential.
	AuthPolicyACPOnly AuthPolicy = "acp_only"
)

// IsValid reports whether p is one of the three defined policies.
func (p AuthPolicy) IsValid() bool {
	switch p {
	case AuthPolicyDirectKey, AuthPolicyOAuthDirectAndACP, AuthPolicyACPOnly:
		return true
	default:
		return false
	}
}

// AllowsDirectCredentials reports whether HoneyComb may import a credential for
// this policy. acp_only providers are never importable that way.
func (p AuthPolicy) AllowsDirectCredentials() bool {
	return p == AuthPolicyDirectKey || p == AuthPolicyOAuthDirectAndACP
}

// Subscription policies per tool. Claude consumer subscriptions stay behind ACP
// (claude-agent-acp); Codex subscriptions may also be used directly.
const (
	// acpRuntimeClaude is the ACP runtime Claude subscription logins are routed
	// to.
	acpRuntimeClaude = "claude-agent-acp"
	// maskMarker replaces the hidden part of a credential.
	maskMarker = "****"
)

// OAuth marker keys. A key with one of these names, whatever its value type,
// marks the provider as a subscription login.
var oauthMarkerKeys = map[string]struct{}{
	"oauth":               {},
	"oauthaccount":        {},
	"oauth_account":       {},
	"claudeaioauth":       {},
	"claude_ai_oauth":     {},
	"oauthtoken":          {},
	"oauth_token":         {},
	"oauth_credentials":   {},
	"oauthcredentials":    {},
	"chatgptauth":         {},
	"chatgpt_auth":        {},
	"chatgpt_auth_tokens": {},
}

// authModeKeys are the fields whose string value names the login mode.
var authModeKeys = map[string]struct{}{
	"auth_mode":    {},
	"authmode":     {},
	"login_method": {},
	"loginmethod":  {},
}

// oauthTokenPrefixes lists the vendor prefixes of OAuth access, refresh and
// session tokens. A value with one of these prefixes is never an API key.
var oauthTokenPrefixes = []string{"sk-ant-oat", "sk-ant-ort", "sk-ant-sid", "ya29."}

// subscriptionCategories lists the CC Switch categories that mean a consumer
// subscription login. The comparison is exact so gateway categories such as
// cn_official stay API key providers.
var subscriptionCategories = map[string]struct{}{
	"official":     {},
	"subscription": {},
	"consumer":     {},
}

// isBaseURLField reports whether a settings key names an endpoint URL. The
// comparison ignores case, dashes and underscores and accepts a vendor prefix,
// so base_url, ANTHROPIC_BASE_URL and customEndpoint all match.
func isBaseURLField(name string) bool {
	normalized := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(name)))
	switch normalized {
	case "baseurl", "apibase", "endpoint", "apiendpoint", "customendpoint":
		return true
	}
	return strings.HasSuffix(normalized, "baseurl")
}

// credentialScan is what the settings walk found.
type credentialScan struct {
	kind   CredentialKind
	source string
	value  string
	reason string
}

// Classification is the policy verdict for one provider. The credential value
// itself lives in an unexported field so that marshalling a classification can
// never leak it.
type Classification struct {
	// Policy is the subscription policy HoneyComb applies.
	Policy AuthPolicy `json:"policy"`
	// Credential is the credential kind that was detected.
	Credential CredentialKind `json:"credential"`
	// Importable reports whether a credential may be imported directly.
	Importable bool `json:"importable"`
	// KeySource is the dotted settings path the credential came from.
	KeySource string `json:"keySource,omitempty"`
	// BaseURL is the sanitised endpoint the provider points at.
	BaseURL string `json:"baseUrl,omitempty"`
	// Reason explains the verdict in one sentence.
	Reason string `json:"reason"`
	// Guidance is the operator-facing next step. It never contains a secret.
	Guidance string `json:"guidance"`

	secret string
}

// Secret returns the detected credential. Callers must never render it; the
// import bundle only copies it when the operator explicitly asked for secrets.
func (c Classification) Secret() string { return c.secret }

// Classify applies HoneyComb's subscription policy to one provider.
//
// The order of the checks is the policy: an OAuth or subscription login always
// wins over an API key, so an OAuth token can never be reclassified as a direct
// third-party credential. A provider with no credential at all is classified
// acp_only rather than assumed importable.
func Classify(p ProviderRecord) Classification {
	appType := NormalizeAppType(p.AppType)
	settings := p.SettingsConfig.Map()
	meta := p.MetaMap()

	scan := scanCredentials(settings, "")
	scanMeta := scanCredentials(meta, "meta")
	switch {
	case scan.kind == CredentialOAuth:
		// an OAuth marker in settings always wins
	case scanMeta.kind == CredentialOAuth:
		scan = scanMeta
	case scan.kind == CredentialNone && scanMeta.kind != CredentialNone:
		scan = scanMeta
	}

	baseURL := extractBaseURL(settings, meta)
	result := Classification{
		Credential: scan.kind,
		KeySource:  scan.source,
		BaseURL:    baseURL,
		secret:     scan.value,
	}
	if result.Credential == "" {
		result.Credential = CredentialNone
	}

	switch {
	case scan.kind == CredentialOAuth:
		result.Policy = subscriptionPolicy(appType)
		result.Reason = firstNonEmpty(scan.reason, "the provider carries an OAuth or subscription login")
	case scan.kind == CredentialAPIKey:
		result.Policy = AuthPolicyDirectKey
		result.Reason = "the provider carries an explicit API key at " + scan.source
	case declaresSubscription(p):
		result.Policy = subscriptionPolicy(appType)
		result.Reason = "CC Switch marks the provider as a consumer subscription"
	default:
		result.Policy = AuthPolicyACPOnly
		result.Reason = "no API key was found in the provider settings"
	}
	result.Importable = result.Policy.AllowsDirectCredentials()
	result.Guidance = guidanceFor(result.Policy, appType)
	return result
}

// subscriptionPolicy maps an app type to the policy a subscription login gets.
// Only Codex subscriptions may also be used directly; every other tool stays
// behind ACP.
func subscriptionPolicy(appType string) AuthPolicy {
	if appType == AppCodex {
		return AuthPolicyOAuthDirectAndACP
	}
	return AuthPolicyACPOnly
}

// declaresSubscription reports whether the record's category or meta marks it as
// a consumer subscription login.
func declaresSubscription(p ProviderRecord) bool {
	if _, ok := subscriptionCategories[strings.ToLower(strings.TrimSpace(p.Category))]; ok {
		return true
	}
	for key, value := range p.MetaMap() {
		lowered := strings.ToLower(strings.TrimSpace(key))
		if lowered == "subscription" || lowered == "consumer_subscription" {
			if flag, ok := value.(bool); ok && flag {
				return true
			}
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				return true
			}
		}
	}
	return false
}

// scanCredentials walks one settings object and returns the credential it
// found. Keys are visited in sorted order so the result is deterministic.
func scanCredentials(node map[string]any, prefix string) credentialScan {
	scan := credentialScan{kind: CredentialNone}
	if len(node) == 0 {
		return scan
	}
	walkCredentials(node, prefix, &scan)
	return scan
}

// walkCredentials descends into nested objects, recording OAuth markers and API
// key fields as it goes.
func walkCredentials(node map[string]any, prefix string, scan *credentialScan) {
	keys := make([]string, 0, len(node))
	for key := range node {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		path := joinPath(prefix, key)
		value := node[key]
		if _, isOAuthKey := oauthMarkerKeys[strings.ToLower(strings.TrimSpace(key))]; isOAuthKey {
			recordOAuth(scan, path, scalarString(value), "settings field "+path+" declares an OAuth or subscription login")
			continue
		}
		switch typed := value.(type) {
		case map[string]any:
			walkCredentials(typed, path, scan)
		case string:
			classifyCredentialField(path, key, strings.TrimSpace(typed), scan)
		}
	}
}

// classifyCredentialField classifies one string-valued settings field.
func classifyCredentialField(path, key, value string, scan *credentialScan) {
	if value == "" {
		return
	}
	name := strings.ToLower(strings.TrimSpace(key))
	if _, isMode := authModeKeys[name]; isMode {
		lowered := strings.ToLower(value)
		if strings.Contains(lowered, "oauth") || strings.Contains(lowered, "subscription") ||
			strings.Contains(lowered, "login") || strings.Contains(lowered, "account") {
			recordOAuth(scan, path, "", "settings field "+path+" declares an OAuth login mode")
		}
		return
	}
	if looksLikeOAuthToken(value) {
		recordOAuth(scan, path, value, "settings field "+path+" carries an OAuth token")
		return
	}
	if isAPIKeyFieldName(name) {
		recordAPIKey(scan, path, value)
	}
}

// recordOAuth records an OAuth marker. It always wins over an API key.
func recordOAuth(scan *credentialScan, path, value, reason string) {
	if scan.kind == CredentialOAuth {
		return
	}
	scan.kind = CredentialOAuth
	scan.source = path
	scan.value = value
	scan.reason = reason
}

// recordAPIKey records an API key, unless an OAuth marker was already found.
func recordAPIKey(scan *credentialScan, path, value string) {
	if scan.kind != CredentialNone {
		return
	}
	scan.kind = CredentialAPIKey
	scan.source = path
	scan.value = value
	scan.reason = "settings field " + path + " carries an API key"
}

// looksLikeOAuthToken reports whether value carries a vendor OAuth token prefix.
func looksLikeOAuthToken(value string) bool {
	lowered := strings.ToLower(strings.TrimSpace(value))
	for _, prefix := range oauthTokenPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// isAPIKeyFieldName reports whether a settings key names an API key. The
// comparison ignores case, dashes and underscores, so ANTHROPIC_API_KEY and
// apiKey both match.
func isAPIKeyFieldName(name string) bool {
	normalized := strings.NewReplacer("-", "", "_", "").Replace(name)
	switch normalized {
	case "apikey", "xapikey", "authtoken", "secretkey":
		return true
	}
	return strings.HasSuffix(normalized, "apikey") || strings.HasSuffix(normalized, "authtoken")
}

// scalarString renders a scalar settings value as a string; objects yield "".
func scalarString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return fmt.Sprintf("%v", typed)
	default:
		return ""
	}
}

// joinPath builds one dotted settings path.
func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// extractBaseURL finds the endpoint a provider points at, preferring the env
// block, and returns it sanitised: userinfo, query and fragment are dropped so
// a URL can never smuggle a credential into a snapshot.
func extractBaseURL(settings, meta map[string]any) string {
	for _, node := range []map[string]any{settings, meta} {
		if len(node) == 0 {
			continue
		}
		if found := findBaseURL(node, 0); found != "" {
			return found
		}
	}
	return ""
}

// findBaseURL searches one settings object breadth-first for an endpoint field.
func findBaseURL(node map[string]any, depth int) string {
	if depth > 2 || len(node) == 0 {
		return ""
	}
	keys := make([]string, 0, len(node))
	for key := range node {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if isBaseURLField(key) {
			if text, ok := node[key].(string); ok {
				if sanitised := sanitizeURL(text); sanitised != "" {
					return sanitised
				}
			}
		}
	}
	for _, key := range keys {
		if nested, ok := node[key].(map[string]any); ok {
			if found := findBaseURL(nested, depth+1); found != "" {
				return found
			}
		}
	}
	return ""
}

// sanitizeURL returns a bare http or https URL without userinfo, query or
// fragment. Anything else yields "".
func sanitizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if parsed.Host == "" {
		return ""
	}
	cleaned := url.URL{Scheme: scheme, Host: parsed.Host, Path: parsed.Path}
	return cleaned.String()
}

// guidanceFor returns the operator guidance for one policy. Every string is
// free of emoji and of credential material.
func guidanceFor(policy AuthPolicy, appType string) string {
	switch policy {
	case AuthPolicyDirectKey:
		return "API key provider: importable as a direct HoneyComb credential. Review the endpoint before enabling it."
	case AuthPolicyOAuthDirectAndACP:
		return "Codex subscription login: usable directly and through ACP. HoneyComb keeps the login on this machine and never copies the token into another provider."
	default:
		switch appType {
		case AppClaude:
			return "Claude subscription login: HoneyComb does not convert this login into a third-party direct credential. Route the provider through ACP (" + acpRuntimeClaude + ") instead."
		case AppGemini:
			return "Gemini consumer subscription: not importable as a direct credential. Route the provider through ACP instead."
		default:
			return "No importable API key was found. Route the provider through ACP or add an API key provider in CC Switch."
		}
	}
}

// ImportCandidate is the secret-free view of one provider HoneyComb may import.
// The plaintext credential, when there is one, stays in an unexported field so
// that marshalling a candidate or calling Summary can never leak it.
type ImportCandidate struct {
	// ID is the stable HoneyComb id derived from the app type and provider id.
	ID string `json:"id"`
	// ProviderID is the provider id inside CC Switch.
	ProviderID string `json:"providerId"`
	// AppType is the normalised tool the provider belongs to.
	AppType string `json:"appType"`
	// Name is the operator-visible provider name.
	Name string `json:"name"`
	// Policy is the subscription policy HoneyComb applies.
	Policy AuthPolicy `json:"policy"`
	// Credential is the credential kind that was detected.
	Credential CredentialKind `json:"credential"`
	// Importable reports whether the provider may become a direct credential.
	Importable bool `json:"importable"`
	// Category is the CC Switch category of the provider.
	Category string `json:"category,omitempty"`
	// BaseURL is the sanitised endpoint of the provider.
	BaseURL string `json:"baseUrl,omitempty"`
	// KeySource is the dotted settings path the credential came from.
	KeySource string `json:"keySource,omitempty"`
	// MaskedKey is the masked credential. It is only filled for API keys and
	// never contains the plaintext value.
	MaskedKey string `json:"maskedKey,omitempty"`
	// IsCurrent reports whether CC Switch currently applies the provider.
	IsCurrent bool `json:"isCurrent"`
	// InFailoverQueue reports whether CC Switch may fall back to the provider.
	InFailoverQueue bool `json:"inFailoverQueue"`
	// WebsiteURL links the provider dashboard.
	WebsiteURL string `json:"websiteUrl,omitempty"`
	// Reason explains the policy verdict.
	Reason string `json:"reason,omitempty"`
	// Guidance is the operator-facing next step.
	Guidance string `json:"guidance"`

	secret string
}

// Convert classifies one provider and returns its secret-free import candidate.
func Convert(p ProviderRecord) ImportCandidate {
	verdict := Classify(p)
	appType := NormalizeAppType(p.AppType)
	providerID := strings.TrimSpace(p.ID)
	if providerID == "" {
		providerID = strings.TrimSpace(p.Name)
	}
	masked := ""
	if verdict.Credential == CredentialAPIKey {
		masked = MaskKey(verdict.secret)
	}
	return ImportCandidate{
		ID:              CandidateID(appType, providerID),
		ProviderID:      providerID,
		AppType:         appType,
		Name:            p.NormalizedName(),
		Policy:          verdict.Policy,
		Credential:      verdict.Credential,
		Importable:      verdict.Importable,
		Category:        strings.TrimSpace(p.Category),
		BaseURL:         verdict.BaseURL,
		KeySource:       verdict.KeySource,
		MaskedKey:       masked,
		IsCurrent:       p.IsCurrent,
		InFailoverQueue: p.InFailoverQueue,
		WebsiteURL:      strings.TrimSpace(p.WebsiteURL),
		Reason:          verdict.Reason,
		Guidance:        verdict.Guidance,
		secret:          verdict.secret,
	}
}

// ConvertAll converts every provider of a set in order.
func ConvertAll(records []ProviderRecord) []ImportCandidate {
	candidates := make([]ImportCandidate, 0, len(records))
	for _, record := range records {
		candidates = append(candidates, Convert(record))
	}
	return candidates
}

// Summary renders a one-line description that is safe to log: it carries the
// masked credential only.
func (c ImportCandidate) Summary() string {
	keyState := "key=none"
	if c.MaskedKey != "" {
		keyState = "key=" + c.MaskedKey
	}
	return fmt.Sprintf("%s/%s (%s) policy=%s credential=%s importable=%t current=%t %s",
		c.AppType, c.ProviderID, c.Name, c.Policy, c.Credential, c.Importable, c.IsCurrent, keyState)
}

// CandidateID builds the stable HoneyComb id for one CC Switch provider. The
// app type and provider id are reduced to a safe identifier so an id can never
// carry a separator or a control character into another subsystem.
func CandidateID(appType, providerID string) string {
	app := sanitizeIDPart(NormalizeAppType(appType))
	if app == "" {
		app = AppUnknown
	}
	id := sanitizeIDPart(providerID)
	if id == "" {
		return "cc-switch." + app
	}
	return "cc-switch." + app + "." + id
}

// sanitizeIDPart reduces a value to lowercase letters, digits, dots, dashes and
// underscores, capped at 48 characters.
func sanitizeIDPart(value string) string {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(value)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_':
			builder.WriteRune(r)
			lastDash = false
		case r == '-':
			if !lastDash {
				builder.WriteRune('-')
				lastDash = true
			}
		default:
			if !lastDash {
				builder.WriteRune('-')
				lastDash = true
			}
		}
	}
	cleaned := strings.Trim(builder.String(), "-.")
	if len(cleaned) > 48 {
		cleaned = strings.Trim(cleaned[:48], "-.")
	}
	return cleaned
}

// MaskKey renders a credential so an operator can recognise it without seeing
// it. Values shorter than 12 characters collapse to a fixed marker, and the
// result is never equal to the input.
func MaskKey(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) < 12 {
		return maskMarker
	}
	return string(runes[:4]) + maskMarker + string(runes[len(runes)-4:])
}

// ImportBundleSchema identifies the bundle shape honeycombd consumes.
const ImportBundleSchema = "honeycomb.plugin.ccswitch.import/v1"

// ExportOptions controls how a honeycombd import bundle is rendered.
type ExportOptions struct {
	// IncludeSecrets copies direct_key credentials into the bundle. The zero
	// value keeps every secret out of the output, which is the default.
	IncludeSecrets bool
	// Apps limits the bundle to the given app types. Empty means every app.
	Apps []string
	// GeneratedAt stamps the bundle. Zero means the current UTC time.
	GeneratedAt time.Time
}

// ImportProvider is one importable provider of a bundle.
type ImportProvider struct {
	// ID is the stable HoneyComb id of the provider.
	ID string `json:"id"`
	// ProviderID is the provider id inside CC Switch.
	ProviderID string `json:"providerId"`
	// AppType is the normalised tool the provider belongs to.
	AppType string `json:"appType"`
	// Name is the operator-visible provider name.
	Name string `json:"name"`
	// Policy is the subscription policy HoneyComb applied.
	Policy AuthPolicy `json:"policy"`
	// BaseURL is the sanitised endpoint of the provider.
	BaseURL string `json:"baseUrl,omitempty"`
	// KeySource is the dotted settings path the credential came from.
	KeySource string `json:"keySource,omitempty"`
	// MaskedKey is the masked credential.
	MaskedKey string `json:"maskedKey,omitempty"`
	// APIKey is the plaintext credential. It is only filled for direct_key
	// providers when ExportOptions.IncludeSecrets is true.
	APIKey string `json:"apiKey,omitempty"`
	// RequiresSecret reports that the bundle omitted a secret the operator must
	// supply out of band.
	RequiresSecret bool `json:"requiresSecret,omitempty"`
	// IsCurrent reports whether CC Switch currently applies the provider.
	IsCurrent bool `json:"isCurrent,omitempty"`
	// InFailoverQueue reports whether CC Switch may fall back to the provider.
	InFailoverQueue bool `json:"inFailoverQueue,omitempty"`
}

// SkippedProvider records a provider HoneyComb refuses to import as a direct
// credential, together with the guidance shown to the operator.
type SkippedProvider struct {
	// ID is the stable HoneyComb id of the provider.
	ID string `json:"id"`
	// ProviderID is the provider id inside CC Switch.
	ProviderID string `json:"providerId"`
	// AppType is the normalised tool the provider belongs to.
	AppType string `json:"appType"`
	// Name is the operator-visible provider name.
	Name string `json:"name"`
	// Policy is the subscription policy that caused the skip.
	Policy AuthPolicy `json:"policy"`
	// Reason explains why the provider was skipped.
	Reason string `json:"reason"`
	// Guidance is the operator-facing next step.
	Guidance string `json:"guidance"`
}

// ImportCounts summarises one bundle.
type ImportCounts struct {
	// Total counts every considered candidate.
	Total int `json:"total"`
	// DirectKey counts direct_key candidates.
	DirectKey int `json:"directKey"`
	// OAuthDirectAndACP counts oauth_direct_and_acp candidates.
	OAuthDirectAndACP int `json:"oauthDirectAndAcp"`
	// ACPOnly counts acp_only candidates.
	ACPOnly int `json:"acpOnly"`
}

// ImportBundle is the JSON document honeycombd imports.
type ImportBundle struct {
	// Schema identifies the bundle shape.
	Schema string `json:"schema"`
	// GeneratedAt is the bundle timestamp.
	GeneratedAt string `json:"generatedAt"`
	// IncludeSecrets records whether credentials were copied into the bundle.
	IncludeSecrets bool `json:"includeSecrets"`
	// Counts summarises the candidates.
	Counts ImportCounts `json:"counts"`
	// Providers are the importable providers, in candidate order.
	Providers []ImportProvider `json:"providers"`
	// Skipped are the providers HoneyComb will not import directly.
	Skipped []SkippedProvider `json:"skipped"`
}

// BuildImportBundle renders the honeycombd import bundle for the given
// candidates. A credential is only ever copied into the bundle for a direct_key
// provider and only when opts.IncludeSecrets is true; an acp_only provider is
// always listed under skipped and never carries credential material.
func BuildImportBundle(candidates []ImportCandidate, opts ExportOptions) (ImportBundle, error) {
	generated := opts.GeneratedAt
	if generated.IsZero() {
		generated = time.Now().UTC()
	}
	filter := appFilter(opts.Apps)
	bundle := ImportBundle{
		Schema:         ImportBundleSchema,
		GeneratedAt:    generated.UTC().Format(time.RFC3339),
		IncludeSecrets: opts.IncludeSecrets,
		Providers:      []ImportProvider{},
		Skipped:        []SkippedProvider{},
	}
	for _, candidate := range candidates {
		if !candidate.Policy.IsValid() {
			return ImportBundle{}, fmt.Errorf("ccswitch: candidate %s has unknown policy %q", candidate.ID, candidate.Policy)
		}
		if filter != nil {
			if _, allowed := filter[candidate.AppType]; !allowed {
				continue
			}
		}
		bundle.Counts.Total++
		switch candidate.Policy {
		case AuthPolicyDirectKey:
			bundle.Counts.DirectKey++
			entry := ImportProvider{
				ID:              candidate.ID,
				ProviderID:      candidate.ProviderID,
				AppType:         candidate.AppType,
				Name:            candidate.Name,
				Policy:          candidate.Policy,
				BaseURL:         candidate.BaseURL,
				KeySource:       candidate.KeySource,
				MaskedKey:       candidate.MaskedKey,
				IsCurrent:       candidate.IsCurrent,
				InFailoverQueue: candidate.InFailoverQueue,
			}
			switch {
			case opts.IncludeSecrets && candidate.secret != "":
				entry.APIKey = candidate.secret
			case candidate.secret != "":
				entry.RequiresSecret = true
			}
			bundle.Providers = append(bundle.Providers, entry)
		case AuthPolicyOAuthDirectAndACP:
			bundle.Counts.OAuthDirectAndACP++
			bundle.Providers = append(bundle.Providers, ImportProvider{
				ID:              candidate.ID,
				ProviderID:      candidate.ProviderID,
				AppType:         candidate.AppType,
				Name:            candidate.Name,
				Policy:          candidate.Policy,
				BaseURL:         candidate.BaseURL,
				KeySource:       candidate.KeySource,
				MaskedKey:       candidate.MaskedKey,
				IsCurrent:       candidate.IsCurrent,
				InFailoverQueue: candidate.InFailoverQueue,
			})
		default:
			bundle.Counts.ACPOnly++
			bundle.Skipped = append(bundle.Skipped, SkippedProvider{
				ID:         candidate.ID,
				ProviderID: candidate.ProviderID,
				AppType:    candidate.AppType,
				Name:       candidate.Name,
				Policy:     candidate.Policy,
				Reason:     candidate.Reason,
				Guidance:   candidate.Guidance,
			})
		}
	}
	return bundle, nil
}

// appFilter turns an app allow-list into a lookup set. An empty list yields nil,
// which means every app is allowed.
func appFilter(apps []string) map[string]struct{} {
	cleaned := make([]string, 0, len(apps))
	for _, app := range apps {
		if trimmed := strings.TrimSpace(app); trimmed != "" {
			cleaned = append(cleaned, NormalizeAppType(trimmed))
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	filter := make(map[string]struct{}, len(cleaned))
	for _, app := range cleaned {
		filter[app] = struct{}{}
	}
	return filter
}

// MarshalIndent renders the bundle as indented JSON ready for honeycombd.
func (b ImportBundle) MarshalIndent() ([]byte, error) {
	encoded, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("ccswitch: encoding import bundle: %w", err)
	}
	return append(encoded, '\n'), nil
}
