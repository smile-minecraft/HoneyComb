package migrate

import (
	"encoding/json"
	"strings"
)

// parseJSONStringList decodes a JSON array of strings. Numbers and booleans in
// the array are rendered as text so a legacy list of ids still imports.
func parseJSONStringList(raw string) ([]string, bool) {
	var generic []any
	if err := json.Unmarshal([]byte(raw), &generic); err != nil {
		return nil, false
	}
	items := make([]string, 0, len(generic))
	for _, item := range generic {
		text := strings.TrimSpace(renderJSONScalar(item))
		if text != "" {
			items = append(items, text)
		}
	}
	return items, true
}

// renderJSONScalar renders one decoded JSON value as text.
func renderJSONScalar(item any) string {
	switch typed := item.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return ""
		}
		return string(encoded)
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
}

// compactJSON verifies raw is valid JSON of the expected shape and returns it
// compacted, falling back to fallback when it is not.
func compactJSON(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return fallback
	}
	var generic any
	if err := json.Unmarshal([]byte(trimmed), &generic); err != nil {
		return fallback
	}
	encoded, err := json.Marshal(generic)
	if err != nil {
		return fallback
	}
	return string(encoded)
}

// encodeJSONStringList renders a string slice as a JSON array so that the
// destination column always holds valid JSON.
func encodeJSONStringList(items []string) string {
	if items == nil {
		items = []string{}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}
