package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultEvidenceThreshold is the smallest evidence output that is worth
	// compressing. Below it the bookkeeping costs more than it saves.
	DefaultEvidenceThreshold = 64 << 10

	// DefaultEvidenceInlineLimit is the largest compressed blob that is kept in
	// the row. Anything larger goes to a file: a database row is read whole on
	// every scan, so big values belong beside the database, not in it.
	DefaultEvidenceInlineLimit = 4 << 10

	// DefaultEvidenceDirName is the directory beside the database the spilled
	// outputs are written to when no other directory is named.
	DefaultEvidenceDirName = "evidence"
)

// EvidenceOptions configures one evidence compaction pass.
type EvidenceOptions struct {
	// Dir is where spilled outputs are written. Empty writes them to an
	// evidence directory beside the database.
	Dir string
	// Threshold is the smallest output that is compacted. Zero uses
	// DefaultEvidenceThreshold; a negative value compacts nothing.
	Threshold int
	// InlineLimit is the largest compressed blob kept inside the row. Zero
	// uses defaultEvidenceInlineLimit.
	InlineLimit int
}

// EvidenceReport is what one evidence compaction pass did.
type EvidenceReport struct {
	// Dir is the directory the spilled outputs were written to.
	Dir string `json:"dir"`
	// Scanned is the number of rows with a large output the pass looked at.
	Scanned int `json:"scanned"`
	// Compacted is the number of rows the pass rewrote.
	Compacted int `json:"compacted"`
	// Spilled is the number of outputs moved out of the database into a file.
	Spilled int `json:"spilled"`
	// Inline is the number of outputs kept in the row, compressed.
	Inline int `json:"inline"`
	// BytesBefore and BytesAfter are the total output bytes before and after
	// the pass, measured the way the database stores them.
	BytesBefore int64 `json:"bytes_before"`
	BytesAfter  int64 `json:"bytes_after"`
}

// EvidenceSpiller writes the compressed output of an evidence row to a file,
// so the database keeps a pointer to the text instead of the text.
type EvidenceSpiller struct {
	// Dir is the directory the files are written to.
	Dir string
}

// SpilledOutput describes one spilled evidence output.
type SpilledOutput struct {
	// Path is the file the encoded output was written to.
	Path string
	// Codec is the codec the file is encoded with.
	Codec string
	// Bytes is the size of the original, uncompressed output.
	Bytes int
}

// Spill compresses output and writes it to the directory of the spiller. The
// file is named after the evidence row, so spilling the same row twice
// replaces the file instead of leaving a second one behind, and it is written
// through a temporary file that is flushed before the rename: a reader never
// sees a half-written spill.
func (p EvidenceSpiller) Spill(evidenceID, output string) (SpilledOutput, error) {
	if strings.TrimSpace(p.Dir) == "" {
		return SpilledOutput{}, errors.New("store: evidence spill directory is required")
	}
	codec, blob, err := EncodeBlob([]byte(output))
	if err != nil {
		return SpilledOutput{}, err
	}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return SpilledOutput{}, fmt.Errorf("store: create evidence spill directory: %w", err)
	}
	path := filepath.Join(p.Dir, evidenceFileName(evidenceID, codec))
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return SpilledOutput{}, fmt.Errorf("store: write evidence spill: %w", err)
	}
	if _, err := file.Write(blob); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return SpilledOutput{}, fmt.Errorf("store: write evidence spill: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return SpilledOutput{}, fmt.Errorf("store: flush evidence spill: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return SpilledOutput{}, fmt.Errorf("store: close evidence spill: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return SpilledOutput{}, fmt.Errorf("store: replace evidence spill: %w", err)
	}
	return SpilledOutput{Path: path, Codec: codec, Bytes: len(output)}, nil
}

// evidenceFileName names the spill file of one evidence row. Everything outside
// a conservative character set is replaced, so an identifier that carries a path
// separator cannot name a file outside the spill directory, and a short hash of
// the identifier keeps two sanitized names apart.
func evidenceFileName(evidenceID, codec string) string {
	var safe strings.Builder
	for _, r := range evidenceID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			safe.WriteRune(r)
		default:
			safe.WriteByte('_')
		}
	}
	name := safe.String()
	if name == "" {
		name = "evidence"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	if codec == CodecNone {
		codec = "raw"
	}
	sum := sha256.Sum256([]byte(evidenceID))
	return name + "-" + hex.EncodeToString(sum[:4]) + "." + codec
}

// CompactEvidence rewrites the evidence rows whose output grew large: the
// output is compressed, kept in the row when the result is small enough and
// spilled to a file when it is not. The original size stays in the row, so
// nothing has to decompress a value to know how big it was, and a row that was
// compacted already is left alone: running the pass twice changes nothing the
// second time.
func (s *Store) CompactEvidence(ctx context.Context, opts EvidenceOptions) (EvidenceReport, error) {
	if err := s.checkOpen(); err != nil {
		return EvidenceReport{}, err
	}
	threshold := opts.Threshold
	if threshold == 0 {
		threshold = DefaultEvidenceThreshold
	}
	if threshold < 0 {
		return EvidenceReport{}, nil
	}
	inlineLimit := opts.InlineLimit
	if inlineLimit <= 0 {
		inlineLimit = DefaultEvidenceInlineLimit
	}
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.path), DefaultEvidenceDirName)
	}
	report := EvidenceReport{Dir: dir}
	spiller := EvidenceSpiller{Dir: dir}

	rows, err := s.readDB.QueryContext(ctx, `
		SELECT evidence_id, output
		FROM evidence
		WHERE output_codec = '' AND length(output) >= ?
		ORDER BY evidence_id
	`, threshold)
	if err != nil {
		return report, fmt.Errorf("store: scan evidence output: %w", err)
	}
	type candidate struct{ id, output string }
	var candidates []candidate
	for rows.Next() {
		var row candidate
		if err := rows.Scan(&row.id, &row.output); err != nil {
			_ = rows.Close()
			return report, fmt.Errorf("store: scan evidence output: %w", err)
		}
		candidates = append(candidates, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return report, fmt.Errorf("store: scan evidence output: %w", err)
	}
	if err := rows.Close(); err != nil {
		return report, fmt.Errorf("store: scan evidence output: %w", err)
	}

	for _, row := range candidates {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.Scanned++
		report.BytesBefore += int64(len(row.output))

		codec, blob, err := EncodeBlob([]byte(row.output))
		if err != nil {
			return report, err
		}

		inline := ""
		path := ""
		stored := int64(len(blob))
		if len(blob) <= inlineLimit {
			inline = string(blob)
			report.Inline++
		} else {
			spilled, err := spiller.Spill(row.id, row.output)
			if err != nil {
				return report, err
			}
			codec, path, stored = spilled.Codec, spilled.Path, 0
			report.Spilled++
		}

		if _, err := s.writeDB.ExecContext(ctx, `
			UPDATE evidence
			SET output = ?, output_path = ?, output_codec = ?, output_bytes = ?
			WHERE evidence_id = ?
		`, inline, path, codec, len(row.output), row.id); err != nil {
			return report, fmt.Errorf("store: compact evidence %q: %w", row.id, err)
		}
		report.Compacted++
		report.BytesAfter += stored
	}
	return report, nil
}

// EvidenceOutput returns the output of one evidence row as it was written,
// whether it is still stored in the row, compressed in the row, or spilled to
// a file. A row that was never compacted is returned exactly as stored.
func (s *Store) EvidenceOutput(ctx context.Context, evidenceID string) (string, error) {
	if strings.TrimSpace(evidenceID) == "" {
		return "", fmt.Errorf("%w: evidence id is required", ErrInvalidArgument)
	}
	var (
		output string
		path   string
		codec  string
	)
	err := s.readDB.QueryRowContext(ctx, `
		SELECT output, output_path, output_codec FROM evidence WHERE evidence_id = ?
	`, evidenceID).Scan(&output, &path, &codec)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: read evidence %q: %w", evidenceID, err)
	}

	blob := []byte(output)
	if path != "" {
		blob, err = os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("store: read evidence spill %s: %w", path, err)
		}
	}
	if codec == CodecNone {
		return string(blob), nil
	}
	raw, err := DecodeBlob(codec, blob)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
