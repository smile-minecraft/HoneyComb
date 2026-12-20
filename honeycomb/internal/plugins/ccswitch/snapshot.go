package ccswitch

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// PluginID is the plugin id of this package, matching plugin.toml.
const PluginID = "cc-switch"

// maxSnapshotRows caps how many rows one declarative section renders, so a huge
// CC Switch directory can never blow the declarative UI node budget.
const maxSnapshotRows = 64

// SnapshotOptions tunes one surface snapshot.
type SnapshotOptions struct {
	// Title is the snapshot heading.
	Title string
	// ConfigDir is the CC Switch directory the snapshot was built from.
	ConfigDir string
	// GeneratedAt stamps the snapshot. Zero means the current UTC time.
	GeneratedAt time.Time
}

// CurrentProvider describes the provider one tool currently uses.
type CurrentProvider struct {
	// AppType is the tool the provider belongs to.
	AppType string `json:"appType"`
	// ProviderID is the provider id CC Switch currently applies.
	ProviderID string `json:"providerId,omitempty"`
	// Name is the operator-visible provider name.
	Name string `json:"name,omitempty"`
	// Policy is the subscription policy of the current provider.
	Policy AuthPolicy `json:"policy,omitempty"`
	// HasProvider reports whether a current provider was found.
	HasProvider bool `json:"hasProvider"`
}

// SnapshotRow is one declarative label and value row.
type SnapshotRow struct {
	// Label is the row label.
	Label string `json:"label"`
	// Value is the row value. It never contains credential material.
	Value string `json:"value"`
	// Tone is one of neutral, ok, warn or danger.
	Tone string `json:"tone,omitempty"`
}

// SnapshotSection groups rows under one heading.
type SnapshotSection struct {
	// ID is the stable section id.
	ID string `json:"id"`
	// Title is the section heading.
	Title string `json:"title"`
	// Rows are the section rows in display order.
	Rows []SnapshotRow `json:"rows"`
}

// SurfaceSnapshot is the declarative UI summary of one CC Switch directory. It
// carries no credential material: every candidate it holds has its secret
// stripped, and every row is derived from counts, names and masked keys only.
type SurfaceSnapshot struct {
	// PluginID is the plugin that produced the snapshot.
	PluginID string `json:"pluginId"`
	// Title is the snapshot heading.
	Title string `json:"title"`
	// GeneratedAt is the snapshot timestamp.
	GeneratedAt string `json:"generatedAt"`
	// ConfigDir is the CC Switch directory the snapshot was built from.
	ConfigDir string `json:"configDir,omitempty"`
	// TotalProviders counts every provider in the directory.
	TotalProviders int `json:"totalProviders"`
	// ImportableCount counts direct_key providers.
	ImportableCount int `json:"importableCount"`
	// OAuthDirectAndACPCount counts oauth_direct_and_acp providers.
	OAuthDirectAndACPCount int `json:"oauthDirectAndAcpCount"`
	// ACPOnlyCount counts acp_only providers.
	ACPOnlyCount int `json:"acpOnlyCount"`
	// FailoverQueueCount counts providers in the CC Switch failover queue.
	FailoverQueueCount int `json:"failoverQueueCount"`
	// CurrentProviders lists the provider each tool currently uses.
	CurrentProviders []CurrentProvider `json:"currentProviders"`
	// LiveConfigs is the read-only downstream config detection result.
	LiveConfigs LiveConfigReport `json:"liveConfigs"`
	// LiveConfigsPresent counts the downstream config files that exist.
	LiveConfigsPresent int `json:"liveConfigsPresent"`
	// Sources names the CC Switch files that contributed providers.
	Sources []string `json:"sources,omitempty"`
	// Warnings records non-fatal gaps such as a missing optional document.
	Warnings []string `json:"warnings,omitempty"`
	// Candidates are the secret-free import candidates in deterministic order.
	Candidates []ImportCandidate `json:"candidates"`
	// Sections are the declarative label and value rows of the snapshot.
	Sections []SnapshotSection `json:"sections"`
	// Nodes is the declarative UI tree the plugin surface renders.
	Nodes []protocol.DeclarativeUINode `json:"nodes"`
}

// BuildSurfaceSnapshot renders the declarative UI summary of one CC Switch
// directory. It reads nothing: the provider set and the live config report are
// supplied by the caller, and every credential is stripped before the snapshot
// is returned.
func BuildSurfaceSnapshot(set *ProviderSet, report LiveConfigReport, opts SnapshotOptions) SurfaceSnapshot {
	generated := opts.GeneratedAt
	if generated.IsZero() {
		generated = time.Now().UTC()
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = "CC Switch"
	}
	snapshot := SurfaceSnapshot{
		PluginID:           PluginID,
		Title:              title,
		GeneratedAt:        generated.UTC().Format(time.RFC3339),
		ConfigDir:          strings.TrimSpace(opts.ConfigDir),
		LiveConfigs:        report,
		LiveConfigsPresent: report.Present,
		CurrentProviders:   []CurrentProvider{},
		Candidates:         []ImportCandidate{},
		Sections:           []SnapshotSection{},
		Nodes:              []protocol.DeclarativeUINode{},
	}

	warnings := []string{}
	sources := []string{}
	if set != nil {
		warnings = append(warnings, set.Warnings...)
		sources = append(sources, set.Sources...)

		records := set.Records
		candidates := make([]ImportCandidate, 0, len(records))
		for _, record := range records {
			candidate := Convert(record)
			// The snapshot never needs the plaintext credential.
			candidate.secret = ""
			candidates = append(candidates, candidate)
			switch candidate.Policy {
			case AuthPolicyDirectKey:
				snapshot.ImportableCount++
			case AuthPolicyOAuthDirectAndACP:
				snapshot.OAuthDirectAndACPCount++
			default:
				snapshot.ACPOnlyCount++
			}
			if record.InFailoverQueue {
				snapshot.FailoverQueueCount++
			}
		}
		snapshot.TotalProviders = len(records)
		snapshot.Candidates = candidates
		snapshot.CurrentProviders = currentProviders(records)
	}
	snapshot.Sources = sources
	snapshot.Warnings = warnings
	snapshot.Sections = buildSections(snapshot)
	snapshot.Nodes = buildNodes(snapshot)
	return snapshot
}

// currentProviders lists the current provider of every tool, in display order.
func currentProviders(records []ProviderRecord) []CurrentProvider {
	current := make(map[string]ProviderRecord, len(records))
	appTypes := make(map[string]struct{}, len(records))
	for _, record := range records {
		appType := NormalizeAppType(record.AppType)
		appTypes[appType] = struct{}{}
		if record.IsCurrent {
			// Records are already sorted, so the first current record wins.
			if _, seen := current[appType]; !seen {
				current[appType] = record
			}
		}
	}

	ordered := make([]string, 0, len(appTypes))
	seen := make(map[string]struct{}, len(appTypes))
	for _, appType := range KnownAppTypes() {
		if _, ok := appTypes[appType]; ok {
			ordered = append(ordered, appType)
			seen[appType] = struct{}{}
		}
	}
	extras := make([]string, 0, len(appTypes))
	for appType := range appTypes {
		if _, ok := seen[appType]; !ok {
			extras = append(extras, appType)
		}
	}
	sort.Strings(extras)
	ordered = append(ordered, extras...)

	providers := make([]CurrentProvider, 0, len(ordered))
	for _, appType := range ordered {
		entry := CurrentProvider{AppType: appType}
		if record, ok := current[appType]; ok {
			entry.ProviderID = record.ID
			entry.Name = record.NormalizedName()
			entry.Policy = Classify(record).Policy
			entry.HasProvider = true
		}
		providers = append(providers, entry)
	}
	return providers
}

// buildSections renders the label and value rows of one snapshot.
func buildSections(snapshot SurfaceSnapshot) []SnapshotSection {
	providerRows := []SnapshotRow{
		{Label: "Providers", Value: fmt.Sprintf("%d", snapshot.TotalProviders)},
		{Label: "Direct API key", Value: fmt.Sprintf("%d", snapshot.ImportableCount), Tone: "ok"},
		{Label: "Subscription with direct access", Value: fmt.Sprintf("%d", snapshot.OAuthDirectAndACPCount)},
		{Label: "ACP only", Value: fmt.Sprintf("%d", snapshot.ACPOnlyCount), Tone: "warn"},
		{Label: "Failover queue", Value: fmt.Sprintf("%d", snapshot.FailoverQueueCount)},
	}

	currentRows := make([]SnapshotRow, 0, len(snapshot.CurrentProviders))
	for _, provider := range snapshot.CurrentProviders {
		value := "none"
		tone := ""
		if provider.HasProvider {
			value = provider.Name + " (policy " + string(provider.Policy) + ")"
		} else {
			tone = "warn"
		}
		currentRows = append(currentRows, SnapshotRow{
			Label: displayAppType(provider.AppType),
			Value: value,
			Tone:  tone,
		})
	}

	liveRows := make([]SnapshotRow, 0, len(snapshot.LiveConfigs.Configs)+1)
	if !snapshot.LiveConfigs.Configured {
		liveRows = append(liveRows, SnapshotRow{
			Label: "Live config detection",
			Value: "not configured",
			Tone:  "warn",
		})
	} else {
		for _, config := range snapshot.LiveConfigs.Configs {
			value := "missing"
			tone := ""
			switch {
			case config.Exists:
				value = fmt.Sprintf("present (%d bytes)", config.Bytes)
				tone = "ok"
			case config.Error != "":
				value = "unreadable"
				tone = "danger"
			}
			liveRows = append(liveRows, SnapshotRow{
				Label: displayAppType(config.AppType),
				Value: value,
				Tone:  tone,
			})
		}
	}

	providerList := make([]SnapshotRow, 0, len(snapshot.Candidates))
	for _, candidate := range snapshot.Candidates {
		providerList = append(providerList, SnapshotRow{
			Label: candidate.AppType + "/" + candidate.ProviderID,
			Value: candidate.Name + " (policy " + string(candidate.Policy) + ")",
			Tone:  policyTone(candidate.Policy),
		})
	}

	sections := []SnapshotSection{
		{ID: "summary", Title: "Summary", Rows: providerRows},
		{ID: "current", Title: "Current providers", Rows: currentRows},
		{ID: "live-configs", Title: "Live configs", Rows: liveRows},
		{ID: "providers", Title: "Providers", Rows: providerList},
	}
	if len(snapshot.Warnings) > 0 {
		warningRows := make([]SnapshotRow, 0, len(snapshot.Warnings))
		for _, warning := range snapshot.Warnings {
			warningRows = append(warningRows, SnapshotRow{Label: "Notice", Value: warning, Tone: "warn"})
		}
		sections = append(sections, SnapshotSection{ID: "warnings", Title: "Notices", Rows: warningRows})
	}
	return sections
}

// buildNodes renders the declarative UI tree of one snapshot. Every node is a
// stack, list or badge with plain text, so the tree satisfies the host UI
// contract without any markup, script or emoji.
func buildNodes(snapshot SurfaceSnapshot) []protocol.DeclarativeUINode {
	props := json.RawMessage(`{"pluginId":"` + PluginID + `"}`)
	root := protocol.DeclarativeUINode{
		ID:    PluginID + ".snapshot",
		Type:  protocol.UINodeStack,
		Props: props,
		Children: []protocol.DeclarativeUINode{
			{
				ID:   PluginID + ".counts",
				Type: protocol.UINodeBadge,
				Text: fmt.Sprintf("providers %d / importable %d / acp only %d",
					snapshot.TotalProviders, snapshot.ImportableCount, snapshot.ACPOnlyCount),
			},
		},
	}

	providerNodes := make([]protocol.DeclarativeUINode, 0, len(snapshot.Candidates))
	for index, candidate := range snapshot.Candidates {
		if index >= maxSnapshotRows {
			providerNodes = append(providerNodes, protocol.DeclarativeUINode{
				ID:   fmt.Sprintf("%s.providers.more", PluginID),
				Type: protocol.UINodeBadge,
				Text: fmt.Sprintf("and %d more providers", len(snapshot.Candidates)-index),
			})
			break
		}
		providerNodes = append(providerNodes, protocol.DeclarativeUINode{
			ID:   fmt.Sprintf("%s.providers.%d", PluginID, index),
			Type: protocol.UINodeBadge,
			Text: candidate.Summary(),
		})
	}
	if len(providerNodes) > 0 {
		root.Children = append(root.Children, protocol.DeclarativeUINode{
			ID:       PluginID + ".providers",
			Type:     protocol.UINodeList,
			Children: providerNodes,
		})
	}

	liveNodes := make([]protocol.DeclarativeUINode, 0, len(snapshot.LiveConfigs.Configs))
	for index, config := range snapshot.LiveConfigs.Configs {
		state := "missing"
		if config.Exists {
			state = "present"
		} else if config.Error != "" {
			state = "unreadable"
		}
		liveNodes = append(liveNodes, protocol.DeclarativeUINode{
			ID:   fmt.Sprintf("%s.live.%d", PluginID, index),
			Type: protocol.UINodeBadge,
			Text: fmt.Sprintf("%s live config: %s", config.AppType, state),
		})
	}
	if len(liveNodes) > 0 {
		root.Children = append(root.Children, protocol.DeclarativeUINode{
			ID:       PluginID + ".live-configs",
			Type:     protocol.UINodeList,
			Children: liveNodes,
		})
	}

	warningNodes := make([]protocol.DeclarativeUINode, 0, len(snapshot.Warnings))
	for index, warning := range snapshot.Warnings {
		if index >= maxSnapshotRows {
			break
		}
		warningNodes = append(warningNodes, protocol.DeclarativeUINode{
			ID:   fmt.Sprintf("%s.warning.%d", PluginID, index),
			Type: protocol.UINodeBadge,
			Text: warning,
		})
	}
	if len(warningNodes) > 0 {
		root.Children = append(root.Children, protocol.DeclarativeUINode{
			ID:       PluginID + ".warnings",
			Type:     protocol.UINodeList,
			Children: warningNodes,
		})
	}

	return []protocol.DeclarativeUINode{root}
}

// policyTone maps a policy to a declarative row tone.
func policyTone(policy AuthPolicy) string {
	switch policy {
	case AuthPolicyDirectKey:
		return "ok"
	case AuthPolicyOAuthDirectAndACP:
		return "neutral"
	default:
		return "warn"
	}
}

// displayAppType renders an app type for a UI label.
func displayAppType(appType string) string {
	switch NormalizeAppType(appType) {
	case AppClaude:
		return "Claude Code"
	case AppCodex:
		return "Codex CLI"
	case AppGemini:
		return "Gemini CLI"
	case AppOpenCode:
		return "OpenCode"
	case AppOpenClaw:
		return "OpenClaw"
	default:
		return appType
	}
}

// Inspect runs one complete read-only pass over the configured CC Switch
// directory: it loads the provider set, detects the downstream live configs and
// renders the declarative snapshot in one call.
func (r *Reader) Inspect(ctx context.Context, opts SnapshotOptions) (SurfaceSnapshot, error) {
	set, err := r.LoadProviders(ctx)
	if err != nil {
		return SurfaceSnapshot{}, err
	}
	if strings.TrimSpace(opts.ConfigDir) == "" {
		opts.ConfigDir = r.configDir
	}
	return BuildSurfaceSnapshot(set, r.DetectLiveConfigs(), opts), nil
}
