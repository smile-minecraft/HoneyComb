package daemonlink

import (
	"context"
	"encoding/json"
	"strings"
)

// Control-plane methods of the Models.dev provider catalog and the Magpie and
// CC Switch plugins. An older daemon answers method-not-found, which the
// settings panel treats as an unsupported surface.
const (
	MethodSubscriptionsCatalog   = "subscriptions.catalog"
	MethodPluginsMagpieStatus    = "plugins.magpie.status"
	MethodPluginsMagpieQuotas    = "plugins.magpie.quotas"
	MethodPluginsCCSwitchInspect = "plugins.ccswitch.inspect"
	MethodPluginsCCSwitchImport  = "plugins.ccswitch.import"
)

// CatalogModel is one model a catalog provider publishes.
type CatalogModel struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName,omitempty"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
}

// CatalogProvider is one provider of the Models.dev catalog.
type CatalogProvider struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Kind         string         `json:"kind,omitempty"`
	BaseURL      string         `json:"baseUrl,omitempty"`
	WireProtocol string         `json:"wireProtocol,omitempty"`
	AuthType     string         `json:"authType,omitempty"`
	AuthPolicy   string         `json:"authPolicy,omitempty"`
	Protocols    []string       `json:"protocols,omitempty"`
	Env          []string       `json:"env,omitempty"`
	DocURL       string         `json:"docUrl,omitempty"`
	Models       []CatalogModel `json:"models,omitempty"`
}

// SubscriptionsCatalog lists the Models.dev provider catalog, filtered by the
// optional query and auth policy.
func (l *Link) SubscriptionsCatalog(ctx context.Context, query, authPolicy string) ([]CatalogProvider, error) {
	params := struct {
		Query      string `json:"query,omitempty"`
		AuthPolicy string `json:"authPolicy,omitempty"`
	}{Query: strings.TrimSpace(query), AuthPolicy: strings.TrimSpace(authPolicy)}
	raw, err := l.roundTrip(ctx, MethodSubscriptionsCatalog, params)
	if err != nil {
		return nil, err
	}
	return decodeList[CatalogProvider](raw, "providers", "catalog", "result")
}

// MagpieStatus reports the probed Magpie gateway health, its model and group
// counts and the cached quota count plus the scrubbed UI snapshot.
type MagpieStatus struct {
	PlanID       string          `json:"planId,omitempty"`
	Endpoint     string          `json:"endpoint,omitempty"`
	Reachable    bool            `json:"reachable"`
	State        string          `json:"state"`
	GatewayName  string          `json:"gatewayName,omitempty"`
	Version      string          `json:"version,omitempty"`
	GatewayState string          `json:"gatewayState,omitempty"`
	KeyHeld      bool            `json:"keyHeld"`
	ModelCount   int             `json:"modelCount"`
	GroupCount   int             `json:"groupCount"`
	QuotaCount   int             `json:"quotaCount"`
	Error        string          `json:"error,omitempty"`
	UpdatedAt    string          `json:"updatedAt,omitempty"`
	Nodes        json.RawMessage `json:"snapshot,omitempty"`
}

// MagpieQuotaWindow is one rolling window of a cached Magpie quota entry.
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

// MagpieQuotaBalance is the balance of a cached Magpie quota entry.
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

// MagpieQuotas is the cached quota view of the Magpie gateway.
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

// MagpieStatus probes the Magpie gateway plan. An empty planID uses the first
// enabled Magpie plan.
func (l *Link) MagpieStatus(ctx context.Context, planID string) (MagpieStatus, error) {
	params := map[string]string{}
	if id := strings.TrimSpace(planID); id != "" {
		params["planId"] = id
	}
	raw, err := l.roundTrip(ctx, MethodPluginsMagpieStatus, params)
	if err != nil {
		return MagpieStatus{}, err
	}
	return decodeObject[MagpieStatus](raw)
}

// MagpieQuotas reads the cached quotas of the Magpie gateway plan.
func (l *Link) MagpieQuotas(ctx context.Context, planID string) (MagpieQuotas, error) {
	params := map[string]string{}
	if id := strings.TrimSpace(planID); id != "" {
		params["planId"] = id
	}
	raw, err := l.roundTrip(ctx, MethodPluginsMagpieQuotas, params)
	if err != nil {
		return MagpieQuotas{}, err
	}
	return decodeObject[MagpieQuotas](raw)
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

// CCSwitchSnapshot is the scrubbed preview of a CC Switch data folder.
type CCSwitchSnapshot struct {
	PluginID               string                    `json:"pluginId,omitempty"`
	Title                  string                    `json:"title,omitempty"`
	GeneratedAt            string                    `json:"generatedAt,omitempty"`
	ConfigDir              string                    `json:"configDir,omitempty"`
	TotalProviders         int                       `json:"totalProviders"`
	ImportableCount        int                       `json:"importableCount"`
	OAuthDirectAndACPCount int                       `json:"oauthDirectAndAcpCount"`
	ACPOnlyCount           int                       `json:"acpOnlyCount"`
	FailoverQueueCount     int                       `json:"failoverQueueCount"`
	CurrentProviders       []CCSwitchCurrentProvider `json:"currentProviders,omitempty"`
	Candidates             []CCSwitchCandidate       `json:"candidates"`
	Sources                []string                  `json:"sources,omitempty"`
	Warnings               []string                  `json:"warnings,omitempty"`
	Sections               []CCSwitchSection         `json:"sections,omitempty"`
	Nodes                  json.RawMessage           `json:"nodes,omitempty"`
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

// CCSwitchSkippedProvider is one provider an import refused.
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

// CCSwitchImportResult is the answer of a CC Switch import. Only direct key
// providers are stored; an acp_only subscription is always refused.
type CCSwitchImportResult struct {
	IncludeSecrets bool                      `json:"includeSecrets"`
	Counts         CCSwitchImportCounts      `json:"counts"`
	Providers      []CCSwitchBundleProvider  `json:"providers,omitempty"`
	Skipped        []CCSwitchSkippedProvider `json:"skipped,omitempty"`
	Stored         []SubscriptionPlan        `json:"stored,omitempty"`
}

// CCSwitchInspect previews a CC Switch data folder. The folder is always
// injected, so the daemon never falls back to a real home directory.
func (l *Link) CCSwitchInspect(ctx context.Context, configDir, homeDir, title string) (CCSwitchSnapshot, error) {
	params := struct {
		ConfigDir string `json:"configDir"`
		HomeDir   string `json:"homeDir,omitempty"`
		Title     string `json:"title,omitempty"`
	}{ConfigDir: strings.TrimSpace(configDir), HomeDir: strings.TrimSpace(homeDir), Title: strings.TrimSpace(title)}
	raw, err := l.roundTrip(ctx, MethodPluginsCCSwitchInspect, params)
	if err != nil {
		return CCSwitchSnapshot{}, err
	}
	return decodeObject[CCSwitchSnapshot](raw)
}

// CCSwitchImportRequest configures a CC Switch import. IncludeSecrets defaults
// to false, so an import previews and classifies providers without storing any
// plaintext secret.
type CCSwitchImportRequest struct {
	ConfigDir      string   `json:"configDir"`
	HomeDir        string   `json:"homeDir,omitempty"`
	IncludeSecrets bool     `json:"includeSecrets,omitempty"`
	Apps           []string `json:"apps,omitempty"`
}

// CCSwitchImport imports the direct key providers of a CC Switch data folder
// as subscription plans.
func (l *Link) CCSwitchImport(ctx context.Context, request CCSwitchImportRequest) (CCSwitchImportResult, error) {
	request.ConfigDir = strings.TrimSpace(request.ConfigDir)
	request.HomeDir = strings.TrimSpace(request.HomeDir)
	raw, err := l.roundTrip(ctx, MethodPluginsCCSwitchImport, request)
	if err != nil {
		return CCSwitchImportResult{}, err
	}
	return decodeObject[CCSwitchImportResult](raw)
}
