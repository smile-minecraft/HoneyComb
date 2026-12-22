package protocol

import "testing"

func TestEventLogTruncated(t *testing.T) {
	requireValid(t, EventLogTruncated{AfterSeq: 2, FirstSeq: 10}.Validate())
	requireFieldViolation(t, EventLogTruncated{AfterSeq: -1, FirstSeq: 10}.Validate(), "afterSeq")
	requireFieldViolation(t, EventLogTruncated{AfterSeq: 10, FirstSeq: 10}.Validate(), "firstSeq")
	requireJSONKeys(t, EventLogTruncated{}, "afterSeq", "firstSeq")
}
