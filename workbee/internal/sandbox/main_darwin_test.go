//go:build darwin

package sandbox

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the short TMPDIR alias at a throwaway directory so the
// sandbox tests never create or remove entries below /tmp/wb<uid>.
func TestMain(m *testing.M) {
	base, err := os.MkdirTemp("", "workbee-tmp-alias-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create tmp alias test root: %v\n", err)
		os.Exit(1)
	}
	tmpAliasBaseDir = base
	code := m.Run()
	_ = os.RemoveAll(base)
	os.Exit(code)
}
