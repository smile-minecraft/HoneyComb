package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
)

// roles are the run roles a scorecard can be computed for.
var roles = []string{"worker", "reviewer", "lead"}

// runScore implements "hivework score".
func runScore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("score", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	role := flags.String("role", "worker", "run role to score: worker, reviewer or lead")
	model := flags.String("model", "", "restrict the scorecard to one model")
	tags := flags.String("tags", "", "comma separated tech stack tags to select for")
	project := flags.String("project", "", "restrict to the runs of one project")
	asJSON := flags.Bool("json", false, "print the scorecard as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}

	normalised := strings.ToLower(strings.TrimSpace(*role))
	if !containsString(roles, normalised) {
		return fail(stderr, "role %q is not one of %s", *role, strings.Join(roles, ", "))
	}

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	input := engine.ScorecardInput{
		Role:  normalised,
		Model: strings.TrimSpace(*model),
		Tags:  splitList(*tags),
		Filter: engine.RunFilter{
			ProjectID: strings.TrimSpace(*project),
		},
	}
	card, err := eng.Scorecard(ctx, input)
	if err != nil {
		return fail(stderr, "score runs: %v", err)
	}
	candidates, err := eng.RecommendModel(ctx, engine.RecommendInput{
		Role:   input.Role,
		Tags:   input.Tags,
		Filter: input.Filter,
	})
	if err != nil {
		return fail(stderr, "recommend model: %v", err)
	}

	if *asJSON {
		payload := struct {
			Scorecard      eval.Scorecard   `json:"scorecard"`
			Recommendation []eval.Candidate `json:"recommendation"`
		}{Scorecard: card, Recommendation: candidates}
		if err := printJSON(stdout, payload); err != nil {
			return fail(stderr, "write scorecard: %v", err)
		}
		return exitOK
	}
	if err := printScorecard(stdout, card, candidates); err != nil {
		return fail(stderr, "write scorecard: %v", err)
	}
	return exitOK
}

// printScorecard renders the scorecard and the routing recommendation.
func printScorecard(out io.Writer, card eval.Scorecard, candidates []eval.Candidate) error {
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(writer, "role\t%s\n", card.Role)
	if card.Model != "" {
		fmt.Fprintf(writer, "model\t%s\n", card.Model)
	}
	if len(card.Tags) > 0 {
		fmt.Fprintf(writer, "tags\t%s\n", strings.Join(card.Tags, ", "))
	}
	fmt.Fprintf(writer, "runs\t%d\n", card.Samples)
	fmt.Fprintf(writer, "score\t%.1f\t(interval %.1f - %.1f)\n", card.Score, card.CI.Low, card.CI.High)
	fmt.Fprintln(writer)

	fmt.Fprintln(writer, "dimensions")
	fmt.Fprintln(writer, "  dimension\tweight\tscore\tinterval\tsamples")
	for _, dimension := range card.Dimensions {
		fmt.Fprintf(writer, "  %s\t%.2f\t%.1f\t%.1f - %.1f\t%d\n",
			dimension.Key, dimension.Weight, dimension.Score,
			dimension.CI.Low, dimension.CI.High, dimension.Samples)
	}
	fmt.Fprintln(writer)

	fmt.Fprintf(writer, "routing recommendation (%d)\n", len(candidates))
	for _, candidate := range candidates {
		fmt.Fprintf(writer, "  %d\t%s\tscore %.1f\truns %d\n",
			candidate.Rank, candidate.Model, candidate.Score, candidate.Samples)
	}
	if len(candidates) == 0 {
		fmt.Fprintln(writer, "  (no model has enough runs to be ranked)")
	}
	return writer.Flush()
}

// containsString reports whether values holds target.
func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
