package main

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

func main() {
	info := engine.Describe()
	fmt.Printf("%s (protocol %s)\n", info.Name, info.ProtocolVersion)
}
