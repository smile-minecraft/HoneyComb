package ccswitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File names inside the CC Switch data directory.
const (
	// SettingsFileName is CC Switch's desktop settings document.
	SettingsFileName = "settings.json"
	// LiveStateFileName records which provider CC Switch last applied.
	LiveStateFileName = "live-state.json"
	// ProvidersFileName is CC Switch's JSON export of provider records.
	ProvidersFileName = "providers.json"
	// DatabaseFileName is CC Switch's SQLite database.
	DatabaseFileName = "cc-switch.db"
)

// Size caps applied to every document this package reads.
const (
	// DefaultMaxFileBytes caps one document unless the caller lowers it.
	DefaultMaxFileBytes int64 = 4 << 20
	// hardMaxFileBytes is the ceiling an injected cap can never exceed.
	hardMaxFileBytes int64 = 64 << 20
)

// DBReader reads provider records out of CC Switch's SQLite database. The
// integration layer injects an implementation backed by a read-only
// modernc.org/sqlite handle, so this package never depends on a SQL driver.
//
// A ReadProviders error is returned to the caller of LoadProviders unchanged:
// callers should only inject a DBReader once the database file exists.
type DBReader interface {
	// ReadProviders returns every provider row stored in dbPath.
	ReadProviders(ctx context.Context, dbPath string) ([]ProviderRecord, error)
}

// DBReaderFunc adapts a function to the DBReader interface.
type DBReaderFunc func(ctx context.Context, dbPath string) ([]ProviderRecord, error)

// ReadProviders implements DBReader.
func (f DBReaderFunc) ReadProviders(ctx context.Context, dbPath string) ([]ProviderRecord, error) {
	return f(ctx, dbPath)
}

// LiveConfigPaths names the downstream config files of the tools CC Switch
// manages. Every path is injectable so no caller and no test ever has to touch
// a real home directory.
type LiveConfigPaths struct {
	// Claude is the Claude Code settings file.
	Claude string
	// Codex is the Codex CLI config file.
	Codex string
	// OpenCode is the OpenCode config file.
	OpenCode string
}

// IsZero reports whether no path was configured.
func (p LiveConfigPaths) IsZero() bool {
	return strings.TrimSpace(p.Claude) == "" &&
		strings.TrimSpace(p.Codex) == "" &&
		strings.TrimSpace(p.OpenCode) == ""
}

// DefaultLiveConfigPaths returns the standard downstream locations under
// homeDir. An empty home directory yields no paths, which keeps live config
// detection switched off instead of guessing at a real home directory.
func DefaultLiveConfigPaths(homeDir string) LiveConfigPaths {
	home := strings.TrimSpace(homeDir)
	if home == "" {
		return LiveConfigPaths{}
	}
	home = filepath.Clean(home)
	return LiveConfigPaths{
		Claude:   filepath.Join(home, ".claude", "settings.json"),
		Codex:    filepath.Join(home, ".codex", "config.toml"),
		OpenCode: filepath.Join(home, ".opencode", "opencode.json"),
	}
}

// liveConfigEntry pairs one app type with the path it is detected at.
type liveConfigEntry struct {
	appType string
	path    string
}

// entries returns the configured paths in a fixed order.
func (p LiveConfigPaths) entries() []liveConfigEntry {
	return []liveConfigEntry{
		{appType: AppClaude, path: strings.TrimSpace(p.Claude)},
		{appType: AppCodex, path: strings.TrimSpace(p.Codex)},
		{appType: AppOpenCode, path: strings.TrimSpace(p.OpenCode)},
	}
}

// LiveConfigState is the read-only detection result of one downstream file.
type LiveConfigState struct {
	// AppType is the tool the file belongs to.
	AppType string `json:"appType"`
	// Path is the injected path that was probed.
	Path string `json:"path"`
	// Exists reports whether the file was found.
	Exists bool `json:"exists"`
	// Bytes is the file size when it exists.
	Bytes int64 `json:"bytes,omitempty"`
	// ModifiedAt is the modification timestamp when it exists.
	ModifiedAt string `json:"modifiedAt,omitempty"`
	// Error records why detection could not answer, such as a denied stat.
	Error string `json:"error,omitempty"`
}

// LiveConfigReport is the detection result of every configured downstream file.
type LiveConfigReport struct {
	// HomeDir is the home directory the default paths were derived from.
	HomeDir string `json:"homeDir,omitempty"`
	// Configured reports whether live config detection was switched on.
	Configured bool `json:"configured"`
	// Configs holds one state per probed file, in app order.
	Configs []LiveConfigState `json:"configs,omitempty"`
	// Present counts the files that exist.
	Present int `json:"present"`
}

// Options configures a Reader. ConfigDir is required and must be absolute; every
// other field has a safe default.
type Options struct {
	// ConfigDir is the CC Switch data directory, usually ~/.cc-switch.
	ConfigDir string
	// HomeDir derives the default downstream config paths. An empty value keeps
	// live config detection switched off.
	HomeDir string
	// DBReader optionally reads cc-switch.db without this package linking SQL.
	DBReader DBReader
	// DBPath overrides the database location. Empty means
	// <ConfigDir>/cc-switch.db.
	DBPath string
	// MaxFileBytes caps one document. Zero means DefaultMaxFileBytes.
	MaxFileBytes int64
	// LiveConfigs overrides the downstream config paths.
	LiveConfigs LiveConfigPaths
}

// Reader reads and validates one CC Switch data directory. It never writes.
type Reader struct {
	configDir    string
	homeDir      string
	dbReader     DBReader
	dbPath       string
	maxFileBytes int64
	liveConfigs  LiveConfigPaths
}

// NewReader validates the injected paths and returns a reader for one CC Switch
// directory. Every path must be absolute, so a relative or empty value fails
// instead of silently resolving against the process working directory.
func NewReader(opts Options) (*Reader, error) {
	configDir := strings.TrimSpace(opts.ConfigDir)
	if configDir == "" {
		return nil, fmt.Errorf("%w: the CC Switch config directory is required", ErrInvalidPath)
	}
	configDir = filepath.Clean(configDir)
	if !filepath.IsAbs(configDir) {
		return nil, fmt.Errorf("%w: config directory %q must be absolute", ErrInvalidPath, opts.ConfigDir)
	}

	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir != "" {
		homeDir = filepath.Clean(homeDir)
		if !filepath.IsAbs(homeDir) {
			return nil, fmt.Errorf("%w: home directory %q must be absolute", ErrInvalidPath, opts.HomeDir)
		}
	}

	dbPath, err := resolveConfigPath(configDir, strings.TrimSpace(opts.DBPath), DatabaseFileName)
	if err != nil {
		return nil, err
	}

	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	if maxBytes > hardMaxFileBytes {
		maxBytes = hardMaxFileBytes
	}

	liveConfigs := opts.LiveConfigs
	if liveConfigs.IsZero() && homeDir != "" {
		liveConfigs = DefaultLiveConfigPaths(homeDir)
	}
	for _, entry := range liveConfigs.entries() {
		if entry.path == "" {
			continue
		}
		cleaned := filepath.Clean(entry.path)
		if !filepath.IsAbs(cleaned) {
			return nil, fmt.Errorf("%w: live config path %q for %s must be absolute",
				ErrInvalidPath, entry.path, entry.appType)
		}
		switch entry.appType {
		case AppClaude:
			liveConfigs.Claude = cleaned
		case AppCodex:
			liveConfigs.Codex = cleaned
		case AppOpenCode:
			liveConfigs.OpenCode = cleaned
		}
	}

	return &Reader{
		configDir:    configDir,
		homeDir:      homeDir,
		dbReader:     opts.DBReader,
		dbPath:       dbPath,
		maxFileBytes: maxBytes,
		liveConfigs:  liveConfigs,
	}, nil
}

// ConfigDir returns the validated CC Switch data directory.
func (r *Reader) ConfigDir() string { return r.configDir }

// DatabasePath returns the resolved cc-switch.db path.
func (r *Reader) DatabasePath() string { return r.dbPath }

// MaxFileBytes returns the size cap applied to every document.
func (r *Reader) MaxFileBytes() int64 { return r.maxFileBytes }

// resolveConfigPath resolves one file entry inside the CC Switch data directory.
// An empty value falls back to defaultName, a bare file name is joined onto the
// directory, and a relative path with separators is refused so the reader can
// never be pointed outside the directory it validated.
func resolveConfigPath(configDir, value, defaultName string) (string, error) {
	if value == "" {
		return filepath.Join(configDir, defaultName), nil
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value), nil
	}
	if strings.ContainsAny(value, "/\\") || value == "." || value == ".." {
		return "", fmt.Errorf("%w: %q must be a bare file name or an absolute path", ErrInvalidPath, value)
	}
	return filepath.Join(configDir, value), nil
}

// readConfigFile reads one document from the CC Switch data directory under the
// configured size cap. Symlinks and non-regular files are refused before a
// single byte is read, so a planted link cannot redirect the read.
func (r *Reader) readConfigFile(name string) ([]byte, error) {
	path := filepath.Join(r.configDir, name)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return nil, fmt.Errorf("ccswitch: inspecting %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s is a symlink", ErrUnsafeFile, path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrUnsafeFile, path)
	}
	if info.Size() > r.maxFileBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, the limit is %d", ErrFileTooLarge, path, info.Size(), r.maxFileBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ccswitch: opening %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, r.maxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ccswitch: reading %s: %w", path, err)
	}
	if int64(len(data)) > r.maxFileBytes {
		return nil, fmt.Errorf("%w: %s grew past the %d byte limit", ErrFileTooLarge, path, r.maxFileBytes)
	}
	return data, nil
}

// LoadSettings decodes settings.json. A missing document yields ErrNotFound and
// a corrupt one yields ErrMalformed.
func (r *Reader) LoadSettings() (*SettingsFile, error) {
	data, err := r.readConfigFile(SettingsFileName)
	if err != nil {
		return nil, err
	}
	var document SettingsFile
	if err := decodeDocument(data, &document, SettingsFileName); err != nil {
		return nil, err
	}
	return &document, nil
}

// LoadLiveState decodes live-state.json.
func (r *Reader) LoadLiveState() (*LiveState, error) {
	data, err := r.readConfigFile(LiveStateFileName)
	if err != nil {
		return nil, err
	}
	var document LiveState
	if err := decodeDocument(data, &document, LiveStateFileName); err != nil {
		return nil, err
	}
	return &document, nil
}

// LoadProviderExport decodes providers.json.
func (r *Reader) LoadProviderExport() ([]ProviderRecord, error) {
	data, err := r.readConfigFile(ProvidersFileName)
	if err != nil {
		return nil, err
	}
	return parseProviderExport(data)
}

// decodeDocument decodes a JSON object document, refusing empty or non-object
// content instead of silently returning zero values.
func decodeDocument(data []byte, target any, name string) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return fmt.Errorf("%w: %s is empty", ErrMalformed, name)
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: %s must contain a JSON object", ErrMalformed, name)
	}
	if err := json.Unmarshal(trimmed, target); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrMalformed, name, err)
	}
	return nil
}

// parseProviderExport accepts the three shapes a CC Switch JSON export takes:
// a bare array of records, an object with a providers list and an optional app
// hint, and an object keyed by app type.
func parseProviderExport(data []byte) ([]ProviderRecord, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: %s is empty", ErrMalformed, ProvidersFileName)
	}
	switch trimmed[0] {
	case '[':
		var list []ProviderRecord
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrMalformed, ProvidersFileName, err)
		}
		return list, nil
	case '{':
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrMalformed, ProvidersFileName, err)
		}
		if rawProviders, ok := probe["providers"]; ok {
			collection := ProviderCollection{}
			if err := collection.UnmarshalJSON(rawProviders); err != nil {
				return nil, fmt.Errorf("%w: %s: %v", ErrMalformed, ProvidersFileName, err)
			}
			appType := ""
			if rawApp, ok := probe["app"]; ok {
				var decoded string
				if err := json.Unmarshal(rawApp, &decoded); err == nil {
					appType = NormalizeAppType(decoded)
				}
			}
			records := collection.Providers
			if appType != "" {
				for i := range records {
					if strings.TrimSpace(records[i].AppType) == "" {
						records[i].AppType = appType
					}
				}
			}
			return records, nil
		}
		apps := make([]string, 0, len(probe))
		for app := range probe {
			apps = append(apps, app)
		}
		sort.Strings(apps)
		records := make([]ProviderRecord, 0, len(apps))
		for _, app := range apps {
			collection := ProviderCollection{}
			if err := collection.UnmarshalJSON(probe[app]); err != nil {
				return nil, fmt.Errorf("%w: %s: %s: %v", ErrMalformed, ProvidersFileName, app, err)
			}
			appType := NormalizeAppType(app)
			for _, record := range collection.Providers {
				if strings.TrimSpace(record.AppType) == "" {
					record.AppType = appType
				}
				if strings.TrimSpace(collection.Current) != "" {
					record.IsCurrent = strings.EqualFold(strings.TrimSpace(record.ID), strings.TrimSpace(collection.Current))
				}
				records = append(records, record)
			}
		}
		sortRecords(records)
		return records, nil
	}
	return nil, fmt.Errorf("%w: %s must contain a JSON object or array", ErrMalformed, ProvidersFileName)
}

// ProviderSet is the merged provider view of one CC Switch directory together
// with the provenance and non-fatal problems of that merge.
type ProviderSet struct {
	// Records are the merged providers in deterministic order.
	Records []ProviderRecord `json:"records"`
	// Sources names the files that contributed at least one record.
	Sources []string `json:"sources"`
	// Warnings records non-fatal gaps such as a missing optional document.
	Warnings []string `json:"warnings,omitempty"`
	// LiveState is the decoded live-state.json, or nil when it was absent.
	LiveState *LiveState `json:"liveState,omitempty"`
}

// LoadProviders merges every source of the CC Switch directory: settings.json,
// providers.json and, when a DBReader was injected, cc-switch.db. Records are
// de-duplicated by app type and provider id, the first source that mentioned a
// provider wins, and live-state.json overrides which provider is current.
//
// A missing settings.json or providers.json is reported as a warning. A corrupt
// document, an unsafe file and a DBReader failure are returned as errors, so a
// damaged directory never looks like an empty one.
func (r *Reader) LoadProviders(ctx context.Context) (*ProviderSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	set := &ProviderSet{Records: []ProviderRecord{}, Sources: []string{}}
	merged := make(map[string]int, 16)

	addSource := func(origin string, records []ProviderRecord) {
		contributed := false
		for _, record := range records {
			appType := NormalizeAppType(record.AppType)
			record.AppType = appType
			id := strings.TrimSpace(record.ID)
			name := strings.TrimSpace(record.Name)
			if id == "" {
				id = name
			}
			if id == "" {
				continue
			}
			record.ID = id
			contributed = true
			key := appType + "\x00" + id
			if index, seen := merged[key]; seen {
				mergeRecord(&set.Records[index], record)
				continue
			}
			merged[key] = len(set.Records)
			set.Records = append(set.Records, record)
		}
		if contributed {
			set.Sources = append(set.Sources, origin)
		}
	}

	settings, err := r.LoadSettings()
	switch {
	case err == nil:
		addSource(SettingsFileName, settings.Records())
	case errors.Is(err, ErrNotFound):
		set.Warnings = append(set.Warnings, SettingsFileName+" was not found in the CC Switch directory")
	default:
		return nil, err
	}

	export, err := r.LoadProviderExport()
	switch {
	case err == nil:
		addSource(ProvidersFileName, export)
	case errors.Is(err, ErrNotFound):
		set.Warnings = append(set.Warnings, ProvidersFileName+" was not found in the CC Switch directory")
	default:
		return nil, err
	}

	if r.dbReader != nil {
		records, err := r.dbReader.ReadProviders(ctx, r.dbPath)
		if err != nil {
			return nil, fmt.Errorf("ccswitch: reading %s: %w", r.dbPath, err)
		}
		addSource(DatabaseFileName, records)
	}

	liveState, err := r.LoadLiveState()
	switch {
	case err == nil:
		set.LiveState = liveState
	case errors.Is(err, ErrNotFound):
	default:
		return nil, err
	}

	applyLiveState(set)
	sortRecords(set.Records)
	return set, nil
}

// mergeRecord fills the fields an earlier source left empty. Presence wins:
// a later source never overrides a value an earlier source already supplied.
func mergeRecord(target *ProviderRecord, incoming ProviderRecord) {
	if strings.TrimSpace(target.Name) == "" {
		target.Name = incoming.Name
	}
	if target.SettingsConfig.IsEmpty() && !incoming.SettingsConfig.IsEmpty() {
		target.SettingsConfig = incoming.SettingsConfig
	}
	if target.WebsiteURL == "" {
		target.WebsiteURL = incoming.WebsiteURL
	}
	if target.Category == "" {
		target.Category = incoming.Category
	}
	if target.CreatedAt == "" {
		target.CreatedAt = incoming.CreatedAt
	}
	if target.Notes == "" {
		target.Notes = incoming.Notes
	}
	if target.Icon == "" {
		target.Icon = incoming.Icon
	}
	if target.IconColor == "" {
		target.IconColor = incoming.IconColor
	}
	if len(target.Meta) == 0 {
		target.Meta = append(json.RawMessage(nil), incoming.Meta...)
	}
	if incoming.IsCurrent {
		target.IsCurrent = true
	}
	if incoming.InFailoverQueue {
		target.InFailoverQueue = true
	}
}

// applyLiveState marks the provider live-state.json names as current for each
// application, and clears the flag on its siblings.
func applyLiveState(set *ProviderSet) {
	if set == nil || set.LiveState == nil {
		return
	}
	apps := make([]string, 0, len(set.LiveState.Apps))
	for app := range set.LiveState.Apps {
		apps = append(apps, app)
	}
	sort.Strings(apps)
	for _, app := range apps {
		state := set.LiveState.Apps[app]
		currentID := strings.TrimSpace(state.ProviderID)
		currentName := strings.TrimSpace(state.ProviderName)
		if currentID == "" && currentName == "" {
			continue
		}
		appType := NormalizeAppType(app)
		for i := range set.Records {
			if set.Records[i].AppType != appType {
				continue
			}
			match := false
			if currentID != "" {
				match = strings.EqualFold(strings.TrimSpace(set.Records[i].ID), currentID)
			} else {
				match = strings.EqualFold(strings.TrimSpace(set.Records[i].Name), currentName)
			}
			set.Records[i].IsCurrent = match
		}
	}
}

// DetectLiveConfigs reports which downstream config files exist. It only stats
// the injected paths: no file content is read, so detection can never leak a
// credential. When live config detection is switched off the report says so
// instead of guessing at a real home directory.
func (r *Reader) DetectLiveConfigs() LiveConfigReport {
	report := LiveConfigReport{HomeDir: r.homeDir}
	if r.liveConfigs.IsZero() {
		return report
	}
	report.Configured = true
	for _, entry := range r.liveConfigs.entries() {
		if entry.path == "" {
			continue
		}
		state := LiveConfigState{AppType: entry.appType, Path: entry.path}
		info, err := os.Stat(entry.path)
		switch {
		case err == nil:
			if info.IsDir() {
				state.Error = "path is a directory, not a config file"
			} else {
				state.Exists = true
				state.Bytes = info.Size()
				state.ModifiedAt = info.ModTime().UTC().Format(time.RFC3339)
				report.Present++
			}
		case errors.Is(err, os.ErrNotExist):
		default:
			state.Error = err.Error()
		}
		report.Configs = append(report.Configs, state)
	}
	return report
}
