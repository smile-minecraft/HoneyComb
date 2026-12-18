package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// runSearch implements "hivework search".
func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("search", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	layer := flags.String("layer", "", "layer to search: global, domain or project")
	domain := flags.String("domain", "", "domain id of a domain layer search")
	project := flags.String("project", "", "project id of a project layer search")
	limit := flags.Int("limit", 10, "maximum number of hits")
	tag := flags.String("tag", "", "comma separated tags every hit must carry")
	kind := flags.String("kind", "", "comma separated knowledge kinds to search")
	includeRetired := flags.Bool("retired", false, "include retired entries")
	asJSON := flags.Bool("json", false, "print the hits as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}

	query := strings.TrimSpace(strings.Join(flags.Args(), " "))
	if query == "" {
		return fail(stderr, "search needs a query, for example: hivework search rollback")
	}

	input := engine.KnowledgeSearchInput{
		Text:           query,
		Limit:          *limit,
		DomainID:       strings.TrimSpace(*domain),
		ProjectID:      strings.TrimSpace(*project),
		Tags:           splitList(*tag),
		IncludeRetired: *includeRetired,
	}
	for _, raw := range splitList(*kind) {
		knowledgeKind := protocol.KnowledgeKind(strings.ToLower(raw))
		if err := knowledgeKind.Validate(); err != nil {
			return fail(stderr, "kind %q: %v", raw, err)
		}
		input.Kinds = append(input.Kinds, knowledgeKind)
	}

	rawLayer := strings.ToLower(strings.TrimSpace(*layer))
	switch rawLayer {
	case "":
		// A project id selects the project layer; anything else searches the
		// layers every caller can see.
		if input.ProjectID != "" {
			input.Layer = protocol.KnowledgeLayerProject
		} else if input.DomainID != "" {
			input.Layer = protocol.KnowledgeLayerDomain
		} else {
			input.Layer = protocol.KnowledgeLayerGlobal
		}
	default:
		parsed, err := engine.ParseKnowledgeLayer(rawLayer)
		if err != nil {
			return fail(stderr, "%v", err)
		}
		input.Layer = parsed
	}
	// A project or domain search inherits the wider layers unless the caller
	// asked for one layer only by naming it explicitly.
	input.Inherit = rawLayer == ""

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	hits, err := eng.SearchKnowledge(ctx, input)
	if err != nil {
		return fail(stderr, "search memory: %v", err)
	}
	if *asJSON {
		payload := struct {
			Query string                `json:"query"`
			Layer string                `json:"layer"`
			Hits  []engine.KnowledgeHit `json:"hits"`
		}{Query: query, Layer: string(input.Layer), Hits: hits}
		if err := printJSON(stdout, payload); err != nil {
			return fail(stderr, "write hits: %v", err)
		}
		return exitOK
	}
	if err := printHits(stdout, query, input.Layer, hits); err != nil {
		return fail(stderr, "write hits: %v", err)
	}
	return exitOK
}

// printHits renders the search hits for a terminal.
func printHits(out io.Writer, query string, layer protocol.KnowledgeLayer, hits []engine.KnowledgeHit) error {
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(writer, "query\t%s\n", query)
	fmt.Fprintf(writer, "layer\t%s\n", layer)
	fmt.Fprintf(writer, "hits\t%d\n\n", len(hits))
	for index, hit := range hits {
		channels := make([]string, 0, 2)
		if hit.FTSRank > 0 {
			channels = append(channels, fmt.Sprintf("keyword #%d", hit.FTSRank))
		}
		if hit.VectorRank > 0 {
			channels = append(channels, fmt.Sprintf("vector #%d", hit.VectorRank))
		}
		if len(channels) == 0 {
			channels = append(channels, "matched")
		}
		fmt.Fprintf(writer, "%d\t%.4f\t%s\t%s/%s/%s\t%s\t%s\n",
			index+1, hit.Score, hit.Entry.KnowledgeID,
			hit.Entry.Layer, hit.Entry.Kind, hit.Entry.Type,
			hit.Entry.Title, strings.Join(channels, ", "))
		if summary := summarise(hit.Entry.Description, hit.Entry.Body); summary != "" {
			fmt.Fprintf(writer, "\t%s\n", summary)
		}
	}
	if len(hits) == 0 {
		fmt.Fprintln(writer, "(no hits)")
	}
	return writer.Flush()
}

// summarise renders the first non-empty line of an entry, clipped to a short
// length so a listing stays readable.
func summarise(candidates ...string) string {
	const maxLength = 160
	for _, candidate := range candidates {
		text := strings.TrimSpace(candidate)
		if text == "" {
			continue
		}
		if newline := strings.IndexAny(text, "\r\n"); newline >= 0 {
			text = strings.TrimSpace(text[:newline])
		}
		runes := []rune(text)
		if len(runes) > maxLength {
			return string(runes[:maxLength]) + "..."
		}
		return text
	}
	return ""
}
