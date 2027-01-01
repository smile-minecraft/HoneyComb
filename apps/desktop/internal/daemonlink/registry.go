package daemonlink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// JSON-RPC methods of the ACP registry, the subscription catalog and the
// WorkBee model selection. A honeycombd that predates a method answers
// "method not found", which callers detect with IsMethodNotFound instead of
// treating it as a failure.
const (
	// MethodACPList lists the ACP agents the daemon can start.
	MethodACPList = "acp.list"
	// MethodACPRegistrySearch searches the bundled and remote ACP registry.
	MethodACPRegistrySearch = "acp.registry.search"
	// MethodACPRegister registers a custom ACP agent.
	MethodACPRegister = "acp.register"
	// MethodACPInstall installs the connector of an agent the user has.
	MethodACPInstall = "acp.install"
	// MethodACPRemove removes a custom ACP agent.
	MethodACPRemove = "acp.remove"
	// MethodSubscriptionsList lists the stored token plans.
	MethodSubscriptionsList = "subscriptions.list"
	// MethodCredentialsStatus tells how the stored credentials are kept.
	MethodCredentialsStatus = "credentials.status"
	// MethodSubscriptionsUpsert creates or updates one token plan.
	MethodSubscriptionsUpsert = "subscriptions.upsert"
	// MethodSubscriptionsImport imports a Magpie or vendor subscription document.
	MethodSubscriptionsImport = "subscriptions.import"
	// MethodSubscriptionsDelete removes one token plan.
	MethodSubscriptionsDelete = "subscriptions.delete"
	// MethodSubscriptionsDiscover asks a plan which models it serves.
	MethodSubscriptionsDiscover = "subscriptions.discover"
	// MethodSubscriptionsModels lists every model of every enabled plan.
	MethodSubscriptionsModels = "subscriptions.models"
	// MethodWorkBeeModelGet reports the model WorkBee runs with.
	MethodWorkBeeModelGet = "workbee.model.get"
	// MethodWorkBeeModelSet selects the model WorkBee runs with.
	MethodWorkBeeModelSet = "workbee.model.set"
)

// ACPAgent is one agent the daemon knows: a registry entry or a custom agent.
// It mirrors the daemon's registry entry, so one type serves the list, the
// registry search results and the answer of a custom registration.
type ACPAgent struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName,omitempty"`
	Description string   `json:"description,omitempty"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	InstallHint string   `json:"installHint,omitempty"`
	// NeedsConnector says that Installed is about a separate program which
	// speaks ACP for the agent, AgentFound that the agent itself is there and
	// AgentHint how to install it. Installing and InstallError report on
	// InstallConnector.
	NeedsConnector bool     `json:"needsConnector,omitempty"`
	AgentFound     bool     `json:"agentFound,omitempty"`
	AgentHint      string   `json:"agentHint,omitempty"`
	Installing     bool     `json:"installing,omitempty"`
	InstallError   string   `json:"installError,omitempty"`
	Homepage       string   `json:"homepage,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Category       string   `json:"category,omitempty"`
	Featured       bool     `json:"featured,omitempty"`
	Installed      bool     `json:"installed,omitempty"`
	Source         string   `json:"source,omitempty"`

	// Icon is the provider logo URL the official ACP Registry publishes. It is
	// empty for the providers the registry does not list.
	Icon string `json:"icon,omitempty"`
}

// Title names the agent for a list row, falling back to its identifier.
func (a ACPAgent) Title() string {
	if name := strings.TrimSpace(a.DisplayName); name != "" {
		return name
	}
	return a.ID
}

// ACPCustomAgent is the user facing form of a custom ACP agent the daemon
// should be able to start. It mirrors the daemon's custom agent spec.
type ACPCustomAgent struct {
	ID                     string            `json:"id"`
	DisplayName            string            `json:"displayName,omitempty"`
	Description            string            `json:"description,omitempty"`
	Command                string            `json:"command"`
	Args                   []string          `json:"args,omitempty"`
	Env                    map[string]string `json:"env,omitempty"`
	SupportsSessionLoad    bool              `json:"supportsSessionLoad"`
	SupportsDynamicMCP     bool              `json:"supportsDynamicMCP"`
	SupportsModelSelection bool              `json:"supportsModelSelection"`
	SupportsThoughtLevel   bool              `json:"supportsThoughtLevel"`
}

// acpSearchQuery is the parameter object of acp.registry.search.
type acpSearchQuery struct {
	Query         string   `json:"query,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Category      string   `json:"category,omitempty"`
	InstalledOnly bool     `json:"installedOnly,omitempty"`
	Limit         int      `json:"limit,omitempty"`
}

// acpInstallParams is the request of acp.install. OptIn is the user's explicit
// consent: honeycombd refuses to install a connector into its data directory
// without it, and pressing Set up in the wizard is that consent.
type acpInstallParams struct {
	ID    string `json:"id"`
	OptIn bool   `json:"optIn"`
}

// InstallConnector starts installing the connector of an agent. The outcome
// comes with the agent list. The call is made for a user who pressed Set up, so
// it carries the opt-in honeycombd asks for.
func (l *Link) InstallConnector(ctx context.Context, id string) error {
	_, err := l.roundTrip(ctx, MethodACPInstall, acpInstallParams{ID: id, OptIn: true})
	return err
}

// ACPList lists the ACP agents the daemon can start. An older honeycombd that
// does not know acp.list answers with a method-not-found error.
func (l *Link) ACPList(ctx context.Context) ([]ACPAgent, error) {
	raw, err := l.roundTrip(ctx, MethodACPList, nil)
	if err != nil {
		return nil, err
	}
	return decodeList[ACPAgent](raw, "agents", "entries", "result")
}

// ACPSearchRegistry searches the daemon's ACP registry, optionally restricted
// to a category, a set of tags or to the agents installed on this machine.
func (l *Link) ACPSearchRegistry(ctx context.Context, query string, tags []string, category string, installedOnly bool, limit int) ([]ACPAgent, error) {
	params := acpSearchQuery{
		Query:         strings.TrimSpace(query),
		Tags:          tags,
		Category:      strings.TrimSpace(category),
		InstalledOnly: installedOnly,
		Limit:         limit,
	}
	raw, err := l.roundTrip(ctx, MethodACPRegistrySearch, params)
	if err != nil {
		return nil, err
	}
	return decodeList[ACPAgent](raw, "entries", "results", "agents")
}

// ACPRegisterCustom registers a custom ACP agent on the daemon and returns the
// entry the daemon stored.
func (l *Link) ACPRegisterCustom(ctx context.Context, spec ACPCustomAgent) (ACPAgent, error) {
	raw, err := l.roundTrip(ctx, MethodACPRegister, spec)
	if err != nil {
		return ACPAgent{}, err
	}
	return decodeObject[ACPAgent](raw, "agent", "entry")
}

// ACPRemoveCustom removes a custom ACP agent on the daemon. Removing an agent
// that is not registered as custom returns the daemon's not-found error.
func (l *Link) ACPRemoveCustom(ctx context.Context, id string) error {
	_, err := l.roundTrip(ctx, MethodACPRemove, map[string]string{"id": id})
	return err
}

// Auth types a subscription plan or model may carry. A subscription is a
// scheme token plan (OpenCode Go, Command Code, OpenKodo or GitHub Copilot);
// an API key plan carries a direct vendor key or the key a gateway such as
// Magpie is addressed with.
const (
	AuthTypeSubscription = "subscription"
	AuthTypeAPIKey       = "api_key"
)

// SubscriptionPlan is one imported token plan, API key or Magpie gateway
// configuration. It mirrors the daemon's plan: a plan is active only when
// Enabled is true.
type SubscriptionPlan struct {
	ID                string              `json:"id"`
	Name              string              `json:"name,omitempty"`
	Kind              string              `json:"kind"`
	WireProtocol      string              `json:"wireProtocol,omitempty"`
	AuthType          string              `json:"authType,omitempty"`
	AuthPolicy        string              `json:"authPolicy,omitempty"`
	ZDR               bool                `json:"zdr,omitempty"`
	Protocol          string              `json:"protocol,omitempty"`
	BaseURL           string              `json:"baseUrl,omitempty"`
	APIKey            string              `json:"apiKey,omitempty"`
	AccessToken       string              `json:"accessToken,omitempty"`
	ExtraHeaders      map[string]string   `json:"extraHeaders,omitempty"`
	Models            []SubscriptionModel `json:"models,omitempty"`
	Enabled           bool                `json:"enabled"`
	DefaultModel      string              `json:"defaultModel,omitempty"`
	HasCredential     bool                `json:"hasCredential,omitempty"`
	CredentialPreview string              `json:"credentialPreview,omitempty"`
	// CredentialState is "none", "stored" or CredentialNeedsReentry.
	CredentialState string `json:"credentialState,omitempty"`
}

// CredentialNeedsReentry marks a plan whose stored credential can not be read.
const CredentialNeedsReentry = "needs_reentry"

// Auth policies a subscription plan may be classified by: a direct API key, a
// dual OAuth-and-ACP track, or an ACP only consumer subscription that never
// stores a direct credential.
const (
	AuthPolicyDirectKey      = "direct_key"
	AuthPolicyOAuthDirectACP = "oauth_direct_and_acp"
	AuthPolicyACPOnly        = "acp_only"
)

// ResolvedAuthPolicy returns the credential policy of the plan: the explicit
// policy when the daemon sent a valid one, and the policy of the kind
// otherwise. Codex is the dual track, Google AI Plan is ACP only, and every
// other provider is a direct key.
func (p SubscriptionPlan) ResolvedAuthPolicy() string {
	switch policy := strings.ToLower(strings.TrimSpace(p.AuthPolicy)); policy {
	case AuthPolicyDirectKey, AuthPolicyOAuthDirectACP, AuthPolicyACPOnly:
		return policy
	}
	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case "openai-codex", "openai-chatgpt":
		return AuthPolicyOAuthDirectACP
	case "google-ai-plan":
		return AuthPolicyACPOnly
	default:
		return AuthPolicyDirectKey
	}
}

// IsACPOnly reports whether the plan must go through an ACP agent and may
// never carry a direct credential.
func (p SubscriptionPlan) IsACPOnly() bool {
	return p.ResolvedAuthPolicy() == AuthPolicyACPOnly
}

// ResolvedProtocol returns the wire protocol the plan sends, accepting the
// Protocol alias when WireProtocol is empty.
func (p SubscriptionPlan) ResolvedProtocol() string {
	if protocol := strings.TrimSpace(p.WireProtocol); protocol != "" {
		return protocol
	}
	if protocol := strings.TrimSpace(p.Protocol); protocol != "" {
		return protocol
	}
	return ""
}

// SubscriptionModel describes one selectable model of a subscription plan.
type SubscriptionModel struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName,omitempty"`
	PlanID           string `json:"planId,omitempty"`
	PlanName         string `json:"planName,omitempty"`
	Kind             string `json:"kind,omitempty"`
	WireProtocol     string `json:"wireProtocol,omitempty"`
	AuthType         string `json:"authType,omitempty"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
	IsGroup          bool   `json:"isGroup,omitempty"`
}

// Title names the model for a list row, falling back to its identifier.
func (s SubscriptionModel) Title() string {
	if name := strings.TrimSpace(s.DisplayName); name != "" {
		return name
	}
	return s.ID
}

// ResolvedAuthType reports the plan's subscription-or-API-key classification.
// A daemon that predates the authType field sends none, so the classification
// is inferred the way the daemon infers it: the coding scheme kinds (Copilot,
// OpenCode Go, Command Code and OpenKodo) and access-token-only plans are
// subscriptions, while a Magpie gateway and every other kind are API keys.
func (p SubscriptionPlan) ResolvedAuthType() string {
	return resolvedSubscriptionAuthType(p.AuthType, p.Kind, p.APIKey, p.AccessToken)
}

// IsAPIKey reports whether the plan carries a direct vendor API key.
func (p SubscriptionPlan) IsAPIKey() bool {
	return p.ResolvedAuthType() == AuthTypeAPIKey
}

// IsSubscription reports whether the plan is a subscription or gateway plan.
func (p SubscriptionPlan) IsSubscription() bool {
	return p.ResolvedAuthType() == AuthTypeSubscription
}

// ResolvedAuthType reports the model's subscription-or-API-key classification,
// inferring it from the owning plan's kind when the daemon sent none.
func (s SubscriptionModel) ResolvedAuthType() string {
	return resolvedSubscriptionAuthType(s.AuthType, s.Kind, "", "")
}

// IsAPIKey reports whether the model belongs to an API key plan.
func (s SubscriptionModel) IsAPIKey() bool {
	return s.ResolvedAuthType() == AuthTypeAPIKey
}

// IsSubscription reports whether the model belongs to a subscription plan.
func (s SubscriptionModel) IsSubscription() bool {
	return s.ResolvedAuthType() == AuthTypeSubscription
}

// resolvedSubscriptionAuthType returns the explicit auth type when it is a
// valid one and the inferred classification otherwise. The inferred rules match
// the daemon: Copilot, OpenCode Go, Command Code and OpenKodo are scheme
// subscriptions, a Magpie gateway is an API gateway addressed with an API key,
// and any other kind is a subscription only when it carries nothing but an
// access token.
func resolvedSubscriptionAuthType(authType, kind, apiKey, accessToken string) string {
	switch value := strings.ToLower(strings.TrimSpace(authType)); value {
	case AuthTypeSubscription, AuthTypeAPIKey:
		return value
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "copilot", "opencodego", "commandcode", "openkodo":
		return AuthTypeSubscription
	case "magpie":
		return AuthTypeAPIKey
	}
	if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(accessToken) != "" {
		return AuthTypeSubscription
	}
	return AuthTypeAPIKey
}

// WorkBeeModel reports the model WorkBee runs with and the plan serving it.
type WorkBeeModel struct {
	Model       string `json:"model"`
	DisplayName string `json:"displayName,omitempty"`
	PlanID      string `json:"planId,omitempty"`
	PlanName    string `json:"planName,omitempty"`
	Provider    string `json:"provider,omitempty"`
}

// SubscriptionsList lists the stored token plans.
func (l *Link) SubscriptionsList(ctx context.Context) ([]SubscriptionPlan, error) {
	raw, err := l.roundTrip(ctx, MethodSubscriptionsList, nil)
	if err != nil {
		return nil, err
	}
	return decodeList[SubscriptionPlan](raw, "plans", "subscriptions", "result")
}

// CredentialsStatus tells how honeycombd keeps the stored credentials and
// whether it can read them.
type CredentialsStatus struct {
	// Fallback is true when there is no system keychain and the key of the
	// credentials lives in a file.
	Fallback bool `json:"fallback"`
	// State is "ready", "key_missing" or CredentialsCorrupt.
	State string `json:"state"`
	// NeedsReentry is true while the credentials can not be read.
	NeedsReentry bool `json:"needsReentry"`
}

// CredentialsCorrupt is the state of a damaged credential file.
const CredentialsCorrupt = "corrupt"

// CredentialsStatus asks the daemon how it keeps the stored credentials.
func (l *Link) CredentialsStatus(ctx context.Context) (CredentialsStatus, error) {
	raw, err := l.roundTrip(ctx, MethodCredentialsStatus, nil)
	if err != nil {
		return CredentialsStatus{}, err
	}
	var out CredentialsStatus
	return out, json.Unmarshal(raw, &out)
}

// SubscriptionsUpsert stores one token plan and returns the plan the daemon
// saved, including the identifier and defaults it filled in.
func (l *Link) SubscriptionsUpsert(ctx context.Context, plan SubscriptionPlan) (SubscriptionPlan, error) {
	raw, err := l.roundTrip(ctx, MethodSubscriptionsUpsert, plan)
	if err != nil {
		return SubscriptionPlan{}, err
	}
	return decodeObject[SubscriptionPlan](raw, "plan", "subscription")
}

// SubscriptionsImport imports a subscription document, such as a Magpie export
// the user pasted, and returns the plans the daemon stored.
func (l *Link) SubscriptionsImport(ctx context.Context, rawJSON string) ([]SubscriptionPlan, error) {
	raw, err := l.roundTrip(ctx, MethodSubscriptionsImport, map[string]string{"rawJson": rawJSON})
	if err != nil {
		return nil, err
	}
	return decodeList[SubscriptionPlan](raw, "plans", "imported", "subscriptions")
}

// SubscriptionsDelete removes one token plan.
func (l *Link) SubscriptionsDelete(ctx context.Context, id string) error {
	_, err := l.roundTrip(ctx, MethodSubscriptionsDelete, map[string]string{"id": id})
	return err
}

// SubscriptionsDiscover asks one plan which models it serves and returns them.
func (l *Link) SubscriptionsDiscover(ctx context.Context, planID string) ([]SubscriptionModel, error) {
	raw, err := l.roundTrip(ctx, MethodSubscriptionsDiscover, map[string]string{"planId": planID})
	if err != nil {
		return nil, err
	}
	return decodeList[SubscriptionModel](raw, "models", "results", "discovered")
}

// SubscriptionsModels lists every model of every enabled plan.
func (l *Link) SubscriptionsModels(ctx context.Context) ([]SubscriptionModel, error) {
	raw, err := l.roundTrip(ctx, MethodSubscriptionsModels, nil)
	if err != nil {
		return nil, err
	}
	return decodeList[SubscriptionModel](raw, "models", "results")
}

// WorkBeeModelGet reports the model WorkBee runs with. A daemon that has no
// selection yet answers with a null result, which reads as an empty selection.
func (l *Link) WorkBeeModelGet(ctx context.Context) (WorkBeeModel, error) {
	raw, err := l.roundTrip(ctx, MethodWorkBeeModelGet, nil)
	if err != nil {
		return WorkBeeModel{}, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return WorkBeeModel{}, nil
	}
	switch trimmed[0] {
	case '"':
		var model string
		if err := json.Unmarshal(trimmed, &model); err != nil {
			return WorkBeeModel{}, fmt.Errorf("daemonlink: decode %s result: %w", MethodWorkBeeModelGet, err)
		}
		return WorkBeeModel{Model: model}, nil
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return WorkBeeModel{}, fmt.Errorf("daemonlink: decode %s result: %w", MethodWorkBeeModelGet, err)
		}
		// A daemon may wrap the selection under a key; a bare selection carries
		// the model name in its own model field, so only an object value wraps.
		for _, key := range []string{"selection", "model"} {
			value, ok := fields[key]
			if !ok || !bytes.HasPrefix(bytes.TrimSpace(value), []byte("{")) {
				continue
			}
			return decodeObject[WorkBeeModel](value)
		}
		var model WorkBeeModel
		if err := json.Unmarshal(trimmed, &model); err != nil {
			return WorkBeeModel{}, fmt.Errorf("daemonlink: decode %s result: %w", MethodWorkBeeModelGet, err)
		}
		return model, nil
	default:
		return WorkBeeModel{}, fmt.Errorf("daemonlink: unexpected %s result %s", MethodWorkBeeModelGet, previewJSON(trimmed))
	}
}

// WorkBeeModelSet selects the model WorkBee runs with.
func (l *Link) WorkBeeModelSet(ctx context.Context, model string) error {
	_, err := l.roundTrip(ctx, MethodWorkBeeModelSet, map[string]string{"model": model})
	return err
}

// decodeList decodes a list result, accepting either a bare JSON array or an
// object carrying the list under one of the given keys, so a daemon that wraps
// or flattens its answer reads the same.
func decodeList[T any](raw json.RawMessage, keys ...string) ([]T, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	switch trimmed[0] {
	case '[':
		var list []T
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("daemonlink: decode list result: %w", err)
		}
		return list, nil
	case '{':
		value, err := listValue(trimmed, keys)
		if err != nil {
			return nil, err
		}
		var list []T
		if err := json.Unmarshal(value, &list); err != nil {
			return nil, fmt.Errorf("daemonlink: decode list result: %w", err)
		}
		return list, nil
	default:
		return nil, fmt.Errorf("daemonlink: unexpected list result %s", previewJSON(trimmed))
	}
}

// listValue finds the list inside a wrapped result object.
func listValue(raw json.RawMessage, keys []string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("daemonlink: decode list result: %w", err)
	}
	for _, key := range keys {
		if value, ok := fields[key]; ok {
			return value, nil
		}
	}
	return nil, fmt.Errorf("daemonlink: list result has none of %s", strings.Join(keys, ", "))
}

// decodeObject decodes a single object result, accepting the object directly or
// wrapped under one of the given keys.
func decodeObject[T any](raw json.RawMessage, keys ...string) (T, error) {
	var out T
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out, fmt.Errorf("daemonlink: empty object result")
	}
	if trimmed[0] != '{' {
		return out, fmt.Errorf("daemonlink: unexpected object result %s", previewJSON(trimmed))
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return out, fmt.Errorf("daemonlink: decode object result: %w", err)
	}
	target := trimmed
	for _, key := range keys {
		if value, ok := fields[key]; ok {
			target = bytes.TrimSpace(value)
			break
		}
	}
	if len(target) == 0 || target[0] != '{' {
		return out, fmt.Errorf("daemonlink: unexpected object result %s", previewJSON(trimmed))
	}
	if err := json.Unmarshal(target, &out); err != nil {
		return out, fmt.Errorf("daemonlink: decode object result: %w", err)
	}
	return out, nil
}

// previewJSON shortens a result for an error message.
func previewJSON(raw json.RawMessage) string {
	const limit = 80
	text := strings.TrimSpace(string(raw))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

// canonicalKey normalises a JSON key so baseUrl, baseURL and base_url name the
// same field.
func canonicalKey(key string) string {
	replacer := strings.NewReplacer("_", "", "-", "")
	return strings.ToLower(replacer.Replace(key))
}

// canonicalFields rewrites the keys of a JSON object through canonicalKey.
func canonicalFields(data []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	canonical := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		canonical[canonicalKey(key)] = value
	}
	return json.Marshal(canonical)
}

// canonicalPlanTags maps canonical keys onto the tag names Go's decoder reads.
var canonicalSubscriptionKeys = map[string]string{
	"id": "id", "name": "name", "kind": "kind", "wireprotocol": "wireprotocol",
	"baseurl": "baseurl", "apikey": "apikey", "accesstoken": "accesstoken",
	"authtype": "authtype", "category": "authtype",
	"extraheaders": "extraheaders", "models": "models", "enabled": "enabled",
	"defaultmodel": "defaultmodel", "hascredential": "hascredential",
	"credentialpreview": "credentialpreview", "credentialstate": "credentialstate",
	"authpolicy": "authpolicy", "zdr": "zdr", "protocol": "protocol",
}

// UnmarshalJSON reads a plan from any of the key spellings a daemon may send:
// baseUrl, baseURL and base_url all name the same field.
func (p *SubscriptionPlan) UnmarshalJSON(data []byte) error {
	canonical, err := canonicalFields(data)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(canonical, &fields); err != nil {
		return err
	}
	normalized := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		tag, ok := canonicalSubscriptionKeys[key]
		if !ok {
			continue
		}
		normalized[tag] = value
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	type planAlias SubscriptionPlan
	var alias planAlias
	if err := json.Unmarshal(encoded, &alias); err != nil {
		return err
	}
	*p = SubscriptionPlan(alias)
	return nil
}

// canonicalModelKeys maps canonical keys onto the tag names of a model.
var canonicalModelKeys = map[string]string{
	"id": "id", "displayname": "displayname", "planid": "planid", "planname": "planname",
	"kind": "kind", "wireprotocol": "wireprotocol", "contextwindow": "contextwindow",
	"authtype":         "authtype",
	"supportsthinking": "supportsthinking", "isgroup": "isgroup",
}

// UnmarshalJSON reads a model from any spelling of its keys.
func (s *SubscriptionModel) UnmarshalJSON(data []byte) error {
	canonical, err := canonicalFields(data)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(canonical, &fields); err != nil {
		return err
	}
	normalized := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		tag, ok := canonicalModelKeys[key]
		if !ok {
			continue
		}
		normalized[tag] = value
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	type modelAlias SubscriptionModel
	var alias modelAlias
	if err := json.Unmarshal(encoded, &alias); err != nil {
		return err
	}
	*s = SubscriptionModel(alias)
	return nil
}
