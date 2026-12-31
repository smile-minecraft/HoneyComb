package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the sqlite driver
)

// sourceDB reads a legacy SQLite database in read-only mode. Columns are looked
// up by name at runtime, so a legacy database that spells a column differently
// still imports as long as one of the known aliases is present.
type sourceDB struct {
	db *sql.DB
	// columns maps a lower-cased table name to its lower-cased column names.
	columns map[string]map[string]string
}

// sqliteReadOnlyURI builds a percent-encoded file: URI with mode=ro so paths
// containing '#', '?', '%', or spaces open the exact file instead of being
// truncated as URI delimiters.
func sqliteReadOnlyURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slash,
		RawQuery: "mode=ro",
	}
	return u.String()
}

// openSource opens path read-only. The mode=ro DSN guarantees the migrator can
// never modify the legacy database.
func openSource(ctx context.Context, path string) (*sourceDB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("migrate: stat source %s: %w", path, err)
	}
	dsn := sqliteReadOnlyURI(path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("migrate: open source: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: open source %s: %w", path, err)
	}
	source := &sourceDB{db: db, columns: map[string]map[string]string{}}
	if err := source.loadSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return source, nil
}

// Close releases the source handle.
func (s *sourceDB) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// loadSchema records every table and its columns.
func (s *sourceDB) loadSchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return fmt.Errorf("migrate: list source tables: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("migrate: scan source table: %w", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("migrate: list source tables: %w", err)
	}
	_ = rows.Close()

	for _, table := range tables {
		columns, err := s.tableColumns(ctx, table)
		if err != nil {
			return err
		}
		s.columns[strings.ToLower(table)] = columns
	}
	return nil
}

// tableColumns reads the column list of one source table.
func (s *sourceDB) tableColumns(ctx context.Context, table string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+quoteIdent(table)+")")
	if err != nil {
		return nil, fmt.Errorf("migrate: inspect source table %q: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	columns := map[string]string{}
	for rows.Next() {
		var (
			cid       int
			name      string
			columnTyp string
			notNull   int
			defaultV  sql.NullString
			primary   int
		)
		if err := rows.Scan(&cid, &name, &columnTyp, &notNull, &defaultV, &primary); err != nil {
			return nil, fmt.Errorf("migrate: inspect source table %q: %w", table, err)
		}
		columns[strings.ToLower(name)] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: inspect source table %q: %w", table, err)
	}
	return columns, nil
}

// table returns the name of the first candidate that exists in the source, so
// one importer can accept several legacy spellings.
func (s *sourceDB) table(candidates ...string) (string, bool) {
	for _, candidate := range candidates {
		if _, ok := s.columns[strings.ToLower(candidate)]; ok {
			return candidate, true
		}
	}
	return "", false
}

// readRows reads every row of a source table, ordered by rowid when the table
// has one so a replay imports rows in the same order.
func (s *sourceDB) readRows(ctx context.Context, table string) ([]row, error) {
	if _, ok := s.columns[strings.ToLower(table)]; !ok {
		return nil, fmt.Errorf("migrate: source table %q does not exist", table)
	}
	rows, err := s.db.QueryContext(ctx, "SELECT * FROM "+quoteIdent(table)+" ORDER BY rowid")
	if err != nil {
		// A WITHOUT ROWID table cannot be ordered by rowid; read it as is.
		rows, err = s.db.QueryContext(ctx, "SELECT * FROM "+quoteIdent(table))
		if err != nil {
			return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
		}
	}
	defer func() { _ = rows.Close() }()

	columnNames, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
	}
	lowered := make([]string, len(columnNames))
	for i, name := range columnNames {
		lowered[i] = strings.ToLower(name)
	}

	var out []row
	for rows.Next() {
		cells := make([]any, len(columnNames))
		pointers := make([]any, len(columnNames))
		for i := range cells {
			pointers[i] = &cells[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
		}
		record := make(row, len(columnNames))
		for i, cell := range cells {
			record[lowered[i]] = newValue(cell)
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
	}
	return out, nil
}

// readBlobRows reads the two columns of a blob table: an integer key and a blob.
func (s *sourceDB) readBlobRows(ctx context.Context, table, keyColumn, blobColumn string) ([]blobRow, error) {
	if _, ok := s.columns[strings.ToLower(table)]; !ok {
		return nil, fmt.Errorf("migrate: source table %q does not exist", table)
	}
	query := "SELECT " + quoteIdent(keyColumn) + ", " + quoteIdent(blobColumn) +
		", " + quoteIdent("embed_model") + ", " + quoteIdent("dims") +
		" FROM " + quoteIdent(table) + " ORDER BY 1"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []blobRow
	for rows.Next() {
		var (
			item    blobRow
			model   sql.NullString
			dims    sql.NullInt64
			entryID any
			blob    []byte
		)
		if err := rows.Scan(&entryID, &blob, &model, &dims); err != nil {
			return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
		}
		item.EntryID = stringify(entryID)
		item.Model = model.String
		item.Dims = int(dims.Int64)
		item.Blob = blob
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: read source table %q: %w", table, err)
	}
	return out, nil
}

// blobRow is one stored embedding.
type blobRow struct {
	EntryID string
	Model   string
	Dims    int
	Blob    []byte
}

// valueKind classifies one scanned cell.
type valueKind int

const (
	kindNull valueKind = iota
	kindText
	kindInteger
	kindReal
	kindBlob
)

// value is one scanned cell that keeps enough of its original type to be bound
// back into a STRICT table.
type value struct {
	kind valueKind
	text string
	num  int64
	real float64
	blob []byte
}

// newValue converts a scanned cell into a value.
func newValue(cell any) value {
	switch typed := cell.(type) {
	case nil:
		return value{kind: kindNull}
	case string:
		return value{kind: kindText, text: typed}
	case []byte:
		return value{kind: kindBlob, blob: typed, text: string(typed)}
	case int64:
		return value{kind: kindInteger, num: typed, text: strconv.FormatInt(typed, 10)}
	case float64:
		return value{kind: kindReal, real: typed, text: strconv.FormatFloat(typed, 'g', -1, 64)}
	case bool:
		text := "0"
		if typed {
			text = "1"
		}
		return value{kind: kindInteger, num: boolToInt(typed), text: text}
	case time.Time:
		return value{kind: kindText, text: typed.UTC().Format(time.RFC3339Nano)}
	default:
		return value{kind: kindText, text: fmt.Sprintf("%v", typed)}
	}
}

// boolToInt renders a boolean as a stored flag.
func boolToInt(flag bool) int64 {
	if flag {
		return 1
	}
	return 0
}

// stringify renders any scanned cell as text.
func stringify(cell any) string {
	return newValue(cell).String()
}

// present reports whether the cell held a value.
func (v value) present() bool { return v.kind != kindNull }

// String renders the value as text.
func (v value) String() string {
	if v.kind == kindBlob {
		return string(v.blob)
	}
	return v.text
}

// any renders the value for SQL binding.
func (v value) any() any {
	switch v.kind {
	case kindNull:
		return nil
	case kindBlob:
		return v.blob
	case kindInteger:
		return v.num
	case kindReal:
		return v.real
	default:
		return v.text
	}
}

// row is one source row keyed by lower-cased column name.
type row map[string]value

// lookup returns the first candidate column the row carries.
func (r row) lookup(aliases ...string) (value, string, bool) {
	for _, alias := range aliases {
		if cell, ok := r[strings.ToLower(alias)]; ok && cell.present() {
			return cell, strings.ToLower(alias), true
		}
	}
	return value{}, "", false
}

// text returns the first candidate column as text, or "" when none is present.
func (r row) text(aliases ...string) string {
	cell, _, ok := r.lookup(aliases...)
	if !ok {
		return ""
	}
	return cell.String()
}

// raw returns the first candidate column with its stored type kept, so a value
// can be copied into a STRICT table without a lossy text round trip.
func (r row) raw(aliases ...string) (any, bool) {
	cell, _, ok := r.lookup(aliases...)
	if !ok {
		return nil, false
	}
	return cell.any(), true
}

// integer returns the first candidate column as an integer together with
// whether a value was present and parseable.
func (r row) integer(aliases ...string) (int64, bool) {
	cell, _, ok := r.lookup(aliases...)
	if !ok {
		return 0, false
	}
	text := strings.TrimSpace(cell.String())
	if text == "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err == nil {
		return parsed, true
	}
	// Legacy databases store some flags as booleans or floats.
	switch strings.ToLower(text) {
	case "true", "yes":
		return 1, true
	case "false", "no":
		return 0, true
	}
	if real, err := strconv.ParseFloat(text, 64); err == nil {
		return int64(real), true
	}
	return 0, false
}

// number returns the first candidate column as a real number together with
// whether a value was present and parseable.
func (r row) number(aliases ...string) (float64, bool) {
	cell, _, ok := r.lookup(aliases...)
	if !ok {
		return 0, false
	}
	text := strings.TrimSpace(cell.String())
	if text == "" {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// integerOr returns the value of the first candidate column, or fallback.
func (r row) integerOr(fallback int64, aliases ...string) int64 {
	if parsed, ok := r.integer(aliases...); ok {
		return parsed
	}
	return fallback
}

// boolean reports whether the first candidate column holds a true flag.
func (r row) boolean(aliases ...string) bool {
	parsed, ok := r.integer(aliases...)
	return ok && parsed != 0
}

// list reads a candidate column that holds either a JSON array or a delimited
// string and returns it as a string slice.
func (r row) list(aliases ...string) []string {
	text := strings.TrimSpace(r.text(aliases...))
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "[") {
		if items, ok := parseJSONStringList(text); ok {
			return items
		}
	}
	parts := strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == '\n' || r == ';'
	})
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

// jsonList returns the candidate column verbatim when it already holds a JSON
// array, and renders the parsed list otherwise, so a NOT NULL JSON column always
// receives valid JSON.
//
// A column that opens a JSON array but does not parse is an error: replacing it
// with the empty list would drop the stored scope paths, tags or acceptance
// criteria without telling anyone, so the caller skips the row and says why.
func (r row) jsonList(aliases ...string) (string, error) {
	cell, column, ok := r.lookup(aliases...)
	if !ok {
		return "[]", nil
	}
	text := strings.TrimSpace(cell.String())
	if text == "" {
		return "[]", nil
	}
	if strings.HasPrefix(text, "[") {
		compacted := compactJSON(text, "")
		if compacted == "" {
			return "[]", fmt.Errorf("column %s holds a malformed JSON array", column)
		}
		return compacted, nil
	}
	return encodeJSONStringList(r.list(aliases...)), nil
}

// jsonObject returns the candidate column verbatim when it holds a JSON object,
// and "{}" otherwise.
func (r row) jsonObject(aliases ...string) string {
	text := strings.TrimSpace(r.text(aliases...))
	if text == "" {
		return "{}"
	}
	return compactJSON(text, "{}")
}

// quoteIdent quotes a SQL identifier.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// sortedKeys returns the keys of a map in ascending order, which keeps
// generated SQL and JSON deterministic.
func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// errNoSourceTable reports a legacy table the migrator does not know how to read.
var errNoSourceTable = errors.New("migrate: source table not found")
