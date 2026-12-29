package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestDemoWorkItemsCarryASpreadOfRiskLevels proves the demo carries a high, a
// medium and a low risk room, so the risk lens has three finishes to tell
// apart instead of one flat colour.
func TestDemoWorkItemsCarryASpreadOfRiskLevels(t *testing.T) {
	risks := make(map[string]protocol.RiskLevel)
	counts := make(map[protocol.RiskLevel]int)
	for _, item := range demoWorkItems() {
		risks[item.ID] = item.Risk
		counts[item.Risk]++
	}
	if counts[protocol.RiskHigh] != 2 || counts[protocol.RiskMedium] != 6 || counts[protocol.RiskLow] != 4 {
		t.Fatalf("demo risk spread = %v, want 2 high, 6 medium, 4 low", counts)
	}
	// The lens contract test pins these two work items to medium risk.
	for _, id := range []string{"native-window", "daemon-link"} {
		if got := risks[id]; got != protocol.RiskMedium {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskMedium)
		}
	}
	for _, id := range []string{"stage-canvas", "theme-switch"} {
		if got := risks[id]; got != protocol.RiskHigh {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskHigh)
		}
	}
	for _, id := range []string{"rail-view", "sidebar-view", "icon-atlas", "plugin-ui"} {
		if got := risks[id]; got != protocol.RiskLow {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskLow)
		}
	}
}
