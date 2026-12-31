package protocol

import (
	"fmt"
	"strings"
)

// QuotaWindowKind is the normalized class of a provider quota window. Providers
// publish their windows under their own names ("5h", "daily", "task"), so a
// reader that wants to group meters must not guess from the raw window string.
// The protocol converges every window onto this small closed set instead.
type QuotaWindowKind string

const (
	// QuotaWindowKindSession is the short rolling window of the current working
	// session, which is the five hour window most providers publish.
	QuotaWindowKindSession QuotaWindowKind = "session"
	// QuotaWindowKindWeekly is the rolling weekly window.
	QuotaWindowKindWeekly QuotaWindowKind = "weekly"
	// QuotaWindowKindMonthly is the monthly subscription window.
	QuotaWindowKindMonthly QuotaWindowKind = "monthly"
	// QuotaWindowKindOther is every window that is none of the three, such as a
	// per-task budget or a provider specific daily window.
	QuotaWindowKindOther QuotaWindowKind = "other"
)

var quotaWindowKinds = newEnumSet("kind",
	QuotaWindowKindSession, QuotaWindowKindWeekly, QuotaWindowKindMonthly, QuotaWindowKindOther)

// QuotaWindowKindValues returns every defined quota window kind.
func QuotaWindowKindValues() []QuotaWindowKind { return quotaWindowKinds.Values() }

// IsValid reports whether k is a defined quota window kind.
func (k QuotaWindowKind) IsValid() bool { return quotaWindowKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined quota window kind.
func (k QuotaWindowKind) Validate() error { return quotaWindowKinds.Validate(k) }

// Kind returns the normalized class of the window. The five hour window is the
// session window; the daily and per-task windows, and every window a future
// provider adds, fall into other so that a new window name never needs a new
// kind.
func (w QuotaWindow) Kind() QuotaWindowKind {
	switch w {
	case QuotaWindowFiveHour:
		return QuotaWindowKindSession
	case QuotaWindowWeekly:
		return QuotaWindowKindWeekly
	case QuotaWindowMonthly:
		return QuotaWindowKindMonthly
	default:
		return QuotaWindowKindOther
	}
}

// QuotaAvailability says whether a quota meter carries a usable measurement. A
// provider that does not publish a meter and a probe that failed are both
// unavailable: the UI shows why instead of an empty bar that reads as zero use.
type QuotaAvailability string

const (
	// QuotaAvailabilityAvailable means the bucket carries a measurement.
	QuotaAvailabilityAvailable QuotaAvailability = "available"
	// QuotaAvailabilityUnavailable means there is no measurement, and
	// UnavailableReason says why.
	QuotaAvailabilityUnavailable QuotaAvailability = "unavailable"
)

var quotaAvailabilities = newEnumSet("availability",
	QuotaAvailabilityAvailable, QuotaAvailabilityUnavailable)

// QuotaAvailabilityValues returns every defined quota availability.
func QuotaAvailabilityValues() []QuotaAvailability { return quotaAvailabilities.Values() }

// IsValid reports whether a is a defined quota availability.
func (a QuotaAvailability) IsValid() bool { return quotaAvailabilities.IsValid(a) }

// Validate returns a *ValidationError when a is not a defined availability.
func (a QuotaAvailability) Validate() error { return quotaAvailabilities.Validate(a) }

// QuotaUnavailableReason explains why a bucket carries no measurement.
type QuotaUnavailableReason string

const (
	// QuotaUnavailableUnsupported means the provider has no such meter at all,
	// for example an API key account with no subscription window.
	QuotaUnavailableUnsupported QuotaUnavailableReason = "unsupported"
	// QuotaUnavailableProbeFailed means the meter exists but the probe that
	// reads it failed, for example because the endpoint timed out.
	QuotaUnavailableProbeFailed QuotaUnavailableReason = "probeFailed"
)

var quotaUnavailableReasons = newEnumSet("unavailableReason",
	QuotaUnavailableUnsupported, QuotaUnavailableProbeFailed)

// QuotaUnavailableReasonValues returns every defined unavailable reason.
func QuotaUnavailableReasonValues() []QuotaUnavailableReason {
	return quotaUnavailableReasons.Values()
}

// IsValid reports whether r is a defined unavailable reason.
func (r QuotaUnavailableReason) IsValid() bool { return quotaUnavailableReasons.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined reason.
func (r QuotaUnavailableReason) Validate() error { return quotaUnavailableReasons.Validate(r) }

// QuotaWindowID builds the stable identifier of one quota meter from its
// provider, its window and an optional scope such as a per-model bucket. The
// identifier never carries the display label, so renaming or translating a
// label never renames the meter a client caches usage against.
func QuotaWindowID(provider string, window QuotaWindow, scope string) string {
	parts := make([]string, 0, 3)
	for _, part := range []string{provider, string(window), scope} {
		if slug := quotaIDSegment(part); slug != "" {
			parts = append(parts, slug)
		}
	}
	return strings.Join(parts, ":")
}

// quotaIDSegment lowercases one identifier segment and replaces every rune
// that is not a letter, a digit, a dot or a dash with a dash, so one identifier
// stays readable and safe in a URL path.
func quotaIDSegment(value string) string {
	lowered := strings.ToLower(strings.TrimSpace(value))
	if lowered == "" {
		return ""
	}
	var b strings.Builder
	dash := false
	for _, r := range lowered {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.':
			b.WriteRune(r)
			dash = false
		default:
			if !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// StableID returns the identifier the bucket keeps across reads. An explicit ID
// wins; otherwise the identifier is derived from the provider, the window and
// the scope the bucket reports, never from its display label alone.
func (q QuotaBucket) StableID() string {
	if id := strings.TrimSpace(q.ID); id != "" {
		return id
	}
	return QuotaWindowID(q.Provider, q.Window, q.Scope)
}

// Available reports whether the bucket carries a measurement. An unset
// availability means available, so a bucket built before the field existed
// keeps its meaning.
func (q QuotaBucket) Available() bool {
	return q.Availability != QuotaAvailabilityUnavailable
}

// MarkAvailable returns a copy of the bucket that carries a measurement.
func (q QuotaBucket) MarkAvailable() QuotaBucket {
	q.Availability = QuotaAvailabilityAvailable
	q.UnavailableReason = ""
	q.UnavailableDetail = ""
	return q
}

// MarkUnsupported returns a copy of the bucket for a meter the provider does
// not publish. A reason outside the defined set is kept as probeFailed so a
// reader never sees an unknown reason on the wire.
func (q QuotaBucket) MarkUnsupported(detail string) QuotaBucket {
	return q.MarkUnavailable(QuotaUnavailableUnsupported, detail)
}

// MarkProbeFailed returns a copy of the bucket for a meter whose probe failed.
func (q QuotaBucket) MarkProbeFailed(detail string) QuotaBucket {
	return q.MarkUnavailable(QuotaUnavailableProbeFailed, detail)
}

// MarkUnavailable returns a copy of the bucket that carries no usable
// measurement. The measurement fields are cleared so a stale reading can never
// be mistaken for a fresh one.
func (q QuotaBucket) MarkUnavailable(reason QuotaUnavailableReason, detail string) QuotaBucket {
	q.Availability = QuotaAvailabilityUnavailable
	q.UnavailableReason = reason
	q.UnavailableDetail = strings.TrimSpace(detail)
	q.Used = 0
	q.Limit = 0
	q.Percent = 0
	q.ResetAt = nil
	return q
}

// validateQuotaBucketFields checks the availability semantics of one bucket.
// An unavailable bucket must name why; an available bucket must not carry a
// reason, because a reason without an unavailability is a contradiction a
// reader cannot render.
func validateQuotaBucketFields(v *ValidationError, q QuotaBucket) {
	if q.ID != "" && strings.TrimSpace(q.ID) != q.ID {
		v.add("id", "must not have surrounding whitespace")
	}
	if q.ID != "" && strings.ContainsAny(q.ID, " \t\r\n") {
		v.add("id", "must not contain whitespace")
	}
	availability := q.Availability
	if availability == "" {
		availability = QuotaAvailabilityAvailable
	}
	quotaAvailabilities.collect(v, "availability", availability)
	switch availability {
	case QuotaAvailabilityUnavailable:
		if strings.TrimSpace(string(q.UnavailableReason)) == "" {
			v.add("unavailableReason", "is required when the bucket is unavailable")
			return
		}
		quotaUnavailableReasons.collect(v, "unavailableReason", q.UnavailableReason)
	case QuotaAvailabilityAvailable:
		if q.UnavailableReason != "" {
			v.add("unavailableReason", "must be empty when the bucket is available")
		}
		if q.UnavailableDetail != "" {
			v.add("unavailableDetail", "must be empty when the bucket is available")
		}
	}
}

// normalizeQuotaBuckets fills the stable identifier of every bucket and
// resolves a second bucket that derives the same identifier, so two meters of
// one provider never share a cache key.
func normalizeQuotaBuckets(buckets []QuotaBucket) []QuotaBucket {
	if len(buckets) == 0 {
		return nil
	}
	out := make([]QuotaBucket, len(buckets))
	seen := make(map[string]int, len(buckets))
	for i, bucket := range buckets {
		id := bucket.StableID()
		if id == "" {
			id = fmt.Sprintf("quota-%d", i)
		}
		if count, taken := seen[id]; taken {
			seen[id] = count + 1
			id = fmt.Sprintf("%s-%d", id, count+1)
		}
		seen[id] = 1
		bucket.ID = id
		out[i] = bucket
	}
	return out
}

// duplicateQuotaID reports the first identifier two buckets share, so a caller
// that filled the identifiers itself hears about the collision instead of
// losing one meter from a map keyed by identifier.
func duplicateQuotaID(buckets []QuotaBucket) string {
	seen := make(map[string]struct{}, len(buckets))
	for _, bucket := range buckets {
		id := strings.TrimSpace(bucket.ID)
		if id == "" {
			continue
		}
		if _, taken := seen[id]; taken {
			return id
		}
		seen[id] = struct{}{}
	}
	return ""
}
