package telemetry

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// appendChunks stores every chunk and fails the test on the first error.
func appendChunks(t *testing.T, ingester *Ingester, chunks ...protocol.TranscriptChunk) {
	t.Helper()
	ctx := testContext(t)
	for _, chunk := range chunks {
		if err := ingester.AppendTranscript(ctx, chunk); err != nil {
			t.Fatalf("AppendTranscript(%s): %v", chunk.TranscriptID, err)
		}
	}
}

// hitIDs returns the identifiers of the search hits in result order.
func hitIDs(hits []TranscriptHit) []string {
	ids := make([]string, 0, len(hits))
	for _, hit := range hits {
		ids = append(ids, hit.TranscriptID)
	}
	return ids
}

// search runs a query and fails the test on error.
func search(t *testing.T, ingester *Ingester, req TranscriptQuery) []TranscriptHit {
	t.Helper()
	hits, err := ingester.SearchTranscripts(testContext(t), req)
	if err != nil {
		t.Fatalf("SearchTranscripts(%q) = %v", req.Query, err)
	}
	return hits
}

// assertIDs fails unless the hits match want exactly and in order.
func assertIDs(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("hits = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("hits = %v, want %v", got, want)
		}
	}
}

func TestAppendTranscriptIsSearchable(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	chunk := testTranscript("transcript-1", "the sandbox timed out while rebuilding the sqlite index")
	if err := ingester.AppendTranscript(ctx, chunk); err != nil {
		t.Fatalf("AppendTranscript() = %v", err)
	}

	if got := scalarInt(t, s, "SELECT count(*) FROM transcripts"); got != 1 {
		t.Fatalf("stored transcripts = %d, want 1", got)
	}
	if got := countEvents(t, s, EventTranscriptAppended); got != 1 {
		t.Fatalf("transcript events = %d, want 1", got)
	}
	if err := ingester.CheckTranscriptIndex(ctx); err != nil {
		t.Fatalf("CheckTranscriptIndex() = %v", err)
	}

	hits := search(t, ingester, TranscriptQuery{Query: "sqlite"})
	if len(hits) != 1 {
		t.Fatalf("SearchTranscripts() returned %d hits, want 1", len(hits))
	}
	hit := hits[0]
	if hit.TranscriptID != chunk.TranscriptID || hit.SessionID != chunk.SessionID {
		t.Fatalf("hit = %+v, want the appended chunk", hit)
	}
	if hit.ProjectID != chunk.ProjectID || hit.WorkID != chunk.WorkID {
		t.Fatalf("hit scope = %+v, want the chunk scope", hit)
	}
	if hit.Source != chunk.Source || hit.Role != chunk.Role {
		t.Fatalf("hit origin = %+v, want the chunk origin", hit)
	}
	if hit.Content != chunk.Content {
		t.Fatalf("hit content = %q, want %q", hit.Content, chunk.Content)
	}
	if hit.Rank != 1 {
		t.Fatalf("hit rank = %d, want 1", hit.Rank)
	}
	if !hit.CreatedAt.Equal(baseStarted) {
		t.Fatalf("hit createdAt = %v, want %v", hit.CreatedAt, baseStarted)
	}
	if !strings.Contains(hit.Snippet, "[sqlite]") {
		t.Fatalf("snippet = %q, want the matched term highlighted", hit.Snippet)
	}
	if math.IsNaN(hit.Relevance) || math.IsInf(hit.Relevance, 0) {
		t.Fatalf("relevance = %g, want a finite bm25 score", hit.Relevance)
	}
}

func TestAppendTranscriptIsIdempotent(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	chunk := testTranscript("transcript-1", "the sandbox timed out")
	for i := 0; i < 3; i++ {
		if err := ingester.AppendTranscript(ctx, chunk); err != nil {
			t.Fatalf("AppendTranscript() call %d = %v", i, err)
		}
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM transcripts"); got != 1 {
		t.Fatalf("stored transcripts = %d, want 1", got)
	}
	if got := countEvents(t, s, EventTranscriptAppended); got != 1 {
		t.Fatalf("transcript events = %d, want 1", got)
	}
	if err := ingester.CheckTranscriptIndex(ctx); err != nil {
		t.Fatalf("CheckTranscriptIndex() = %v", err)
	}
	assertIDs(t, hitIDs(search(t, ingester, TranscriptQuery{Query: "sandbox"})), []string{"transcript-1"})
}

func TestAppendTranscriptReplacesChangedContent(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	appendChunks(t, ingester, testTranscript("transcript-1", "the sandbox timed out"))

	updated := testTranscript("transcript-1", "the queue drained cleanly")
	updated.CreatedAt = baseStarted.Add(time.Minute)
	if err := ingester.AppendTranscript(ctx, updated); err != nil {
		t.Fatalf("AppendTranscript() = %v", err)
	}

	if got := scalarInt(t, s, "SELECT count(*) FROM transcripts"); got != 1 {
		t.Fatalf("stored transcripts = %d, want 1 row", got)
	}
	if got := countEvents(t, s, EventTranscriptAppended); got != 2 {
		t.Fatalf("transcript events = %d, want 2", got)
	}
	// The stale content is gone from the index, which only holds if the update
	// trigger ran.
	assertIDs(t, hitIDs(search(t, ingester, TranscriptQuery{Query: "sandbox"})), []string{})
	assertIDs(t, hitIDs(search(t, ingester, TranscriptQuery{Query: "queue"})), []string{"transcript-1"})
	if err := ingester.CheckTranscriptIndex(ctx); err != nil {
		t.Fatalf("CheckTranscriptIndex() = %v", err)
	}
}

func TestAppendTranscriptRejectsInvalidChunks(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*protocol.TranscriptChunk)
	}{
		{name: "missing transcript id", mutate: func(c *protocol.TranscriptChunk) { c.TranscriptID = "  " }},
		{name: "missing session id", mutate: func(c *protocol.TranscriptChunk) { c.SessionID = "" }},
		{name: "missing project id", mutate: func(c *protocol.TranscriptChunk) { c.ProjectID = "" }},
		{name: "missing source", mutate: func(c *protocol.TranscriptChunk) { c.Source = "" }},
		{name: "missing role", mutate: func(c *protocol.TranscriptChunk) { c.Role = "" }},
		{name: "empty content", mutate: func(c *protocol.TranscriptChunk) { c.Content = "" }},
		{name: "missing created time", mutate: func(c *protocol.TranscriptChunk) { c.CreatedAt = time.Time{} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester, s := testIngester(t)
			ctx := testContext(t)

			chunk := testTranscript("transcript-1", "content")
			tt.mutate(&chunk)
			if err := ingester.AppendTranscript(ctx, chunk); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("AppendTranscript() = %v, want it to wrap ErrInvalidArgument", err)
			}
			if got := scalarInt(t, s, "SELECT count(*) FROM transcripts"); got != 0 {
				t.Fatalf("stored transcripts = %d, want 0", got)
			}
			if got := scalarInt(t, s, "SELECT count(*) FROM event_log"); got != 0 {
				t.Fatalf("events = %d, want 0", got)
			}
		})
	}
}

func TestSearchTranscriptsEscapesFTS5Syntax(t *testing.T) {
	ingester, _ := testIngester(t)
	appendChunks(t, ingester,
		testTranscript("doc-alpha", "alpha beta"),
		testTranscript("doc-quote", `quote "mark" here`),
		testTranscript("doc-boolean", "NEAR unreachable"),
		testTranscript("doc-column", "column: value"),
		testTranscript("doc-star", "star wildcard"),
		testTranscript("doc-paren", "parenthesis (test)"),
	)

	tests := []struct {
		name    string
		query   string
		wantIDs []string
	}{
		{name: "plain term", query: "alpha", wantIDs: []string{"doc-alpha"}},
		{name: "two terms must both occur", query: "alpha beta", wantIDs: []string{"doc-alpha"}},
		{name: "term order does not matter", query: "beta alpha", wantIDs: []string{"doc-alpha"}},
		{name: "a missing term excludes the chunk", query: "alpha widget", wantIDs: []string{}},
		{name: "a minus sign is not a negated term", query: "-alpha", wantIDs: []string{"doc-alpha"}},
		{name: "a colon is not a column filter", query: "column: value", wantIDs: []string{"doc-column"}},
		{name: "an embedded quote is escaped", query: `"mark"`, wantIDs: []string{"doc-quote"}},
		{name: "boolean operators are literal", query: "alpha OR beta", wantIDs: []string{}},
		{name: "a bare separator is not a column filter", query: "column:value", wantIDs: []string{"doc-column"}},
		{name: "parentheses do not group", query: "(alpha)", wantIDs: []string{"doc-alpha"}},
		{name: "a caret is literal", query: "^alpha", wantIDs: []string{"doc-alpha"}},
		{name: "a star term is a prefix query", query: "wildcard*", wantIDs: []string{"doc-star"}},
		{name: "a star term also matches a longer token", query: "wild*", wantIDs: []string{"doc-star"}},
		{name: "a lone star is dropped", query: "star *", wantIDs: []string{"doc-star"}},
		{name: "the near function is not evaluated", query: "NEAR(alpha beta)", wantIDs: []string{}},
		{name: "a term that does not occur matches nothing", query: "nonexistent", wantIDs: []string{}},
		{name: "trailing punctuation is literal", query: "column:value,", wantIDs: []string{"doc-column"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := search(t, ingester, TranscriptQuery{Query: tt.query})
			assertIDs(t, hitIDs(hits), tt.wantIDs)
		})
	}
}

func TestSearchTranscriptsRejectsEmptyQueries(t *testing.T) {
	ingester, _ := testIngester(t)
	appendChunks(t, ingester, testTranscript("doc-alpha", "alpha beta"))

	tests := []struct {
		name  string
		query string
	}{
		{name: "empty", query: ""},
		{name: "whitespace", query: "   \t  "},
		{name: "punctuation only", query: "!!! ... ***"},
		{name: "quotes only", query: `""`},
		{name: "wildcard only", query: "* *"},
		{name: "parentheses only", query: "()"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits, err := ingester.SearchTranscripts(testContext(t), TranscriptQuery{Query: tt.query})
			if !errors.Is(err, ErrEmptyQuery) {
				t.Fatalf("SearchTranscripts(%q) = %v, want ErrEmptyQuery", tt.query, err)
			}
			if len(hits) != 0 {
				t.Fatalf("SearchTranscripts(%q) returned %d hits, want none", tt.query, len(hits))
			}
		})
	}
}

func TestSearchTranscriptsRanksByBM25(t *testing.T) {
	ingester, _ := testIngester(t)
	appendChunks(t, ingester,
		testTranscript("doc-once", "widget reported once in a long passage of unrelated text about sandboxes and queues"),
		testTranscript("doc-many", "widget widget widget"),
		testTranscript("doc-unrelated", "nothing to see here"),
	)

	hits := search(t, ingester, TranscriptQuery{Query: "widget"})
	assertIDs(t, hitIDs(hits), []string{"doc-many", "doc-once"})
	if hits[0].Relevance > hits[1].Relevance {
		t.Fatalf("relevance = [%g, %g], want the best match to sort first", hits[0].Relevance, hits[1].Relevance)
	}
	for i, hit := range hits {
		if hit.Rank != i+1 {
			t.Fatalf("hit %d has rank %d, want %d", i, hit.Rank, i+1)
		}
	}
}

func TestSearchTranscriptsFilters(t *testing.T) {
	ingester, _ := testIngester(t)
	// Every chunk contains the word "widget", so only the filters separate
	// them.
	alpha := testTranscript("doc-alpha-1", "widget alpha one")
	alpha.CreatedAt = baseStarted
	beta := testTranscript("doc-beta-1", "widget beta one")
	beta.Source = "other-harness"
	beta.SessionID = "session-beta"
	beta.ProjectID = "project-beta"
	beta.CreatedAt = baseStarted.Add(time.Second)
	betaChunk := testTranscript("doc-beta-2", "widget beta two")
	betaChunk.Source = "other-harness"
	betaChunk.Role = protocol.RunRoleReviewer
	betaChunk.CreatedAt = baseStarted.Add(2 * time.Second)
	betaChunk.WorkID = "work-beta"
	betaChunk.SessionID = "session-beta"
	betaChunk.ProjectID = "project-beta"

	appendChunks(t, ingester, alpha, beta, betaChunk)

	tests := []struct {
		name string
		req  TranscriptQuery
		want []string
	}{
		{
			// All three chunks hold the term once in three tokens, so their
			// relevance ties and the identifier breaks it.
			name: "no filter returns every match in identifier order",
			req:  TranscriptQuery{Query: "widget"},
			want: []string{"doc-alpha-1", "doc-beta-1", "doc-beta-2"},
		},
		{name: "by source", req: TranscriptQuery{Query: "widget", Source: "other-harness"}, want: []string{"doc-beta-1", "doc-beta-2"}},
		{name: "by session", req: TranscriptQuery{Query: "widget", SessionID: "session-alpha"}, want: []string{"doc-alpha-1"}},
		{name: "by project", req: TranscriptQuery{Query: "widget", ProjectID: "project-beta"}, want: []string{"doc-beta-1", "doc-beta-2"}},
		{name: "by work", req: TranscriptQuery{Query: "widget", WorkID: "work-beta"}, want: []string{"doc-beta-2"}},
		{name: "by role", req: TranscriptQuery{Query: "widget", Role: protocol.RunRoleReviewer}, want: []string{"doc-beta-2"}},
		{name: "unknown project", req: TranscriptQuery{Query: "widget", ProjectID: "project-gamma"}, want: []string{}},
		{name: "limit caps the hits", req: TranscriptQuery{Query: "widget", Limit: 1}, want: []string{"doc-alpha-1"}},
		{
			name: "two filters together",
			req:  TranscriptQuery{Query: "widget", Source: "other-harness", Role: protocol.RunRoleWorker},
			want: []string{"doc-beta-1"},
		},
		{name: "a term that does not occur under the filter", req: TranscriptQuery{Query: "alpha", ProjectID: "project-beta"}, want: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := search(t, ingester, tt.req)
			assertIDs(t, hitIDs(hits), tt.want)
			for i, hit := range hits {
				if hit.Rank != i+1 {
					t.Fatalf("hit %d has rank %d, want %d", i, hit.Rank, i+1)
				}
			}
		})
	}
}

func TestSearchTranscriptsSnippetOptions(t *testing.T) {
	ingester, _ := testIngester(t)
	appendChunks(t, ingester,
		testTranscript("doc-1", "the sandbox timed out while rebuilding the index"),
		testTranscript("doc-2", "an unrelated transcript about routing tables"),
	)

	tests := []struct {
		name  string
		req   TranscriptQuery
		check func(t *testing.T, hit TranscriptHit)
	}{
		{
			name: "default markers",
			req:  TranscriptQuery{Query: "sandbox"},
			check: func(t *testing.T, hit TranscriptHit) {
				if !strings.Contains(hit.Snippet, "[sandbox]") {
					t.Fatalf("snippet = %q, want the default highlight markers", hit.Snippet)
				}
			},
		},
		{
			name: "custom markers",
			req:  TranscriptQuery{Query: "sandbox", HighlightOpen: "<<", HighlightClose: ">>"},
			check: func(t *testing.T, hit TranscriptHit) {
				if !strings.Contains(hit.Snippet, "<<sandbox>>") {
					t.Fatalf("snippet = %q, want the custom highlight markers", hit.Snippet)
				}
			},
		},
		{
			name: "a short snippet window",
			req:  TranscriptQuery{Query: "rebuilding", SnippetTokens: 1},
			check: func(t *testing.T, hit TranscriptHit) {
				if !strings.Contains(hit.Snippet, "[rebuilding]") {
					t.Fatalf("snippet = %q, want the matched term highlighted", hit.Snippet)
				}
			},
		},
		{
			name: "a long snippet window still returns content",
			req:  TranscriptQuery{Query: "sandbox", SnippetTokens: 64},
			check: func(t *testing.T, hit TranscriptHit) {
				if hit.Snippet == "" || hit.Content == "" {
					t.Fatalf("hit = %+v, want content and snippet", hit)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := search(t, ingester, tt.req)
			if len(hits) != 1 {
				t.Fatalf("SearchTranscripts() returned %d hits, want 1", len(hits))
			}
			tt.check(t, hits[0])
		})
	}
}

func TestCountTranscripts(t *testing.T) {
	ingester, _ := testIngester(t)
	alpha := testTranscript("doc-alpha-1", "widget alpha")
	beta := testTranscript("doc-beta-1", "widget beta")
	beta.Source = "other-harness"
	appendChunks(t, ingester, alpha, beta)

	tests := []struct {
		name string
		req  TranscriptQuery
		want int
	}{
		{name: "no filter counts every chunk", req: TranscriptQuery{}, want: 2},
		{name: "the search text is ignored", req: TranscriptQuery{Query: "unrelated"}, want: 2},
		{name: "by source", req: TranscriptQuery{Source: "other-harness"}, want: 1},
		{name: "by session", req: TranscriptQuery{SessionID: "session-alpha"}, want: 2},
		{name: "unknown project", req: TranscriptQuery{ProjectID: "project-gamma"}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ingester.CountTranscripts(testContext(t), tt.req)
			if err != nil {
				t.Fatalf("CountTranscripts() = %v", err)
			}
			if got != tt.want {
				t.Fatalf("CountTranscripts() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCheckTranscriptIndexDetectsDrift(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	appendChunks(t, ingester,
		testTranscript("doc-1", "the sandbox timed out"),
		testTranscript("doc-2", "the queue drained"),
	)
	if err := ingester.CheckTranscriptIndex(ctx); err != nil {
		t.Fatalf("CheckTranscriptIndex() after writes = %v", err)
	}

	// Dropping an index entry behind the store's back is exactly the drift the
	// check exists to catch.
	if _, err := s.DB().ExecContext(ctx,
		"DELETE FROM transcripts_fts WHERE rowid = (SELECT rowid FROM transcripts WHERE transcript_id = ?)",
		"doc-1",
	); err != nil {
		t.Fatalf("corrupt the index: %v", err)
	}
	if err := ingester.CheckTranscriptIndex(ctx); err == nil {
		t.Fatal("CheckTranscriptIndex() = nil, want an error describing the drift")
	}
}
