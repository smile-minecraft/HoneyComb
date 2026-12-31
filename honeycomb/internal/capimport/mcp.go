package capimport

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// MCPServerPreview is the masked, serializable view of one imported MCP
// server. It is the only part of a candidate that is ever serialized.
type MCPServerPreview struct {
	// Name is the server name as declared in the source.
	Name string `json:"name"`
	// Command and Args describe a stdio server.
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	// URL describes a streamable HTTP server.
	URL string `json:"url,omitempty"`
	// Env and Headers are masked: every credential value is replaced by
	// MaskedValue and its key is listed in SecretEnvKeys or SecretHeaderKeys.
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Scopes and ReadOnly are HoneyComb specific. They are preserved for
	// capabilities.toml and read from foreign files only when present.
	Scopes   []string `json:"scopes,omitempty"`
	ReadOnly bool     `json:"readOnly"`
	// SecretEnvKeys and SecretHeaderKeys name the masked keys in sorted order.
	SecretEnvKeys    []string `json:"secretEnvKeys,omitempty"`
	SecretHeaderKeys []string `json:"secretHeaderKeys,omitempty"`
	// SecretArgIndexes names the positions of Args that hold a credential. The
	// argument at such a position is MaskedValue, never the raw text.
	SecretArgIndexes []int `json:"secretArgIndexes,omitempty"`
	// SecretURL reports that URL carries a credential in its userinfo or its
	// query and is therefore the masked form.
	SecretURL bool `json:"secretUrl,omitempty"`
	// BearerTokenEnvVar is a Codex bearer_token_env_var: the name of the
	// environment variable that holds the token at runtime. It is a variable
	// name, not a secret value.
	BearerTokenEnvVar string `json:"bearerTokenEnvVar,omitempty"`
	// Source records where the entry was read from.
	Source SourceRef `json:"source"`
	// Status reports whether the entry can be applied.
	Status Status `json:"status"`
	// Problem explains StatusInvalid.
	Problem string `json:"problem,omitempty"`
}

// Spec returns the protocol spec described by the preview. Values listed in
// SecretEnvKeys and SecretHeaderKeys are the MaskedValue placeholder, so the
// result is safe to display and to validate but must never be persisted as the
// live configuration: apply time code fills those keys from Secrets.
func (p MCPServerPreview) Spec() protocol.MCPServerSpec {
	return protocol.MCPServerSpec{
		Name:     p.Name,
		Command:  p.Command,
		Args:     copyStrings(p.Args),
		URL:      p.URL,
		Env:      copyStringMap(p.Env),
		Scopes:   copyStrings(p.Scopes),
		ReadOnly: p.ReadOnly,
		Headers:  copyStringMap(p.Headers),
	}
}

// CandidateSecrets carries the raw credential values captured during a
// read-only scan. Apply time code moves them into the secret store instead of
// writing them into a capabilities file. The values are never serialized: every
// field is tagged "-" and MarshalJSON always yields an empty object, so an
// accidental json.Marshal of a candidate or of a whole report cannot leak a
// secret.
type CandidateSecrets struct {
	// Env holds the raw values of SecretEnvKeys.
	Env map[string]string `json:"-"`
	// Headers holds the raw values of SecretHeaderKeys.
	Headers map[string]string `json:"-"`
	// Args holds the raw argument of every position named by SecretArgIndexes,
	// keyed by the decimal index of that position.
	Args map[string]string `json:"-"`
	// URL holds the raw URL when the preview carries the masked one.
	URL string `json:"-"`
}

// MarshalJSON always emits an empty object so a secret value can never leak
// through an accidental serialization.
func (CandidateSecrets) MarshalJSON() ([]byte, error) { return []byte("{}"), nil }

// Empty reports whether no raw secret was captured.
func (s CandidateSecrets) Empty() bool {
	return len(s.Env) == 0 && len(s.Headers) == 0 && len(s.Args) == 0 && s.URL == ""
}

// ImportedMCPServer is one normalized MCP server candidate discovered in a
// foreign or HoneyComb configuration file.
type ImportedMCPServer struct {
	// Preview is the masked view of the entry, safe to hand to a UI or CLI.
	Preview MCPServerPreview `json:"preview"`
	// Secrets holds the raw credentials found in env and headers. It is never
	// serialized.
	Secrets CandidateSecrets `json:"-"`
}

// MCPScanResult is the outcome of scanning MCP sources.
type MCPScanResult struct {
	// Servers holds one candidate per server entry, in source order. A file
	// that cannot be parsed yields a single invalid candidate.
	Servers []ImportedMCPServer `json:"servers"`
	// Conflicts lists the server names declared more than once across sources.
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// SourcesScanned counts the source files that were read successfully.
	SourcesScanned int `json:"sourcesScanned"`
}

// InspectMCP reads every root in read-only mode and normalizes the MCP server
// entries it finds. Roots whose path does not exist are skipped, because the
// conventional per-user configuration files are mostly absent. A file that
// cannot be parsed or fails validation produces an invalid candidate instead of
// an error, so one broken configuration never hides the rest of the scan.
func InspectMCP(roots []SourceRoot) MCPScanResult {
	result := MCPScanResult{Servers: []ImportedMCPServer{}}
	for _, root := range roots {
		root = resolveRoot(root)
		if root.Format == FormatSkillDir {
			continue
		}
		data, err := os.ReadFile(root.Path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			result.Servers = append(result.Servers, invalidCandidate(root, "", fmt.Sprintf("read: %v", err)))
			continue
		}
		result.SourcesScanned++
		result.Servers = append(result.Servers, parseMCPSource(root, data)...)
	}
	result.Conflicts = mcpConflicts(result.Servers)
	return result
}

// parseMCPSource dispatches on the source format.
func parseMCPSource(root SourceRoot, data []byte) []ImportedMCPServer {
	switch root.Format {
	case FormatCodexTOML:
		return parseCodexTOML(root, data)
	case FormatCapabilitiesTOML:
		return parseCapabilitiesTOML(root, data)
	default:
		return parseJSONMCP(root, data)
	}
}

// parseJSONMCP reads every JSON layout this package understands. Claude,
// Cursor, .mcp.json and Gemini files use a top level "mcpServers" object,
// Claude may add per-project sections, and OpenCode uses a top level "mcp"
// table. Sections that are absent are not an error: a Claude configuration with
// no MCP servers is simply empty.
func parseJSONMCP(root SourceRoot, data []byte) []ImportedMCPServer {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return []ImportedMCPServer{invalidCandidate(root, "", fmt.Sprintf("parse JSON: %v", err))}
	}
	var out []ImportedMCPServer
	out = append(out, parseJSONServerTable(root, doc, "mcpServers", "")...)
	out = append(out, parseClaudeProjects(root, doc)...)
	out = append(out, parseJSONServerTable(root, doc, "mcp", "")...)
	return out
}

// parseJSONServerTable decodes one object of servers keyed by server name.
// pointerPrefix is prepended to the entry pointer so a project section can name
// the project it came from.
func parseJSONServerTable(root SourceRoot, doc map[string]json.RawMessage, key, pointerPrefix string) []ImportedMCPServer {
	raw, ok := doc[key]
	if !ok || len(raw) == 0 {
		return nil
	}
	var table map[string]json.RawMessage
	if err := json.Unmarshal(raw, &table); err != nil {
		return []ImportedMCPServer{invalidCandidate(root, "", fmt.Sprintf("%s: expected an object of servers: %v", key, err))}
	}
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ImportedMCPServer, 0, len(names))
	for _, name := range names {
		out = append(out, decodeJSONServer(root, name, table[name], pointerPrefix+key+"."+name))
	}
	return out
}

// parseClaudeProjects reads the per-project mcpServers sections of
// ~/.claude.json. The projects table carries a lot of unrelated state, so a
// section that is not shaped as expected is ignored rather than reported: the
// top level mcpServers table is the authoritative list.
func parseClaudeProjects(root SourceRoot, doc map[string]json.RawMessage) []ImportedMCPServer {
	raw, ok := doc["projects"]
	if !ok || len(raw) == 0 {
		return nil
	}
	var projects map[string]json.RawMessage
	if err := json.Unmarshal(raw, &projects); err != nil {
		return nil
	}
	paths := make([]string, 0, len(projects))
	for path := range projects {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var out []ImportedMCPServer
	for _, path := range paths {
		var project map[string]json.RawMessage
		if err := json.Unmarshal(projects[path], &project); err != nil {
			continue
		}
		out = append(out, parseJSONServerTable(root, project, "mcpServers", "projects["+path+"].")...)
	}
	return out
}

// decodeJSONServer normalizes one JSON server entry. Every foreign layout this
// package reads differs only in how it spells the same fields, so one decoder
// covers them all:
//
//   - command is a string in Claude, Cursor, .mcp.json and Gemini, and a list
//     of strings in OpenCode local servers
//   - url is url, or httpUrl in Gemini settings
//   - env is env, or environment in OpenCode
//   - headers is headers, or http_headers in Codex style JSON
//   - enabled:false or disabled:true marks the server as disabled
func decodeJSONServer(root SourceRoot, name string, raw json.RawMessage, pointer string) ImportedMCPServer {
	ref := SourceRef{Format: root.Format, Path: root.Path, Label: root.Label, Pointer: pointer}
	fields := jsonFields{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return invalidMCP(ref, name, fmt.Sprintf("expected an object: %v", err))
	}

	preview := MCPServerPreview{Name: name, Source: ref}

	command, baseArgs, err := fields.command()
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.Command = command

	args, err := fields.strs("args")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.Args = append(baseArgs, args...)

	url, err := fields.str("url")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	if url == "" {
		httpURL, err := fields.str("httpUrl")
		if err != nil {
			return invalidMCP(ref, name, err.Error())
		}
		url = httpURL
	}
	preview.URL = url

	env := map[string]string{}
	for _, key := range []string{"env", "environment"} {
		values, err := fields.strMap(key)
		if err != nil {
			return invalidMCP(ref, name, err.Error())
		}
		for k, v := range values {
			env[k] = v
		}
	}
	headers := map[string]string{}
	for _, key := range []string{"headers", "http_headers"} {
		values, err := fields.strMap(key)
		if err != nil {
			return invalidMCP(ref, name, err.Error())
		}
		for k, v := range values {
			headers[k] = v
		}
	}

	scopes, err := fields.strs("scopes")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.Scopes = scopes

	readOnly, _, err := fields.boolean("readOnly")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.ReadOnly = readOnly

	disabled := false
	if enabled, present, err := fields.boolean("enabled"); err != nil {
		return invalidMCP(ref, name, err.Error())
	} else if present && !enabled {
		disabled = true
	}
	if off, present, err := fields.boolean("disabled"); err != nil {
		return invalidMCP(ref, name, err.Error())
	} else if present && off {
		disabled = true
	}

	return finishMCP(preview, env, headers, disabled)
}

// finishMCP masks the env and header maps, the argument list and the endpoint
// URL, validates the normalized spec and assigns the status. Validation runs on
// the masked spec: masking never changes whether a spec is well formed.
func finishMCP(preview MCPServerPreview, env, headers map[string]string, disabled bool) ImportedMCPServer {
	maskedEnv := MaskEnv(env)
	maskedHeaders := MaskHeaders(headers)
	maskedArgs := MaskArgs(preview.Args)
	maskedURL := MaskURL(preview.URL)
	preview.Env = maskedEnv.Preview
	preview.Headers = maskedHeaders.Preview
	preview.Args = maskedArgs.Preview
	preview.URL = maskedURL.Preview
	preview.SecretEnvKeys = maskedEnv.SecretKeys
	preview.SecretHeaderKeys = maskedHeaders.SecretKeys
	preview.SecretArgIndexes = maskedArgs.SecretIndexes
	preview.SecretURL = maskedURL.Masked

	candidate := ImportedMCPServer{
		Preview: preview,
		Secrets: CandidateSecrets{
			Env:     maskedEnv.Secrets,
			Headers: maskedHeaders.Secrets,
			Args:    maskedArgs.Secrets,
			URL:     maskedURL.Secret,
		},
	}
	if err := preview.Spec().Validate(); err != nil {
		candidate.Preview.Status = StatusInvalid
		candidate.Preview.Problem = err.Error()
		return candidate
	}
	if disabled {
		candidate.Preview.Status = StatusDisabled
		return candidate
	}
	candidate.Preview.Status = StatusReady
	return candidate
}

// invalidMCP builds an invalid candidate that carries no captured secret.
func invalidMCP(ref SourceRef, name, problem string) ImportedMCPServer {
	return ImportedMCPServer{Preview: MCPServerPreview{
		Name:    name,
		Source:  ref,
		Status:  StatusInvalid,
		Problem: problem,
	}}
}

// invalidCandidate builds an invalid candidate for a whole source file. The
// candidate is named after the file so a UI can still show which file broke.
func invalidCandidate(root SourceRoot, name, problem string) ImportedMCPServer {
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(root.Path)
	}
	return invalidMCP(SourceRef{Format: root.Format, Path: root.Path, Label: root.Label}, name, problem)
}

// jsonFields is one decoded JSON object whose members are still raw, so a
// member with an unexpected type is reported against its own key.
type jsonFields map[string]json.RawMessage

func (f jsonFields) str(key string) (string, error) {
	raw, ok := f[key]
	if !ok || len(raw) == 0 {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%s: expected a string", key)
	}
	return value, nil
}

func (f jsonFields) strs(key string) ([]string, error) {
	raw, ok := f[key]
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("%s: expected a list of strings", key)
	}
	return values, nil
}

func (f jsonFields) strMap(key string) (map[string]string, error) {
	raw, ok := f[key]
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	var values map[string]string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("%s: expected an object of strings", key)
	}
	return values, nil
}

func (f jsonFields) boolean(key string) (value, present bool, err error) {
	raw, ok := f[key]
	if !ok || len(raw) == 0 {
		return false, false, nil
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, true, fmt.Errorf("%s: expected a boolean", key)
	}
	return value, true, nil
}

// command reads the command field, which is a string in most formats and a
// list of strings in an OpenCode local server. The list form splits into the
// command and its leading arguments.
func (f jsonFields) command() (string, []string, error) {
	raw, ok := f["command"]
	if !ok || len(raw) == 0 {
		return "", nil, nil
	}
	var command string
	if err := json.Unmarshal(raw, &command); err == nil {
		return command, nil, nil
	}
	var parts []string
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", nil, fmt.Errorf("command: expected a string or a list of strings")
	}
	if len(parts) == 0 {
		return "", nil, nil
	}
	return parts[0], append([]string(nil), parts[1:]...), nil
}
