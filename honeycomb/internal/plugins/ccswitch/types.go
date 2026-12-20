// Package ccswitch implements HoneyComb's native CC Switch plugin. It reads the
// data directory CC Switch (github.com/farion1231/cc-switch) keeps for each
// tool, normalises the provider records found there, classifies every provider
// against HoneyComb's subscription policy, and renders a declarative UI
// snapshot that never carries credential material.
//
// The package depends on the Go standard library only. Reading CC Switch's
// SQLite database is deliberately left behind the DBReader interface so the
// integration layer can inject a read-only modernc.org/sqlite implementation
// without this package taking a driver dependency.
package ccswitch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Sentinel errors returned by this package. Callers compare with errors.Is.
var (
	// ErrInvalidPath reports an injection such as a relative or empty
	// configuration directory.
	ErrInvalidPath = errors.New("ccswitch: invalid path")
	// ErrUnsafeFile reports a symlink or non-regular entry inside the CC Switch
	// data directory.
	ErrUnsafeFile = errors.New("ccswitch: unsafe file")
	// ErrFileTooLarge reports a document larger than the configured size cap.
	ErrFileTooLarge = errors.New("ccswitch: file exceeds size limit")
	// ErrMalformed reports a document that is not valid JSON of the expected
	// shape.
	ErrMalformed = errors.New("ccswitch: malformed document")
	// ErrNotFound reports a missing optional document.
	ErrNotFound = errors.New("ccswitch: document not found")
)

// Application types CC Switch manages. The strings match the app_type values
// stored in CC Switch's own records.
const (
	// AppClaude is the Claude Code tool.
	AppClaude = "claude"
	// AppCodex is the OpenAI Codex CLI.
	AppCodex = "codex"
	// AppGemini is the Gemini CLI.
	AppGemini = "gemini"
	// AppOpenCode is the OpenCode tool.
	AppOpenCode = "opencode"
	// AppOpenClaw is the OpenClaw tool.
	AppOpenClaw = "openclaw"
	// AppUnknown collects every unrecognised app type.
	AppUnknown = "unknown"
)

// NormalizeAppType lowercases and trims an app type and folds the aliases CC
// Switch versions have used onto their canonical name. Anything empty becomes
// AppUnknown so an unclassified provider can never be mistaken for a supported
// tool.
func NormalizeAppType(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	normalized = strings.NewReplacer("-", "_", " ", "_", "/", "_").Replace(normalized)
	switch normalized {
	case "", "unknown":
		return AppUnknown
	case "claude", "claude_code", "claude_code_cli", "claude_code_acp", "anthropic":
		return AppClaude
	case "codex", "codex_cli", "openai":
		return AppCodex
	case "gemini", "gemini_cli":
		return AppGemini
	case "opencode", "open_code":
		return AppOpenCode
	case "openclaw", "open_claw":
		return AppOpenClaw
	}
	return normalized
}

// KnownAppTypes returns the app types CC Switch manages, in display order.
func KnownAppTypes() []string {
	return []string{AppClaude, AppCodex, AppGemini, AppOpenCode, AppOpenClaw}
}

// SettingsConfig is the settings_config payload of a CC Switch provider. Some
// CC Switch versions store it as a JSON object and others as an escaped JSON
// string, so the type accepts both and always exposes a JSON object.
type SettingsConfig struct {
	raw json.RawMessage
}

// SettingsConfigFrom encodes any value into a SettingsConfig.
func SettingsConfigFrom(value any) (SettingsConfig, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return SettingsConfig{}, fmt.Errorf("ccswitch: encoding settings_config: %w", err)
	}
	config := SettingsConfig{}
	if err := config.UnmarshalJSON(encoded); err != nil {
		return SettingsConfig{}, err
	}
	return config, nil
}

// UnmarshalJSON accepts an inline JSON object, a JSON string holding JSON, or
// null.
func (s *SettingsConfig) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		s.raw = nil
		return nil
	}
	if trimmed[0] == '"' {
		var encoded string
		if err := json.Unmarshal(trimmed, &encoded); err != nil {
			return fmt.Errorf("ccswitch: settings_config must be a JSON object or a JSON string: %w", err)
		}
		s.raw = normaliseEmbeddedJSON(encoded)
		return nil
	}
	if trimmed[0] != '{' {
		return errors.New("ccswitch: settings_config must be a JSON object or a JSON string")
	}
	if !json.Valid(trimmed) {
		return errors.New("ccswitch: settings_config is not valid JSON")
	}
	s.raw = append(json.RawMessage(nil), trimmed...)
	return nil
}

// MarshalJSON writes the normalised payload back out.
func (s SettingsConfig) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return []byte("null"), nil
	}
	return append([]byte(nil), s.raw...), nil
}

// Raw returns a copy of the normalised JSON payload.
func (s SettingsConfig) Raw() json.RawMessage {
	return append(json.RawMessage(nil), s.raw...)
}

// Map decodes the payload into a generic object. A payload that is missing,
// null, or not an object yields nil so callers can treat it as empty.
func (s SettingsConfig) Map() map[string]any {
	return objectFromRaw(s.raw)
}

// IsEmpty reports whether the provider declared no settings at all.
func (s SettingsConfig) IsEmpty() bool {
	trimmed := bytes.TrimSpace(s.raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}"))
}

// normaliseEmbeddedJSON turns a JSON string payload into the JSON it encodes,
// falling back to a JSON string literal when the payload is not JSON at all.
func normaliseEmbeddedJSON(encoded string) json.RawMessage {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	quoted, err := json.Marshal(encoded)
	if err != nil {
		return nil
	}
	return json.RawMessage(quoted)
}

// objectFromRaw decodes a JSON object that may itself be stored as a JSON
// string. Anything else decodes to nil.
func objectFromRaw(raw json.RawMessage) map[string]any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var encoded string
		if err := json.Unmarshal(trimmed, &encoded); err != nil {
			return nil
		}
		trimmed = bytes.TrimSpace(normaliseEmbeddedJSON(encoded))
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return nil
	}
	return decoded
}

// ProviderRecord mirrors one CC Switch provider row. The JSON names match the
// keys farion1231/cc-switch stores in cc-switch.db and in its JSON exports.
type ProviderRecord struct {
	// ID is the provider identifier inside CC Switch.
	ID string `json:"id"`
	// AppType names the tool the provider belongs to, such as claude or codex.
	AppType string `json:"app_type"`
	// Name is the operator-visible provider name.
	Name string `json:"name"`
	// SettingsConfig is the tool configuration CC Switch writes for the provider.
	SettingsConfig SettingsConfig `json:"settings_config,omitempty"`
	// WebsiteURL links the provider dashboard.
	WebsiteURL string `json:"website_url,omitempty"`
	// Category is the CC Switch category such as official or third_party.
	Category string `json:"category,omitempty"`
	// CreatedAt is the creation timestamp CC Switch recorded.
	CreatedAt string `json:"created_at,omitempty"`
	// SortIndex orders providers inside one application.
	SortIndex int `json:"sort_index,omitempty"`
	// Notes carries the operator's own remarks.
	Notes string `json:"notes,omitempty"`
	// Icon is the icon name CC Switch displays.
	Icon string `json:"icon,omitempty"`
	// IconColor is the icon tint CC Switch displays.
	IconColor string `json:"icon_color,omitempty"`
	// Meta carries CC Switch bookkeeping such as the custom endpoint.
	Meta json.RawMessage `json:"meta,omitempty"`
	// IsCurrent marks the provider CC Switch currently applies.
	IsCurrent bool `json:"is_current,omitempty"`
	// InFailoverQueue marks a provider CC Switch may fall back to.
	InFailoverQueue bool `json:"in_failover_queue,omitempty"`
}

// Settings returns the decoded settings object, or nil when the record carries
// no object payload.
func (p ProviderRecord) Settings() map[string]any {
	return p.SettingsConfig.Map()
}

// MetaMap returns the decoded meta object, or nil.
func (p ProviderRecord) MetaMap() map[string]any {
	return objectFromRaw(p.Meta)
}

// NormalizedName returns the display name, falling back to the provider id.
func (p ProviderRecord) NormalizedName() string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return strings.TrimSpace(p.ID)
}

// ProviderCollection holds the providers CC Switch stored for one application.
// CC Switch has written the collection as a bare array, as an object with a
// providers list and a current pointer, and as a map keyed by provider id, so
// the type accepts all three.
type ProviderCollection struct {
	// Current is the provider id CC Switch considers active.
	Current string `json:"current,omitempty"`
	// Providers are the decoded records in a deterministic order.
	Providers []ProviderRecord `json:"providers"`
}

// UnmarshalJSON decodes any of the three collection shapes.
func (c *ProviderCollection) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = ProviderCollection{}
		return nil
	}
	switch trimmed[0] {
	case '[':
		var list []ProviderRecord
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return fmt.Errorf("ccswitch: providers array: %w", err)
		}
		sortRecords(list)
		*c = ProviderCollection{Providers: list}
		return nil
	case '{':
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return fmt.Errorf("ccswitch: providers object: %w", err)
		}
		if nested, ok := probe["providers"]; ok {
			current := ""
			if rawCurrent, ok := probe["current"]; ok {
				var decoded string
				if err := json.Unmarshal(rawCurrent, &decoded); err == nil {
					current = decoded
				}
			}
			inner := ProviderCollection{}
			if err := inner.UnmarshalJSON(nested); err != nil {
				return err
			}
			if inner.Current == "" {
				inner.Current = current
			}
			*c = inner
			return nil
		}
		keys := make([]string, 0, len(probe))
		for key := range probe {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		records := make([]ProviderRecord, 0, len(keys))
		for _, key := range keys {
			var record ProviderRecord
			if err := json.Unmarshal(probe[key], &record); err != nil {
				return fmt.Errorf("ccswitch: provider %q: %w", key, err)
			}
			if strings.TrimSpace(record.ID) == "" {
				record.ID = key
			}
			records = append(records, record)
		}
		sortRecords(records)
		*c = ProviderCollection{Providers: records}
		return nil
	}
	return errors.New("ccswitch: providers must be a JSON array or object")
}

// SettingsFile mirrors CC Switch's settings.json: the desktop settings store
// that lists providers per application.
type SettingsFile struct {
	// SchemaVersion is the document version CC Switch wrote.
	SchemaVersion int `json:"schema_version,omitempty"`
	// Language is the UI language CC Switch stored.
	Language string `json:"language,omitempty"`
	// Theme is the UI theme CC Switch stored.
	Theme string `json:"theme,omitempty"`
	// Current maps an app type to the provider id CC Switch considers active.
	Current map[string]string `json:"current,omitempty"`
	// Providers maps an app type to the providers of that application.
	Providers map[string]ProviderCollection `json:"providers,omitempty"`
}

// Records flattens every provider collection into one slice, stamping the app
// type and the currently applied provider.
func (s *SettingsFile) Records() []ProviderRecord {
	if s == nil {
		return nil
	}
	apps := make([]string, 0, len(s.Providers))
	for app := range s.Providers {
		apps = append(apps, app)
	}
	sort.Strings(apps)
	records := make([]ProviderRecord, 0, len(apps))
	for _, app := range apps {
		collection := s.Providers[app]
		appType := NormalizeAppType(app)
		current := strings.TrimSpace(collection.Current)
		if current == "" && s.Current != nil {
			current = strings.TrimSpace(s.Current[app])
		}
		for _, record := range collection.Providers {
			if strings.TrimSpace(record.AppType) == "" {
				record.AppType = appType
			} else {
				record.AppType = NormalizeAppType(record.AppType)
			}
			if current != "" {
				record.IsCurrent = strings.EqualFold(strings.TrimSpace(record.ID), current)
			}
			records = append(records, record)
		}
	}
	sortRecords(records)
	return records
}

// LiveAppState mirrors the live-state entry of one application.
type LiveAppState struct {
	// ProviderID is the provider CC Switch last applied for the application.
	ProviderID string `json:"provider_id,omitempty"`
	// ProviderName is the recorded display name of that provider.
	ProviderName string `json:"provider_name,omitempty"`
	// ConfigPath is the tool config file CC Switch wrote.
	ConfigPath string `json:"config_path,omitempty"`
	// AppliedAt is the timestamp of the last switch.
	AppliedAt string `json:"applied_at,omitempty"`
	// TempMode reports whether CC Switch applied a temporary provider.
	TempMode bool `json:"temp_mode,omitempty"`
}

// LiveState mirrors CC Switch's live-state.json: the per-application record of
// what was last written to a tool's live configuration.
type LiveState struct {
	// SchemaVersion is the document version CC Switch wrote.
	SchemaVersion int `json:"schema_version,omitempty"`
	// UpdatedAt is the timestamp of the last live-state write.
	UpdatedAt string `json:"updated_at,omitempty"`
	// Apps maps an app type to its live state.
	Apps map[string]LiveAppState `json:"apps,omitempty"`
}

// CurrentProviderID returns the provider id CC Switch last applied for one app.
func (l *LiveState) CurrentProviderID(appType string) string {
	if l == nil {
		return ""
	}
	wanted := NormalizeAppType(appType)
	for app, state := range l.Apps {
		if NormalizeAppType(app) == wanted {
			return strings.TrimSpace(state.ProviderID)
		}
	}
	return ""
}

// sortRecords orders records deterministically: by app type, then sort index,
// then name, then id. CC Switch stores providers in unordered maps, so a stable
// order is what keeps snapshots and tests reproducible.
func sortRecords(records []ProviderRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		left, right := records[i], records[j]
		if left.AppType != right.AppType {
			return left.AppType < right.AppType
		}
		if left.SortIndex != right.SortIndex {
			return left.SortIndex < right.SortIndex
		}
		if left.NormalizedName() != right.NormalizedName() {
			return left.NormalizedName() < right.NormalizedName()
		}
		return left.ID < right.ID
	})
}
