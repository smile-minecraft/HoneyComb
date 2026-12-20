package bot

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testCallbackSecret is the secret the GenUI callback fixtures sign with.
const testCallbackSecret = "test-callback-secret-not-for-production"

// genUITestSigner builds a signer over a clock the test moves by hand.
func genUITestSigner(t *testing.T, now *time.Time, opts CallbackSignerOptions) *CallbackSigner {
	t.Helper()
	opts.Now = func() time.Time { return *now }
	signer, err := NewCallbackSigner([]byte(testCallbackSecret), opts)
	if err != nil {
		t.Fatalf("NewCallbackSigner() error = %v", err)
	}
	return signer
}

// genUITestBinding builds one callback binding fixture.
func genUITestBinding() GenUICallback {
	return GenUICallback{
		ArtifactID:      "art_1",
		ArtifactVersion: 3,
		NodeID:          "n_approval",
		ActionID:        "act_approve",
		Target:          protocol.UIActionTargetApprovalDecision,
		Decision:        protocol.ApprovalStatusApproved,
	}
}

func TestGenUICallbackSignVerifyRoundTrip(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{TTL: time.Hour})
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if !IsGenUICallbackData(data) {
		t.Fatalf("IsGenUICallbackData(%q) = false", data)
	}
	if strings.HasPrefix(data, callbackPrefix+":") {
		t.Fatalf("signed payload %q collides with the card envelope", data)
	}
	if len(data) > telegramMaxGenUICallbackBytes {
		t.Fatalf("signed payload is %d bytes, want at most %d for Telegram",
			len(data), telegramMaxGenUICallbackBytes)
	}
	binding, err := signer.Verify(data)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if binding.ArtifactID != "art_1" || binding.ArtifactVersion != 3 ||
		binding.NodeID != "n_approval" || binding.ActionID != "act_approve" ||
		binding.Target != protocol.UIActionTargetApprovalDecision ||
		binding.Decision != protocol.ApprovalStatusApproved {
		t.Fatalf("binding = %+v", binding)
	}
	if binding.Token == "" {
		t.Fatal("binding carries no token")
	}
	if binding.RequestID != genUICallbackRequestID(binding.Token) {
		t.Fatalf("request id = %q, want the id of the token", binding.RequestID)
	}
	if !binding.IssuedAt.Equal(now) || !binding.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("validity window = %s to %s", binding.IssuedAt, binding.ExpiresAt)
	}
	if again, err := signer.Verify(data); err != nil || again.RequestID != binding.RequestID {
		t.Fatalf("Verify() of one payload twice = %q, %v", again.RequestID, err)
	}
}

func TestGenUICallbackSignMintsUniqueTokens(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{})
	first, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	second, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if first == second {
		t.Fatal("two signings produced the same payload")
	}
	firstBinding, err := signer.Verify(first)
	if err != nil {
		t.Fatalf("Verify(first) error = %v", err)
	}
	secondBinding, err := signer.Verify(second)
	if err != nil {
		t.Fatalf("Verify(second) error = %v", err)
	}
	if firstBinding.RequestID == secondBinding.RequestID {
		t.Fatalf("two signings share the request id %q", firstBinding.RequestID)
	}
}

func TestGenUICallbackVerifyRejectsTamperedPayload(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{})
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	cases := map[string]string{
		"tampered mac":    flipLastChar(data),
		"tampered expiry": strings.Replace(data, ".", "1.", 2),
		"forged payload":  "hcg:AAAAAAAAAAAAAAAA.AAAA.AAAAAAAAAAAAAAAA",
		"missing segment": data[:strings.LastIndex(data, ".")],
		"card envelope":   EncodeActionData(CardEscalation, ActionApprove, "card_1"),
		"empty":           "",
	}
	for name, payload := range cases {
		if _, err := signer.Verify(payload); !errors.Is(err, ErrInvalidCallbackSignature) {
			t.Fatalf("Verify(%s) = %v, want ErrInvalidCallbackSignature", name, err)
		}
	}
}

func TestGenUICallbackVerifyRejectsForeignSecret(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{})
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	foreign, err := NewCallbackSigner([]byte("another-deployment-secret-0123456789"), CallbackSignerOptions{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCallbackSigner() error = %v", err)
	}
	if _, err := foreign.Verify(data); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("Verify() across deployments = %v, want ErrInvalidCallbackSignature", err)
	}
}

func TestGenUICallbackVerifyRejectsExpiredPayload(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{TTL: time.Minute})
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, err := signer.Verify(data); !errors.Is(err, ErrCallbackExpired) {
		t.Fatalf("Verify() after the window = %v, want ErrCallbackExpired", err)
	}
}

func TestGenUICallbackVerifyRejectsUnknownToken(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{})
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	// A restarted deployment shares the secret but not the memory, so a button
	// from before the restart verifies its signature and still fails closed.
	restarted := genUITestSigner(t, &now, CallbackSignerOptions{})
	if _, err := restarted.Verify(data); !errors.Is(err, ErrCallbackUnknown) {
		t.Fatalf("Verify() after a restart = %v, want ErrCallbackUnknown", err)
	}
}

func TestNewCallbackSignerRejectsShortSecret(t *testing.T) {
	if _, err := NewCallbackSigner(nil, CallbackSignerOptions{}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewCallbackSigner(nil) = %v, want ErrInvalidCallbackSignature", err)
	}
	if _, err := NewCallbackSigner([]byte("   "), CallbackSignerOptions{}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewCallbackSigner(blank) = %v, want ErrInvalidCallbackSignature", err)
	}
	if _, err := NewCallbackSigner([]byte("too-short"), CallbackSignerOptions{}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewCallbackSigner(short) = %v, want ErrInvalidCallbackSignature", err)
	}
}

func TestNewCallbackSignerRejectsTTLBeyondProcessedWindow(t *testing.T) {
	// Replay protection is the requestId deduplication of the GenUI action
	// pipeline, which remembers a processed request for 24h. A button that
	// outlived that memory could be resolved twice, so the signer refuses it.
	if _, err := NewCallbackSigner([]byte(testCallbackSecret), CallbackSignerOptions{
		TTL: maxGenUICallbackTTL + time.Second,
	}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewCallbackSigner(25h) = %v, want ErrInvalidCallbackSignature", err)
	}
	signer, err := NewCallbackSigner([]byte(testCallbackSecret), CallbackSignerOptions{TTL: maxGenUICallbackTTL})
	if err != nil {
		t.Fatalf("NewCallbackSigner(24h) error = %v", err)
	}
	now := genUITestStamp()
	signer.now = func() time.Time { return now }
	data, err := signer.Sign(genUITestBinding())
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	now = now.Add(maxGenUICallbackTTL + time.Second)
	if _, err := signer.Verify(data); !errors.Is(err, ErrCallbackExpired) {
		t.Fatalf("Verify() after the window = %v, want ErrCallbackExpired", err)
	}
}

func TestGenUICallbackSignRejectsIncompleteBinding(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{})
	cases := map[string]func(*GenUICallback){
		"no artifact": func(b *GenUICallback) { b.ArtifactID = "" },
		"no revision": func(b *GenUICallback) { b.ArtifactVersion = 0 },
		"no node":     func(b *GenUICallback) { b.NodeID = "" },
		"no action":   func(b *GenUICallback) { b.ActionID = "" },
		"bad target":  func(b *GenUICallback) { b.Target = "nope" },
	}
	for name, mutate := range cases {
		binding := genUITestBinding()
		mutate(&binding)
		if _, err := signer.Sign(binding); !errors.Is(err, ErrInvalidCallbackSignature) {
			t.Fatalf("Sign(%s) = %v, want ErrInvalidCallbackSignature", name, err)
		}
	}
}

func TestGenUICallbackSignerForgetsOldButtons(t *testing.T) {
	now := genUITestStamp()
	signer := genUITestSigner(t, &now, CallbackSignerOptions{Limit: 2, TTL: time.Hour})
	payloads := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		data, err := signer.Sign(genUITestBinding())
		if err != nil {
			t.Fatalf("Sign() error = %v", err)
		}
		payloads = append(payloads, data)
	}
	if got := signer.Len(); got != 2 {
		t.Fatalf("Len() = %d, want the signer inside its limit", got)
	}
	// The signer keeps the newest buttons it published: the two it evicted are
	// refused and the two it just minted stay pressable.
	for _, evicted := range payloads[:2] {
		if _, err := signer.Verify(evicted); !errors.Is(err, ErrCallbackUnknown) {
			t.Fatalf("Verify(evicted) = %v, want ErrCallbackUnknown", err)
		}
	}
	for _, kept := range payloads[2:] {
		if _, err := signer.Verify(kept); err != nil {
			t.Fatalf("Verify(newest) error = %v, want the newest buttons kept", err)
		}
	}
	now = now.Add(2 * time.Hour)
	if _, err := signer.Sign(genUITestBinding()); err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if got := signer.Len(); got != 1 {
		t.Fatalf("Len() after the window = %d, want the expired bindings dropped", got)
	}
}

func TestIsGenUICallbackData(t *testing.T) {
	if !IsGenUICallbackData("hcg:token.exp.mac") {
		t.Fatal("IsGenUICallbackData(genui) = false")
	}
	for _, data := range []string{"", "hcb:card:approve:1", "genui", "hcg"} {
		if IsGenUICallbackData(data) {
			t.Fatalf("IsGenUICallbackData(%q) = true", data)
		}
	}
}

// flipLastChar changes the last character of one payload, so its signature no
// longer verifies.
func flipLastChar(in string) string {
	if in == "" {
		return "x"
	}
	last := in[len(in)-1]
	replacement := byte('A')
	if last == 'A' {
		replacement = 'B'
	}
	return in[:len(in)-1] + string(replacement)
}
