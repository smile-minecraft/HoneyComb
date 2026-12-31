package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// seedEvidence writes one evidence row with output content.
func seedEvidence(t *testing.T, s *Store, evidenceID, output string) {
	t.Helper()
	_, project := seedRegistry(t, s)
	execSQL(t, s, `
		INSERT INTO evidence (evidence_id, project_id, kind, output, created_at)
		VALUES (?, ?, 'verify', ?, ?)
	`, evidenceID, project.ProjectID, output, formatTime(time.Now().UTC()))
}

// repetitiveText returns size bytes of output that compresses well, the shape a
// verbose verification log has.
func repetitiveText(size int) string {
	var sb strings.Builder
	for i := 0; i < size/48; i++ {
		fmt.Fprintf(&sb, "{\"line\":%d,\"status\":\"ok\",\"detail\":\"verified\"}\n", i)
	}
	return sb.String()
}

// noisyText returns size bytes of output that compresses a little: a log with
// many distinct tokens but a small alphabet.
func noisyText(t *testing.T, size int) string {
	t.Helper()
	words := make([]string, 64)
	for i := range words {
		words[i] = fmt.Sprintf("token%02d", i)
	}
	rng := mrand.New(mrand.NewPCG(7, 11))
	var sb strings.Builder
	for sb.Len() < size {
		sb.WriteString(words[rng.IntN(len(words))])
		sb.WriteByte(' ')
	}
	return sb.String()
}

func TestEncodeBlobRoundTrips(t *testing.T) {
	raw := []byte(repetitiveText(200 << 10))
	codec, blob, err := EncodeBlob(raw)
	if err != nil {
		t.Fatalf("EncodeBlob(): %v", err)
	}
	if codec != CodecZstd {
		t.Fatalf("EncodeBlob() codec = %q, want %q", codec, CodecZstd)
	}
	if len(blob) >= len(raw) {
		t.Fatalf("EncodeBlob() blob is %d bytes for %d bytes of input, want it smaller", len(blob), len(raw))
	}
	back, err := DecodeBlob(codec, blob)
	if err != nil {
		t.Fatalf("DecodeBlob(): %v", err)
	}
	if !bytes.Equal(back, raw) {
		t.Fatalf("DecodeBlob() returned %d bytes, want the %d encoded", len(back), len(raw))
	}
}

func TestEncodeBlobKeepsAValueItCannotShrink(t *testing.T) {
	raw := make([]byte, 4096)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	codec, blob, err := EncodeBlob(raw)
	if err != nil {
		t.Fatalf("EncodeBlob(): %v", err)
	}
	if codec != CodecNone {
		t.Fatalf("EncodeBlob() codec = %q, want %q for a value compression cannot shrink", codec, CodecNone)
	}
	if !bytes.Equal(blob, raw) {
		t.Fatal("EncodeBlob() rewrote a value it could not shrink")
	}
	back, err := DecodeBlob(codec, blob)
	if err != nil {
		t.Fatalf("DecodeBlob(): %v", err)
	}
	if !bytes.Equal(back, raw) {
		t.Fatal("DecodeBlob() changed a value stored with the none codec")
	}
}

func TestEncodeBlobHandlesAnEmptyValue(t *testing.T) {
	codec, blob, err := EncodeBlob(nil)
	if err != nil {
		t.Fatalf("EncodeBlob(nil): %v", err)
	}
	if codec != CodecNone || len(blob) != 0 {
		t.Fatalf("EncodeBlob(nil) = (%q, %d bytes), want (CodecNone, 0 bytes)", codec, len(blob))
	}
}

func TestDecodeBlobRejectsAnUnknownCodec(t *testing.T) {
	if _, err := DecodeBlob("zstd-v9", []byte("data")); err == nil {
		t.Fatal("DecodeBlob() accepted an unknown codec, want an error")
	}
}

func TestDecodeBlobRejectsATruncatedStream(t *testing.T) {
	_, blob, err := EncodeBlob([]byte(repetitiveText(64 << 10)))
	if err != nil {
		t.Fatalf("EncodeBlob(): %v", err)
	}
	if _, err := DecodeBlob(CodecZstd, blob[:len(blob)/2]); err == nil {
		t.Fatal("DecodeBlob() accepted a truncated stream, want an error")
	}
}

// TestEncodeBlobIsSafeUnderConcurrentUse exercises the pooled encoders and
// decoders from many goroutines at once: a pooled writer handed to two callers
// at the same time corrupts both streams, and the race detector sees it.
func TestEncodeBlobIsSafeUnderConcurrentUse(t *testing.T) {
	const workers = 8
	inputs := make([][]byte, workers)
	for i := range inputs {
		inputs[i] = []byte(repetitiveText(32<<10) + fmt.Sprintf("worker-%d", i))
	}

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range inputs {
		wg.Add(1)
		go func(input []byte) {
			defer wg.Done()
			for round := 0; round < 8; round++ {
				codec, blob, err := EncodeBlob(input)
				if err != nil {
					errs <- err
					return
				}
				back, err := DecodeBlob(codec, blob)
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(back, input) {
					errs <- fmt.Errorf("round trip lost the value: %d bytes back for %d", len(back), len(input))
					return
				}
			}
		}(inputs[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent round trip: %v", err)
	}
}

func TestCompactEvidenceKeepsASmallCompressedOutputInTheRow(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	output := strings.Repeat(repetitiveText(4<<10), 32)
	seedEvidence(t, s, "ev-inline", output)

	dir := filepath.Join(t.TempDir(), "spill")
	report, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: dir, Threshold: 32 << 10})
	if err != nil {
		t.Fatalf("CompactEvidence(): %v", err)
	}
	if report.Scanned != 1 || report.Compacted != 1 || report.Inline != 1 || report.Spilled != 0 {
		t.Fatalf("CompactEvidence() = %+v, want one row compacted in place", report)
	}
	if report.BytesAfter >= report.BytesBefore {
		t.Fatalf("CompactEvidence() stored %d bytes for %d bytes of output, want it smaller", report.BytesAfter, report.BytesBefore)
	}

	var (
		stored string
		path   string
		codec  string
		full   int
	)
	if err := s.ReadDB().QueryRowContext(ctx,
		`SELECT output, output_path, output_codec, output_bytes FROM evidence WHERE evidence_id = 'ev-inline'`).
		Scan(&stored, &path, &codec, &full); err != nil {
		t.Fatalf("read compacted evidence: %v", err)
	}
	if codec != CodecZstd || path != "" {
		t.Fatalf("compacted row = (codec %q, path %q), want an encoded value kept in the row", codec, path)
	}
	if full != len(output) {
		t.Fatalf("output_bytes = %d, want the %d bytes of the original output", full, len(output))
	}
	if len(stored) >= len(output) {
		t.Fatalf("stored output is %d bytes for %d bytes of text, want it compressed", len(stored), len(output))
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the spill directory exists although nothing was spilled: %v", err)
	}

	back, err := s.EvidenceOutput(ctx, "ev-inline")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatalf("EvidenceOutput() returned %d bytes, want the %d bytes stored", len(back), len(output))
	}
}

func TestCompactEvidenceSpillsAnOutputThatStaysLarge(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	output := noisyText(t, 400<<10)
	seedEvidence(t, s, "ev-spill", output)

	dir := filepath.Join(t.TempDir(), "spill")
	report, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: dir, Threshold: 32 << 10, InlineLimit: 8 << 10})
	if err != nil {
		t.Fatalf("CompactEvidence(): %v", err)
	}
	if report.Spilled != 1 || report.Inline != 0 {
		t.Fatalf("CompactEvidence() = %+v, want one row spilled", report)
	}

	var (
		stored string
		path   string
		codec  string
		full   int
	)
	if err := s.ReadDB().QueryRowContext(ctx,
		`SELECT output, output_path, output_codec, output_bytes FROM evidence WHERE evidence_id = 'ev-spill'`).
		Scan(&stored, &path, &codec, &full); err != nil {
		t.Fatalf("read spilled evidence: %v", err)
	}
	if stored != "" {
		t.Fatalf("the row still holds %d bytes of output, want them spilled", len(stored))
	}
	if path == "" || filepath.Dir(path) != dir {
		t.Fatalf("output_path = %q, want a file inside %q", path, dir)
	}
	if codec != CodecZstd {
		t.Fatalf("output_codec = %q, want %q", codec, CodecZstd)
	}
	if full != len(output) {
		t.Fatalf("output_bytes = %d, want %d", full, len(output))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat spill file: %v", err)
	}
	if info.Size() >= int64(len(output)) {
		t.Fatalf("spill file is %d bytes for %d bytes of output, want it compressed", info.Size(), len(output))
	}
	// Windows has no Unix permission bits: Go reports a writable file as 0666
	// whatever mode it was created with, so the 0600 contract only holds on the
	// systems that carry it.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("spill file mode = %v, want 0600", perm)
		}
	}

	back, err := s.EvidenceOutput(ctx, "ev-spill")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatalf("EvidenceOutput() returned %d bytes, want the %d bytes stored", len(back), len(output))
	}
}

func TestCompactEvidenceSpillsAnOutputItCannotCompress(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	raw := make([]byte, 200<<10)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	output := base64.StdEncoding.EncodeToString(raw)
	seedEvidence(t, s, "ev-raw", output)

	dir := filepath.Join(t.TempDir(), "spill")
	report, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: dir, Threshold: 32 << 10})
	if err != nil {
		t.Fatalf("CompactEvidence(): %v", err)
	}
	if report.Spilled != 1 {
		t.Fatalf("CompactEvidence() = %+v, want the big output spilled", report)
	}
	back, err := s.EvidenceOutput(ctx, "ev-raw")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatalf("EvidenceOutput() returned %d bytes, want the %d bytes stored", len(back), len(output))
	}
}

func TestCompactEvidenceLeavesASmallOutputAlone(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	seedEvidence(t, s, "ev-small", "unit suite passed")

	report, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: t.TempDir(), Threshold: 32 << 10})
	if err != nil {
		t.Fatalf("CompactEvidence(): %v", err)
	}
	if report.Scanned != 0 || report.Compacted != 0 {
		t.Fatalf("CompactEvidence() = %+v, want nothing to do for a small output", report)
	}
	back, err := s.EvidenceOutput(ctx, "ev-small")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != "unit suite passed" {
		t.Fatalf("EvidenceOutput() = %q, want the stored output", back)
	}
}

func TestCompactEvidenceIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	output := repetitiveText(200 << 10)
	seedEvidence(t, s, "ev-once", output)
	dir := filepath.Join(t.TempDir(), "spill")

	if _, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: dir, Threshold: 32 << 10}); err != nil {
		t.Fatalf("first CompactEvidence(): %v", err)
	}
	second, err := s.CompactEvidence(ctx, EvidenceOptions{Dir: dir, Threshold: 32 << 10})
	if err != nil {
		t.Fatalf("second CompactEvidence(): %v", err)
	}
	if second.Scanned != 0 || second.Compacted != 0 {
		t.Fatalf("second CompactEvidence() = %+v, want nothing left to compact", second)
	}
	back, err := s.EvidenceOutput(ctx, "ev-once")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatal("EvidenceOutput() lost the output across a second compaction pass")
	}
}

func TestCompactEvidenceRunsFromMaintenance(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	seedEvidence(t, s, "ev-pass", repetitiveText(200<<10))
	dir := filepath.Join(t.TempDir(), "spill")

	report, err := s.RunMaintenance(ctx, MaintenanceOptions{
		EventRetention: -1,
		Evidence:       EvidenceOptions{Dir: dir, Threshold: 32 << 10},
	})
	if err != nil {
		t.Fatalf("RunMaintenance(): %v", err)
	}
	if report.Evidence.Compacted != 1 {
		t.Fatalf("report.Evidence = %+v, want the large evidence row compacted", report.Evidence)
	}
	back, err := s.EvidenceOutput(ctx, "ev-pass")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if len(back) != len(repetitiveText(200<<10)) {
		t.Fatalf("EvidenceOutput() returned %d bytes, want the original output", len(back))
	}
}

func TestEvidenceOutputReportsAMissingRow(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	if _, err := s.EvidenceOutput(ctx, "ev-absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EvidenceOutput() of a missing row error = %v, want ErrNotFound", err)
	}
	if _, err := s.EvidenceOutput(ctx, " "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("EvidenceOutput() without an id error = %v, want invalid argument", err)
	}
}

func TestEvidenceSpillerReplacesItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	spiller := EvidenceSpiller{Dir: dir}
	first, err := spiller.Spill("ev-1", "first output that is long enough to compress well "+strings.Repeat("x", 4096))
	if err != nil {
		t.Fatalf("Spill(): %v", err)
	}
	second, err := spiller.Spill("ev-1", "second output "+strings.Repeat("y", 4096))
	if err != nil {
		t.Fatalf("second Spill(): %v", err)
	}
	if first.Path != second.Path {
		t.Fatalf("Spill() wrote %q then %q, want the same file for one row", first.Path, second.Path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read spill directory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("spill directory holds %d files, want the single replaced spill", len(entries))
	}
	if strings.HasSuffix(entries[0].Name(), ".tmp") {
		t.Fatalf("spill directory still holds the temporary file %q", entries[0].Name())
	}
}

func TestEvidenceSpillerSanitisesAnIdentifier(t *testing.T) {
	dir := t.TempDir()
	spiller := EvidenceSpiller{Dir: dir}
	spilled, err := spiller.Spill("../../etc/passwd", strings.Repeat("secret ", 1024))
	if err != nil {
		t.Fatalf("Spill(): %v", err)
	}
	if filepath.Dir(spilled.Path) != dir {
		t.Fatalf("Spill() wrote %q, want a file inside %q", spilled.Path, dir)
	}
	if base := filepath.Base(spilled.Path); strings.ContainsAny(base, "/\\") || strings.Contains(base, "..") {
		t.Fatalf("Spill() named the file %q, want a name without a path in it", spilled.Path)
	}
}

func TestEvidenceSpillerNeedsADirectory(t *testing.T) {
	if _, err := (EvidenceSpiller{}).Spill("ev-1", "output"); err == nil {
		t.Fatal("Spill() without a directory succeeded, want an error")
	}
}
