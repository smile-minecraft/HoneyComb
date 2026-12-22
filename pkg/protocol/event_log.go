package protocol

// EventLogTruncatedType is the type of the event that tells a client its
// cursor lies before the oldest event the daemon still holds. The events in
// between are gone, so whatever the client built from the stream may be out of
// date: it reads its lists and snapshots again and then goes on with the events
// that follow the notice.
//
// The notice is not part of the log. Its sequence number is the cursor it
// answers, so a client that does not know the type skips it as an event it has
// already seen.
const EventLogTruncatedType = "events.truncated"

// EventLogTruncated is the payload of an EventLogTruncatedType event.
type EventLogTruncated struct {
	// AfterSeq is the cursor the daemon could not answer completely.
	AfterSeq int64 `json:"afterSeq"`
	// FirstSeq is the oldest sequence number the daemon still holds, so the
	// client missed everything between AfterSeq and FirstSeq.
	FirstSeq int64 `json:"firstSeq"`
}

// Validate returns a *ValidationError describing every invalid field.
func (g EventLogTruncated) Validate() error {
	var v ValidationError
	requireNonNegative(&v, "afterSeq", g.AfterSeq)
	if g.FirstSeq <= g.AfterSeq {
		v.add("firstSeq", "must be greater than afterSeq")
	}
	return v.err()
}
