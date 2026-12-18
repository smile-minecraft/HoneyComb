package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// maxReportedLineErrors caps how many failures a BatchReport keeps in memory.
// A corrupted file can produce a failure on every single line, and a report
// that grows without bound is worse than a truncated one; Failed still counts
// every rejected line.
const maxReportedLineErrors = 50

// LineError describes one line that could not be ingested.
type LineError struct {
	// File is the source name the line came from.
	File string `json:"file"`
	// Line is the one-based line number inside that source.
	Line int `json:"line"`
	// Err is the reason the line was rejected.
	Err string `json:"error"`
}

// BatchReport summarises a JSONL batch import.
type BatchReport struct {
	// Files is the number of sources that were read.
	Files int `json:"files"`
	// Lines is the number of non-blank lines that were parsed.
	Lines int `json:"lines"`
	// Created is the number of runs stored for the first time.
	Created int `json:"created"`
	// Updated is the number of stored runs rewritten because their content
	// changed.
	Updated int `json:"updated"`
	// Unchanged is the number of runs that already matched their stored row.
	Unchanged int `json:"unchanged"`
	// Failed is the number of lines that were rejected, either because the
	// JSON did not decode or because the record failed validation.
	Failed int `json:"failed"`
	// Errors holds the first rejected lines, capped at a fixed number.
	Errors []LineError `json:"errors,omitempty"`
}

// Ingested returns the number of runs that were written.
func (r BatchReport) Ingested() int { return r.Created + r.Updated }

// record folds one successful ingest into the report.
func (r *BatchReport) record(summary IngestSummary) {
	switch {
	case summary.Created:
		r.Created++
	case summary.Updated:
		r.Updated++
	default:
		r.Unchanged++
	}
}

// fail folds one rejected line into the report.
func (r *BatchReport) fail(le LineError) {
	r.Failed++
	if len(r.Errors) < maxReportedLineErrors {
		r.Errors = append(r.Errors, le)
	}
}

// merge appends the counters and reported failures of another report.
func (r *BatchReport) merge(other BatchReport) {
	r.Files += other.Files
	r.Lines += other.Lines
	r.Created += other.Created
	r.Updated += other.Updated
	r.Unchanged += other.Unchanged
	r.Failed += other.Failed
	room := maxReportedLineErrors - len(r.Errors)
	if room <= 0 {
		return
	}
	if len(other.Errors) > room {
		r.Errors = append(r.Errors, other.Errors[:room]...)
		return
	}
	r.Errors = append(r.Errors, other.Errors...)
}

// IngestJSONL imports newline-delimited run telemetry from r.
//
// Each non-blank line must be one JSON object that decodes into a
// protocol.RunTelemetry. A line that does not decode, or that decodes but
// fails validation, is counted in Failed and reported in Errors while the rest
// of the file is still imported, because one truncated line at the tail of a
// rotated log must not cost the whole batch. Only a context cancellation or a
// read error stops the import early; the report then describes what was
// imported before the failure.
//
// name labels the source in the reported line errors.
func (i *Ingester) IngestJSONL(ctx context.Context, r io.Reader, name string) (BatchReport, error) {
	report := BatchReport{Files: 1}
	if r == nil {
		return BatchReport{}, fmt.Errorf("%w: nil reader", ErrInvalidArgument)
	}
	if strings.TrimSpace(name) == "" {
		name = "stdin"
	}

	// A buffered reader is used rather than a scanner so that a single
	// oversized line cannot abort the import with a token-too-long error.
	reader := bufio.NewReaderSize(r, 64*1024)
	// physical counts every line of the source so that a reported failure
	// points at the line an editor would show, while Lines counts only the
	// lines that carried a record.
	physical := 0
	for {
		text, err := reader.ReadString('\n')
		if ctxErr := ctx.Err(); ctxErr != nil {
			return report, ctxErr
		}
		if len(text) > 0 {
			physical++
		}
		trimmed := bytes.TrimSpace([]byte(text))
		if len(trimmed) > 0 {
			report.Lines++
			i.ingestLine(ctx, &report, name, physical, trimmed)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return report, fmt.Errorf("telemetry: read %s: %w", name, err)
		}
	}
	return report, nil
}

// ingestLine decodes and stores one JSONL line, recording any failure in the
// report instead of aborting.
func (i *Ingester) ingestLine(ctx context.Context, report *BatchReport, name string, line int, data []byte) {
	var rec protocol.RunTelemetry
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&rec); err != nil {
		report.fail(LineError{File: name, Line: line, Err: "decode: " + err.Error()})
		return
	}
	summary, err := i.IngestTelemetry(ctx, rec)
	if err != nil {
		report.fail(LineError{File: name, Line: line, Err: err.Error()})
		return
	}
	report.record(summary)
}

// IngestJSONLFile imports the JSONL file at path.
func (i *Ingester) IngestJSONLFile(ctx context.Context, path string) (BatchReport, error) {
	if strings.TrimSpace(path) == "" {
		return BatchReport{}, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}
	file, err := os.Open(path)
	if err != nil {
		return BatchReport{}, fmt.Errorf("telemetry: open %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	report, err := i.IngestJSONL(ctx, file, path)
	if err != nil {
		return report, err
	}
	return report, nil
}

// IngestRotated imports a rotated log set: path itself plus the older
// generations path.1 through path.N, where N is generations.
//
// Older generations are read first so that the runs keep their chronological
// order, and the generations form a contiguous run: reading stops at the first
// generation that does not exist. A generations value of zero reads only path;
// a negative value returns an error. The missing generations are not an error,
// because a log that has not rotated yet has none; a missing path is an error.
func (i *Ingester) IngestRotated(ctx context.Context, path string, generations int) (BatchReport, error) {
	if strings.TrimSpace(path) == "" {
		return BatchReport{}, fmt.Errorf("%w: path is required", ErrInvalidArgument)
	}
	if generations < 0 {
		return BatchReport{}, fmt.Errorf("%w: generations %d is negative", ErrInvalidArgument, generations)
	}
	if _, err := os.Stat(path); err != nil {
		return BatchReport{}, fmt.Errorf("telemetry: stat %s: %w", path, err)
	}

	older := make([]string, 0, generations)
	for generation := 1; generation <= generations; generation++ {
		candidate := fmt.Sprintf("%s.%d", path, generation)
		if _, err := os.Stat(candidate); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return BatchReport{}, fmt.Errorf("telemetry: stat %s: %w", candidate, err)
		}
		older = append(older, candidate)
	}

	total := BatchReport{}
	for generation := len(older) - 1; generation >= 0; generation-- {
		report, err := i.IngestJSONLFile(ctx, older[generation])
		total.merge(report)
		if err != nil {
			return total, err
		}
	}
	report, err := i.IngestJSONLFile(ctx, path)
	total.merge(report)
	if err != nil {
		return total, err
	}
	return total, nil
}
