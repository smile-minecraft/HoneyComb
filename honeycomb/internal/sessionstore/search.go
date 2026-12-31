package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// defaultSearchLimit is how many hits a search returns when the caller does
	// not say.
	defaultSearchLimit = 20

	// snippetTokens is how many words of a matching message a hit carries.
	snippetTokens = 16
)

// Hit is one transcript message a search matched.
type Hit struct {
	// SessionID is the session the message belongs to.
	SessionID string
	// MessageID is the message inside that session.
	MessageID string
	// Role is who sent the message.
	Role string
	// Author is the name shown for who sent it.
	Author string
	// Snippet is the matching part of the message, cut at whole words.
	Snippet string
	// CreatedAt is when the message was recorded.
	CreatedAt time.Time
	// Rank is the FTS5 relevance of the hit: lower is a better match.
	Rank float64
}

// Search finds the transcript messages that match query, best match first. Every
// word of the query has to appear in the message, and the words are searched
// for as text: operators and punctuation of the FTS5 query language are quoted,
// so a message that holds `NOT` or a quote is found instead of making the
// query fail.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]Hit, error) {
	match := matchQuery(query)
	if match == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}

	var hits []Hit
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `
			SELECT session_id, message_id, role, author,
				snippet(messages_fts, 1, '', '', '...', ?),
				created_at, rank
			FROM messages_fts
			WHERE messages_fts MATCH ?
			ORDER BY rank
			LIMIT ?
		`, snippetTokens, match, limit)
		if err != nil {
			return fmt.Errorf("sessionstore: search transcripts: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				hit     Hit
				created string
			)
			if err := rows.Scan(&hit.SessionID, &hit.MessageID, &hit.Role, &hit.Author, &hit.Snippet, &created, &hit.Rank); err != nil {
				return fmt.Errorf("sessionstore: search transcripts: %w", err)
			}
			if stamp, err := parseStamp(created); err == nil {
				hit.CreatedAt = stamp
			}
			hits = append(hits, hit)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// SearchSessions finds the sessions whose title, agent or account match query,
// best match first.
func (s *Store) SearchSessions(ctx context.Context, query string, limit int) ([]string, error) {
	match := matchQuery(query)
	if match == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}

	var ids []string
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `
			SELECT session_id FROM sessions_fts
			WHERE sessions_fts MATCH ?
			ORDER BY rank
			LIMIT ?
		`, match, limit)
		if err != nil {
			return fmt.Errorf("sessionstore: search sessions: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return fmt.Errorf("sessionstore: search sessions: %w", err)
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// matchQuery turns what a user typed into an FTS5 match expression: every word
// is quoted, so a word that means something to the query language is searched
// for as text, and the words are joined with a space, which FTS5 reads as "all
// of these words".
func matchQuery(query string) string {
	words := strings.Fields(query)
	if len(words) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, `"`+strings.ReplaceAll(word, `"`, `""`)+`"`)
	}
	return strings.Join(quoted, " ")
}

// parseStamp reads a timestamp the index stored with formatStamp.
func parseStamp(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, errors.New("sessionstore: empty timestamp")
	}
	stamp, err := time.Parse("2006-01-02T15:04:05.000000000Z", raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("sessionstore: decode timestamp %q: %w", raw, err)
	}
	return stamp, nil
}
