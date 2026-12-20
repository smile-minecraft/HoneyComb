package client

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods of the Models.dev provider catalog and the Magpie and
// CC Switch plugins. They extend the control plane without changing any
// earlier method, so a daemon that predates one answers method-not-found.
const (
	// MethodSubscriptionsCatalog lists the built-in and loaded provider catalog.
	MethodSubscriptionsCatalog = "subscriptions.catalog"
	// MethodPluginsMagpieQuotas reads the cached Magpie gateway quotas.
	MethodPluginsMagpieQuotas = "plugins.magpie.quotas"
	// MethodPluginsMagpieStatus probes the Magpie gateway health and model
	// inventory without leaking its key.
	MethodPluginsMagpieStatus = "plugins.magpie.status"
	// MethodPluginsCCSwitchInspect previews a CC Switch data folder with every
	// secret removed.
	MethodPluginsCCSwitchInspect = "plugins.ccswitch.inspect"
	// MethodPluginsCCSwitchImport imports the direct key entries of a CC Switch
	// data folder.
	MethodPluginsCCSwitchImport = "plugins.ccswitch.import"
)

// Auth policies of a subscription plan. The policy names which credential path
// the vendor allows: a direct API key, a dual OAuth-and-ACP track, or an ACP
// only consumer subscription that must never be stored as a direct credential.
const (
	SubscriptionAuthPolicyDirectKey      = "direct_key"
	SubscriptionAuthPolicyOAuthDirectACP = "oauth_direct_and_acp"
	SubscriptionAuthPolicyACPOnly        = "acp_only"
)

// SubscriptionAuthPolicies lists every valid auth policy in display order.
var SubscriptionAuthPolicies = []string{
	SubscriptionAuthPolicyDirectKey,
	SubscriptionAuthPolicyOAuthDirectACP,
	SubscriptionAuthPolicyACPOnly,
}

// IsValidSubscriptionAuthPolicy reports whether policy is one of the three
// auth policies the daemon understands.
func IsValidSubscriptionAuthPolicy(policy string) bool {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case SubscriptionAuthPolicyDirectKey, SubscriptionAuthPolicyOAuthDirectACP, SubscriptionAuthPolicyACPOnly:
		return true
	default:
		return false
	}
}

// SubscriptionCatalogParams filters the provider catalog. Empty filters return
// the whole catalog.
type SubscriptionCatalogParams struct {
	Query      string `json:"query,omitempty"`
	AuthPolicy string `json:"authPolicy,omitempty"`
}

// CatalogModelInfo is one model a catalog provider publishes.
type CatalogModelInfo struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName,omitempty"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
}

// CatalogProviderInfo is one provider of the Models.dev catalog seed.
type CatalogProviderInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	BaseURL      string `json:"baseUrl,omitempty"`
	WireProtocol string `json:"wireProtocol,omitempty"`
	// AuthType and AuthPolicy classify the provider: a subscription or API key
	// classification plus the direct_key, oauth_direct_and_acp or acp_only
	// credential path.
	AuthType   string             `json:"authType,omitempty"`
	AuthPolicy string             `json:"authPolicy,omitempty"`
	Protocols  []string           `json:"protocols,omitempty"`
	Env        []string           `json:"env,omitempty"`
	DocURL     string             `json:"docUrl,omitempty"`
	Models     []CatalogModelInfo `json:"models,omitempty"`
}

// SubscriptionCatalog is the answer of subscriptions.catalog.
type SubscriptionCatalog struct {
	Source    string                `json:"source"`
	Providers []CatalogProviderInfo `json:"providers"`
}

// SubscriptionCatalog lists the providers of the Models.dev catalog, filtered
// by the optional query and auth policy.
func (b *rpcBase) SubscriptionCatalog(ctx context.Context, params SubscriptionCatalogParams) ([]CatalogProviderInfo, error) {
	var payload SubscriptionCatalog
	if err := b.callInto(ctx, MethodSubscriptionsCatalog, params, &payload); err != nil {
		return nil, err
	}
	return payload.Providers, nil
}

// MagpieStatusParams selects the Magpie gateway plan to probe. An empty PlanID
// uses the first enabled Magpie plan.
type MagpieStatusParams struct {
	PlanID string `json:"planId,omitempty"`
}

// MagpieQuotaWindow is one rolling window of a Magpie quota entry.
type MagpieQuotaWindow struct {
	Window    string   `json:"window,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Remaining *float64 `json:"remaining,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	ResetsAt  string   `json:"resetsAt,omitempty"`
	Unlimited bool     `json:"unlimited,omitempty"`
	Display   string   `json:"display,omitempty"`
	Unit      string   `json:"unit,omitempty"`
}

// MagpieQuotaBalance is the prepaid or credit balance of a Magpie quota entry.
type MagpieQuotaBalance struct {
	Amount    *float64 `json:"amount,omitempty"`
	Remaining *float64 `json:"remaining,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Display   string   `json:"display,omitempty"`
	Unlimited bool     `json:"unlimited,omitempty"`
}

// MagpieQuotaEntry is one provider quota the Magpie gateway cached.
type MagpieQuotaEntry struct {
	Provider string              `json:"provider,omitempty"`
	Name     string              `json:"name,omitempty"`
	Plan     string              `json:"plan,omitempty"`
	Kind     string              `json:"kind,omitempty"`
	AsOf     string              `json:"asOf,omitempty"`
	Error    string              `json:"error,omitempty"`
	Windows  []MagpieQuotaWindow `json:"windows,omitempty"`
	Balance  *MagpieQuotaBalance `json:"balance,omitempty"`
}

// MagpieQuotas is the answer of plugins.magpie.quotas. It carries the cached
// quotas the gateway kept, never a credential.
type MagpieQuotas struct {
	PlanID    string             `json:"planId,omitempty"`
	Endpoint  string             `json:"endpoint,omitempty"`
	Reachable bool               `json:"reachable"`
	State     string             `json:"state"`
	Kept      bool               `json:"kept"`
	AsOf      string             `json:"asOf,omitempty"`
	Quotas    []MagpieQuotaEntry `json:"quotas"`
	Error     string             `json:"error,omitempty"`
}

// MagpieStatus is the answer of plugins.magpie.status: the probed gateway
// health, its model and group counts, the cached quota count and the scrubbed
// UI snapshot. It never carries the gateway key.
type MagpieStatus struct {
	PlanID       string                      `json:"planId,omitempty"`
	Endpoint     string                      `json:"endpoint,omitempty"`
	Reachable    bool                        `json:"reachable"`
	State        string                      `json:"state"`
	GatewayName  string                      `json:"gatewayName,omitempty"`
	Version      string                      `json:"version,omitempty"`
	GatewayState string                      `json:"gatewayState,omitempty"`
	KeyHeld      bool                        `json:"keyHeld"`
	ModelCount   int                         `json:"modelCount"`
	GroupCount   int                         `json:"groupCount"`
	QuotaCount   int                         `json:"quotaCount"`
	Error        string                      `json:"error,omitempty"`
	UpdatedAt    time.Time                   `json:"updatedAt,omitempty"`
	Snapshot     *protocol.DeclarativeUINode `json:"snapshot,omitempty"`
}

// MagpieStatus probes the configured Magpie gateway and reports its health,
// model and group counts plus the scrubbed UI snapshot.
func (b *rpcBase) MagpieStatus(ctx context.Context, params MagpieStatusParams) (MagpieStatus, error) {
	var out MagpieStatus
	return out, b.callInto(ctx, MethodPluginsMagpieStatus, params, &out)
}

// MagpieQuotas returns the cached quotas of the configured Magpie gateway.
func (b *rpcBase) MagpieQuotas(ctx context.Context, params MagpieStatusParams) (MagpieQuotas, error) {
	var out MagpieQuotas
	return out, b.callInto(ctx, MethodPluginsMagpieQuotas, params, &out)
}

// CCSwitchInspectParams names the CC Switch data folder to preview. The folder
// is always injected, so the daemon never reads a real home directory on its
// own.
type CCSwitchInspectParams struct {
	ConfigDir string `json:"configDir"`
	HomeDir   string `json:"homeDir,omitempty"`
	Title     string `json:"title,omitempty"`
}

// CCSwitchCandidate is one CC Switch provider the inspect preview reports.
type CCSwitchCandidate struct {
	ID              string `json:"id"`
	ProviderID      string `json:"providerId,omitempty"`
	AppType         string `json:"appType,omitempty"`
	Name            string `json:"name,omitempty"`
	Policy          string `json:"policy,omitempty"`
	Importable      bool   `json:"importable"`
	Category        string `json:"category,omitempty"`
	BaseURL         string `json:"baseUrl,omitempty"`
	MaskedKey       string `json:"maskedKey,omitempty"`
	IsCurrent       bool   `json:"isCurrent,omitempty"`
	InFailoverQueue bool   `json:"inFailoverQueue,omitempty"`
	NeedsSecret     bool   `json:"needsSecret,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Guidance        string `json:"guidance,omitempty"`
}

// CCSwitchCurrentProvider is the provider CC Switch currently uses per tool.
type CCSwitchCurrentProvider struct {
	AppType      string `json:"appType,omitempty"`
	ProviderID   string `json:"providerId,omitempty"`
	ProviderName string `json:"providerName,omitempty"`
	Policy       string `json:"policy,omitempty"`
}

// CCSwitchRow is one key and value row of a snapshot section.
type CCSwitchRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Tone  string `json:"tone,omitempty"`
}

// CCSwitchSection is one scrubbed section of the CC Switch snapshot.
type CCSwitchSection struct {
	ID    string        `json:"id"`
	Title string        `json:"title"`
	Rows  []CCSwitchRow `json:"rows,omitempty"`
}

// CCSwitchSnapshot is the answer of plugins.ccswitch.inspect: the scrubbed
// preview of a CC Switch data folder, its candidates and policy counts.
type CCSwitchSnapshot struct {
	PluginID               string                       `json:"pluginId,omitempty"`
	Title                  string                       `json:"title,omitempty"`
	GeneratedAt            string                       `json:"generatedAt,omitempty"`
	ConfigDir              string                       `json:"configDir,omitempty"`
	TotalProviders         int                          `json:"totalProviders"`
	ImportableCount        int                          `json:"importableCount"`
	OAuthDirectAndACPCount int                          `json:"oauthDirectAndAcpCount"`
	ACPOnlyCount           int                          `json:"acpOnlyCount"`
	FailoverQueueCount     int                          `json:"failoverQueueCount"`
	CurrentProviders       []CCSwitchCurrentProvider    `json:"currentProviders,omitempty"`
	Candidates             []CCSwitchCandidate          `json:"candidates"`
	Sources                []string                     `json:"sources,omitempty"`
	Warnings               []string                     `json:"warnings,omitempty"`
	Sections               []CCSwitchSection            `json:"sections,omitempty"`
	Nodes                  []protocol.DeclarativeUINode `json:"nodes,omitempty"`
}

// CCSwitchImportParams configures plugins.ccswitch.import. IncludeSecrets
// defaults to false, so an import previews and classifies providers without
// reading or storing any plaintext secret.
type CCSwitchImportParams struct {
	ConfigDir      string   `json:"configDir"`
	HomeDir        string   `json:"homeDir,omitempty"`
	IncludeSecrets bool     `json:"includeSecrets,omitempty"`
	Apps           []string `json:"apps,omitempty"`
}

// CCSwitchBundleProvider is one importable bundle provider without its secret.
type CCSwitchBundleProvider struct {
	ID          string `json:"id"`
	ProviderID  string `json:"providerId,omitempty"`
	AppType     string `json:"appType,omitempty"`
	Name        string `json:"name,omitempty"`
	Policy      string `json:"policy,omitempty"`
	BaseURL     string `json:"baseUrl,omitempty"`
	KeySource   string `json:"keySource,omitempty"`
	MaskedKey   string `json:"maskedKey,omitempty"`
	NeedsSecret bool   `json:"needsSecret,omitempty"`
}

// CCSwitchSkippedProvider is one provider the import refused.
type CCSwitchSkippedProvider struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerId,omitempty"`
	AppType    string `json:"appType,omitempty"`
	Name       string `json:"name,omitempty"`
	Policy     string `json:"policy,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Guidance   string `json:"guidance,omitempty"`
}

// CCSwitchImportCounts summarises one CC Switch import.
type CCSwitchImportCounts struct {
	Importable     int `json:"importable"`
	Imported       int `json:"imported"`
	Skipped        int `json:"skipped"`
	NeedsSecret    int `json:"needsSecret"`
	OAuthDirectACP int `json:"oauthDirectAndAcp"`
	ACPOnly        int `json:"acpOnly"`
}

// CCSwitchImportResult is the answer of plugins.ccswitch.import. Only direct
// key providers are stored, and an acp_only subscription is always refused.
type CCSwitchImportResult struct {
	IncludeSecrets bool                      `json:"includeSecrets"`
	Counts         CCSwitchImportCounts      `json:"counts"`
	Providers      []CCSwitchBundleProvider  `json:"providers,omitempty"`
	Skipped        []CCSwitchSkippedProvider `json:"skipped,omitempty"`
	Stored         []SubscriptionPlanInfo    `json:"stored,omitempty"`
}

// CCSwitchInspect previews a CC Switch data folder with every secret removed.
func (b *rpcBase) CCSwitchInspect(ctx context.Context, params CCSwitchInspectParams) (CCSwitchSnapshot, error) {
	if strings.TrimSpace(params.ConfigDir) == "" {
		return CCSwitchSnapshot{}, fmt.Errorf("%w: cc switch config directory is required", ErrInvalidConfig)
	}
	var out CCSwitchSnapshot
	return out, b.callInto(ctx, MethodPluginsCCSwitchInspect, params, &out)
}

// CCSwitchImport imports the direct key entries of a CC Switch data folder.
// It defaults to includeSecrets false, so callers must opt in before any
// credential is stored, and it always refuses an acp_only subscription.
func (b *rpcBase) CCSwitchImport(ctx context.Context, params CCSwitchImportParams) (CCSwitchImportResult, error) {
	if strings.TrimSpace(params.ConfigDir) == "" {
		return CCSwitchImportResult{}, fmt.Errorf("%w: cc switch config directory is required", ErrInvalidConfig)
	}
	var out CCSwitchImportResult
	return out, b.callInto(ctx, MethodPluginsCCSwitchImport, params, &out)
}
