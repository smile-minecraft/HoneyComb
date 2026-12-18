package runtime

import (
	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	bee "github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Summary reports the integrated HoneyComb control-plane modules.
type Summary struct {
	Protocol string
	HiveWork string
	WorkBee  string
}

// Inspect verifies in-process wiring between HiveWork and WorkBee.
func Inspect() Summary {
	return Summary{
		Protocol: protocol.Version,
		HiveWork: hive.Describe().Name,
		WorkBee:  bee.Describe().Name,
	}
}
