package knowledge

import (
	"fmt"
	"math"
	"sort"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// sortedIDs returns the knowledge ids of the results, sorted, so a test can
// compare a candidate set without depending on the ranker.
func sortedIDs(results []Result) []string {
	ids := resultIDs(results)
	sort.Strings(ids)
	return ids
}

func TestBuildFTSQuerySanitisesCallerText(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{name: "two terms", text: "hybrid search", want: `hybrid* AND search*`},
		{name: "long term is a prefix", text: "sqlite", want: "sqlite*"},
		{name: "short terms are exact", text: "go db", want: `"go" AND "db"`},
		{name: "punctuation splits terms", text: "hybrid-search/v2", want: `hybrid* AND search* AND "v2"`},
		{name: "unbalanced quote", text: `"hybrid`, want: "hybrid*"},
		{name: "column filter becomes terms", text: "title:hybrid", want: `title* AND hybrid*`},
		{name: "near group becomes terms", text: "NEAR(hybrid search)", want: `near* AND hybrid* AND search*`},
		{name: "boolean words become terms", text: "hybrid OR NOT search", want: `hybrid* AND "or" AND not* AND search*`},
		{name: "repeated terms collapse", text: "hybrid hybrid HYBRID", want: "hybrid*"},
		{name: "only punctuation", text: `* () " ' ; -- %`, want: ""},
		{name: "only whitespace", text: "\t \n", want: ""},
		{name: "empty", text: "", want: ""},
		{name: "digits", text: "sqlite 3.45", want: `sqlite* AND "3" AND "45"`},
		{name: "short cjk term is a prefix", text: "混合", want: "混合*"},
		{name: "cjk runs stay whole terms", text: "混合知識庫 設計", want: "混合知識庫* AND 設計*"},
		{name: "mixed cjk and latin", text: "fts5混合 檢索", want: "fts5混合* AND 檢索*"},
		{name: "cjk punctuation splits", text: "混合，知識庫", want: "混合* AND 知識庫*"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := buildFTSQuery(tc.text)
			if got != tc.want {
				t.Fatalf("buildFTSQuery(%q) = %q, want %q", tc.text, got, tc.want)
			}
			if wantTerms := tc.want != ""; ok != wantTerms {
				t.Fatalf("buildFTSQuery(%q) reported terms = %v, want %v", tc.text, ok, wantTerms)
			}
		})
	}
}

func TestFTSTokensBoundTheQueryLength(t *testing.T) {
	text := ""
	for i := 0; i < maxFTSQueryTokens+20; i++ {
		text += "term" + string(rune('a'+i%26)) + " "
	}
	tokens := ftsTokens(text)
	if len(tokens) > maxFTSQueryTokens {
		t.Fatalf("ftsTokens() returned %d tokens, want at most %d", len(tokens), maxFTSQueryTokens)
	}
	if len(tokens) == 0 {
		t.Fatal("ftsTokens() returned no tokens")
	}
}

func TestSearchEscapesAdversarialText(t *testing.T) {
	f := newFixture(t)
	entry := f.projectEntry("kn-adversarial", "Hybrid retrieval notes")
	entry.Body = "The body mentions sqlite and reciprocal rank fusion."
	entry.Tags = []string{"sqlite"}
	f.createEntry(t, entry)

	// None of these queries may reach the FTS5 parser as syntax: they must all
	// answer without error, and none of them may widen the scope.
	texts := []string{
		`"`,
		`' OR 1=1 --`,
		"title:hybrid",
		"NEAR(hybrid sqlite)",
		"hybrid OR sqlite",
		"hybrid AND",
		"*hybrid*",
		"((-))",
		"hybrid) UNION SELECT 1;",
		"^hybrid",
		"hybrid:",
		`content:"sqlite"`,
		"sqlite\"",
		"",
	}
	for i, text := range texts {
		t.Run(fmt.Sprintf("query-%d", i), func(t *testing.T) {
			results, err := f.svc.Search(f.ctx, SearchQuery{
				Text:   text,
				Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
			})
			if err != nil {
				t.Fatalf("Search(%q): %v", text, err)
			}
			for _, result := range results {
				if result.Entry.ProjectID != f.projectID {
					t.Fatalf("Search(%q) returned entry %q outside the scope: %+v", text, result.Entry.KnowledgeID, result.Entry)
				}
			}
		})
	}

	// A quoted phrase is not a phrase query: it is a single term.
	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   `"hybrid retrieval"`,
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(quoted text): %v", err)
	}
	if len(results) != 1 || results[0].Entry.KnowledgeID != "kn-adversarial" {
		t.Fatalf("Search(quoted text) = %v, want [kn-adversarial]", resultIDs(results))
	}
}

func TestSearchKeywordChannelAndScope(t *testing.T) {
	f := newFixture(t)
	f.createEntry(t, globalEntry("kn-global", "Global retrieval guidance"))
	f.createEntry(t, f.domainEntry("kn-domain", "Domain retrieval notes"))
	f.createEntry(t, f.projectEntry("kn-alpha", "Alpha retrieval playbook"))
	other := f.projectEntry("kn-beta", "Beta retrieval playbook")
	other.ProjectID = f.otherProjectID
	f.createEntry(t, other)

	cases := []struct {
		name  string
		scope Scope
		want  []string
	}{
		{
			name:  "project scope alone",
			scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
			want:  []string{"kn-alpha"},
		},
		{
			name: "project scope inherits its domain and global",
			scope: Scope{
				Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID, Inherit: true,
			},
			want: []string{"kn-alpha", "kn-domain", "kn-global"},
		},
		{
			name:  "domain scope alone",
			scope: Scope{Layer: protocol.KnowledgeLayerDomain, DomainID: f.domainID},
			want:  []string{"kn-domain"},
		},
		{
			name:  "domain scope inherits global",
			scope: Scope{Layer: protocol.KnowledgeLayerDomain, DomainID: f.domainID, Inherit: true},
			want:  []string{"kn-domain", "kn-global"},
		},
		{
			name:  "global scope",
			scope: Scope{Layer: protocol.KnowledgeLayerGlobal},
			want:  []string{"kn-global"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results, err := f.svc.Search(f.ctx, SearchQuery{Text: "retrieval", Filter: Filter{Scope: tc.scope}})
			if err != nil {
				t.Fatalf("Search(): %v", err)
			}
			if got := sortedIDs(results); !sameStrings(got, tc.want) {
				t.Fatalf("Search() = %v, want %v", got, tc.want)
			}
			for _, result := range results {
				if result.FTSRank < 1 {
					t.Fatalf("result %q has FTSRank %d, want a positive rank", result.Entry.KnowledgeID, result.FTSRank)
				}
				if result.VectorRank != 0 {
					t.Fatalf("result %q has VectorRank %d without a query vector", result.Entry.KnowledgeID, result.VectorRank)
				}
			}
		})
	}

	// A term that appears nowhere yields no results at all.
	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "nonexistentterm",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID, Inherit: true}},
	})
	if err != nil {
		t.Fatalf("Search(no match): %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("Search(no match) = %v, want no results", resultIDs(results))
	}
}

func TestSearchRanksRepeatedTermsHigher(t *testing.T) {
	f := newFixture(t)
	light := f.projectEntry("kn-light", "Retrieval notes")
	light.Body = "retrieval once"
	f.createEntry(t, light)
	heavy := f.projectEntry("kn-heavy", "Retrieval notes")
	heavy.Body = "retrieval retrieval retrieval retrieval retrieval"
	f.createEntry(t, heavy)

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "retrieval",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if got := resultIDs(results); !sameStrings(got, []string{"kn-heavy", "kn-light"}) {
		t.Fatalf("Search() = %v, want [kn-heavy kn-light]", got)
	}
	if results[0].BM25 >= results[1].BM25 {
		t.Fatalf("bm25 scores = (%v, %v), want the heavier match to score better",
			results[0].BM25, results[1].BM25)
	}
}

func TestSearchPrefixTermsMatch(t *testing.T) {
	f := newFixture(t)
	f.createEntry(t, f.projectEntry("kn-prefix", "Hybrid retrieval pipeline"))

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "hybri retriev",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(results) != 1 || results[0].Entry.KnowledgeID != "kn-prefix" {
		t.Fatalf("Search(prefix) = %v, want [kn-prefix]", resultIDs(results))
	}
}

func TestSearchFindsCJKEntryByPrefix(t *testing.T) {
	f := newFixture(t)
	entry := f.projectEntry("kn-cjk", "混合知識庫設計")
	entry.Description = "三層作用域與版本快照"
	entry.Body = "以 BM25 與向量檢索排序"
	f.createEntry(t, entry)

	// A two character CJK query is shorter than any Latin prefix term, yet the
	// keyword channel has to find the entry: the tokenizer indexes the whole run
	// of characters as one token, so the query has to be a prefix query.
	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "混合",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(results) != 1 || results[0].Entry.KnowledgeID != "kn-cjk" {
		t.Fatalf("Search(混合) = %v, want [kn-cjk]", resultIDs(results))
	}
	if results[0].FTSRank != 1 || results[0].VectorRank != 0 {
		t.Fatalf("Search(混合) ranks = fts %d, vector %d; want 1 and 0 for a keyword only query",
			results[0].FTSRank, results[0].VectorRank)
	}
}

func TestSearchFusesKeywordAndVectorChannels(t *testing.T) {
	f := newFixture(t)
	const model = "embed-fusion"

	both := f.projectEntry("kn-both", "Fusion notes")
	both.Body = "fusionterm fusionterm fusionterm"
	bothCreated := f.createEntry(t, both)

	keyword := f.projectEntry("kn-keyword", "Keyword notes")
	keyword.Body = "fusionterm"
	keywordCreated := f.createEntry(t, keyword)

	vectorOnly := f.projectEntry("kn-vector", "Vector notes")
	vectorOnly.Body = "unrelated content"
	vectorCreated := f.createEntry(t, vectorOnly)

	if err := f.svc.PutVector(f.ctx, bothCreated.KnowledgeID, model, []float32{1, 0, 0, 0}); err != nil {
		t.Fatalf("PutVector(both): %v", err)
	}
	if err := f.svc.PutVector(f.ctx, vectorCreated.KnowledgeID, model, []float32{0.9, 0.4, 0, 0}); err != nil {
		t.Fatalf("PutVector(vector): %v", err)
	}
	if err := f.svc.PutVector(f.ctx, keywordCreated.KnowledgeID, model, []float32{0, 1, 0, 0}); err != nil {
		t.Fatalf("PutVector(keyword): %v", err)
	}

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:        "fusionterm",
		QueryVector: []float32{1, 0, 0, 0},
		Filter:      Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if got := resultIDs(results); !sameStrings(got, []string{"kn-both", "kn-keyword", "kn-vector"}) {
		t.Fatalf("Search() = %v, want [kn-both kn-keyword kn-vector]", got)
	}

	// Every fused score is the Reciprocal Rank Fusion sum of the ranks of the
	// channels that returned the entry.
	const k = float64(defaultRRFK)
	for _, result := range results {
		want := 0.0
		if result.FTSRank > 0 {
			want += 1 / (k + float64(result.FTSRank))
		}
		if result.VectorRank > 0 {
			want += 1 / (k + float64(result.VectorRank))
		}
		if math.Abs(result.Score-want) > 1e-12 {
			t.Fatalf("result %q score = %v, want %v (fts rank %d, vector rank %d)",
				result.Entry.KnowledgeID, result.Score, want, result.FTSRank, result.VectorRank)
		}
	}

	byID := map[string]Result{}
	for _, result := range results {
		byID[result.Entry.KnowledgeID] = result
	}
	if got := byID["kn-both"]; got.FTSRank != 1 || got.VectorRank != 1 {
		t.Fatalf("kn-both ranks = (fts %d, vector %d), want (1, 1)", got.FTSRank, got.VectorRank)
	}
	if got := byID["kn-keyword"]; got.FTSRank != 2 || got.VectorRank == 0 {
		t.Fatalf("kn-keyword ranks = (fts %d, vector %d), want the second keyword rank plus a vector rank",
			got.FTSRank, got.VectorRank)
	}
	if got := byID["kn-vector"]; got.FTSRank != 0 || got.VectorRank != 2 {
		t.Fatalf("kn-vector ranks = (fts %d, vector %d), want (0, 2)", got.FTSRank, got.VectorRank)
	}
	if !approxScore(byID["kn-both"].VectorScore, 1) {
		t.Fatalf("kn-both cosine = %v, want 1", byID["kn-both"].VectorScore)
	}

	// A match found by both channels outranks a stronger single-channel match
	// only because it is found twice; with a large k the two channels flatten.
	flat, err := f.svc.Search(f.ctx, SearchQuery{
		Text:        "fusionterm",
		QueryVector: []float32{1, 0, 0, 0},
		RRFK:        10_000,
		Filter:      Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(flat k): %v", err)
	}
	if got := resultIDs(flat); !sameStrings(got, []string{"kn-both", "kn-keyword", "kn-vector"}) {
		t.Fatalf("Search(flat k) = %v, want the same ranking", got)
	}
	if flat[0].Score >= results[0].Score {
		t.Fatalf("fused score with k=10000 = %v, want it below the default score %v",
			flat[0].Score, results[0].Score)
	}
}

func TestSearchVectorChannelFilters(t *testing.T) {
	f := newFixture(t)
	const model = "embed-filter"

	closeEntry := f.projectEntry("kn-close", "Close vector")
	closeEntry.Type = protocol.KnowledgePitfall
	closeEntry.Tags = []string{"sqlite", "hybrid"}
	closeCreated := f.createEntry(t, closeEntry)

	farEntry := f.projectEntry("kn-far", "Far vector")
	farEntry.Tags = []string{"sqlite"}
	farCreated := f.createEntry(t, farEntry)

	if err := f.svc.PutVector(f.ctx, closeCreated.KnowledgeID, model, []float32{1, 0}); err != nil {
		t.Fatalf("PutVector(close): %v", err)
	}
	if err := f.svc.PutVector(f.ctx, farCreated.KnowledgeID, model, []float32{0, 1}); err != nil {
		t.Fatalf("PutVector(far): %v", err)
	}

	cases := []struct {
		name   string
		filter Filter
		query  []float32
		want   []string
	}{
		{
			name:   "no filter",
			query:  []float32{1, 0},
			filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
			want:   []string{"kn-close", "kn-far"},
		},
		{
			name:  "type filter",
			query: []float32{1, 0},
			filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Types: []protocol.KnowledgeType{protocol.KnowledgePitfall},
			},
			want: []string{"kn-close"},
		},
		{
			name:  "tag filter",
			query: []float32{1, 0},
			filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Tags:  []string{"hybrid"},
			},
			want: []string{"kn-close"},
		},
		{
			name:  "kind filter that matches nothing",
			query: []float32{1, 0},
			filter: Filter{
				Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
				Kinds: []protocol.KnowledgeKind{protocol.KnowledgeKindSkill},
			},
			want: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results, err := f.svc.Search(f.ctx, SearchQuery{
				QueryVector: tc.query,
				Filter:      tc.filter,
			})
			if err != nil {
				t.Fatalf("Search(): %v", err)
			}
			if got := sortedIDs(results); !sameStrings(got, tc.want) {
				t.Fatalf("Search() = %v, want %v", got, tc.want)
			}
			for _, result := range results {
				if result.VectorRank == 0 {
					t.Fatalf("result %q has VectorRank 0, want a vector rank", result.Entry.KnowledgeID)
				}
			}
		})
	}
}

func TestSearchMinVectorScoreDropsWeakHits(t *testing.T) {
	f := newFixture(t)
	const model = "embed-threshold"
	closeCreated := f.createEntry(t, f.projectEntry("kn-near", "Near vector"))
	farCreated := f.createEntry(t, f.projectEntry("kn-distant", "Distant vector"))
	if err := f.svc.PutVector(f.ctx, closeCreated.KnowledgeID, model, []float32{1, 0}); err != nil {
		t.Fatalf("PutVector(near): %v", err)
	}
	if err := f.svc.PutVector(f.ctx, farCreated.KnowledgeID, model, []float32{0, 1}); err != nil {
		t.Fatalf("PutVector(distant): %v", err)
	}

	results, err := f.svc.Search(f.ctx, SearchQuery{
		QueryVector:    []float32{1, 0},
		MinVectorScore: 0.5,
		Filter:         Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if got := resultIDs(results); !sameStrings(got, []string{"kn-near"}) {
		t.Fatalf("Search(MinVectorScore 0.5) = %v, want [kn-near]", got)
	}
}

func TestSearchPinnedEntriesComeFirst(t *testing.T) {
	f := newFixture(t)
	light := f.projectEntry("kn-light", "Pinned candidates")
	light.Body = "candidate"
	f.createEntry(t, light)
	heavy := f.projectEntry("kn-heavy", "Pinned candidates")
	heavy.Body = "candidate candidate candidate candidate candidate"
	pinned := f.createEntry(t, heavy)
	if _, err := f.svc.Pin(f.ctx, pinned.KnowledgeID, true, "operator"); err != nil {
		t.Fatalf("Pin(): %v", err)
	}
	heavier := f.projectEntry("kn-heavy-title", "Pinned candidates")
	heavier.Body = "candidate candidate candidate candidate candidate candidate"
	f.createEntry(t, heavier)

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "candidate",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("Search() = %v, want 3 results", resultIDs(results))
	}
	if results[0].Entry.KnowledgeID != "kn-heavy" {
		t.Fatalf("top result = %q, want the pinned entry", results[0].Entry.KnowledgeID)
	}
	if results[0].Score > results[1].Score {
		t.Fatalf("pinned result scored %v above the best match %v, so this does not prove pinning",
			results[0].Score, results[1].Score)
	}
	if results[1].Score < results[2].Score {
		t.Fatalf("scores after the pinned entry = (%v, %v), want descending order", results[1].Score, results[2].Score)
	}
}

func TestSearchExcludesRetiredEntriesUnlessAsked(t *testing.T) {
	f := newFixture(t)
	active := f.projectEntry("kn-active", "Retirement notes")
	active.Body = "retirement candidate"
	f.createEntry(t, active)
	retired := f.projectEntry("kn-retired", "Retirement notes")
	retired.Body = "retirement candidate retirement candidate retirement candidate"
	f.createEntry(t, retired)
	if _, err := f.svc.Retire(f.ctx, retired.KnowledgeID, "operator", "obsolete"); err != nil {
		t.Fatalf("Retire(): %v", err)
	}

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "retirement",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if got := resultIDs(results); !sameStrings(got, []string{"kn-active"}) {
		t.Fatalf("Search() = %v, want [kn-active]", got)
	}

	withRetired, err := f.svc.Search(f.ctx, SearchQuery{
		Text: "retirement",
		Filter: Filter{
			Scope:          Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID},
			IncludeRetired: true,
		},
	})
	if err != nil {
		t.Fatalf("Search(IncludeRetired): %v", err)
	}
	if got := resultIDs(withRetired); !sameStrings(got, []string{"kn-retired", "kn-active"}) {
		t.Fatalf("Search(IncludeRetired) = %v, want [kn-retired kn-active]", got)
	}
}

func TestSearchHonoursTheResultLimit(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"kn-1", "kn-2", "kn-3"} {
		entry := f.projectEntry(id, "Limit notes")
		entry.Body = "limitterm"
		f.createEntry(t, entry)
	}

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "limitterm",
		Limit:  2,
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("Search(Limit 2) = %d results, want 2", len(results))
	}
	if results[0].Score < results[1].Score {
		t.Fatalf("scores = (%v, %v), want descending order", results[0].Score, results[1].Score)
	}
}

func TestSearchWithoutChannelsBehavesLikeList(t *testing.T) {
	f := newFixture(t)
	first := f.projectEntry("kn-first", "First entry")
	f.createEntry(t, first)
	second := f.projectEntry("kn-second", "Second entry")
	second.Body = "newer"
	f.createEntry(t, second)
	if _, err := f.svc.Pin(f.ctx, first.KnowledgeID, true, "operator"); err != nil {
		t.Fatalf("Pin(): %v", err)
	}

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if got := resultIDs(results); !sameStrings(got, []string{"kn-first", "kn-second"}) {
		t.Fatalf("Search() = %v, want [kn-first kn-second]", got)
	}
	for _, result := range results {
		if result.Score != 0 {
			t.Fatalf("result %q score = %v, want 0 without a ranking channel", result.Entry.KnowledgeID, result.Score)
		}
	}
}

func TestSearchRejectsQueryVectorOfTheWrongSize(t *testing.T) {
	f := newFixture(t)
	const model = "embed-dims"
	entry := f.createEntry(t, f.projectEntry("kn-dims", "Dims entry"))
	if err := f.svc.PutVector(f.ctx, entry.KnowledgeID, model, []float32{1, 0, 0}); err != nil {
		t.Fatalf("PutVector(): %v", err)
	}

	_, err := f.svc.Search(f.ctx, SearchQuery{
		QueryVector: []float32{1, 0},
		Filter:      Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	requireInvalidArgument(t, err, "Search(wrong dims)")

	// A zero vector cannot be ranked, and that is not an error.
	results, err := f.svc.Search(f.ctx, SearchQuery{
		QueryVector: []float32{0, 0, 0},
		Filter:      Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(zero vector): %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("Search(zero vector) = %v, want no results", resultIDs(results))
	}
}

func TestSearchWithAnEmptyIndexSkipsTheVectorChannel(t *testing.T) {
	f := newFixture(t)
	f.createEntry(t, f.projectEntry("kn-empty-index", "Empty index notes"))

	results, err := f.svc.Search(f.ctx, SearchQuery{
		Text:        "empty",
		QueryVector: []float32{1, 0, 0},
		Filter:      Filter{Scope: Scope{Layer: protocol.KnowledgeLayerProject, ProjectID: f.projectID}},
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(results) != 1 || results[0].Entry.KnowledgeID != "kn-empty-index" {
		t.Fatalf("Search() = %v, want [kn-empty-index]", resultIDs(results))
	}
	if results[0].VectorRank != 0 {
		t.Fatalf("VectorRank = %d, want 0 while the index is empty", results[0].VectorRank)
	}
}

func TestSearchRejectsIncoherentScope(t *testing.T) {
	f := newFixture(t)

	_, err := f.svc.Search(f.ctx, SearchQuery{
		Text:   "anything",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerDomain}},
	})
	requireInvalidArgument(t, err, "Search(domain without domain id)")

	_, err = f.svc.Search(f.ctx, SearchQuery{
		Text:   "anything",
		Filter: Filter{Scope: Scope{Layer: protocol.KnowledgeLayerGlobal, DomainID: f.domainID}},
	})
	requireInvalidArgument(t, err, "Search(global with domain id)")
}

func TestCandidateCountStaysBounded(t *testing.T) {
	cases := []struct {
		limit int
		want  int
	}{
		{limit: 1, want: candidateFloor},
		{limit: 10, want: candidateFloor},
		{limit: 20, want: 80},
		{limit: 10_000, want: candidateCap},
	}
	for _, tc := range cases {
		if got := candidateCount(tc.limit); got != tc.want {
			t.Fatalf("candidateCount(%d) = %d, want %d", tc.limit, got, tc.want)
		}
	}
}
