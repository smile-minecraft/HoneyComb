package assets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundledFontsValidAndUnderBudget(t *testing.T) {
	inter := InterFontTTF()
	fira := FiraCodeFontTTF()
	if len(inter) == 0 || len(fira) == 0 {
		t.Fatalf("expected non-empty font bytes: inter=%d fira=%d", len(inter), len(fira))
	}
	// TrueType sfnt version 0x00010000.
	for name, data := range map[string][]byte{"Inter": inter, "Fira Code": fira} {
		if len(data) < 4 || data[0] != 0x00 || data[1] != 0x01 || data[2] != 0x00 || data[3] != 0x00 {
			t.Errorf("%s font does not start with TrueType sfnt header", name)
		}
	}
	if total := len(inter) + len(fira); total > 600*1024 {
		t.Fatalf("combined font size = %d bytes, exceeds 600 KB budget", total)
	}
	for _, rel := range []string{
		filepath.Join("..", "..", "..", "..", "THIRD_PARTY_LICENSES", "Inter-OFL.txt"),
		filepath.Join("..", "..", "..", "..", "THIRD_PARTY_LICENSES", "FiraCode-OFL.txt"),
	} {
		info, err := os.Stat(rel)
		if err != nil {
			t.Errorf("missing license file %s: %v", rel, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("license file %s is empty", rel)
		}
	}
}
