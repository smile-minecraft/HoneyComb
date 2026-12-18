package main

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/runtime"
)

func main() {
	s := runtime.Inspect()
	fmt.Printf("hc cli (protocol=%s)\n", s.Protocol)
}
