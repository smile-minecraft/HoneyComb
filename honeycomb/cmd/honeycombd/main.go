package main

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/runtime"
)

func main() {
	s := runtime.Inspect()
	fmt.Printf("honeycombd ready (protocol=%s, hivework=%s, workbee=%s)\n", s.Protocol, s.HiveWork, s.WorkBee)
}
