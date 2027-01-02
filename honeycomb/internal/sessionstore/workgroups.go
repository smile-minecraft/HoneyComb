package sessionstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// workGroupsSuffix is the extension of a session's persisted turn work
	// groups file. Ending in .jsonl lets repairTranscripts recover a trailing
	// partial line after a crash automatically.
	workGroupsSuffix = ".workgroups.jsonl"

	// MaxWorkGroupsPerSession bounds how many historical turn work groups are
	// kept on disk for a single session.
	MaxWorkGroupsPerSession = 200

	// MaxWorkGroupBytes bounds the serialized size of one TurnWorkGroup record.
	MaxWorkGroupBytes = 512 << 10

	workGroupTruncatedMarker = "\n... (truncated)"
)

// workGroupsPath returns the file where one session's turn work groups live.
func (s *Store) workGroupsPath(sessionID string) string {
	base := strings.TrimSuffix(transcriptFileName(sessionID), transcriptSuffix)
	return filepath.Join(s.opts.TranscriptDir, base+workGroupsSuffix)
}

// WorkGroups returns the persisted turn work groups of one session, oldest
// first. A session without persisted work groups returns an empty slice.
func (s *Store) WorkGroups(ctx context.Context, sessionID string) ([]protocol.TurnWorkGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("sessionstore: session id is required")
	}
	return s.readWorkGroups(sessionID)
}

// AppendWorkGroup persists one turn work group for sessionID, updating an
// existing entry with the same ID or appending a new one, enforcing size and
// retention bounds, and replacing the file atomically.
func (s *Store) AppendWorkGroup(ctx context.Context, sessionID string, group protocol.TurnWorkGroup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("sessionstore: session id is required")
	}
	if group.SessionID == "" {
		group.SessionID = sessionID
	}
	if err := group.Validate(); err != nil {
		return fmt.Errorf("sessionstore: invalid work group: %w", err)
	}
	group = boundWorkGroupSize(group, MaxWorkGroupBytes)

	path := s.workGroupsPath(sessionID)
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if s.closed.Load() {
		return ErrClosed
	}
	existing, err := readWorkGroupsFile(path)
	if err != nil {
		return err
	}
	updated := false
	for i := range existing {
		if existing[i].ID == group.ID {
			existing[i] = group
			updated = true
			break
		}
	}
	if !updated {
		existing = append(existing, group)
	}
	if len(existing) > MaxWorkGroupsPerSession {
		existing = existing[len(existing)-MaxWorkGroupsPerSession:]
	}
	lines, err := encodeWorkGroupLines(sessionID, existing)
	if err != nil {
		return err
	}
	return replaceWorkGroupsFile(path, lines)
}

// ReplaceWorkGroups atomically replaces all persisted turn work groups of one
// session. Passing an empty slice removes the file.
func (s *Store) ReplaceWorkGroups(ctx context.Context, sessionID string, groups []protocol.TurnWorkGroup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("sessionstore: session id is required")
	}
	trimmed := groups
	if len(trimmed) > MaxWorkGroupsPerSession {
		trimmed = trimmed[len(trimmed)-MaxWorkGroupsPerSession:]
	}
	bounded := make([]protocol.TurnWorkGroup, 0, len(trimmed))
	for _, group := range trimmed {
		if group.SessionID == "" {
			group.SessionID = sessionID
		}
		if err := group.Validate(); err != nil {
			return fmt.Errorf("sessionstore: invalid work group: %w", err)
		}
		bounded = append(bounded, boundWorkGroupSize(group, MaxWorkGroupBytes))
	}

	path := s.workGroupsPath(sessionID)
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if s.closed.Load() {
		return ErrClosed
	}
	if len(bounded) == 0 {
		if err := removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("sessionstore: remove work groups %s: %w", path, err)
		}
		return nil
	}
	lines, err := encodeWorkGroupLines(sessionID, bounded)
	if err != nil {
		return err
	}
	return replaceWorkGroupsFile(path, lines)
}

// readWorkGroups reads the persisted work groups of one session under a read lock.
func (s *Store) readWorkGroups(sessionID string) ([]protocol.TurnWorkGroup, error) {
	path := s.workGroupsPath(sessionID)
	s.fileMu.RLock()
	groups, err := readWorkGroupsFile(path)
	s.fileMu.RUnlock()
	if err != nil {
		return nil, err
	}
	return groups, nil
}

// readWorkGroupsFile reads a session's .workgroups.jsonl file. A missing file
// returns an empty slice and no error.
func readWorkGroupsFile(path string) ([]protocol.TurnWorkGroup, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("sessionstore: read work groups %s: %w", path, err)
	}
	var groups []protocol.TurnWorkGroup
	for offset := 0; offset < len(data); {
		end := len(data)
		lineEnd := len(data)
		if next := bytes.IndexByte(data[offset:], '\n'); next >= 0 {
			lineEnd = offset + next
			end = lineEnd + 1
		}
		line := bytes.TrimSpace(data[offset:lineEnd])
		if len(line) > 0 {
			var group protocol.TurnWorkGroup
			if err := json.Unmarshal(line, &group); err != nil {
				return nil, fmt.Errorf("sessionstore: decode work groups %s: %w", path, err)
			}
			groups = append(groups, group)
		}
		offset = end
	}
	return groups, nil
}

// encodeWorkGroupLines renders work groups as newline-delimited JSON objects.
func encodeWorkGroupLines(sessionID string, groups []protocol.TurnWorkGroup) ([]byte, error) {
	var buf bytes.Buffer
	for _, group := range groups {
		if group.SessionID == "" {
			group.SessionID = sessionID
		}
		raw, err := json.Marshal(group)
		if err != nil {
			return nil, fmt.Errorf("sessionstore: encode work group %q: %w", group.ID, err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// replaceWorkGroupsFile writes lines to a temporary file, syncs it to disk,
// and atomically renames it into place.
func replaceWorkGroupsFile(path string, lines []byte) error {
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("sessionstore: write work groups %s: %w", path, err)
	}
	if _, err := file.Write(lines); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("sessionstore: write work groups %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("sessionstore: sync work groups %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sessionstore: close work groups %s: %w", path, err)
	}
	if err := replaceFile(tmp, path); err != nil {
		_ = removeFile(tmp)
		return fmt.Errorf("sessionstore: replace work groups %s: %w", path, err)
	}
	return nil
}

// boundWorkGroupSize ensures the marshaled JSON of group fits within maxBytes
// by progressively tightening step payload limits when a turn is unusually large.
func boundWorkGroupSize(group protocol.TurnWorkGroup, maxBytes int) protocol.TurnWorkGroup {
	if maxBytes <= 0 {
		return group
	}
	if raw, err := json.Marshal(group); err == nil && len(raw) <= maxBytes {
		return group
	}
	out := cloneWorkGroup(group)
	for _, capBytes := range []int{8 << 10, 2 << 10, 512, 128, 0} {
		for i := range out.Steps {
			out.Steps[i].Output = trimUTF8Bytes(out.Steps[i].Output, capBytes)
			out.Steps[i].Diff = trimUTF8Bytes(out.Steps[i].Diff, capBytes)
			out.Steps[i].Input = trimUTF8Bytes(out.Steps[i].Input, capBytes)
			if capBytes <= 512 {
				out.Steps[i].Detail = trimUTF8Bytes(out.Steps[i].Detail, capBytes)
			}
		}
		if raw, err := json.Marshal(out); err == nil && len(raw) <= maxBytes {
			return out
		}
	}
	return out
}

func cloneWorkGroup(group protocol.TurnWorkGroup) protocol.TurnWorkGroup {
	out := group
	if group.EndedAt != nil {
		ended := *group.EndedAt
		out.EndedAt = &ended
	}
	if len(group.Steps) > 0 {
		out.Steps = append([]protocol.TurnWorkStep(nil), group.Steps...)
	}
	if len(group.SubagentResults) > 0 {
		out.SubagentResults = append([]protocol.SubagentResultCard(nil), group.SubagentResults...)
	}
	return out
}

func trimUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	budget := maxBytes - len(workGroupTruncatedMarker)
	if budget <= 0 {
		return workGroupTruncatedMarker[:min(len(workGroupTruncatedMarker), maxBytes)]
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + workGroupTruncatedMarker
}
