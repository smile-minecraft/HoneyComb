package main

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

func main() {
	info := swarm.Describe()
	fmt.Printf("%s (protocol %s)\n", info.Name, info.ProtocolVersion)
}
