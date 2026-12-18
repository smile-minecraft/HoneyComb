package knowledge

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// float32Size is the encoded size of one vector component.
const float32Size = 4

const (
	// scanParallelWorkload is the number of products below which a scan stays on
	// the calling goroutine. Spreading out a scan that costs a few hundred
	// microseconds costs more in wakeups than it saves.
	scanParallelWorkload = 1 << 19

	// scanMinRowsPerWorker keeps every worker busy enough to pay for itself.
	scanMinRowsPerWorker = 128
)

// EncodeVector serialises a vector as little-endian float32 components, which
// is the layout knowledge_vectors.vector_blob stores.
func EncodeVector(vec []float32) []byte {
	buf := make([]byte, len(vec)*float32Size)
	for i, value := range vec {
		binary.LittleEndian.PutUint32(buf[i*float32Size:], math.Float32bits(value))
	}
	return buf
}

// DecodeVector reads dims little-endian float32 components from blob.
func DecodeVector(blob []byte, dims int) ([]float32, error) {
	if dims <= 0 {
		return nil, fmt.Errorf("%w: vector dims must be positive (got %d)", store.ErrInvalidArgument, dims)
	}
	if want := dims * float32Size; len(blob) != want {
		return nil, fmt.Errorf("%w: vector blob is %d bytes, want %d for %d dims",
			store.ErrInvalidArgument, len(blob), want, dims)
	}
	vec := make([]float32, dims)
	for i := range vec {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*float32Size:]))
	}
	return vec, nil
}

// Hit is one ranked vector match.
type Hit struct {
	EntryID int64
	Score   float32
}

// VectorIndex is a concurrency-safe, in-memory index of unit-length float32
// vectors keyed by knowledge entry row id.
//
// Every vector is L2-normalised on the way in, so cosine similarity is a plain
// dot product and a query costs one multiply-add per component. The components
// of all vectors live in one contiguous slice, laid out row-major: a scan reads
// memory strictly forwards and never dereferences a per-vector slice header or
// pointer, which keeps the search loop cache friendly and lets the garbage
// collector ignore the bulk of the data. Entries are swapped out in place on
// delete, so the layout survives deletions without a compaction pass.
//
// An index holds exactly one embedding model and one dimensionality; the first
// Upsert fixes both and later mismatches are rejected, because cosine
// similarities between embeddings of different models carry no meaning.
type VectorIndex struct {
	mu sync.RWMutex

	model string
	dims  int

	// data holds len(entryIDs)*dims components; row i starts at i*dims.
	data     []float32
	entryIDs []int64
	// pos maps an entry id to its row in data.
	pos map[int64]int

	// scanWorkers overrides how many goroutines a scan splits into. Zero picks
	// the worker count from the workload and GOMAXPROCS.
	scanWorkers int
}

// NewVectorIndex returns an empty index. A dims of 0 or an empty model means
// "adopt from the first inserted vector".
func NewVectorIndex(dims int, model string) *VectorIndex {
	return &VectorIndex{
		model: model,
		dims:  dims,
		pos:   make(map[int64]int),
	}
}

// Len returns the number of indexed vectors.
func (v *VectorIndex) Len() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.entryIDs)
}

// Dims returns the dimensionality of the indexed vectors, or 0 when the index
// is empty and unconfigured.
func (v *VectorIndex) Dims() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.dims
}

// Model returns the embedding model of the indexed vectors, or "" when the
// index is empty and unconfigured.
func (v *VectorIndex) Model() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.model
}

// SetScanWorkers fixes how many goroutines a scan runs in. A value of 1 keeps
// every scan on the calling goroutine, which is what a host that must not give a
// search its own CPU budget wants; 0 restores the default, where the worker count
// follows the workload and GOMAXPROCS.
func (v *VectorIndex) SetScanWorkers(workers int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.scanWorkers = workers
}

// Reserve pre-allocates room for n vectors so that bulk loading does not copy
// the component slice while it grows. It is a no-op until the dimensionality is
// known.
func (v *VectorIndex) Reserve(n int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.reserveLocked(n)
}

func (v *VectorIndex) reserveLocked(n int) {
	if v.dims <= 0 || n <= len(v.entryIDs) {
		return
	}
	if cap(v.entryIDs) < n {
		grown := make([]int64, len(v.entryIDs), n)
		copy(grown, v.entryIDs)
		v.entryIDs = grown
	}
	if cap(v.data) < n*v.dims {
		grown := make([]float32, len(v.data), n*v.dims)
		copy(grown, v.data)
		v.data = grown
	}
}

// Upsert stores or replaces the vector of one entry. The vector is copied and
// normalised, so the caller keeps ownership of vec.
func (v *VectorIndex) Upsert(entryID int64, model string, vec []float32) error {
	if entryID <= 0 {
		return fmt.Errorf("%w: entry id must be positive (got %d)", store.ErrInvalidArgument, entryID)
	}
	unit, err := normalizeVector(vec)
	if err != nil {
		return err
	}
	model = normalizeModel(model)

	v.mu.Lock()
	defer v.mu.Unlock()

	switch {
	case v.dims == 0:
		v.dims = len(vec)
	case v.dims != len(vec):
		return fmt.Errorf("%w: vector has %d dims, index holds %d",
			store.ErrInvalidArgument, len(vec), v.dims)
	}
	if model != "" {
		switch {
		case v.model == "":
			v.model = model
		case v.model != model:
			return fmt.Errorf("%w: vector model is %q, index holds %q",
				store.ErrInvalidArgument, model, v.model)
		}
	}

	if row, ok := v.pos[entryID]; ok {
		copy(v.data[row*v.dims:(row+1)*v.dims], unit)
		return nil
	}
	v.reserveLocked(len(v.entryIDs) + 1)
	v.entryIDs = append(v.entryIDs, entryID)
	v.data = append(v.data, unit...)
	v.pos[entryID] = len(v.entryIDs) - 1
	return nil
}

// Delete removes one entry from the index and reports whether it was present.
func (v *VectorIndex) Delete(entryID int64) bool {
	v.mu.Lock()
	defer v.mu.Unlock()

	row, ok := v.pos[entryID]
	if !ok {
		return false
	}
	last := len(v.entryIDs) - 1
	if row != last {
		moved := v.entryIDs[last]
		copy(v.data[row*v.dims:(row+1)*v.dims], v.data[last*v.dims:(last+1)*v.dims])
		v.entryIDs[row] = moved
		v.pos[moved] = row
	}
	delete(v.pos, entryID)
	v.entryIDs = v.entryIDs[:last]
	v.data = v.data[:last*v.dims]
	return true
}

// Reset drops every indexed vector and forgets the model and dimensionality.
func (v *VectorIndex) Reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.model = ""
	v.dims = 0
	v.data = nil
	v.entryIDs = nil
	v.pos = make(map[int64]int)
}

// Search returns the k nearest vectors to query ordered by descending cosine
// similarity. Ties are broken by ascending entry id so the ranking is stable.
func (v *VectorIndex) Search(query []float32, k int) []Hit {
	return v.SearchFiltered(query, k, nil)
}

// SearchFiltered is Search restricted to the entries allow accepts; a nil allow
// matches every entry. The filter runs inside the scan, so the k returned hits
// are the k best allowed entries rather than the best entries that happen to
// pass the filter.
func (v *VectorIndex) SearchFiltered(query []float32, k int, allow func(entryID int64) bool) []Hit {
	if k <= 0 {
		return nil
	}

	v.mu.RLock()
	defer v.mu.RUnlock()

	if len(v.entryIDs) == 0 || v.dims == 0 || len(query) != v.dims {
		return nil
	}
	unit, err := normalizeVector(query)
	if err != nil {
		// A zero or non-finite query vector cannot be ranked against anything.
		return nil
	}

	top := newTopHits(k)
	v.scan(top, unit, allow)
	return top.result()
}

// dotLanes is how many products the scan sums in parallel. A single float
// accumulator serialises on the latency of the add, which dominates a cosine
// scan: independent accumulators let the core issue several products per cycle,
// which is what keeps a scan over a hundred thousand vectors inside a few
// milliseconds.
const dotLanes = 8

// scan fills top with the best matches of unit. The caller holds the index read
// lock, so the component slice and the entry ids stay put for the whole scan and
// the workers only read them.
func (v *VectorIndex) scan(top *topHits, unit []float32, allow func(entryID int64) bool) {
	rows := len(v.entryIDs)
	workers := v.scanWorkerCount(rows)
	if workers < 2 {
		scanRows(top, v.data, v.dims, unit, v.entryIDs, 0, rows, allow)
		return
	}

	partials := make([]*topHits, workers)
	var wg sync.WaitGroup
	chunk := (rows + workers - 1) / workers
	for worker := 0; worker < workers; worker++ {
		start := worker * chunk
		end := min(start+chunk, rows)
		if start >= end {
			continue
		}
		partials[worker] = newTopHits(top.k)
		wg.Add(1)
		go func(slot *topHits, start, end int) {
			defer wg.Done()
			scanRows(slot, v.data, v.dims, unit, v.entryIDs, start, end, allow)
		}(partials[worker], start, end)
	}
	wg.Wait()

	// Merging in worker order keeps the result identical to a single scan: the
	// comparison of topHits is a total order over (score, entry id).
	for _, partial := range partials {
		if partial == nil {
			continue
		}
		for _, hit := range partial.items {
			if top.accepts(hit.Score, hit.EntryID) {
				top.offer(hit.Score, hit.EntryID)
			}
		}
	}
}

// scanWorkerCount decides how many goroutines a scan of rows vectors runs in.
// A corpus small enough to score in a few hundred microseconds stays on the
// calling goroutine, because waking workers would cost more than the scan.
func (v *VectorIndex) scanWorkerCount(rows int) int {
	workers := v.scanWorkers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers < 1 {
		workers = 1
	}
	if rows*v.dims < scanParallelWorkload {
		return 1
	}
	if most := rows / scanMinRowsPerWorker; workers > most {
		workers = most
	}
	if workers < 1 {
		return 1
	}
	return workers
}

// scanRows scores the vectors of rows [start, end) against unit and keeps the k
// best in top.
//
// The scan walks the component slice strictly forwards, so a large corpus is
// read as one linear stream. allow, when not nil, is a predicate over entry ids
// that runs before a vector is scored, and it may be called from several
// goroutines at once.
func scanRows(top *topHits, data []float32, dims int, unit []float32, entryIDs []int64, start, end int, allow func(entryID int64) bool) {
	_ = data[len(data)-1] // every component below is inside the slice
	_ = unit[dims-1]
	full := dims - dims%dotLanes

	for row := start; row < end; row++ {
		entryID := entryIDs[row]
		if allow != nil && !allow(entryID) {
			continue
		}
		component := data[row*dims : row*dims+dims]

		var s0, s1, s2, s3, s4, s5, s6, s7 float32
		i := 0
		for ; i < full; i += dotLanes {
			s0 += component[i] * unit[i]
			s1 += component[i+1] * unit[i+1]
			s2 += component[i+2] * unit[i+2]
			s3 += component[i+3] * unit[i+3]
			s4 += component[i+4] * unit[i+4]
			s5 += component[i+5] * unit[i+5]
			s6 += component[i+6] * unit[i+6]
			s7 += component[i+7] * unit[i+7]
		}
		for ; i < dims; i++ {
			s0 += component[i] * unit[i]
		}
		score := ((s0 + s1) + (s2 + s3)) + ((s4 + s5) + (s6 + s7))

		// The guard keeps the heap work off the hot path: most candidates of a
		// large corpus lose to the current k-th best hit.
		if top.accepts(score, entryID) {
			top.offer(score, entryID)
		}
	}
}

// normalizeVector returns a unit-length copy of vec, rejecting a vector that
// contains a non-finite component or has no direction at all.
func normalizeVector(vec []float32) ([]float32, error) {
	if len(vec) == 0 {
		return nil, fmt.Errorf("%w: vector is empty", store.ErrInvalidArgument)
	}
	var sum float64
	for i, value := range vec {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return nil, fmt.Errorf("%w: vector component %d is not finite", store.ErrInvalidArgument, i)
		}
		sum += float64(value) * float64(value)
	}
	if sum == 0 {
		return nil, fmt.Errorf("%w: vector has zero length and cannot be normalised", store.ErrInvalidArgument)
	}
	norm := float32(1 / math.Sqrt(sum))
	unit := make([]float32, len(vec))
	for i, value := range vec {
		unit[i] = value * norm
	}
	return unit, nil
}

// normalizeModel trims an embedding model name.
func normalizeModel(model string) string { return strings.TrimSpace(model) }

// topHits keeps the k best hits seen so far in a min-heap, so a scan only costs
// memory for candidates that can still enter the result set.
type topHits struct {
	items []Hit
	k     int
}

func newTopHits(k int) *topHits {
	return &topHits{items: make([]Hit, 0, k), k: k}
}

// better reports whether a ranks ahead of b: higher score first, then the lower
// entry id.
func better(a, b Hit) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.EntryID < b.EntryID
}

// accepts reports whether a candidate can enter a result set that is already
// full. It is the hot path of a scan, so it compares the fields of the worst
// kept hit directly instead of building a Hit to compare against.
func (t *topHits) accepts(score float32, entryID int64) bool {
	if len(t.items) < t.k {
		return true
	}
	worst := &t.items[0]
	if score != worst.Score {
		return score > worst.Score
	}
	return entryID < worst.EntryID
}

// offer adds a candidate, evicting the worst hit once the heap is full.
func (t *topHits) offer(score float32, entryID int64) {
	candidate := Hit{Score: score, EntryID: entryID}
	if len(t.items) < t.k {
		t.items = append(t.items, candidate)
		t.siftUp(len(t.items) - 1)
		return
	}
	t.items[0] = candidate
	t.siftDown(0)
}

// result returns the hits ordered best first.
func (t *topHits) result() []Hit {
	if len(t.items) == 0 {
		return nil
	}
	hits := make([]Hit, len(t.items))
	copy(hits, t.items)
	sort.Slice(hits, func(i, j int) bool { return better(hits[i], hits[j]) })
	return hits
}

// worse reports whether heap element i ranks behind element j, which is the
// min-heap order of the eviction candidate.
func (t *topHits) worse(i, j int) bool { return better(t.items[j], t.items[i]) }

func (t *topHits) siftUp(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !t.worse(parent, i) {
			return
		}
		t.items[parent], t.items[i] = t.items[i], t.items[parent]
		i = parent
	}
}

func (t *topHits) siftDown(i int) {
	n := len(t.items)
	for {
		left := 2*i + 1
		if left >= n {
			return
		}
		worst := left
		if right := left + 1; right < n && t.worse(left, right) {
			worst = right
		}
		if !t.worse(i, worst) {
			return
		}
		t.items[i], t.items[worst] = t.items[worst], t.items[i]
		i = worst
	}
}

// Vectors returns the in-memory index of the service. Readers may search it;
// writes must go through PutVector and DeleteVector so the stored rows and the
// index stay in step.
func (s *Service) Vectors() *VectorIndex { return s.vectors.Load() }

// LoadVectors rebuilds the in-memory index from knowledge_vectors and returns
// the number of loaded vectors. The previous index is replaced atomically, so
// concurrent searches keep using a consistent index.
func (s *Service) LoadVectors(ctx context.Context) (int, error) {
	db := s.store.ReadDB()

	var (
		count int
		dims  int
		model sql.NullString
	)
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(dims), 0), MAX(embed_model) FROM knowledge_vectors`,
	).Scan(&count, &dims, &model); err != nil {
		return 0, fmt.Errorf("knowledge: count stored vectors: %w", err)
	}
	if count == 0 {
		s.vectors.Store(NewVectorIndex(0, ""))
		return 0, nil
	}

	rows, err := db.QueryContext(ctx,
		`SELECT entry_id, embed_model, dims, vector_blob FROM knowledge_vectors ORDER BY entry_id ASC`)
	if err != nil {
		return 0, fmt.Errorf("knowledge: load stored vectors: %w", err)
	}
	defer func() { _ = rows.Close() }()

	index := NewVectorIndex(0, "")
	loaded := 0
	for rows.Next() {
		var (
			entryID  int64
			rowModel string
			rowDims  int
			blob     []byte
		)
		if err := rows.Scan(&entryID, &rowModel, &rowDims, &blob); err != nil {
			return 0, fmt.Errorf("knowledge: scan stored vector: %w", err)
		}
		if rowDims <= 0 {
			return 0, fmt.Errorf("%w: stored vector of entry %d has dims %d",
				store.ErrInvalidArgument, entryID, rowDims)
		}
		vec, err := DecodeVector(blob, rowDims)
		if err != nil {
			return 0, fmt.Errorf("knowledge: decode stored vector of entry %d: %w", entryID, err)
		}
		if loaded == 0 {
			index = NewVectorIndex(rowDims, normalizeModel(rowModel))
			index.reserveLocked(count)
		}
		if err := index.Upsert(entryID, rowModel, vec); err != nil {
			return 0, fmt.Errorf("knowledge: index stored vector of entry %d: %w", entryID, err)
		}
		loaded++
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("knowledge: load stored vectors: %w", err)
	}
	s.vectors.Store(index)
	return loaded, nil
}

// PutVector stores the embedding of one entry and updates the in-memory index.
//
// The vector must match the dimensionality and model of the vectors already in
// the index, because cosine similarity is only meaningful inside one embedding
// space. Vectors carry no event of their own: they are derived data.
func (s *Service) PutVector(ctx context.Context, knowledgeID, model string, vec []float32) error {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	model = normalizeModel(model)
	if model == "" {
		return fmt.Errorf("%w: embed model is required", store.ErrInvalidArgument)
	}
	unit, err := normalizeVector(vec)
	if err != nil {
		return err
	}

	index := s.vectors.Load()
	if held := index.Dims(); held != 0 && held != len(vec) {
		return fmt.Errorf("%w: vector has %d dims, index holds %d", store.ErrInvalidArgument, len(vec), held)
	}
	if held := index.Model(); held != "" && held != model {
		return fmt.Errorf("%w: vector model is %q, index holds %q", store.ErrInvalidArgument, model, held)
	}

	blob := EncodeVector(unit)
	var entryID int64
	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		id, err := entryIDByKnowledgeID(ctx, tx, knowledgeID)
		if err != nil {
			return err
		}
		entryID = id
		_, stamp := nowStamp()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO knowledge_vectors (entry_id, embed_model, dims, vector_blob, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (entry_id) DO UPDATE SET
				embed_model = excluded.embed_model,
				dims = excluded.dims,
				vector_blob = excluded.vector_blob,
				updated_at = excluded.updated_at
		`, id, model, len(vec), blob, stamp); err != nil {
			return fmt.Errorf("knowledge: store vector of %q: %w", knowledgeID, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := index.Upsert(entryID, model, vec); err != nil {
		return fmt.Errorf("knowledge: index vector of %q: %w", knowledgeID, err)
	}
	return nil
}

// DeleteVector removes the stored embedding of an entry. Deleting an entry that
// has no embedding is a no-op.
func (s *Service) DeleteVector(ctx context.Context, knowledgeID string) error {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	index := s.vectors.Load()
	var entryID int64
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		id, err := entryIDByKnowledgeID(ctx, tx, knowledgeID)
		if err != nil {
			return err
		}
		entryID = id
		if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_vectors WHERE entry_id = ?`, id); err != nil {
			return fmt.Errorf("knowledge: delete vector of %q: %w", knowledgeID, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	index.Delete(entryID)
	return nil
}

// GetVector loads the stored embedding of one entry together with its model.
func (s *Service) GetVector(ctx context.Context, knowledgeID string) (string, []float32, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return "", nil, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	entryID, err := entryIDByKnowledgeID(ctx, s.store.ReadDB(), knowledgeID)
	if err != nil {
		return "", nil, err
	}

	var (
		model string
		dims  int
		blob  []byte
	)
	row := s.store.ReadDB().QueryRowContext(ctx,
		`SELECT embed_model, dims, vector_blob FROM knowledge_vectors WHERE entry_id = ?`, entryID)
	switch err := row.Scan(&model, &dims, &blob); {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil, fmt.Errorf("%w: entry %q has no vector", store.ErrNotFound, knowledgeID)
	case err != nil:
		return "", nil, fmt.Errorf("knowledge: load vector of %q: %w", knowledgeID, err)
	}
	vec, err := DecodeVector(blob, dims)
	if err != nil {
		return "", nil, fmt.Errorf("knowledge: decode vector of %q: %w", knowledgeID, err)
	}
	return model, vec, nil
}
