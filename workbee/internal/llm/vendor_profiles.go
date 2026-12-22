package llm

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// Vendor endpoints, environment variable names and header names shared by the
// optimized vendor profiles, their detection helpers and their tests.
const (
	// openKodoBackupBaseURL is the secondary OpenKodo inference endpoint that
	// OpenKodoCandidateBaseURLs offers when the primary endpoint is unhealthy.
	openKodoBackupBaseURL = "https://api.openkodo.ai/v1"

	// commandCodeModelDiscoveryURL lists the models a Command Code credential
	// may use.
	commandCodeModelDiscoveryURL = defaultCommandCodeBaseURL + "/models"

	// openKodoModelDiscoveryURL lists the models an OpenKodo credential may
	// use on the primary endpoint.
	openKodoModelDiscoveryURL = defaultOpenKodoBaseURL + "/models"

	// Environment variables read by the vendor detection helpers.
	envCommandCodeAPIKey          = childenv.CommandCodeAPIKey
	envCommandCodeAPIKeyAlternate = childenv.CommandCodeAPIKeyAlternate
	envCommandCodeZDR             = "CMD_ZDR"
	envOpenKodoAPIKey             = childenv.OpenKodoAPIKey

	// CommandCodeZDRHeader marks a request that asks for zero data retention.
	CommandCodeZDRHeader = "X-Command-Code-ZDR"
	// commandCodeZDRValue is the header value that enables ZDR handling.
	commandCodeZDRValue = "true"

	// MagpieSessionHeaderName carries the caller supplied Magpie session id.
	MagpieSessionHeaderName = "X-Magpie-Session"
	// maxMagpieSessionLen caps a session id so it cannot bloat a request.
	maxMagpieSessionLen = 128

	// openKodoKeyPrefix marks a live OpenKodo API key.
	openKodoKeyPrefix = "ok_live_"
	// minOpenKodoKeyLen and maxOpenKodoKeyLen bound a plausible OpenKodo key.
	minOpenKodoKeyLen = 16
	maxOpenKodoKeyLen = 128

	// Metadata provenance markers carried by a VendorProfile.
	//
	// metadataSourceHeuristic marks metadata that is inferred from a model ID
	// because the provider did not advertise any.
	metadataSourceHeuristic = "heuristic"
	// metadataSourceFallback marks metadata that comes from the built in
	// fallback table and is replaced by a successful model discovery.
	metadataSourceFallback = "fallback"

	// maskMark separates the readable parts of a masked secret.
	maskMark = "****"
	// shortSecretLimit is the largest secret that is masked completely.
	shortSecretLimit = 8
	// longSecretLimit is the length from which a masked secret keeps a prefix.
	longSecretLimit = 16
)

// ErrInvalidMagpieBaseURL reports a Magpie gateway base URL that cannot be
// normalized into an endpoint prefix.
var ErrInvalidMagpieBaseURL = errors.New("llm: invalid magpie base url")

// MaskSecret masks a credential so it can be logged or returned in a
// diagnostic without leaking the secret itself.
//
// Secrets of up to eight characters are masked completely. Longer secrets keep
// their last four characters, and secrets of sixteen characters or more also
// keep a four character prefix.
func MaskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	switch {
	case len(runes) <= shortSecretLimit:
		return strings.Repeat("*", len(runes))
	case len(runes) < longSecretLimit:
		return maskMark + string(runes[len(runes)-4:])
	default:
		return string(runes[:4]) + maskMark + string(runes[len(runes)-4:])
	}
}

// sanitizeHeaderValue drops the characters that would let a value break out of
// its header line and trims the surrounding whitespace.
func sanitizeHeaderValue(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '\r' || r == '\n' || r == 0:
			return -1
		case r < 0x20 && r != '\t':
			return -1
		default:
			return r
		}
	}, value)
	return strings.TrimSpace(cleaned)
}

// envLookup returns getenv, falling back to os.Getenv when a caller passes nil
// so production callers stay concise while tests can inject a fake environment.
func envLookup(getenv func(string) string) func(string) string {
	if getenv != nil {
		return getenv
	}
	return os.Getenv
}

// parseAbsoluteHTTPURL parses raw and reports whether it is an absolute http or
// https URL that carries a host.
func parseAbsoluteHTTPURL(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, false
	}
	if parsed.Host == "" {
		return nil, false
	}
	return parsed, true
}

// VendorProfile is a read only description of a vendor's optimized defaults:
// its endpoint, credential environment variables, wire protocols and model
// discovery. A profile never carries a credential.
type VendorProfile struct {
	// Kind is the subscription kind the profile optimizes.
	Kind SubscriptionKind
	// Name is the human readable vendor name.
	Name string
	// AuthType classifies the credential the vendor expects.
	AuthType SubscriptionAuthType
	// BaseURL is the default endpoint of the vendor.
	BaseURL string
	// FallbackBaseURLs are additional endpoints to probe when BaseURL fails.
	FallbackBaseURLs []string
	// APIKeyEnvVars are the environment variables searched for a credential,
	// in priority order.
	APIKeyEnvVars []string
	// WireProtocol is the protocol a plan of this vendor uses by default.
	WireProtocol Provider
	// Protocols lists every wire protocol the vendor accepts.
	Protocols []string
	// DefaultProtocol is the recommended protocol when a vendor offers more
	// than one protocol.
	DefaultProtocol string
	// ModelDiscoveryURL is the endpoint that lists the available models.
	ModelDiscoveryURL string
	// DefaultModel is an optional first choice for callers that need one.
	DefaultModel string
	// ZDREnvVar is the environment variable that switches on zero data
	// retention, empty when the vendor has no such switch.
	ZDREnvVar string
	// MetadataSource reports where Models came from.
	MetadataSource string
	// Models lists known model descriptors. They are a fallback: a successful
	// model discovery supersedes them.
	Models []ModelDescriptor
	// Notes documents the profile for diagnostics and reviews.
	Notes []string
}

// SupportsProtocol reports whether the profile lists protocol, matching the
// aliases that ParseOpenKodoProtocol accepts.
func (p VendorProfile) SupportsProtocol(protocol string) bool {
	normalized := strings.ToLower(strings.TrimSpace(protocol))
	if parsed, ok := ParseOpenKodoProtocol(protocol); ok {
		normalized = string(parsed)
	}
	for _, candidate := range p.Protocols {
		if strings.ToLower(strings.TrimSpace(candidate)) == normalized {
			return true
		}
	}
	return false
}

// CommandCodeOptions configures the headers sent to the Command Code
// inference endpoint.
type CommandCodeOptions struct {
	// APIKey authenticates the request. It is never echoed by String.
	APIKey string
	// ZDR requests zero data retention handling for the request.
	ZDR bool
	// ExtraHeaders are copied into the result before the canonical headers
	// are applied, so they can add headers but not replace Authorization or
	// the ZDR marker.
	ExtraHeaders http.Header
}

// String reports the options with the API key masked so logging an options
// value never leaks a credential.
func (o CommandCodeOptions) String() string {
	return fmt.Sprintf("CommandCodeOptions{api_key:%s zdr:%t extra_headers:%d}", MaskSecret(o.APIKey), o.ZDR, len(o.ExtraHeaders))
}

// DetectCommandCodeAPIKey returns the Command Code credential found in getenv,
// preferring CMD_API_KEY over COMMAND_CODE_API_KEY. It returns the empty string
// when no credential is configured.
func DetectCommandCodeAPIKey(getenv func(string) string) string {
	lookup := envLookup(getenv)
	for _, name := range commandCodeAPIKeyEnvVars() {
		if key := strings.TrimSpace(lookup(name)); key != "" {
			return key
		}
	}
	return ""
}

// commandCodeAPIKeyEnvVars lists the Command Code credential environment
// variables in priority order.
func commandCodeAPIKeyEnvVars() []string {
	return []string{envCommandCodeAPIKey, envCommandCodeAPIKeyAlternate}
}

// DetectCommandCodeZDR reports whether getenv asks for zero data retention
// mode. CMD_ZDR accepts 1, true, yes and on, in any letter case.
func DetectCommandCodeZDR(getenv func(string) string) bool {
	raw := strings.ToLower(strings.TrimSpace(envLookup(getenv)(envCommandCodeZDR)))
	switch raw {
	case "1", "true", "yes", "on", "y", "t":
		return true
	default:
		return false
	}
}

// CommandCodeHeaders builds the headers for one Command Code request. The
// Authorization header is only set when an API key is present and the ZDR
// marker is only set when ZDR mode is on. Control characters are stripped so a
// header value can never inject a second header.
func CommandCodeHeaders(opts CommandCodeOptions) http.Header {
	headers := make(http.Header, len(opts.ExtraHeaders)+2)
	for name, values := range opts.ExtraHeaders {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		for _, value := range values {
			headers.Add(trimmed, sanitizeHeaderValue(value))
		}
	}
	if key := sanitizeHeaderValue(opts.APIKey); key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	if opts.ZDR {
		headers.Set(CommandCodeZDRHeader, commandCodeZDRValue)
	}
	return headers
}

// CommandCodeProfile returns the optimized Command Code defaults: the provider
// endpoint, the credential environment variables, the OpenAI wire protocol, the
// ZDR switch and the model discovery endpoint.
func CommandCodeProfile() VendorProfile {
	return VendorProfile{
		Kind:              SubscriptionCommandCode,
		Name:              "Command Code",
		AuthType:          AuthTypeSubscription,
		BaseURL:           defaultCommandCodeBaseURL,
		APIKeyEnvVars:     commandCodeAPIKeyEnvVars(),
		WireProtocol:      ProviderOpenAI,
		Protocols:         []string{string(ProviderOpenAI)},
		DefaultProtocol:   string(ProviderOpenAI),
		ModelDiscoveryURL: commandCodeModelDiscoveryURL,
		ZDREnvVar:         envCommandCodeZDR,
		MetadataSource:    metadataSourceHeuristic,
		Notes: []string{
			"Command Code speaks the OpenAI chat completions protocol.",
			"Set CMD_ZDR=1 to request zero data retention handling.",
			"Model metadata is enriched from the model id when the provider does not advertise it.",
		},
	}
}

// EnrichCommandCodeModel fills in the metadata of a Command Code model
// descriptor from its model ID. Values the caller already supplied are kept.
func EnrichCommandCodeModel(desc ModelDescriptor) ModelDescriptor {
	return enrichVendorModel(desc, SubscriptionCommandCode, ProviderOpenAI, nil)
}

// OpenKodoProtocol names one wire protocol an OpenKodo endpoint accepts.
type OpenKodoProtocol string

// The protocols OpenKodo accepts.
const (
	// OpenKodoProtocolResponses is the OpenAI Responses API, the protocol the
	// OpenKodo profile recommends.
	OpenKodoProtocolResponses OpenKodoProtocol = "openai-responses"
	// OpenKodoProtocolChat is the OpenAI chat completions protocol.
	OpenKodoProtocolChat OpenKodoProtocol = "openai"
	// OpenKodoProtocolAnthropic is the Anthropic messages protocol.
	OpenKodoProtocolAnthropic OpenKodoProtocol = "anthropic"
)

// defaultOpenKodoProtocol is the protocol OpenKodoProfile recommends.
const defaultOpenKodoProtocol = OpenKodoProtocolResponses

// ParseOpenKodoProtocol maps raw, including the common aliases, onto one of the
// three supported OpenKodo protocols. The bool reports whether raw was
// recognised; an unknown value maps to the recommended protocol.
func ParseOpenKodoProtocol(raw string) (OpenKodoProtocol, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "openai-responses", "responses", "responses-api", "openai-responses-api":
		return OpenKodoProtocolResponses, true
	case "openai", "chat", "chat-completions", "chat_completions", "completions", "openai-chat":
		return OpenKodoProtocolChat, true
	case "anthropic", "messages", "anthropic-messages", "claude":
		return OpenKodoProtocolAnthropic, true
	default:
		return defaultOpenKodoProtocol, false
	}
}

// Provider reports the llm.Provider adapter that speaks p. The Responses API
// is its own adapter, so the recommended OpenKodo protocol no longer collapses
// onto the OpenAI chat completions provider.
func (p OpenKodoProtocol) Provider() Provider {
	switch p {
	case OpenKodoProtocolAnthropic:
		return ProviderAnthropic
	case OpenKodoProtocolChat:
		return ProviderOpenAI
	default:
		return ProviderOpenAIResponses
	}
}

// Path returns the endpoint path p appends to an OpenKodo base URL.
func (p OpenKodoProtocol) Path() string {
	switch p {
	case OpenKodoProtocolChat:
		return "/chat/completions"
	case OpenKodoProtocolAnthropic:
		return "/messages"
	default:
		return "/responses"
	}
}

// normalizeOpenKodoBaseURL returns raw as an OpenKodo base URL that ends in
// exactly one /v1 segment. An empty or invalid value falls back to the primary
// OpenKodo endpoint.
func normalizeOpenKodoBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if _, ok := parseAbsoluteHTTPURL(trimmed); !ok {
		return defaultOpenKodoBaseURL
	}
	base := strings.TrimRight(trimmed, "/")
	for strings.HasSuffix(strings.ToLower(base), "/v1") {
		base = strings.TrimRight(base[:len(base)-len("/v1")], "/")
	}
	return base + "/v1"
}

// OpenKodoEndpointForProtocol returns the full endpoint URL for baseURL and
// protocol. An invalid or empty baseURL falls back to the primary OpenKodo
// endpoint and an unrecognised protocol falls back to the recommended Responses
// API, so the result is always usable.
func OpenKodoEndpointForProtocol(baseURL, protocol string) string {
	parsed, ok := ParseOpenKodoProtocol(protocol)
	if !ok {
		parsed = defaultOpenKodoProtocol
	}
	return normalizeOpenKodoBaseURL(baseURL) + parsed.Path()
}

// OpenKodoCandidateBaseURLs returns the OpenKodo base URLs to probe, in order:
// the normalized preferred URL when it is valid, then the primary endpoint and
// then the backup endpoint. Duplicates are dropped.
func OpenKodoCandidateBaseURLs(preferred string) []string {
	candidates := make([]string, 0, 3)
	seen := make(map[string]struct{}, 3)
	add := func(base string) {
		if base == "" {
			return
		}
		if _, ok := seen[base]; ok {
			return
		}
		seen[base] = struct{}{}
		candidates = append(candidates, base)
	}
	if _, ok := parseAbsoluteHTTPURL(preferred); ok {
		add(normalizeOpenKodoBaseURL(preferred))
	}
	add(defaultOpenKodoBaseURL)
	add(openKodoBackupBaseURL)
	return candidates
}

// OpenKodoKeyDiagnostic is a safe report about an OpenKodo API key. It reports
// the key shape and a masked hint, and never carries the key itself.
type OpenKodoKeyDiagnostic struct {
	// Present reports whether a key was supplied at all.
	Present bool
	// HasLivePrefix reports whether the key starts with ok_live_.
	HasLivePrefix bool
	// LooksValid reports whether no issue was found.
	LooksValid bool
	// Length is the number of characters in the trimmed key.
	Length int
	// Masked is the masked hint safe to show a person or write to a log.
	Masked string
	// Issues lists the problems found, as human readable sentences that never
	// contain the key.
	Issues []string
}

// ValidateOpenKodoKey inspects an OpenKodo API key. It reports the ok_live_
// prefix, whitespace and length problems, and returns a masked hint such as
// ok_live_****abcd together with the key length. The plain key is never part of
// the diagnostic.
func ValidateOpenKodoKey(key string) OpenKodoKeyDiagnostic {
	trimmed := strings.TrimSpace(key)
	diagnostic := OpenKodoKeyDiagnostic{Present: trimmed != ""}
	if trimmed == "" {
		diagnostic.Issues = append(diagnostic.Issues, "openkodo: api key is missing")
		return diagnostic
	}
	diagnostic.Length = len([]rune(trimmed))
	diagnostic.HasLivePrefix = strings.HasPrefix(trimmed, openKodoKeyPrefix)
	diagnostic.Masked = maskOpenKodoKey(trimmed)

	if trimmed != key {
		diagnostic.Issues = append(diagnostic.Issues, "openkodo: api key has surrounding whitespace")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		diagnostic.Issues = append(diagnostic.Issues, "openkodo: api key contains whitespace")
	}
	if !diagnostic.HasLivePrefix {
		diagnostic.Issues = append(diagnostic.Issues, "openkodo: api key is missing the ok_live_ prefix")
	}
	if diagnostic.Length < minOpenKodoKeyLen || diagnostic.Length > maxOpenKodoKeyLen {
		diagnostic.Issues = append(diagnostic.Issues,
			fmt.Sprintf("openkodo: api key length %d is outside the expected %d to %d", diagnostic.Length, minOpenKodoKeyLen, maxOpenKodoKeyLen))
	}
	diagnostic.LooksValid = len(diagnostic.Issues) == 0
	return diagnostic
}

// maskOpenKodoKey masks a key, keeping the ok_live_ prefix readable so the
// shape of the key stays obvious while the secret stays hidden.
func maskOpenKodoKey(key string) string {
	if key == "" {
		return ""
	}
	if !strings.HasPrefix(key, openKodoKeyPrefix) {
		return MaskSecret(key)
	}
	rest := []rune(key[len(openKodoKeyPrefix):])
	if len(rest) <= 4 {
		return openKodoKeyPrefix + maskMark
	}
	return openKodoKeyPrefix + maskMark + string(rest[len(rest)-4:])
}

// DetectOpenKodoAPIKey returns the OpenKodo credential found in getenv, or the
// empty string when OPENKODO_API_KEY is unset.
func DetectOpenKodoAPIKey(getenv func(string) string) string {
	return strings.TrimSpace(envLookup(getenv)(envOpenKodoAPIKey))
}

// OpenKodoProfile returns the optimized OpenKodo defaults: the primary and
// backup endpoints, the three supported protocols with the Responses API
// recommended, the credential environment variable and the fallback model
// metadata.
func OpenKodoProfile() VendorProfile {
	return VendorProfile{
		Kind:              SubscriptionOpenKodo,
		Name:              "OpenKodo",
		AuthType:          AuthTypeSubscription,
		BaseURL:           defaultOpenKodoBaseURL,
		FallbackBaseURLs:  []string{openKodoBackupBaseURL},
		APIKeyEnvVars:     []string{envOpenKodoAPIKey},
		WireProtocol:      defaultOpenKodoProtocol.Provider(),
		Protocols:         []string{string(OpenKodoProtocolResponses), string(OpenKodoProtocolChat), string(OpenKodoProtocolAnthropic)},
		DefaultProtocol:   string(defaultOpenKodoProtocol),
		ModelDiscoveryURL: openKodoModelDiscoveryURL,
		DefaultModel:      "deepseek-v4",
		MetadataSource:    metadataSourceFallback,
		Models:            openKodoFallbackModels(),
		Notes: []string{
			"OpenKodo recommends the OpenAI Responses API; chat completions and the Anthropic messages protocol are also accepted.",
			"api.openkodo.dev is the primary endpoint and api.openkodo.ai is the backup.",
			"The model list is fallback metadata and is replaced by model discovery.",
		},
	}
}

// openKodoFallbackModels returns the built in OpenKodo model metadata. Every
// value is a best effort fallback: a successful model discovery supersedes it.
func openKodoFallbackModels() []ModelDescriptor {
	descriptor := func(id, name string, contextWindow int, supportsThinking bool) ModelDescriptor {
		return ModelDescriptor{
			ID:               id,
			DisplayName:      name,
			Kind:             SubscriptionOpenKodo,
			WireProtocol:     ProviderOpenAI,
			AuthType:         AuthTypeSubscription,
			ContextWindow:    contextWindow,
			SupportsThinking: supportsThinking,
		}
	}
	return []ModelDescriptor{
		descriptor("deepseek-v4", "DeepSeek V4", 262144, true),
		descriptor("deepseek-v4-chat", "DeepSeek V4 Chat", 131072, false),
		descriptor("hunyuan-4", "Hunyuan 4", 196608, true),
		descriptor("hunyuan-4-turbo", "Hunyuan 4 Turbo", 131072, true),
		descriptor("muse-ember", "Muse Ember", 131072, true),
		descriptor("muse-ember-instruct", "Muse Ember Instruct", 131072, false),
	}
}

// EnrichOpenKodoModel fills in the metadata of an OpenKodo model descriptor
// from the fallback table first and the model ID afterwards. Values the caller
// already supplied are kept.
func EnrichOpenKodoModel(desc ModelDescriptor) ModelDescriptor {
	return enrichVendorModel(desc, SubscriptionOpenKodo, ProviderOpenAI, openKodoFallbackModels())
}

// enrichVendorModel applies the vendor kind, protocol and auth type defaults
// and fills in the display name, context window and reasoning support that the
// caller left empty.
func enrichVendorModel(desc ModelDescriptor, kind SubscriptionKind, protocol Provider, fallback []ModelDescriptor) ModelDescriptor {
	enriched := desc
	enriched.ID = strings.TrimSpace(desc.ID)
	if enriched.Kind == "" {
		enriched.Kind = kind
	}
	if enriched.WireProtocol == "" {
		enriched.WireProtocol = protocol
	}
	if enriched.AuthType == "" {
		enriched.AuthType = AuthTypeSubscription
	}

	declared := strings.TrimSpace(desc.DisplayName)
	display := declared
	if display == "" || display == desc.ID {
		display = ""
	}
	if entry, ok := lookupFallbackModel(fallback, enriched.ID); ok {
		if display == "" && entry.DisplayName != "" {
			display = entry.DisplayName
		}
		if enriched.ContextWindow == 0 {
			enriched.ContextWindow = entry.ContextWindow
		}
		if !enriched.SupportsThinking {
			enriched.SupportsThinking = entry.SupportsThinking
		}
	}
	if display == "" {
		display = humanizeModelID(enriched.ID)
	}
	if display == "" {
		display = enriched.ID
	}
	enriched.DisplayName = display
	if !enriched.SupportsThinking {
		enriched.SupportsThinking = modelIDSupportsThinking(enriched.ID)
	}
	return enriched
}

// lookupFallbackModel finds the fallback entry for id, preferring an exact
// match and then the longest prefix match so a dated or sized variant such as
// hunyuan-4-turbo inherits from hunyuan-4.
func lookupFallbackModel(fallback []ModelDescriptor, id string) (ModelDescriptor, bool) {
	needle := strings.ToLower(strings.TrimSpace(id))
	if needle == "" || len(fallback) == 0 {
		return ModelDescriptor{}, false
	}
	for _, entry := range fallback {
		if entry.ID != "" && strings.ToLower(entry.ID) == needle {
			return entry, true
		}
	}
	var best ModelDescriptor
	bestLen := 0
	for _, entry := range fallback {
		key := strings.ToLower(strings.TrimSpace(entry.ID))
		if key == "" || len(key) >= len(needle) || !strings.HasPrefix(needle, key) {
			continue
		}
		switch needle[len(key)] {
		case '-', '_', ':', '/', '.':
		default:
			continue
		}
		if len(key) > bestLen {
			best = entry
			bestLen = len(key)
		}
	}
	if bestLen == 0 {
		return ModelDescriptor{}, false
	}
	return best, true
}

// modelIDAcronyms keeps well known model ID tokens uppercase when a display
// name is derived from a model ID.
var modelIDAcronyms = map[string]string{
	"gpt": "GPT",
	"ai":  "AI",
	"llm": "LLM",
	"api": "API",
	"zdr": "ZDR",
}

// humanizeModelID turns a model ID such as claude-sonnet-4-5 into a readable
// name such as Claude Sonnet 4.5.
func humanizeModelID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndexAny(trimmed, "/:"); index >= 0 && index+1 < len(trimmed) {
		trimmed = trimmed[index+1:]
	}
	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || unicode.IsSpace(r)
	})
	if len(tokens) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if isAllDigits(token) {
			// Merge a run of numbers into one dotted version so 4-5 reads 4.5.
			run := []string{token}
			for i+1 < len(tokens) && isAllDigits(tokens[i+1]) {
				i++
				run = append(run, tokens[i])
			}
			parts = append(parts, strings.Join(run, "."))
			continue
		}
		parts = append(parts, titleModelToken(token))
	}
	return strings.Join(parts, " ")
}

// titleModelToken upper cases the first letter of a model ID token, keeping the
// known acronyms intact.
func titleModelToken(token string) string {
	lower := strings.ToLower(token)
	if acronym, ok := modelIDAcronyms[lower]; ok {
		return acronym
	}
	runes := []rune(lower)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// isAllDigits reports whether text is a non empty run of ASCII digits.
func isAllDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// thinkingModelFragments are model ID fragments that advertise reasoning
// support when the provider advertises nothing.
var thinkingModelFragments = []string{"think", "reason", "qwq"}

// thinkingModelPrefixes are model families that reason before answering.
var thinkingModelPrefixes = []string{
	"o1", "o3", "o4", "r1",
	"deepseek-r1", "gpt-5", "claude-sonnet", "claude-opus", "gemini-2.5",
}

// modelIDSupportsThinking guesses reasoning support from a model ID when the
// provider did not report it.
func modelIDSupportsThinking(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	if lower == "" {
		return false
	}
	for _, fragment := range thinkingModelFragments {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	// Compare the bare model name so a provider/o3-mini id still matches.
	name := lower
	if index := strings.LastIndexAny(name, "/:"); index >= 0 && index+1 < len(name) {
		name = name[index+1:]
	}
	for _, prefix := range thinkingModelPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// MagpieModelClass classifies a Magpie model ID.
type MagpieModelClass string

// The Magpie model classes.
const (
	// MagpieModelClassGroup marks a group/* routing group that fans out to
	// several upstream models.
	MagpieModelClassGroup MagpieModelClass = "group"
	// MagpieModelClassAuto marks an auto/* model that Magpie picks for the
	// request on its own.
	MagpieModelClassAuto MagpieModelClass = "auto"
	// MagpieModelClassDirect marks a provider/model addressed upstream model.
	MagpieModelClassDirect MagpieModelClass = "direct"
	// MagpieModelClassUnknown marks a model ID with no recognised shape.
	MagpieModelClassUnknown MagpieModelClass = "unknown"
)

// Magpie routing prefixes.
const (
	magpieGroupPrefix = "group/"
	magpieAutoPrefix  = "auto/"
	// magpieQuotasPath, magpieRoutePath, magpieHelloPath and magpieModelsPath
	// are the gateway paths relative to a normalized Magpie base URL.
	magpieHelloPath  = "/api/hello"
	magpieModelsPath = "/v1/models"
	magpieQuotasPath = "/v1/magpie/quotas"
	magpieRoutePath  = "/v1/magpie/route"
)

// NormalizeMagpieBaseURL returns a Magpie gateway base URL without trailing
// slashes or a duplicated trailing /v1 segment, so MagpieURL can append
// /api/hello, /v1/models, /v1/magpie/quotas and /v1/magpie/route.
//
// The URL must be absolute and use http or https. Credentials, query strings
// and fragments are dropped. The error never echoes the rejected value.
func NormalizeMagpieBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: base url is required", ErrInvalidMagpieBaseURL)
	}
	parsed, ok := parseAbsoluteHTTPURL(trimmed)
	if !ok {
		return "", fmt.Errorf("%w: base url must be an absolute http or https url", ErrInvalidMagpieBaseURL)
	}
	path := strings.TrimRight(parsed.Path, "/")
	for strings.HasSuffix(strings.ToLower(path), "/v1") {
		path = strings.TrimRight(path[:len(path)-len("/v1")], "/")
	}
	normalized := url.URL{
		Scheme: strings.ToLower(parsed.Scheme),
		Host:   parsed.Host,
		Path:   path,
	}
	return normalized.String(), nil
}

// MagpieURL joins a normalized Magpie base URL with a gateway path such as
// /v1/models.
func MagpieURL(baseURL, path string) (string, error) {
	base, err := NormalizeMagpieBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return base, nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	return base + trimmed, nil
}

// ClassifyMagpieModel classifies a Magpie model ID as a routing group, an
// automatic selection, a direct provider/model pair, or an unknown shape.
func ClassifyMagpieModel(modelID string) MagpieModelClass {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return MagpieModelClassUnknown
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, magpieGroupPrefix):
		if strings.Trim(strings.TrimSpace(trimmed[len(magpieGroupPrefix):]), "/") != "" {
			return MagpieModelClassGroup
		}
		return MagpieModelClassUnknown
	case strings.HasPrefix(lower, magpieAutoPrefix):
		if strings.Trim(strings.TrimSpace(trimmed[len(magpieAutoPrefix):]), "/") != "" {
			return MagpieModelClassAuto
		}
		return MagpieModelClassUnknown
	}
	if provider, model, found := strings.Cut(trimmed, "/"); found {
		provider = strings.TrimSpace(provider)
		model = strings.TrimSpace(model)
		// A doubled or trailing separator carries no upstream model name.
		if provider != "" && model != "" && !strings.HasPrefix(model, "/") && !strings.HasSuffix(model, "/") {
			return MagpieModelClassDirect
		}
	}
	return MagpieModelClassUnknown
}

// MagpieSessionHeader builds the X-Magpie-Session header for a session id. All
// whitespace and control characters are removed, so a session id can never
// inject a second header, and an id that is empty after that is dropped. It
// returns an empty header set when no session id survives.
func MagpieSessionHeader(sessionID string) http.Header {
	headers := make(http.Header, 1)
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, sessionID)
	runes := []rune(cleaned)
	if len(runes) == 0 {
		return headers
	}
	if len(runes) > maxMagpieSessionLen {
		runes = runes[:maxMagpieSessionLen]
	}
	headers.Set(MagpieSessionHeaderName, string(runes))
	return headers
}

// MagpieEndpointPaths lists the gateway paths that follow a normalized Magpie
// base URL: the hello probe, the model list, the quota report and the routing
// preview.
func MagpieEndpointPaths() []string {
	return []string{magpieHelloPath, magpieModelsPath, magpieQuotasPath, magpieRoutePath}
}
