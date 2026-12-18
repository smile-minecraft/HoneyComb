package knowledge

import (
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// approxScore compares two cosine scores with a tolerance for float32 rounding.
func approxScore(got, want float32) bool {
	delta := float64(got - want)
	if delta < 0 {
		delta = -delta
	}
	return delta < 1e-5
}

func TestEncodeDecodeVectorRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		vec  []float32
	}{
		{name: "single component", vec: []float32{1}},
		{name: "mixed values", vec: []float32{0.5, -0.25, 1024, -0.0009765625}},
		{name: "zeros", vec: []float32{0, 0, 0}},
		{name: "small vector", vec: []float32{1e-7, -1e-7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			blob := EncodeVector(tc.vec)
			if len(blob) != len(tc.vec)*float32Size {
				t.Fatalf("encoded length = %d, want %d", len(blob), len(tc.vec)*float32Size)
			}
			decoded, err := DecodeVector(blob, len(tc.vec))
			if err != nil {
				t.Fatalf("DecodeVector(): %v", err)
			}
			for i := range tc.vec {
				if decoded[i] != tc.vec[i] {
					t.Fatalf("decoded[%d] = %v, want %v", i, decoded[i], tc.vec[i])
				}
			}
		})
	}

	// The layout is little-endian, which the stored blobs of other tools rely on.
	blob := EncodeVector([]float32{1})
	if blob[0] != 0 || blob[1] != 0 || blob[2] != 0x80 || blob[3] != 0x3f {
		t.Fatalf("encoded 1.0f = % x, want 00 00 80 3f", blob)
	}
}

func TestDecodeVectorRejectsWrongSize(t *testing.T) {
	cases := []struct {
		name string
		blob []byte
		dims int
	}{
		{name: "zero dims", blob: []byte{}, dims: 0},
		{name: "negative dims", blob: []byte{}, dims: -1},
		{name: "too short", blob: make([]byte, 3), dims: 1},
		{name: "too long", blob: make([]byte, 12), dims: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeVector(tc.blob, tc.dims); err == nil {
				t.Fatal("DecodeVector(): got nil error, want invalid argument")
			}
		})
	}
}

// unit builds a unit vector of dims components with a single non-zero entry.
func unit(dims, at int) []float32 {
	vec := make([]float32, dims)
	vec[at] = 1
	return vec
}

func TestVectorIndexRanksByCosine(t *testing.T) {
	index := NewVectorIndex(3, "test-model")
	inputs := []struct {
		entryID int64
		vec     []float32
	}{
		{entryID: 1, vec: []float32{1, 0, 0}},
		{entryID: 2, vec: []float32{0, 1, 0}},
		{entryID: 3, vec: []float32{2, 2, 0}},
	}
	for _, in := range inputs {
		if err := index.Upsert(in.entryID, "test-model", in.vec); err != nil {
			t.Fatalf("Upsert(%d): %v", in.entryID, err)
		}
	}
	if index.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", index.Len())
	}

	hits := index.Search([]float32{1, 0, 0}, 3)
	if len(hits) != 3 {
		t.Fatalf("Search() = %d hits, want 3", len(hits))
	}
	wantIDs := []int64{1, 3, 2}
	wantScores := []float32{1, float32(1 / math.Sqrt2), 0}
	for i, hit := range hits {
		if hit.EntryID != wantIDs[i] {
			t.Fatalf("hits[%d].EntryID = %d, want %d", i, hit.EntryID, wantIDs[i])
		}
		if !approxScore(hit.Score, wantScores[i]) {
			t.Fatalf("hits[%d].Score = %v, want %v", i, hit.Score, wantScores[i])
		}
	}

	// A zero query cannot be ranked, and an oversized k is truncated.
	if got := index.Search([]float32{0, 0, 0}, 3); got != nil {
		t.Fatalf("Search(zero query) = %v, want no hits", got)
	}
	if got := index.Search(unit(3, 0), 10); len(got) != 3 {
		t.Fatalf("Search(k=10) = %d hits, want 3", len(got))
	}
	if got := index.Search(unit(3, 0), 0); got != nil {
		t.Fatalf("Search(k=0) = %v, want no hits", got)
	}
	if got := index.Search([]float32{1, 0}, 3); got != nil {
		t.Fatalf("Search(wrong dims) = %v, want no hits", got)
	}
}

func TestVectorIndexUpsertReplacesInPlace(t *testing.T) {
	index := NewVectorIndex(3, "test-model")
	if err := index.Upsert(1, "test-model", []float32{1, 0, 0}); err != nil {
		t.Fatalf("Upsert(): %v", err)
	}
	if err := index.Upsert(1, "test-model", []float32{0, 1, 0}); err != nil {
		t.Fatalf("Upsert(same id): %v", err)
	}
	if index.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", index.Len())
	}
	hits := index.Search([]float32{0, 1, 0}, 1)
	if len(hits) != 1 || hits[0].EntryID != 1 || !approxScore(hits[0].Score, 1) {
		t.Fatalf("Search() = %v, want entry 1 with score 1", hits)
	}

	// The caller keeps ownership of the vector it passed in.
	shared := []float32{1, 0, 0}
	if err := index.Upsert(2, "test-model", shared); err != nil {
		t.Fatalf("Upsert(2): %v", err)
	}
	shared[0] = 0
	hits = index.Search([]float32{1, 0, 0}, 1)
	if len(hits) != 1 || hits[0].EntryID != 2 || !approxScore(hits[0].Score, 1) {
		t.Fatalf("Search() after mutating the caller vector = %v, want entry 2 with score 1", hits)
	}
}

func TestVectorIndexDeleteSwapsInPlace(t *testing.T) {
	index := NewVectorIndex(4, "test-model")
	for i := 1; i <= 4; i++ {
		if err := index.Upsert(int64(i), "test-model", unit(4, i-1)); err != nil {
			t.Fatalf("Upsert(%d): %v", i, err)
		}
	}
	if !index.Delete(2) {
		t.Fatal("Delete(2) = false, want true")
	}
	if index.Delete(2) {
		t.Fatal("second Delete(2) = true, want false")
	}
	if index.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", index.Len())
	}

	// The surviving rows keep their vectors after the swap.
	for _, tc := range []struct {
		component int
		wantID    int64
	}{
		{component: 0, wantID: 1},
		{component: 2, wantID: 3},
		{component: 3, wantID: 4},
	} {
		hits := index.Search(unit(4, tc.component), 1)
		if len(hits) != 1 || hits[0].EntryID != tc.wantID || !approxScore(hits[0].Score, 1) {
			t.Fatalf("Search(e%d) = %v, want entry %d with score 1", tc.component+1, hits, tc.wantID)
		}
	}

	if err := index.Upsert(5, "test-model", unit(4, 3)); err != nil {
		t.Fatalf("Upsert after delete: %v", err)
	}
	if index.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", index.Len())
	}
	index.Reset()
	if index.Len() != 0 || index.Dims() != 0 || index.Model() != "" {
		t.Fatalf("after Reset(): len=%d dims=%d model=%q, want an empty index", index.Len(), index.Dims(), index.Model())
	}
	if err := index.Upsert(1, "other-model", unit(2, 0)); err != nil {
		t.Fatalf("Upsert after Reset() with a new model: %v", err)
	}
}

func TestVectorIndexRejectsInvalidVectors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) *VectorIndex
		write func(index *VectorIndex) error
	}{
		{
			name:  "non-positive entry id",
			setup: func(t *testing.T) *VectorIndex { return NewVectorIndex(2, "") },
			write: func(index *VectorIndex) error { return index.Upsert(0, "m", []float32{1, 0}) },
		},
		{
			name:  "empty vector",
			setup: func(t *testing.T) *VectorIndex { return NewVectorIndex(2, "") },
			write: func(index *VectorIndex) error { return index.Upsert(1, "m", nil) },
		},
		{
			name:  "zero vector",
			setup: func(t *testing.T) *VectorIndex { return NewVectorIndex(2, "") },
			write: func(index *VectorIndex) error { return index.Upsert(1, "m", []float32{0, 0}) },
		},
		{
			name:  "not a number",
			setup: func(t *testing.T) *VectorIndex { return NewVectorIndex(2, "") },
			write: func(index *VectorIndex) error {
				return index.Upsert(1, "m", []float32{float32(math.NaN()), 1})
			},
		},
		{
			name:  "infinite component",
			setup: func(t *testing.T) *VectorIndex { return NewVectorIndex(2, "") },
			write: func(index *VectorIndex) error {
				return index.Upsert(1, "m", []float32{float32(math.Inf(1)), 1})
			},
		},
		{
			name: "dimensionality mismatch",
			setup: func(t *testing.T) *VectorIndex {
				index := NewVectorIndex(0, "")
				if err := index.Upsert(1, "m", []float32{1, 0, 0}); err != nil {
					t.Fatalf("Upsert(): %v", err)
				}
				return index
			},
			write: func(index *VectorIndex) error { return index.Upsert(2, "m", []float32{1, 0}) },
		},
		{
			name: "model mismatch",
			setup: func(t *testing.T) *VectorIndex {
				index := NewVectorIndex(0, "")
				if err := index.Upsert(1, "first-model", []float32{1, 0, 0}); err != nil {
					t.Fatalf("Upsert(): %v", err)
				}
				return index
			},
			write: func(index *VectorIndex) error { return index.Upsert(2, "second-model", []float32{1, 0, 0}) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index := tc.setup(t)
			before := index.Len()
			err := tc.write(index)
			requireInvalidArgument(t, err, "Upsert("+tc.name+")")
			if index.Len() != before {
				t.Fatalf("Len() = %d after a rejected upsert, want %d", index.Len(), before)
			}
		})
	}
}

func TestVectorIndexAdoptsFirstConfiguration(t *testing.T) {
	index := NewVectorIndex(0, "")
	if index.Dims() != 0 || index.Model() != "" {
		t.Fatalf("new index = (dims %d, model %q), want (0, empty)", index.Dims(), index.Model())
	}
	if err := index.Upsert(1, "embed-v1", []float32{3, 4}); err != nil {
		t.Fatalf("Upsert(): %v", err)
	}
	if index.Dims() != 2 || index.Model() != "embed-v1" {
		t.Fatalf("index = (dims %d, model %q), want (2, embed-v1)", index.Dims(), index.Model())
	}
	// The first vector is normalised on the way in.
	hits := index.Search([]float32{3, 4}, 1)
	if len(hits) != 1 || !approxScore(hits[0].Score, 1) {
		t.Fatalf("Search() = %v, want a perfect match", hits)
	}
	if err := index.Upsert(2, "  ", []float32{0, 1}); err != nil {
		t.Fatalf("Upsert(blank model): %v", err)
	}
}

func TestVectorIndexSearchFilteredReturnsBestAllowed(t *testing.T) {
	index := NewVectorIndex(4, "test-model")
	for i := 1; i <= 4; i++ {
		if err := index.Upsert(int64(i), "test-model", unit(4, i-1)); err != nil {
			t.Fatalf("Upsert(%d): %v", i, err)
		}
	}

	// Entry 1 is the exact match but the filter rejects it, so the best allowed
	// entries fill the result instead.
	allowed := map[int64]bool{2: true, 3: true, 4: true}
	hits := index.SearchFiltered(unit(4, 0), 2, func(entryID int64) bool { return allowed[entryID] })
	if len(hits) != 2 {
		t.Fatalf("SearchFiltered() = %d hits, want 2", len(hits))
	}
	for _, hit := range hits {
		if hit.EntryID == 1 {
			t.Fatalf("SearchFiltered() returned the rejected entry: %v", hits)
		}
	}

	if got := index.SearchFiltered(unit(4, 0), 2, func(int64) bool { return false }); got != nil {
		t.Fatalf("SearchFiltered(reject all) = %v, want no hits", got)
	}
}

func TestVectorIndexConcurrentUse(t *testing.T) {
	index := NewVectorIndex(8, "test-model")
	const (
		writers = 4
		readers = 4
		rounds  = 50
	)

	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			random := rand.New(rand.NewSource(seed))
			vec := make([]float32, 8)
			for i := 0; i < rounds; i++ {
				for j := range vec {
					vec[j] = random.Float32()*2 - 1
				}
				// Write, read back, then drop the row again so the writers keep
				// exercising both the append and the swap-remove paths.
				if err := index.Upsert(seed*1000+int64(i), "", vec); err != nil {
					t.Errorf("Upsert(): %v", err)
					return
				}
				if !index.Delete(seed*1000) && i == 0 {
					// The first row was created above, so it must exist.
					t.Errorf("Delete(): row %d missing", seed*1000)
					return
				}
			}
		}(int64(w + 1))
	}
	query := make([]float32, 8)
	for i := range query {
		query[i] = 0.25
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				_ = index.Search(query, 5)
				_ = index.Len()
				_ = index.Dims()
			}
		}()
	}
	wg.Wait()

	// Every writer left its last round behind.
	if got, want := index.Len(), writers*(rounds-1); got != want {
		t.Fatalf("Len() = %d, want %d", got, want)
	}
}

func TestServiceVectorLifecycle(t *testing.T) {
	f := newFixture(t)
	first := f.createEntry(t, f.projectEntry("kn-vector-1", "First vector"))
	second := f.createEntry(t, f.projectEntry("kn-vector-2", "Second vector"))

	if got, err := f.svc.LoadVectors(f.ctx); err != nil || got != 0 {
		t.Fatalf("LoadVectors() on an empty table = (%d, %v), want (0, nil)", got, err)
	}

	model := "embed-1"
	if err := f.svc.PutVector(f.ctx, first.KnowledgeID, model, []float32{3, 4}); err != nil {
		t.Fatalf("PutVector(%q): %v", first.KnowledgeID, err)
	}
	if err := f.svc.PutVector(f.ctx, second.KnowledgeID, model, []float32{0, 1}); err != nil {
		t.Fatalf("PutVector(%q): %v", second.KnowledgeID, err)
	}
	if got := f.svc.Vectors().Len(); got != 2 {
		t.Fatalf("index length = %d, want 2", got)
	}
	if dims, held := f.svc.Vectors().Dims(), f.svc.Vectors().Model(); dims != 2 || held != model {
		t.Fatalf("index = (dims %d, model %q), want (2, %q)", dims, held, model)
	}

	storedModel, storedVec, err := f.svc.GetVector(f.ctx, first.KnowledgeID)
	if err != nil {
		t.Fatalf("GetVector(%q): %v", first.KnowledgeID, err)
	}
	if storedModel != model {
		t.Fatalf("stored model = %q, want %q", storedModel, model)
	}
	// The stored vector is the normalised form of the input.
	if len(storedVec) != 2 || !approxScore(storedVec[0], 0.6) || !approxScore(storedVec[1], 0.8) {
		t.Fatalf("stored vector = %v, want [0.6 0.8]", storedVec)
	}

	// A fresh service rebuilds the same index from knowledge_vectors.
	reloaded, err := New(f.ctx, f.store)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	loaded, err := reloaded.LoadVectors(f.ctx)
	if err != nil {
		t.Fatalf("LoadVectors(): %v", err)
	}
	if loaded != 2 {
		t.Fatalf("LoadVectors() = %d, want 2", loaded)
	}
	hits := reloaded.Vectors().Search([]float32{3, 4}, 1)
	if len(hits) != 1 || hits[0].EntryID != first.ID || !approxScore(hits[0].Score, 1) {
		t.Fatalf("reloaded Search() = %v, want entry %d with score 1", hits, first.ID)
	}

	if err := f.svc.DeleteVector(f.ctx, first.KnowledgeID); err != nil {
		t.Fatalf("DeleteVector(%q): %v", first.KnowledgeID, err)
	}
	if got := f.svc.Vectors().Len(); got != 1 {
		t.Fatalf("index length after delete = %d, want 1", got)
	}
	_, _, err = f.svc.GetVector(f.ctx, first.KnowledgeID)
	requireNotFound(t, err, "GetVector after delete")

	// Deleting again is a no-op: the entry still exists, it simply has no vector.
	if err := f.svc.DeleteVector(f.ctx, first.KnowledgeID); err != nil {
		t.Fatalf("second DeleteVector(%q): %v", first.KnowledgeID, err)
	}
}

func TestServiceVectorRejectsInvalidInput(t *testing.T) {
	f := newFixture(t)
	entry := f.createEntry(t, f.projectEntry("kn-vector-bad", "Vector input checks"))
	if err := f.svc.PutVector(f.ctx, entry.KnowledgeID, "embed-1", []float32{1, 0}); err != nil {
		t.Fatalf("PutVector(): %v", err)
	}

	cases := []struct {
		name  string
		write func() error
		want  error
	}{
		{
			name:  "blank knowledge id",
			write: func() error { return f.svc.PutVector(f.ctx, "  ", "embed-1", []float32{1, 0}) },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "unknown knowledge id",
			write: func() error { return f.svc.PutVector(f.ctx, "kn-missing", "embed-1", []float32{1, 0}) },
			want:  store.ErrNotFound,
		},
		{
			name:  "blank model",
			write: func() error { return f.svc.PutVector(f.ctx, entry.KnowledgeID, " ", []float32{1, 0}) },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "dimensionality mismatch",
			write: func() error { return f.svc.PutVector(f.ctx, entry.KnowledgeID, "embed-1", []float32{1, 0, 0}) },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "model mismatch",
			write: func() error { return f.svc.PutVector(f.ctx, entry.KnowledgeID, "embed-2", []float32{1, 0}) },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "zero vector",
			write: func() error { return f.svc.PutVector(f.ctx, entry.KnowledgeID, "embed-1", []float32{0, 0}) },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "get vector of unknown entry",
			write: func() error { _, _, err := f.svc.GetVector(f.ctx, "kn-missing"); return err },
			want:  store.ErrNotFound,
		},
		{
			name: "get vector of an entry without a vector",
			write: func() error {
				other := f.createEntry(t, f.projectEntry("kn-vector-none", "No vector"))
				_, _, err := f.svc.GetVector(f.ctx, other.KnowledgeID)
				return err
			},
			want: store.ErrNotFound,
		},
		{
			name:  "delete vector with a blank id",
			write: func() error { return f.svc.DeleteVector(f.ctx, " ") },
			want:  store.ErrInvalidArgument,
		},
		{
			name:  "delete vector of an unknown entry",
			write: func() error { return f.svc.DeleteVector(f.ctx, "kn-missing") },
			want:  store.ErrNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.write()
			if err == nil {
				t.Fatalf("got nil error, want %v", tc.want)
			}
			if !errorIs(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}

	// The stored vector survived every rejected write.
	if got := f.svc.Vectors().Len(); got != 1 {
		t.Fatalf("index length = %d, want 1", got)
	}
}

func TestLoadVectorsRejectsMixedEmbeddingModels(t *testing.T) {
	f := newFixture(t)
	first := f.createEntry(t, f.projectEntry("kn-mix-1", "First model"))
	second := f.createEntry(t, f.projectEntry("kn-mix-2", "Second model"))
	if err := f.svc.PutVector(f.ctx, first.KnowledgeID, "embed-1", []float32{1, 0}); err != nil {
		t.Fatalf("PutVector(): %v", err)
	}

	// A row written with another model bypasses the service, exactly like a
	// second embedding model arriving from another process would.
	blob := EncodeVector([]float32{1, 0})
	if _, err := f.store.DB().ExecContext(f.ctx, `
		INSERT INTO knowledge_vectors (entry_id, embed_model, dims, vector_blob, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`, second.ID, "embed-2", 2, blob, mustStamp(t)); err != nil {
		t.Fatalf("insert foreign vector: %v", err)
	}

	fresh, err := New(f.ctx, f.store)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	if _, err := fresh.LoadVectors(f.ctx); err == nil {
		t.Fatal("LoadVectors() = nil error, want a mixed model report")
	}
}

func TestLoadVectorsRejectsTruncatedBlob(t *testing.T) {
	f := newFixture(t)
	entry := f.createEntry(t, f.projectEntry("kn-short-blob", "Short blob"))
	// The schema constrains dims to a positive value but cannot constrain the
	// blob length, so a truncated blob is caught while decoding.
	if _, err := f.store.DB().ExecContext(f.ctx, `
		INSERT INTO knowledge_vectors (entry_id, embed_model, dims, vector_blob, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`, entry.ID, "embed-1", 3, EncodeVector([]float32{1, 0}), mustStamp(t)); err != nil {
		t.Fatalf("insert truncated vector: %v", err)
	}

	fresh, err := New(f.ctx, f.store)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	if _, err := fresh.LoadVectors(f.ctx); err == nil {
		t.Fatal("LoadVectors() = nil error, want a blob size report")
	}
}

// mustStamp returns a timestamp in the stored layout.
func mustStamp(t *testing.T) string {
	t.Helper()
	_, stamp := nowStamp()
	return stamp
}

// buildVectorCorpus fills an index with size deterministic pseudo-random
// vectors of dim responses and returns it together with one exact match vector
// inserted at plantedID.
func buildVectorCorpus(tb testing.TB, size, dims int, plantedID int64) (*VectorIndex, []float32) {
	tb.Helper()

	query := make([]float32, dims)
	random := rand.New(rand.NewSource(20240607))
	for i := range query {
		query[i] = random.Float32()*2 - 1
	}

	index := NewVectorIndex(dims, "bench-model")
	index.Reserve(size + 1)
	vec := make([]float32, dims)
	for i := 0; i < size; i++ {
		for j := range vec {
			vec[j] = random.Float32()*2 - 1
		}
		if err := index.Upsert(int64(i+1), "bench-model", vec); err != nil {
			tb.Fatalf("Upsert(%d): %v", i+1, err)
		}
	}
	if plantedID > 0 {
		if err := index.Upsert(plantedID, "bench-model", query); err != nil {
			tb.Fatalf("Upsert(planted): %v", err)
		}
	}
	return index, query
}

// scaleSize is the corpus size of the latency test, reduced under -short.
func scaleSize() int {
	if testing.Short() {
		return 5_000
	}
	return 100_000
}

// scaleDims is the embedding dimensionality of the latency test.
const scaleDims = 128

// maxSearchLatency is the safety net of the latency test. The benchmark reports
// the real number; the test fails only when a search regresses far beyond it.
const maxSearchLatency = 25 * time.Millisecond

func TestVectorIndexScale(t *testing.T) {
	size := scaleSize()
	index, query := buildVectorCorpus(t, size, scaleDims, int64(size)+1)

	hits := index.Search(query, 10)
	if len(hits) != 10 {
		t.Fatalf("Search() = %d hits, want 10", len(hits))
	}
	if hits[0].EntryID != int64(size)+1 {
		t.Fatalf("top hit = entry %d, want the planted entry %d", hits[0].EntryID, size+1)
	}
	if !approxScore(hits[0].Score, 1) {
		t.Fatalf("top score = %v, want 1", hits[0].Score)
	}

	const rounds = 5
	best := 24 * time.Hour
	for i := 0; i < rounds; i++ {
		start := time.Now()
		if got := index.Search(query, 10); len(got) != 10 {
			t.Fatalf("Search() = %d hits, want 10", len(got))
		}
		if elapsed := time.Since(start); elapsed < best {
			best = elapsed
		}
	}
	t.Logf("cosine search over %d vectors of %d dims: best of %d rounds = %s", index.Len(), scaleDims, rounds, best)

	// The race detector and the -short corpus both distort the measurement, so
	// the threshold only guards the full run.
	if !testing.Short() && !raceDetectorEnabled && best > maxSearchLatency {
		t.Fatalf("cosine search took %s, want at most %s", best, maxSearchLatency)
	}
}

func BenchmarkVectorSearch(b *testing.B) {
	const (
		size = 100_000
		dims = 128
		topK = 10
	)
	index, query := buildVectorCorpus(b, size, dims, size+1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if hits := index.Search(query, topK); len(hits) != topK {
			b.Fatalf("Search() = %d hits, want %d", len(hits), topK)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(index.Len()), "vectors")
	b.ReportMetric(float64(dims), "dims")
}

func BenchmarkVectorSearchFiltered(b *testing.B) {
	const (
		size = 100_000
		dims = 128
		topK = 10
	)
	index, query := buildVectorCorpus(b, size, dims, size+1)
	allowed := make(map[int64]struct{}, size/2)
	for i := int64(1); i <= size; i += 2 {
		allowed[i] = struct{}{}
	}

	allow := func(entryID int64) bool {
		_, ok := allowed[entryID]
		return ok
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if hits := index.SearchFiltered(query, topK, allow); len(hits) != topK {
			b.Fatalf("SearchFiltered() = %d hits, want %d", len(hits), topK)
		}
	}
}
