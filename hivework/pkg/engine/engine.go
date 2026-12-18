package engine

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// Info describes the embedded or standalone HiveWork governance engine.
type Info struct {
	Name            string
	ProtocolVersion string
}

// Describe returns basic runtime metadata for HiveWork.
func Describe() Info {
	return Info{
		Name:            "hivework",
		ProtocolVersion: protocol.Version,
	}
}
