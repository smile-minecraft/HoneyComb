package acpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ACP encodes environment variables and HTTP headers as name/value lists.
// Older clients use the configuration map representation directly.
type sessionServers []protocol.MCPServerSpec
type wireFields map[string]string

func (fields *wireFields) UnmarshalJSON(raw []byte) error {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		return json.Unmarshal(raw, (*map[string]string)(fields))
	}
	var entries []struct {
		Name  string  `json:"name"`
		Value *string `json:"value"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	out := make(wireFields, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Name) == "" || entry.Value == nil {
			return fmt.Errorf("MCP field requires a name and string value")
		}
		if _, ok := out[entry.Name]; ok {
			return fmt.Errorf("duplicate MCP field %q", entry.Name)
		}
		out[entry.Name] = *entry.Value
	}
	*fields = out
	return nil
}

func (servers *sessionServers) UnmarshalJSON(raw []byte) error {
	var entries []struct {
		protocol.MCPServerSpec
		Env     wireFields `json:"env"`
		Headers wireFields `json:"headers"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	out := make(sessionServers, len(entries))
	for i, entry := range entries {
		out[i] = entry.MCPServerSpec
		out[i].Env = entry.Env
		out[i].Headers = entry.Headers
	}
	*servers = out
	return nil
}
