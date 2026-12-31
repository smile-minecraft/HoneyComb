package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

func TestComposedIntegrationCopyFollowsLocale(t *testing.T) {
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	code := daemonlink.PairingCode{Code: "48213057", ExpiresAt: fixedNow().Add(5 * time.Minute)}
	if got, want := model.pairingCodeExpiry(code, fixedNow()), "expires in 5 min"; got != want {
		t.Fatalf("en expiry = %q, want %q", got, want)
	}
	entry := daemonlink.MagpieQuotaEntry{
		Name:    "Test Provider",
		Windows: []daemonlink.MagpieQuotaWindow{{Window: "5h", Unlimited: true}},
		Balance: &daemonlink.MagpieQuotaBalance{Unlimited: true},
	}
	if got := model.magpieQuotaSummary(entry); !strings.Contains(got, "5h: unlimited") || !strings.Contains(got, "balance unlimited") {
		t.Fatalf("en quota summary = %q", got)
	}

	model.setLocale(i18n.LocaleZhTW)
	tt.Frame()
	if got, want := model.pairingCodeExpiry(code, fixedNow()), "將於 5 分鐘後過期"; got != want {
		t.Errorf("zh-TW expiry = %q, want %q", got, want)
	}
	model.copyCompanionText(code.Code, model.tf("Copied the pairing code. It works once and %s.", model.pairingCodeExpiry(code, fixedNow())))
	if notice := model.registry.notice.Peek(); strings.Contains(notice, "expires in") || !strings.Contains(notice, "將於 5 分鐘後過期") {
		t.Errorf("zh-TW copy notice = %q", notice)
	}
	summary := model.magpieQuotaSummary(entry)
	if strings.Contains(summary, "unlimited") || !strings.Contains(summary, "5h：無限") || !strings.Contains(summary, "餘額無限") {
		t.Errorf("zh-TW quota summary = %q", summary)
	}
}

func TestCachedImageErrorFollowsLocale(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	buffers := &deckBuffers{}
	asset := buffers.image("assets/missing.png")
	if asset.problemKey != "No project folder open." {
		t.Fatalf("cached problem key = %q", asset.problemKey)
	}
	if got := model.t(asset.problemKey); got != "No project folder open." {
		t.Fatalf("en problem = %q", got)
	}
	model.setLocale(i18n.LocaleZhTW)
	tt.Frame()
	if got := model.t(asset.problemKey); got != "未開啟專案資料夾。" {
		t.Errorf("zh-TW problem = %q, want the translated message", got)
	}
}

func TestCompanionAndCCSwitchRowsFollowLocale(t *testing.T) {
	model, tt := companionWindow(t, newCompanionFake(t))
	status := daemonlink.RemoteGatewayStatus{Listening: true, ListenAddr: "127.0.0.1:2486"}
	candidate := daemonlink.CCSwitchCandidate{
		Name: "Example", Policy: daemonlink.AuthPolicyDirectKey, Importable: true,
	}
	if got := model.companionGatewayText(status); got != "Listening on 127.0.0.1:2486" {
		t.Fatalf("en gateway state = %q", got)
	}
	if got := model.ccswitchCandidateText(candidate); !strings.Contains(got, "API Key") || !strings.Contains(got, "importable") {
		t.Fatalf("en candidate = %q", got)
	}
	model.setLocale(i18n.LocaleZhTW)
	tt.Frame()
	if got := model.companionGatewayText(status); !strings.Contains(got, "正在監聽") || strings.Contains(got, "Listening on") {
		t.Errorf("zh-TW gateway state = %q", got)
	}
	status = daemonlink.RemoteGatewayStatus{Enabled: true}
	if got := model.companionGatewayText(status); got != "已開啟，未監聽" {
		t.Errorf("zh-TW gateway state = %q", got)
	}
	if got := model.ccswitchCandidateText(candidate); !strings.Contains(got, "可匯入") || strings.Contains(got, "importable") {
		t.Errorf("zh-TW candidate = %q", got)
	}
	candidate = daemonlink.CCSwitchCandidate{Name: "Example", Policy: daemonlink.AuthPolicyDirectKey}
	if got := model.ccswitchCandidateText(candidate); !strings.Contains(got, "已拒絕") || strings.Contains(got, "refused") {
		t.Errorf("zh-TW refused candidate = %q", got)
	}
}
