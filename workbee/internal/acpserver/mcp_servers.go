package acpserver

import (
	"bytes"
	"encoding/json"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type acpMCPServers []protocol.MCPServerSpec

func (servers *acpMCPServers) UnmarshalJSON(data []byte) error {
	var wire []struct {
		protocol.MCPServerSpec
		Env     acpNameValues `json:"env"`
		Headers acpNameValues `json:"headers"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	var specs acpMCPServers
	for _, server := range wire {
		spec := server.MCPServerSpec
		spec.Env = server.Env
		spec.Headers = server.Headers
		specs = append(specs, spec)
	}
	*servers = specs
	return nil
}

type acpNameValues map[string]string

func (values *acpNameValues) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		var pairs []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(data, &pairs); err != nil {
			return err
		}
		*values = make(acpNameValues, len(pairs))
		for _, pair := range pairs {
			(*values)[pair.Name] = pair.Value
		}
		return nil
	}

	var legacy map[string]string
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	*values = legacy
	return nil
}
