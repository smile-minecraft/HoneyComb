package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// TestCredentialNoticeTellsWhatIsWrong opens the Models & Keys page for every
// way the daemon may keep credentials.
func TestCredentialNoticeTellsWhatIsWrong(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Models & Keys settings page")
	for _, tc := range []struct {
		name   string
		status daemonlink.CredentialsStatus
		want   string
	}{
		{"healthy", daemonlink.CredentialsStatus{State: "ready"}, ""},
		{"unknown to an older daemon", daemonlink.CredentialsStatus{}, ""},
		{"damaged", daemonlink.CredentialsStatus{State: daemonlink.CredentialsCorrupt, NeedsReentry: true}, "is damaged"},
		{"locked", daemonlink.CredentialsStatus{State: "key_missing", NeedsReentry: true}, "Unlock the keychain"},
		{"locked without a keychain", daemonlink.CredentialsStatus{State: "key_missing", NeedsReentry: true, Fallback: true}, "Unlock the keychain"},
		{"key in a file", daemonlink.CredentialsStatus{State: "ready", Fallback: true}, "no keychain"},
	} {
		model.registry.credentials.Set(tc.status)
		tt.Frame()
		shown := ""
		for _, text := range tt.Texts() {
			if strings.Contains(text, "saved keys") {
				shown = text
			}
		}
		if (tc.want == "") != (shown == "") || !strings.Contains(shown, tc.want) {
			t.Errorf("%s: the page says %q, want %q", tc.name, shown, tc.want)
		}
	}
}

// TestCredentialProblemNamesEveryWayKeysAreKept checks the line the window
// shows above the key forms for every way the daemon may keep credentials: a
// damaged file asks for the keys again, a locked keychain says how to unlock
// it, and a system without one says where the key that opens the file is.
func TestCredentialProblemNamesEveryWayKeysAreKept(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status daemonlink.CredentialsStatus
		want   string
	}{
		{"healthy", daemonlink.CredentialsStatus{State: "ready"}, ""},
		{"unknown to an older daemon", daemonlink.CredentialsStatus{}, ""},
		{"damaged file", daemonlink.CredentialsStatus{State: daemonlink.CredentialsCorrupt, NeedsReentry: true}, "Enter the key of each plan again"},
		{"locked keychain", daemonlink.CredentialsStatus{State: "key_missing", NeedsReentry: true}, "Unlock the keychain"},
		{"no keychain", daemonlink.CredentialsStatus{State: "ready", Fallback: true}, "no keychain HoneyComb can use"},
	} {
		got := credentialProblem(tc.status)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: credentialProblem = %q, want it to hold %q", tc.name, got, tc.want)
		}
	}
}

// TestADamagedKeyIsEnteredAgain damages the credential file under a real daemon
// and enters the key again from the row of its plan.
func TestADamagedKeyIsEnteredAgain(t *testing.T) {
	server := gatewayModelServer(t)
	first := daemontest.Start(t)
	plan := daemonlink.SubscriptionPlan{
		ID: "kept-plan", Name: "Kept plan", Kind: "openai", WireProtocol: "openai", AuthType: daemonlink.AuthTypeAPIKey,
		BaseURL: server.URL + "/v1", APIKey: "key-of-the-first-start", Enabled: true,
	}
	link := dialDaemon(t, first)
	if _, err := link.SubscriptionsUpsert(daemontest.Context(t), plan); err != nil {
		t.Fatal(err)
	}
	_ = link.Close()
	first.Stop()
	if err := os.WriteFile(filepath.Join(first.DataDir, "credentials.enc"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	model, tt := newTestWindow(t)
	model.mode = ModeLive
	model.live.link = dialDaemon(t, daemontest.StartIn(t, daemontest.Binary(t), first.DataDir, first.Socket))
	model.refreshRegistry()
	press(t, tt, "Settings")
	press(t, tt, "Open the Models & Keys settings page")
	press(t, tt, "Settings section Linked accounts")
	reveal(t, tt, "Settings body", "API key kept-plan")
	if !tt.HasText("The saved key can not be read") || !containsRenderedText(tt.Texts(), "is damaged") {
		t.Fatalf("the page does not tell that the key is lost: status %+v, plans %+v", model.registry.credentials.Peek(), model.registry.plans.Peek())
	}

	// The row is below the fold where the fonts are larger.
	pressPlan := func(name string) {
		t.Helper()
		reveal(t, tt, "Settings body", name)
		press(t, tt, name)
	}
	pressPlan("Enter the key of kept-plan again")
	pressPlan("Save the key of kept-plan")
	if got := model.registry.notice.Peek(); got != "Enter the key of Kept plan first." {
		t.Errorf("notice without a key = %q", got)
	}
	pressPlan("Key of kept-plan")
	tt.Type("key-entered-again")
	tt.Frame()
	if containsRenderedText(tt.Texts(), "key-entered-again") {
		t.Error("the field shows the key")
	}
	pressPlan("Save the key of kept-plan")
	waitUntil(t, tt, 5*time.Second, func() bool { return !tt.HasText("The saved key can not be read") }, "the plan has its key again")
	saved := planByID(t, model.registry.plans.Peek(), "kept-plan")
	if !saved.HasCredential || saved.BaseURL != plan.BaseURL || saved.Name != plan.Name {
		t.Errorf("plan = %+v, want the same plan with a key", saved)
	}
	if model.registry.reentry.Peek() != "" {
		t.Error("the key stays in the window")
	}
	if containsRenderedText(tt.Texts(), "is damaged") {
		t.Error("the page still says that the file is damaged")
	}
}

func dialDaemon(t *testing.T, daemon *daemontest.Daemon) *daemonlink.Link {
	t.Helper()
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: daemon.Socket}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}
