package protocol

import (
	"strings"
	"testing"
)

// testQuotaBucket returns a bucket that validates as it stands.
func testQuotaBucket() QuotaBucket {
	return QuotaBucket{
		ID:                "claude:5h",
		Provider:          "claude",
		ProviderDisplay:   "Claude",
		Label:             "Session",
		Window:            QuotaWindowFiveHour,
		Used:              12,
		Limit:             100,
		Percent:           12,
		PaceMarkerPercent: 50,
		Availability:      QuotaAvailabilityAvailable,
	}
}

func TestQuotaEnums(t *testing.T) {
	t.Run("QuotaWindowKind", func(t *testing.T) {
		assertEnumAccessors(t, quotaWindowKinds, QuotaWindowKindValues,
			QuotaWindowKind.IsValid, QuotaWindowKind.Validate)
	})
	t.Run("QuotaAvailability", func(t *testing.T) {
		assertEnumAccessors(t, quotaAvailabilities, QuotaAvailabilityValues,
			QuotaAvailability.IsValid, QuotaAvailability.Validate)
	})
	t.Run("QuotaUnavailableReason", func(t *testing.T) {
		assertEnumAccessors(t, quotaUnavailableReasons, QuotaUnavailableReasonValues,
			QuotaUnavailableReason.IsValid, QuotaUnavailableReason.Validate)
	})
}

func TestQuotaWindowKindMapping(t *testing.T) {
	cases := []struct {
		window QuotaWindow
		want   QuotaWindowKind
	}{
		{window: QuotaWindowFiveHour, want: QuotaWindowKindSession},
		{window: QuotaWindowWeekly, want: QuotaWindowKindWeekly},
		{window: QuotaWindowMonthly, want: QuotaWindowKindMonthly},
		{window: QuotaWindowDaily, want: QuotaWindowKindOther},
		{window: QuotaWindowTask, want: QuotaWindowKindOther},
	}
	for _, tc := range cases {
		t.Run(string(tc.window), func(t *testing.T) {
			if got := tc.window.Kind(); got != tc.want {
				t.Fatalf("%q kind = %q, want %q", tc.window, got, tc.want)
			}
			bucket := testQuotaBucket()
			bucket.Window = tc.window
			if got := bucket.Kind(); got != tc.want {
				t.Fatalf("bucket kind = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestQuotaWindowIDIsStable(t *testing.T) {
	t.Run("derives from provider, window and scope", func(t *testing.T) {
		if got := QuotaWindowID("Claude", QuotaWindowFiveHour, "Opus 4"); got != "claude:5h:opus-4" {
			t.Fatalf("QuotaWindowID = %q", got)
		}
	})
	t.Run("omits an empty scope", func(t *testing.T) {
		if got := QuotaWindowID("openai-codex", QuotaWindowWeekly, ""); got != "openai-codex:weekly" {
			t.Fatalf("QuotaWindowID = %q", got)
		}
	})
	t.Run("renaming the label keeps the identifier", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.ID = ""
		first := bucket.StableID()
		bucket.Label = "Five hour window"
		if second := bucket.StableID(); second != first {
			t.Fatalf("stable identifier changed with the label: %q -> %q", first, second)
		}
	})
	t.Run("explicit identifier wins", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.ID = "claude:session:primary"
		if got := bucket.StableID(); got != "claude:session:primary" {
			t.Fatalf("StableID = %q", got)
		}
	})
}

func TestUsageAndContextSnapshotNormalize(t *testing.T) {
	t.Run("fills the identifier of every bucket", func(t *testing.T) {
		first := testQuotaBucket()
		first.ID = ""
		second := testQuotaBucket()
		second.ID = ""
		second.Provider = "openai-codex"
		second.Window = QuotaWindowWeekly
		snapshot := UsageAndContextSnapshot{
			SessionID: "sess_1",
			ProjectID: "proj_1",
			Context:   validContextThreshold(),
			Quotas:    []QuotaBucket{first, second},
			UpdatedAt: refTime(),
		}
		normalized := snapshot.Normalize()
		if normalized.Quotas[0].ID != "claude:5h" {
			t.Fatalf("first identifier = %q", normalized.Quotas[0].ID)
		}
		if normalized.Quotas[1].ID != "openai-codex:weekly" {
			t.Fatalf("second identifier = %q", normalized.Quotas[1].ID)
		}
		requireValid(t, normalized.Validate())
		if snapshot.Quotas[0].ID != "" {
			t.Fatalf("Normalize mutated the receiver")
		}
	})

	t.Run("resolves two buckets that derive the same identifier", func(t *testing.T) {
		first := testQuotaBucket()
		first.ID = ""
		second := testQuotaBucket()
		second.ID = ""
		second.Label = "Weekly"
		second.Window = QuotaWindowFiveHour
		normalized := normalizeQuotaBuckets([]QuotaBucket{first, second})
		if normalized[0].ID == normalized[1].ID {
			t.Fatalf("both buckets got %q", normalized[0].ID)
		}
		if normalized[1].ID != "claude:5h-2" {
			t.Fatalf("second identifier = %q", normalized[1].ID)
		}
	})

	t.Run("rejects duplicate explicit identifiers", func(t *testing.T) {
		snapshot := UsageAndContextSnapshot{
			SessionID: "sess_1",
			ProjectID: "proj_1",
			Context:   validContextThreshold(),
			Quotas:    []QuotaBucket{testQuotaBucket(), testQuotaBucket()},
			UpdatedAt: refTime(),
		}
		requireFieldViolation(t, snapshot.Validate(), "quotas")
	})
}

func TestQuotaBucketAvailability(t *testing.T) {
	t.Run("an unset availability means available", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.Availability = ""
		if !bucket.Available() {
			t.Fatalf("bucket without availability should be available")
		}
		requireValid(t, bucket.Validate())
	})

	t.Run("unsupported clears the measurement", func(t *testing.T) {
		bucket := testQuotaBucket().MarkUnsupported("API key accounts have no window")
		if bucket.Available() {
			t.Fatalf("bucket should be unavailable")
		}
		if bucket.Availability != QuotaAvailabilityUnavailable {
			t.Fatalf("availability = %q", bucket.Availability)
		}
		if bucket.UnavailableReason != QuotaUnavailableUnsupported {
			t.Fatalf("reason = %q", bucket.UnavailableReason)
		}
		if bucket.Used != 0 || bucket.Limit != 0 || bucket.Percent != 0 || bucket.ResetAt != nil {
			t.Fatalf("measurement should be cleared, got %+v", bucket)
		}
		requireValid(t, bucket.Validate())
	})

	t.Run("probe failure names probeFailed", func(t *testing.T) {
		bucket := testQuotaBucket().MarkProbeFailed("usage endpoint timed out")
		if bucket.UnavailableReason != QuotaUnavailableProbeFailed {
			t.Fatalf("reason = %q", bucket.UnavailableReason)
		}
		if bucket.UnavailableDetail != "usage endpoint timed out" {
			t.Fatalf("detail = %q", bucket.UnavailableDetail)
		}
		requireValid(t, bucket.Validate())
	})

	t.Run("marking available clears the reason", func(t *testing.T) {
		bucket := testQuotaBucket().MarkProbeFailed("timeout").MarkAvailable()
		if !bucket.Available() || bucket.UnavailableReason != "" || bucket.UnavailableDetail != "" {
			t.Fatalf("unexpected bucket %+v", bucket)
		}
		requireValid(t, bucket.Validate())
	})

	t.Run("unavailable without a reason is refused", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.Availability = QuotaAvailabilityUnavailable
		requireFieldViolation(t, bucket.Validate(), "unavailableReason")
	})

	t.Run("an unknown reason is refused", func(t *testing.T) {
		bucket := testQuotaBucket().MarkProbeFailed("timeout")
		bucket.UnavailableReason = "networkDown"
		requireFieldViolation(t, bucket.Validate(), "unavailableReason")
	})

	t.Run("an available bucket carries no reason", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.UnavailableReason = QuotaUnavailableUnsupported
		requireFieldViolation(t, bucket.Validate(), "unavailableReason")
		bucket = testQuotaBucket()
		bucket.UnavailableDetail = "leftover detail"
		requireFieldViolation(t, bucket.Validate(), "unavailableDetail")
	})

	t.Run("an unknown availability is refused", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.Availability = "maybe"
		requireFieldViolation(t, bucket.Validate(), "availability")
	})

	t.Run("an identifier with whitespace is refused", func(t *testing.T) {
		bucket := testQuotaBucket()
		bucket.ID = "claude :5h"
		requireFieldViolation(t, bucket.Validate(), "id")
		bucket.ID = " claude:5h"
		requireFieldViolation(t, bucket.Validate(), "id")
	})
}

func TestQuotaBucketJSONRoundTrip(t *testing.T) {
	bucket := testQuotaBucket()
	bucket.ResetAt = refTimePtr()
	out := assertJSONRoundTrip(t, bucket)
	if out.ID != bucket.ID || out.Availability != bucket.Availability {
		t.Fatalf("round trip lost fields: %+v", out)
	}

	unavailable := testQuotaBucket().MarkUnsupported("no window")
	out = assertJSONRoundTrip(t, unavailable)
	if out.UnavailableReason != QuotaUnavailableUnsupported {
		t.Fatalf("round trip lost the reason: %+v", out)
	}
}

func TestQuotaWindowKindErrorNamesAllowedValues(t *testing.T) {
	err := QuotaWindowKind("yearly").Validate()
	if err == nil {
		t.Fatalf("expected a validation error")
	}
	for _, want := range []string{"session", "weekly", "monthly", "other"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should name %q: %v", want, err)
		}
	}
}
