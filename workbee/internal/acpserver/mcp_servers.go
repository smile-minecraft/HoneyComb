package acpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type acpMCPServers []protocol.MCPServerSpec

func (servers *acpMCPServers) UnmarshalJSON(data []byte) error {
	var wire []struct {
		protocol.MCPServerSpec
		Env     acpMCPValues `json:"env"`
		Headers acpMCPValues `json:"headers"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	specs := make([]protocol.MCPServerSpec, 0, len(wire))
	for _, server := range wire {
		server.MCPServerSpec.Env = server.Env
		server.MCPServerSpec.Headers = server.Headers
		specs = append(specs, server.MCPServerSpec)
	}
	*servers = specs
	return nil
}

type acpMCPValues map[string]string

func (values *acpMCPValues) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*values = nil
		return nil
	}
	if trimmed[0] == '[' {
		var wire []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(trimmed, &wire); err != nil {
			return err
		}
		if len(wire) == 0 {
			*values = nil
			return nil
		}
		out := make(acpMCPValues, len(wire))
		for i, nv := range wire {
			if strings.TrimSpace(nv.Name) == "" {
				return fmt.Errorf("acpserver: mcp entry %d has an empty name", i)
			}
			if _, exists := out[nv.Name]; exists {
				return fmt.Errorf("acpserver: duplicate mcp entry name %q", nv.Name)
			}
			out[nv.Name] = nv.Value
		}
		*values = out
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("acpserver: mcp values must be a JSON object or array")
	}
	out := make(acpMCPValues)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("acpserver: mcp entry name must be a string")
		}
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("acpserver: mcp entry has an empty name")
		}
		if _, exists := out[key]; exists {
			return fmt.Errorf("acpserver: duplicate mcp entry name %q", key)
		}
		var val string
		if err := dec.Decode(&val); err != nil {
			return err
		}
		out[key] = val
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if len(out) == 0 {
		*values = nil
		return nil
	}
	*values = out
	return nil
}
