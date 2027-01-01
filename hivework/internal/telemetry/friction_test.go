package telemetry

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// frictionBase is the fixed instant the friction tests run on.
var frictionBase = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

// validFrictionEvents returns one valid observation per kind, so every test
// works on records the schema accepts.
func validFrictionEvents() []FrictionEvent {
	return []FrictionEvent{
		{Kind: FrictionToolError, At: frictionBase, Tool: FrictionToolRunPreset, Count: 2},
		{Kind: FrictionToolRetry, At: frictionBase.Add(time.Second), Tool: FrictionToolEdit, Attempt: 2},
		{Kind: FrictionRefusal, At: frictionBase.Add(2 * time.Second), Code: RefusalOutOfScopePath, Count: 3},
		{Kind: FrictionCapSpill, At: frictionBase.Add(3 * time.Second), Bytes: 4096},
		{Kind: FrictionExecGateWait, At: frictionBase.Add(4 * time.Second), DurationMs: 1200},
		{Kind: FrictionACPLatency, At: frictionBase.Add(5 * time.Second), DurationMs: 350},
		{Kind: FrictionInterrupt, At: frictionBase.Add(6 * time.Second), Count: 1},
		{Kind: FrictionSteer, At: frictionBase.Add(7 * time.Second), Count: 2},
	}
}

// TestFrictionEventValidateAcceptsEveryKindAndEnumValue pins the positive side
// of the schema: every kind and every enum member the package publishes is a
// record Validate accepts.
func TestFrictionEventValidateAcceptsEveryKindAndEnumValue(t *testing.T) {
	for _, event := range validFrictionEvents() {
		if err := event.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", event, err)
		}
	}
	for _, code := range FrictionRefusalCodes() {
		event := FrictionEvent{Kind: FrictionRefusal, At: frictionBase, Code: code}
		if err := event.Validate(); err != nil {
			t.Errorf("refusal code %q was refused: %v", code, err)
		}
	}
	for _, tool := range FrictionTools() {
		for _, kind := range []string{FrictionToolError, FrictionToolRetry} {
			event := FrictionEvent{Kind: kind, At: frictionBase, Tool: tool, Attempt: 1}
			if err := event.Validate(); err != nil {
				t.Errorf("%s with tool %q was refused: %v", kind, tool, err)
			}
		}
	}
	if len(FrictionKinds()) != 8 {
		t.Errorf("FrictionKinds() has %d kinds, want the 8 documented ones", len(FrictionKinds()))
	}
	if len(FrictionRefusalCodes()) != 30 {
		t.Errorf("FrictionRefusalCodes() has %d codes, want the 30 documented ones", len(FrictionRefusalCodes()))
	}
}

// TestFrictionEventValidateRefusesAnythingOutsideTheEnums pins the negative
// side: free text, an unknown enum member, a code on a kind that has none and
// a negative measurement are all refused.
func TestFrictionEventValidateRefusesAnythingOutsideTheEnums(t *testing.T) {
	cases := map[string]FrictionEvent{
		"unknown kind":        {Kind: "frustration", At: frictionBase},
		"empty kind":          {At: frictionBase},
		"unknown code":        {Kind: FrictionRefusal, At: frictionBase, Code: "because I said so"},
		"empty code":          {Kind: FrictionRefusal, At: frictionBase},
		"unknown tool":        {Kind: FrictionToolError, At: frictionBase, Tool: "bash -c rm -rf"},
		"empty tool":          {Kind: FrictionToolError, At: frictionBase},
		"code on a spill":     {Kind: FrictionCapSpill, At: frictionBase, Bytes: 10, Code: RefusalNoChanges},
		"tool on a spill":     {Kind: FrictionCapSpill, At: frictionBase, Bytes: 10, Tool: FrictionToolRead},
		"code on a latency":   {Kind: FrictionACPLatency, At: frictionBase, DurationMs: 5, Code: RefusalGitFailure},
		"missing time":        {Kind: FrictionInterrupt},
		"negative count":      {Kind: FrictionInterrupt, At: frictionBase, Count: -1},
		"negative bytes":      {Kind: FrictionCapSpill, At: frictionBase, Bytes: -1},
		"spill without size":  {Kind: FrictionCapSpill, At: frictionBase},
		"negative duration":   {Kind: FrictionExecGateWait, At: frictionBase, DurationMs: -5},
		"retry without a try": {Kind: FrictionToolRetry, At: frictionBase, Tool: FrictionToolEdit},
		"negative attempt":    {Kind: FrictionToolRetry, At: frictionBase, Tool: FrictionToolEdit, Attempt: -1},
	}
	for name, event := range cases {
		err := event.Validate()
		if err == nil {
			t.Errorf("%s: Validate(%+v) = nil, want a refusal", name, event)
			continue
		}
		if !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidArgument", name, err)
		}
	}
}

// TestFrictionEventJSONCarriesOnlyNumbersAndEnums pins that a record has no
// field outside the schema: the key set of a fully populated record is exactly
// the documented list, so there is nowhere for a reason, a message or a
// conversation to be stored.
func TestFrictionEventJSONCarriesOnlyNumbersAndEnums(t *testing.T) {
	full := FrictionEvent{
		Kind:       FrictionRefusal,
		At:         frictionBase,
		Code:       RefusalNoChanges,
		Tool:       FrictionToolEdit,
		Attempt:    2,
		Count:      3,
		Bytes:      4096,
		DurationMs: 12,
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded) != len(frictionJSONFields) {
		t.Errorf("a full record has %d fields, want %d: %s", len(decoded), len(frictionJSONFields), raw)
	}
	for _, field := range frictionJSONFields {
		if _, ok := decoded[field]; !ok {
			t.Errorf("the field %q is missing from %s", field, raw)
		}
	}
	for key := range decoded {
		if !containsString(frictionJSONFields, key) {
			t.Errorf("the field %q is not in the documented schema", key)
		}
	}
	// A record that carries anything else does not decode, which is what stops
	// a free text field from being stored at all.
	withReason := append([]byte(nil), raw[:len(raw)-1]...)
	withReason = append(withReason, []byte(`,"reason":"the model refused"`)...)
	if _, err := decodeFrictionEvent(withReason); err == nil {
		t.Errorf("a record with a reason field decoded, want a refusal")
	}
	for _, event := range validFrictionEvents() {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatalf("marshal %+v: %v", event, err)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		for key := range keys {
			if !containsString(frictionJSONFields, key) {
				t.Errorf("the record %s carries the undocumented field %q", raw, key)
			}
		}
	}
}

// TestFrictionReportIsIndependentOfInputOrder pins the determinism of the
// report: the same observations in any order produce the same report and the
// same bytes.
func TestFrictionReportIsIndependentOfInputOrder(t *testing.T) {
	events := validFrictionEvents()
	first := FrictionReport(events, nil)
	reversed := make([]FrictionEvent, 0, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		reversed = append(reversed, events[i])
	}
	second := FrictionReport(reversed, nil)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("the report changed with the input order:\n%+v\n%+v", first, second)
	}
	shuffled := []FrictionEvent{events[3], events[0], events[6], events[2], events[7], events[1], events[5], events[4]}
	third := FrictionReport(shuffled, nil)
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("the report changed with a shuffled input:\n%+v\n%+v", first, third)
	}
	firstRaw, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	secondRaw, err := json.Marshal(third)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(firstRaw) != string(secondRaw) {
		t.Errorf("the report serialised differently:\n%s\n%s", firstRaw, secondRaw)
	}
	if strings.Contains(string(firstRaw), frictionBase.Format("2006-01-02")) {
		t.Errorf("the report holds a wall clock date: %s", firstRaw)
	}
}

// TestFrictionReportCountsAndRates pins the numbers of the report.
func TestFrictionReportCountsAndRates(t *testing.T) {
	events := validFrictionEvents()
	events = append(events, FrictionEvent{Kind: FrictionRefusal, At: frictionBase.Add(8 * time.Second), Code: RefusalReadOnlyRole})
	report := FrictionReport(events, nil)
	if report.Observations != 9 {
		t.Errorf("Observations = %d, want 9", report.Observations)
	}
	if report.ToolErrors != 2 || report.ToolRetries != 1 {
		t.Errorf("tool errors/retries = %d/%d, want 2/1", report.ToolErrors, report.ToolRetries)
	}
	if report.ToolRetryRate != 0.5 {
		t.Errorf("ToolRetryRate = %v, want 0.5", report.ToolRetryRate)
	}
	if report.Refusals != 4 {
		t.Errorf("Refusals = %d, want 4", report.Refusals)
	}
	want := []CodeCount{{Code: RefusalOutOfScopePath, Count: 3}, {Code: RefusalReadOnlyRole, Count: 1}}
	if !reflect.DeepEqual(report.RefusalsByCode, want) {
		t.Errorf("RefusalsByCode = %+v, want %+v sorted by code", report.RefusalsByCode, want)
	}
	if report.CapSpills != 1 || report.CapSpillBytes != 4096 {
		t.Errorf("cap spills = %d/%d bytes, want 1/4096", report.CapSpills, report.CapSpillBytes)
	}
	if report.CapSpillRate != 0.1111 {
		t.Errorf("CapSpillRate = %v, want 0.1111", report.CapSpillRate)
	}
	if report.ExecGateWaitMs.Samples != 1 || report.ExecGateWaitMs.Total != 1200 || report.ExecGateWaitMs.Max != 1200 {
		t.Errorf("ExecGateWaitMs = %+v, want one sample of 1200ms", report.ExecGateWaitMs)
	}
	if report.ACPLatencyMs.Total != 350 {
		t.Errorf("ACPLatencyMs = %+v, want 350ms", report.ACPLatencyMs)
	}
	if report.Interrupts != 1 || report.Steers != 2 {
		t.Errorf("interrupts/steers = %d/%d, want 1/2", report.Interrupts, report.Steers)
	}
	if report.Runs != nil {
		t.Errorf("Runs = %+v, want it left out without run telemetry", report.Runs)
	}
}

// TestFrictionReportFoldsRepeatedSamples pins that a record with a count folds
// its measurement that many times, so a batched observation reports the same
// numbers as the individual ones.
func TestFrictionReportFoldsRepeatedSamples(t *testing.T) {
	batched := []FrictionEvent{{Kind: FrictionExecGateWait, At: frictionBase, DurationMs: 100, Count: 3}}
	report := FrictionReport(batched, nil)
	if report.ExecGateWaitMs.Samples != 3 {
		t.Errorf("Samples = %d, want 3", report.ExecGateWaitMs.Samples)
	}
	if report.ExecGateWaitMs.Total != 300 {
		t.Errorf("Total = %d, want 300", report.ExecGateWaitMs.Total)
	}
	if report.ExecGateWaitMs.Mean != 100 {
		t.Errorf("Mean = %v, want 100", report.ExecGateWaitMs.Mean)
	}
	individual := []FrictionEvent{
		{Kind: FrictionExecGateWait, At: frictionBase, DurationMs: 100},
		{Kind: FrictionExecGateWait, At: frictionBase.Add(time.Second), DurationMs: 100},
		{Kind: FrictionExecGateWait, At: frictionBase.Add(2 * time.Second), DurationMs: 100},
	}
	if other := FrictionReport(individual, nil); !reflect.DeepEqual(report.ExecGateWaitMs, other.ExecGateWaitMs) {
		t.Errorf("a batched observation reported %+v, want %+v", report.ExecGateWaitMs, other.ExecGateWaitMs)
	}
}

// TestFrictionReportSummarisesRunTelemetry pins the run section: the counters
// of the stored run telemetry are summed and the rates divide by the steps.
func TestFrictionReportSummarisesRunTelemetry(t *testing.T) {
	runs := []protocol.RunTelemetry{
		{Steps: 10, PreflightRejects: 1, PolicyDenies: 2, OutputSpillCount: 4, ExecQueueWaitMs: 30, LoopBreakerTrips: 1, CompactionCount: 2},
		{Steps: 30, PreflightRejects: 3, PolicyDenies: 6, OutputSpillCount: 8, ExecQueueWaitMs: 70, LoopBreakerTrips: 0, CompactionCount: 1},
	}
	report := FrictionReport(nil, runs)
	if report.Runs == nil {
		t.Fatal("Runs = nil, want the run section")
	}
	got := *report.Runs
	if got.Runs != 2 || got.Steps != 40 {
		t.Errorf("runs/steps = %d/%d, want 2/40", got.Runs, got.Steps)
	}
	if got.PreflightRejects != 4 || got.PolicyDenies != 8 || got.OutputSpillCount != 12 {
		t.Errorf("counters = %+v, want the sums", got)
	}
	if got.ExecQueueWaitMs != 100 || got.LoopBreakerTrips != 1 || got.CompactionCount != 3 {
		t.Errorf("counters = %+v, want the sums", got)
	}
	if got.PolicyDenyRate != 0.2 || got.OutputSpillRate != 0.3 || got.PreflightRejectRate != 0.1 {
		t.Errorf("rates = %v/%v/%v, want 0.2/0.3/0.1", got.PolicyDenyRate, got.OutputSpillRate, got.PreflightRejectRate)
	}
	reversed := []protocol.RunTelemetry{runs[1], runs[0]}
	if other := FrictionReport(nil, reversed); !reflect.DeepEqual(report, other) {
		t.Errorf("the run section changed with the input order: %+v, want %+v", other.Runs, report.Runs)
	}
	empty := FrictionReport(nil, []protocol.RunTelemetry{{}})
	if empty.Runs == nil || empty.Runs.PolicyDenyRate != 0 {
		t.Errorf("a run without steps reported %+v, want zero rates", empty.Runs)
	}
}
