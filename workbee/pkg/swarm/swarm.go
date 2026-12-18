package swarm

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// Info describes the standalone or embedded WorkBee execution engine.
type Info struct {
	Name            string
	ProtocolVersion string
	SupportedRoles  []protocol.SubagentRole
}

// Describe returns basic runtime metadata for WorkBee.
func Describe() Info {
	return Info{
		Name:            "workbee",
		ProtocolVersion: protocol.Version,
		SupportedRoles:  []protocol.SubagentRole{protocol.RoleWorker, protocol.RoleReviewer},
	}
}
