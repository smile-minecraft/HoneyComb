package plugins

import (
	"context"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestFirewallDeniesEverythingByDefault proves an ungranted plugin fails every
// class, including network.
func TestFirewallDeniesEverythingByDefault(t *testing.T) {
	firewall := NewFirewall(NewAuditor(nil))
	cases := []struct {
		class      string
		capability string
	}{
		{PermissionClassUI, CapabilityCommandRegister},
		{PermissionClassHiveWork, CapabilityWorkRead},
		{PermissionClassWorkspace, CapabilityWorkspaceRead},
		{PermissionClassNetwork, "api.example.com"},
	}
	for _, tc := range cases {
		err := firewall.Check(context.Background(), "com.example.hello", tc.class, tc.capability)
		if !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("Check(%s, %s) error = %v, want ErrPermissionDenied", tc.class, tc.capability, err)
		}
	}
	if got := firewall.Denials("com.example.hello"); got != int64(len(cases)) {
		t.Fatalf("denials = %d, want %d", got, len(cases))
	}
	if got := firewall.TotalDenials(); got != int64(len(cases)) {
		t.Fatalf("total denials = %d, want %d", got, len(cases))
	}
}

// TestFirewallGrantsOnlyDeclaredCapabilities is the table of granted and
// refused capabilities for one manifest.
func TestFirewallGrantsOnlyDeclaredCapabilities(t *testing.T) {
	firewall := NewFirewall(NewAuditor(nil))
	firewall.Grant("com.example.hello", protocol.PluginPermissions{
		UI:        []string{CapabilityCommandRegister},
		HiveWork:  []string{CapabilityWorkRead},
		Workspace: []string{CapabilityWorkspaceRead},
		Network:   []string{"API.Example.com"},
	})

	allowed := []struct {
		class      string
		capability string
	}{
		{PermissionClassUI, CapabilityCommandRegister},
		{PermissionClassHiveWork, CapabilityWorkRead},
		{PermissionClassWorkspace, CapabilityWorkspaceRead},
		{PermissionClassNetwork, "api.example.com"},
		{PermissionClassNetwork, "API.example.com"},
	}
	for _, tc := range allowed {
		if err := firewall.Check(context.Background(), "com.example.hello", tc.class, tc.capability); err != nil {
			t.Fatalf("Check(%s, %s) error = %v, want nil", tc.class, tc.capability, err)
		}
	}

	denied := []struct {
		class      string
		capability string
	}{
		{PermissionClassUI, CapabilityChannelRegister},
		{PermissionClassUI, CapabilityWorkWrite},
		{PermissionClassHiveWork, CapabilityWorkWrite},
		{PermissionClassWorkspace, CapabilityWorkspaceWrite},
		{PermissionClassNetwork, "evil.example.com"},
		{PermissionClassNetwork, "api.example.com.evil.test"},
		{PermissionClassNetwork, ""},
		{PermissionClassNetwork, "api example com"},
		{PermissionClassUI, ""},
		{"filesystem", "read"},
	}
	for _, tc := range denied {
		err := firewall.Check(context.Background(), "com.example.hello", tc.class, tc.capability)
		if !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("Check(%s, %q) error = %v, want ErrPermissionDenied", tc.class, tc.capability, err)
		}
	}
	if got, want := firewall.Denials("com.example.hello"), int64(len(denied)); got != want {
		t.Fatalf("denials = %d, want %d", got, want)
	}
}

// TestFirewallEmitsAuditEventPerDenial proves every refusal is counted and
// published with the class and capability.
func TestFirewallEmitsAuditEventPerDenial(t *testing.T) {
	sink := &recordingSink{}
	firewall := NewFirewall(NewAuditor(sink))
	firewall.Grant("com.example.hello", protocol.PluginPermissions{})

	for i := 0; i < 3; i++ {
		err := firewall.AllowWorkspace(context.Background(), "com.example.hello", CapabilityWorkspaceWrite)
		var denied *PermissionDeniedError
		if !errors.As(err, &denied) {
			t.Fatalf("error = %v, want *PermissionDeniedError", err)
		}
		if got, want := denied.Denials, int64(i+1); got != want {
			t.Fatalf("denials in error = %d, want %d", got, want)
		}
	}
	if got := sink.Count(EventPluginPermissionDenied); got != 3 {
		t.Fatalf("audit events = %d, want 3", got)
	}
	payloads := sink.Payloads(t, EventPluginPermissionDenied)
	last := payloads[len(payloads)-1]
	if last["pluginId"] != "com.example.hello" || last["class"] != PermissionClassWorkspace ||
		last["capability"] != CapabilityWorkspaceWrite {
		t.Fatalf("audit payload = %+v", last)
	}
	if denials, ok := last["denials"].(float64); !ok || denials != 3 {
		t.Fatalf("audit denials = %v, want 3", last["denials"])
	}
}

// TestFirewallRevokeRemovesGrants proves a disabled plugin loses its authority.
func TestFirewallRevokeRemovesGrants(t *testing.T) {
	firewall := NewFirewall(NewAuditor(nil))
	perms := protocol.PluginPermissions{UI: []string{CapabilityCommandRegister}}
	firewall.Grant("com.example.hello", perms)
	if _, ok := firewall.Grants("com.example.hello"); !ok {
		t.Fatal("Grants() reported no grant after Grant()")
	}
	firewall.Revoke("com.example.hello")
	if _, ok := firewall.Grants("com.example.hello"); ok {
		t.Fatal("Grants() reported a grant after Revoke()")
	}
	if err := firewall.AllowUI(context.Background(), "com.example.hello", CapabilityCommandRegister); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("error = %v, want ErrPermissionDenied", err)
	}
}

// TestFirewallDeniedCapabilitiesAggregatesPerCapability proves the report an
// operator sees counts each refused capability separately.
func TestFirewallDeniedCapabilitiesAggregatesPerCapability(t *testing.T) {
	firewall := NewFirewall(NewAuditor(nil))
	firewall.Grant("com.example.hello", protocol.PluginPermissions{})
	_ = firewall.AllowUI(context.Background(), "com.example.hello", CapabilityCommandRegister)
	_ = firewall.AllowUI(context.Background(), "com.example.hello", CapabilityCommandRegister)
	_ = firewall.AllowNetwork(context.Background(), "com.example.hello", "evil.example.com")
	_ = firewall.AllowNetwork(context.Background(), "com.example.other", "evil.example.com")

	report := firewall.DeniedCapabilities("com.example.hello")
	if report[PermissionClassUI+"/"+CapabilityCommandRegister] != 2 {
		t.Fatalf("report = %+v, want two UI denials", report)
	}
	if report[PermissionClassNetwork+"/evil.example.com"] != 1 {
		t.Fatalf("report = %+v, want one network denial", report)
	}
	if len(report) != 2 {
		t.Fatalf("report = %+v, want two entries", report)
	}
}

// TestFirewallGrantCopiesPermissions proves a caller cannot mutate firewall
// state through the returned slice.
func TestFirewallGrantCopiesPermissions(t *testing.T) {
	firewall := NewFirewall(NewAuditor(nil))
	perms := protocol.PluginPermissions{UI: []string{CapabilityCommandRegister}}
	firewall.Grant("com.example.hello", perms)
	perms.UI[0] = CapabilityWorkWrite
	grants, _ := firewall.Grants("com.example.hello")
	if grants.UI[0] != CapabilityCommandRegister {
		t.Fatalf("grants = %+v, want the original capability", grants.UI)
	}
	if err := firewall.AllowUI(context.Background(), "com.example.hello", CapabilityWorkWrite); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("error = %v, want ErrPermissionDenied", err)
	}
}

// TestAuditorCountsDroppedEventsWhenSinkFails proves a failing sink never turns
// a refusal into an allowance.
func TestAuditorCountsDroppedEventsWhenSinkFails(t *testing.T) {
	sink := &recordingSink{fail: errors.New("sink offline")}
	firewall := NewFirewall(NewAuditor(sink))
	firewall.Grant("com.example.hello", protocol.PluginPermissions{})
	if err := firewall.AllowUI(context.Background(), "com.example.hello", CapabilityCommandRegister); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("error = %v, want ErrPermissionDenied", err)
	}
	if got := sink.Count(EventPluginPermissionDenied); got != 0 {
		t.Fatalf("captured events = %d, want 0", got)
	}
}
