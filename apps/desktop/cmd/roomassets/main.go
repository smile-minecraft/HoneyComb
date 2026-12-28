// Command roomassets exports single-frame desktop rooms for the mobile binary.
// Run go generate ./apps/mobile/internal/mobileui from the workspace root.
package main

import (
	"os"
	"path/filepath"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

func main() {
	if len(os.Args) != 2 {
		panic("expected output directory")
	}
	for _, kind := range assets.ListMascotKinds() {
		data := assets.MascotSVG(kind, assets.ActionRunning, 0)
		if err := os.WriteFile(filepath.Join(os.Args[1], string(kind)+".svg"), data, 0644); err != nil {
			panic(err)
		}
	}
}
