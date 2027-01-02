package acpserver

import (
	"encoding/json"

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
	if len(data) == 0 || data[0] != '[' {
		return json.Unmarshal(data, (*map[string]string)(values))
	}
	var wire []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*values = make(acpMCPValues, len(wire))
	for _, nv := range wire {
		(*values)[nv.Name] = nv.Value
	}
	return nil
}
