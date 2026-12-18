package telemetry

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
)

// EvalMeta carries the facts the scorecard engine needs for one run that run
// telemetry does not record: the tech stack the run touched, the risk it was
// dispatched under and its review outcome.
type EvalMeta struct {
	// Tags is the tech stack the run touched.
	Tags []string
	// Risk groups the run for cost comparison.
	Risk string
	// Outcome is the review and verification result of the run.
	Outcome eval.Outcome
}

// EvalRecords loads the stored runs matching filter and pairs each one with
// the scorecard metadata supplied by the caller, keyed by run identifier.
//
// A run without metadata is still returned, with an empty tag list, an empty
// risk and a zero outcome, so its telemetry keeps contributing to the hygiene,
// stability and efficiency dimensions while the first-pass dimension correctly
// ignores it.
func (i *Ingester) EvalRecords(ctx context.Context, filter TelemetryFilter, meta map[string]EvalMeta) ([]eval.Record, error) {
	rows, err := i.ListTelemetry(ctx, filter)
	if err != nil {
		return nil, err
	}
	records := make([]eval.Record, 0, len(rows))
	for _, row := range rows {
		entry := meta[row.RunID]
		records = append(records, eval.Record{
			RunID:     row.RunID,
			Tags:      entry.Tags,
			Risk:      entry.Risk,
			Telemetry: row,
			Outcome:   entry.Outcome,
		})
	}
	return records, nil
}

// RecommendModel scores the stored runs of a role and tech stack and ranks the
// models that executed them, which is the routing question HiveWork asks before
// it dispatches work.
//
// The runs are selected by filter and then grouped by model inside the
// scorecard engine; the recommender supplied by the caller controls the weight
// profiles, the minimum sample size and the confidence level.
func (i *Ingester) RecommendModel(ctx context.Context, filter TelemetryFilter, meta map[string]EvalMeta, recommender eval.Recommender, role string, tags []string) ([]eval.Candidate, error) {
	records, err := i.EvalRecords(ctx, filter, meta)
	if err != nil {
		return nil, err
	}
	return recommender.RecommendModel(records, role, tags)
}
