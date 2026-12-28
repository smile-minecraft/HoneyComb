package migrate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// eventsTableName is the destination append-only event log.
const eventsTableName = "event_log"

// importEvents imports the legacy event stream into the destination event log
// without changing event identities, payloads or timestamps.
func (s *session) importEvents(ctx context.Context) error {
	table, ok := s.src.table("events", eventsTableName, "work_events")
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	report := s.builder.table(table, eventsTableName)

	for index, record := range rows {
		report.Scanned++
		sourceEventID := strings.TrimSpace(record.text("event_id", "eventId", "id", "uid"))
		sourceKey := sourceEventID
		eventID := sourceEventID
		if sourceKey == "" {
			if seq := strings.TrimSpace(record.text("seq", "sequence", "event_seq", "eventSeq")); seq != "" {
				sourceKey = "seq:" + seq
				eventID = "legacy-" + seq
			} else {
				sourceKey = fmt.Sprintf("row:%d", index+1)
				eventID = fmt.Sprintf("legacy-%d", index+1)
			}
		}
		if _, mapped, err := s.lookupMapping(ctx, table, sourceKey); err != nil {
			return err
		} else if mapped {
			report.Skipped++
			continue
		}
		present, err := s.exists(ctx, eventsTableName, "event_id", eventID)
		if err != nil {
			return err
		}
		if present {
			if err := s.recordMapping(ctx, table, sourceKey, eventsTableName, eventID); err != nil {
				return err
			}
			report.Skipped++
			continue
		}

		kind := strings.TrimSpace(record.text("kind", "type", "event_type", "eventType", "name"))
		if kind == "" {
			report.Failed++
			s.builder.warn("%s: row %d has no event kind", table, index+1)
			continue
		}
		sourceDomain := record.text("domain_id", "domainId", "domain")
		if strings.TrimSpace(sourceDomain) == "" {
			sourceDomain = s.defaultDomainID
		}
		domainID := s.mappedID(ctx, s.domainTable, sourceDomain)
		projectID := s.mappedID(ctx, s.projectTable, record.text("project_id", "projectId", "project"))
		if selected, err := s.projectRowsSelected(ctx, projectID); err != nil {
			return err
		} else if !selected {
			// The event belongs to a project this run left out, so it is skipped
			// with the project it describes.
			report.Skipped++
			continue
		}
		workID := s.mappedID(ctx, s.workTable, record.text("work_id", "workId", "work"))
		createdAt := s.now()
		if parsed, ok := parseSourceTime(record.text("created_at", "createdAt", "timestamp", "ts", "occurred_at", "occurredAt")); ok {
			createdAt = parsed
		}
		recordEvent := store.EventRecord{
			EventID:   eventID,
			DomainID:  domainID,
			ProjectID: projectID,
			WorkID:    workID,
			SessionID: strings.TrimSpace(record.text("session_id", "sessionId", "session")),
			Kind:      kind,
			Actor:     record.text("actor", "actor_id", "actorId", "created_by", "createdBy"),
			Payload:   normalizeEventPayload(record.text("payload", "data", "details", "raw_json", "body")),
			CreatedAt: createdAt,
		}
		if !s.dryRun {
			if err := s.st.AppendEventTx(ctx, s.tx, &recordEvent); err != nil {
				return fmt.Errorf("migrate: insert event %q: %w", eventID, err)
			}
		}
		if err := s.recordMapping(ctx, table, sourceKey, eventsTableName, eventID); err != nil {
			return err
		}
		report.Migrated++
	}
	return nil
}

// normalizeEventPayload keeps a valid JSON payload compact and wraps a plain
// text payload as a JSON string so nothing is lost on the way into event_log.
func normalizeEventPayload(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	if json.Valid([]byte(trimmed)) {
		return compactJSON(trimmed, "{}")
	}
	encoded, err := json.Marshal(trimmed)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
