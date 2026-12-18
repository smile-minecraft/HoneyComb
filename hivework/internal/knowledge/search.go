package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// defaultSearchLimit is how many results a search returns when the caller
	// passes no limit.
	defaultSearchLimit = 10

	// defaultRRFK is the Reciprocal Rank Fusion constant. RRF scores a document
	// as the sum of 1/(k+rank) over the channels that found it. k=60 is the
	// value from the original RRF paper: it flattens the head of each ranking
	// enough that one channel's top hit cannot drown a document that both
	// channels agree on.
	defaultRRFK = 60

	// maxFTSQueryTokens bounds how many terms a keyword query contributes to the
	// MATCH expression.
	maxFTSQueryTokens = 32

	// prefixTokenRunes is the shortest term that is matched as a prefix. Shorter
	// terms match exactly, because a one or two character prefix matches almost
	// every row.
	prefixTokenRunes = 3

	// candidateFloor and candidateCap bound how many candidates each channel
	// contributes to the fusion, and candidateFactor is how many candidates a
	// result slot receives.
	candidateFactor = 4
	candidateFloor  = 50
	candidateCap    = 500

	// maxFTSScanRows bounds how many ranked FTS rows are read while collecting
	// allowed candidates, so a filter that rejects nearly every row still
	// terminates after a bounded amount of work.
	maxFTSScanRows = 10_000

	// maxIDBatch bounds how many ids one IN (...) lookup carries.
	maxIDBatch = 400
)

// SearchQuery describes a hybrid search.
//
// Text feeds the BM25 channel and QueryVector feeds the cosine channel; either
// may be omitted. A query with neither behaves like List, ordered by pinned
// first and then by most recent update.
type SearchQuery struct {
	// Text is the keyword part of the query. Terms are matched as prefixes, and
	// every term has to match.
	Text string
	// QueryVector is the embedding of the query. It must have the same number of
	// dimensions as the vectors in the index.
	QueryVector []float32
	// MinVectorScore drops vector hits below this cosine similarity. A value of
	// 0 or less keeps every hit.
	MinVectorScore float64
	// Limit is the number of results; 0 selects defaultSearchLimit.
	Limit int
	// RRFK overrides the Reciprocal Rank Fusion constant; 0 selects defaultRRFK.
	RRFK int
	Filter
}

// Result is one ranked entry with the evidence of how it was found. A zero
// FTSRank or VectorRank means the channel did not return the entry.
type Result struct {
	Entry       protocol.KnowledgeEntry
	Score       float64
	FTSRank     int
	BM25        float64
	VectorRank  int
	VectorScore float32
}

// channelHit is one candidate of the BM25 channel with its ranker score.
type channelHit struct {
	entryID int64
	score   float64
}

// fusion tracks how one entry was ranked by each channel while the fused score
// accumulates.
type fusion struct {
	score       float64
	ftsRank     int
	bm25        float64
	vectorRank  int
	vectorScore float32
}

// Search runs the hybrid search: SQLite FTS5 BM25 over the keyword channel, a
// cosine scan over the in-memory vector index for the embedding channel, and
// Reciprocal Rank Fusion over both rankings.
//
// Retired entries stay out of the candidate set unless Filter.IncludeRetired is
// set, and pinned entries are always ranked ahead of unpinned ones.
func (s *Service) Search(ctx context.Context, q SearchQuery) ([]Result, error) {
	limit := normalizeLimit(q.Limit, defaultSearchLimit)
	rrfK := q.RRFK
	if rrfK < 1 {
		rrfK = defaultRRFK
	}

	clauses, args, err := buildEntryClauses(ctx, s.store.ReadDB(), q.Filter)
	if err != nil {
		return nil, err
	}

	ftsQuery, hasText := buildFTSQuery(q.Text)
	useVectors := len(q.QueryVector) > 0
	if !hasText && !useVectors {
		entries, err := s.List(ctx, ListQuery{Filter: q.Filter, Limit: limit})
		if err != nil {
			return nil, err
		}
		results := make([]Result, 0, len(entries))
		for _, entry := range entries {
			results = append(results, Result{Entry: entry})
		}
		return results, nil
	}

	candidates := candidateCount(limit)
	var allowed map[int64]struct{}
	if len(q.Filter.Tags) > 0 || useVectors {
		// The vector channel needs the allowed set as a predicate and the tag
		// filter needs it as an exact page, so it is materialised once here and
		// shared by both channels.
		allowed, err = s.allowedEntryIDs(ctx, clauses, args, q.Filter.Tags)
		if err != nil {
			return nil, err
		}
		if len(allowed) == 0 {
			return nil, nil
		}
	}

	fused := make(map[int64]*fusion)

	if hasText {
		hits, err := s.ftsHits(ctx, ftsQuery, clauses, args, candidates, allowed)
		if err != nil {
			return nil, err
		}
		for i, hit := range hits {
			entry := fused[hit.entryID]
			if entry == nil {
				entry = &fusion{}
				fused[hit.entryID] = entry
			}
			entry.ftsRank = i + 1
			entry.bm25 = hit.score
			entry.score += 1 / (float64(rrfK) + float64(i+1))
		}
	}

	if useVectors {
		hits, err := s.vectorHits(q.QueryVector, candidates, allowed, q.MinVectorScore)
		if err != nil {
			return nil, err
		}
		for i, hit := range hits {
			entry := fused[hit.EntryID]
			if entry == nil {
				entry = &fusion{}
				fused[hit.EntryID] = entry
			}
			entry.vectorRank = i + 1
			entry.vectorScore = hit.Score
			entry.score += 1 / (float64(rrfK) + float64(i+1))
		}
	}

	if len(fused) == 0 {
		return nil, nil
	}

	ids := make([]int64, 0, len(fused))
	for entryID := range fused {
		ids = append(ids, entryID)
	}
	entries, err := s.entriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}

	results := make([]Result, 0, len(entries))
	for entryID, entry := range entries {
		ranks := fused[entryID]
		results = append(results, Result{
			Entry:       entry,
			Score:       ranks.score,
			FTSRank:     ranks.ftsRank,
			BM25:        ranks.bm25,
			VectorRank:  ranks.vectorRank,
			VectorScore: ranks.vectorScore,
		})
	}
	sort.Slice(results, func(i, j int) bool {
		left, right := results[i], results[j]
		if left.Entry.Pinned != right.Entry.Pinned {
			return left.Entry.Pinned
		}
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		if !left.Entry.UpdatedAt.Equal(right.Entry.UpdatedAt) {
			return left.Entry.UpdatedAt.After(right.Entry.UpdatedAt)
		}
		return left.Entry.KnowledgeID < right.Entry.KnowledgeID
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

// ftsHits runs the BM25 channel and returns its ranked candidates.
//
// The MATCH expression is built by buildFTSQuery from alphanumeric tokens only,
// so the caller text never reaches the FTS5 parser as syntax. Rows rejected by
// the allowed set are skipped while ranking, which keeps the candidate list
// complete instead of cutting it off before the filter runs.
func (s *Service) ftsHits(ctx context.Context, match string, clauses []string, args []any, candidates int, allowed map[int64]struct{}) ([]channelHit, error) {
	query := `
		SELECT knowledge_fts.rowid, bm25(knowledge_fts)
		FROM knowledge_fts
		JOIN knowledge_entries AS ke ON ke.id = knowledge_fts.rowid
		WHERE knowledge_fts MATCH ?`
	if len(clauses) > 0 {
		query += " AND " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY bm25(knowledge_fts) ASC, knowledge_fts.rowid ASC"

	encoded := append([]any{match}, args...)
	rows, err := s.store.ReadDB().QueryContext(ctx, query, encoded...)
	if err != nil {
		// A malformed MATCH expression is a caller problem, not a store failure;
		// the query is generated from sanitised tokens, so this reports the
		// query itself.
		return nil, fmt.Errorf("knowledge: keyword search %q: %w", match, err)
	}
	defer func() { _ = rows.Close() }()

	hits := make([]channelHit, 0, candidates)
	scanned := 0
	for rows.Next() && scanned < maxFTSScanRows {
		var (
			entryID int64
			score   sql.NullFloat64
		)
		if err := rows.Scan(&entryID, &score); err != nil {
			return nil, fmt.Errorf("knowledge: scan keyword hit: %w", err)
		}
		scanned++
		if allowed != nil {
			if _, ok := allowed[entryID]; !ok {
				continue
			}
		}
		hits = append(hits, channelHit{entryID: entryID, score: score.Float64})
		if len(hits) == candidates {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: keyword search: %w", err)
	}
	return hits, nil
}

// vectorHits runs the cosine channel over the in-memory index.
func (s *Service) vectorHits(query []float32, candidates int, allowed map[int64]struct{}, minScore float64) ([]Hit, error) {
	index := s.vectors.Load()
	if index.Len() == 0 {
		return nil, nil
	}
	if dims := index.Dims(); dims != len(query) {
		return nil, fmt.Errorf("%w: query vector has %d dims, the index holds %d",
			store.ErrInvalidArgument, len(query), dims)
	}
	var allow func(int64) bool
	if allowed != nil {
		allow = func(entryID int64) bool {
			_, ok := allowed[entryID]
			return ok
		}
	}
	hits := index.SearchFiltered(query, candidates, allow)
	if minScore <= 0 {
		return hits, nil
	}
	kept := hits[:0]
	for _, hit := range hits {
		if float64(hit.Score) >= minScore {
			kept = append(kept, hit)
		}
	}
	return kept, nil
}

// allowedEntryIDs materialises the entry ids that pass the scope, facet and tag
// filter. It is only called when a channel needs an id set: the keyword channel
// alone is filtered in SQL.
func (s *Service) allowedEntryIDs(ctx context.Context, clauses []string, args []any, tags []string) (map[int64]struct{}, error) {
	query := `SELECT ke.id, ke.tags FROM knowledge_entries AS ke` + whereFromClauses(clauses)
	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("knowledge: collect candidate entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	allowed := make(map[int64]struct{})
	for rows.Next() {
		var (
			entryID int64
			rawTags string
		)
		if err := rows.Scan(&entryID, &rawTags); err != nil {
			return nil, fmt.Errorf("knowledge: scan candidate entry: %w", err)
		}
		if len(tags) > 0 {
			decoded, err := unmarshalStringList(rawTags)
			if err != nil {
				return nil, fmt.Errorf("knowledge: decode tags of entry %d: %w", entryID, err)
			}
			if !hasAllTags(decoded, tags) {
				continue
			}
		}
		allowed[entryID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: collect candidate entries: %w", err)
	}
	return allowed, nil
}

// entriesByIDs loads the entries of a candidate set in batches.
func (s *Service) entriesByIDs(ctx context.Context, ids []int64) (map[int64]protocol.KnowledgeEntry, error) {
	found := make(map[int64]protocol.KnowledgeEntry, len(ids))
	for start := 0; start < len(ids); start += maxIDBatch {
		batch := ids[start:min(start+maxIDBatch, len(ids))]
		placeholders := make([]string, 0, len(batch))
		batchArgs := make([]any, 0, len(batch))
		for _, id := range batch {
			placeholders = append(placeholders, "?")
			batchArgs = append(batchArgs, id)
		}
		query := `SELECT ` + entryColumns + ` FROM knowledge_entries WHERE id IN (` +
			strings.Join(placeholders, ", ") + `)`
		rows, err := s.store.ReadDB().QueryContext(ctx, query, batchArgs...)
		if err != nil {
			return nil, fmt.Errorf("knowledge: load candidate entries: %w", err)
		}
		for rows.Next() {
			entry, err := scanEntry(rows)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("knowledge: scan candidate entry: %w", err)
			}
			found[entry.ID] = entry
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("knowledge: load candidate entries: %w", err)
		}
		_ = rows.Close()
	}
	return found, nil
}

// buildFTSQuery renders caller text as an FTS5 MATCH expression and reports
// whether it carries any searchable term.
//
// Only letters and digits survive tokenisation: the terms are lowercased,
// deduplicated and emitted either as a prefix term or as a quoted term. Because
// no other character can reach the expression, caller text cannot inject FTS5
// syntax such as a column filter, a NEAR group, a boolean operator or an
// unbalanced quote; a query made of punctuation alone simply has no keyword
// channel.
func buildFTSQuery(text string) (string, bool) {
	tokens := ftsTokens(text)
	if len(tokens) == 0 {
		return "", false
	}
	terms := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if isPrefixTerm(token) {
			terms = append(terms, token+"*")
			continue
		}
		terms = append(terms, `"`+token+`"`)
	}
	return strings.Join(terms, " AND "), true
}

// isPrefixTerm reports whether a term is searched as a prefix.
//
// A Latin term needs prefixTokenRunes runes before a prefix match is selective
// enough to be useful, so shorter ones are searched exactly. The default FTS5
// tokenizer keeps a run of CJK characters inside a single token, so a shorter
// CJK term is only reachable through a prefix query: the two characters of 混合
// match the token 混合知識庫 as the prefix 混合*, and would match nothing when
// searched as an exact term.
func isPrefixTerm(token string) bool {
	if utf8.RuneCountInString(token) >= prefixTokenRunes {
		return true
	}
	for _, r := range token {
		if r > unicode.MaxASCII {
			return true
		}
	}
	return false
}

// ftsTokens extracts the alphanumeric terms of text.
func ftsTokens(text string) []string {
	var (
		tokens []string
		seen   = make(map[string]struct{})
		build  strings.Builder
	)
	flush := func() {
		if build.Len() == 0 {
			return
		}
		token := strings.ToLower(build.String())
		build.Reset()
		if _, dup := seen[token]; dup {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			build.WriteRune(r)
			continue
		}
		flush()
		if len(tokens) == maxFTSQueryTokens {
			break
		}
	}
	if len(tokens) < maxFTSQueryTokens {
		flush()
	}
	return tokens
}

// candidateCount is how many candidates each channel contributes to the fusion
// for a result limit.
func candidateCount(limit int) int {
	candidates := limit * candidateFactor
	if candidates < candidateFloor {
		candidates = candidateFloor
	}
	if candidates > candidateCap {
		candidates = candidateCap
	}
	return candidates
}
