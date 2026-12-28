package capimport

import (
	"fmt"
	"sort"

	"github.com/pelletier/go-toml/v2"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
)

// parseCodexTOML reads the [mcp_servers.<name>] tables of a Codex config.toml.
// The decoder is the general TOML parser, so a file that also holds unrelated
// Codex settings parses fine and only the mcp_servers table is imported.
func parseCodexTOML(root SourceRoot, data []byte) []ImportedMCPServer {
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return []ImportedMCPServer{invalidCandidate(root, "", fmt.Sprintf("parse TOML: %v", err))}
	}
	raw, ok := doc["mcp_servers"]
	if !ok {
		return nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return []ImportedMCPServer{invalidCandidate(root, "", "mcp_servers: expected a table of servers")}
	}
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ImportedMCPServer, 0, len(names))
	for _, name := range names {
		out = append(out, decodeCodexServer(root, name, table[name]))
	}
	return out
}

// decodeCodexServer normalizes one [mcp_servers.<name>] table. Codex spells the
// credential headers http_headers and can defer a header value to the
// environment with env_http_headers or bearer_token_env_var.
func decodeCodexServer(root SourceRoot, name string, raw any) ImportedMCPServer {
	ref := SourceRef{
		Format:  root.Format,
		Path:    root.Path,
		Label:   root.Label,
		Pointer: "[mcp_servers." + name + "]",
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return invalidMCP(ref, name, "expected a table")
	}

	preview := MCPServerPreview{Name: name, Source: ref}

	command, err := tomlString(table, "command")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.Command = command

	args, err := tomlStringList(table, "args")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.Args = args

	url, err := tomlString(table, "url")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.URL = url

	bearer, err := tomlString(table, "bearer_token_env_var")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	preview.BearerTokenEnvVar = bearer

	env, err := tomlStringMap(table, "env")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	headers, err := tomlStringMap(table, "http_headers")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}

	// env_http_headers maps a header name to the environment variable that holds
	// its value at runtime. The value never appears in the file, so the header is
	// reported as a masked secret with no captured value: there is nothing to
	// move into the secret store.
	deferredHeaders, err := tomlStringMapKeys(table, "env_http_headers")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}

	disabled := false
	enabled, present, err := tomlBool(table, "enabled")
	if err != nil {
		return invalidMCP(ref, name, err.Error())
	}
	if present && !enabled {
		disabled = true
	}

	candidate := finishMCP(preview, env, headers, disabled)
	if candidate.Preview.Status == StatusInvalid || len(deferredHeaders) == 0 {
		return candidate
	}
	if candidate.Preview.Headers == nil {
		candidate.Preview.Headers = make(map[string]string, len(deferredHeaders))
	}
	for _, header := range deferredHeaders {
		if _, exists := candidate.Preview.Headers[header]; exists {
			continue
		}
		candidate.Preview.Headers[header] = MaskedValue
		candidate.Preview.SecretHeaderKeys = append(candidate.Preview.SecretHeaderKeys, header)
	}
	sort.Strings(candidate.Preview.SecretHeaderKeys)
	return candidate
}

// parseCapabilitiesTOML reads HoneyComb's own capabilities.toml through the
// broker parser, so the import view matches what the broker will actually load.
// The file is still masked like any foreign source: an existing plaintext
// credential in capabilities.toml is reported as a secret key.
func parseCapabilitiesTOML(root SourceRoot, data []byte) []ImportedMCPServer {
	caps, err := capbroker.ParseCapabilities(data)
	if err != nil {
		return []ImportedMCPServer{invalidCandidate(root, "", fmt.Sprintf("parse capabilities: %v", err))}
	}
	out := make([]ImportedMCPServer, 0, len(caps.Servers))
	for _, spec := range caps.Servers {
		preview := MCPServerPreview{
			Name:     spec.Name,
			Command:  spec.Command,
			Args:     copyStrings(spec.Args),
			URL:      spec.URL,
			Scopes:   copyStrings(spec.Scopes),
			ReadOnly: spec.ReadOnly,
			Source: SourceRef{
				Format:  root.Format,
				Path:    root.Path,
				Label:   root.Label,
				Pointer: "[mcp." + spec.Name + "]",
			},
		}
		out = append(out, finishMCP(preview, spec.Env, spec.Headers, false))
	}
	return out
}

func tomlString(table map[string]any, key string) (string, error) {
	value, ok := table[key]
	if !ok {
		return "", nil
	}
	str, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: expected a string", key)
	}
	return str, nil
}

func tomlStringList(table map[string]any, key string) ([]string, error) {
	value, ok := table[key]
	if !ok {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: expected a list of strings", key)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		str, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%d]: expected a string", key, i)
		}
		out = append(out, str)
	}
	return out, nil
}

func tomlStringMap(table map[string]any, key string) (map[string]string, error) {
	value, ok := table[key]
	if !ok {
		return nil, nil
	}
	entries, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: expected a table of strings", key)
	}
	out := make(map[string]string, len(entries))
	for name, raw := range entries {
		str, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s.%s: expected a string", key, name)
		}
		out[name] = str
	}
	return out, nil
}

func tomlStringMapKeys(table map[string]any, key string) ([]string, error) {
	value, ok := table[key]
	if !ok {
		return nil, nil
	}
	entries, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: expected a table", key)
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func tomlBool(table map[string]any, key string) (value, present bool, err error) {
	raw, ok := table[key]
	if !ok {
		return false, false, nil
	}
	flag, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("%s: expected a boolean", key)
	}
	return flag, true, nil
}
