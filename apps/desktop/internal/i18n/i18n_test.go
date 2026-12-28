package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		raw  string
		want Locale
	}{
		{"", LocaleEN},
		{"en", LocaleEN},
		{"en-US", LocaleEN},
		{"zh-TW", LocaleZhTW},
		{"zh_tw", LocaleZhTW},
		{"zh-Hant", LocaleZhTW},
		{"zh-CN", LocaleZhCN},
		{"zh-Hans", LocaleZhCN},
		{"zh", LocaleZhCN},
		{"ja", LocaleJA},
		{"ja-JP", LocaleJA},
		{"unknown", LocaleEN},
	}
	for _, tc := range cases {
		if got := Normalize(tc.raw); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestTranslationsCoverCoreKeys(t *testing.T) {
	keys := []string{
		"Settings", "General", "Appearance", "Language",
		"Hex Map", "Task Board", "Usage", "Sessions",
		"Run plan", "Monthly", "Weekly", "Session",
		"action.coding", "action.inspecting",
	}
	for _, opt := range Supported() {
		for _, key := range keys {
			got := T(opt.Code, key)
			if got == "" {
				t.Errorf("T(%q, %q) returned empty string", opt.Code, key)
			}
			if opt.Code != LocaleEN && key != "English" && got == key {
				t.Errorf("T(%q, %q) was not translated", opt.Code, key)
			}
		}
	}
}

// builtinMessageFile reads one built-in language pack and returns its keys in
// file order together with the messages they map to.
func builtinMessageFile(t *testing.T, code Locale) ([]string, map[string]string) {
	t.Helper()
	path := filepath.Join("plugins", string(code), "messages.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		t.Fatalf("%s: want a JSON object, got %v", path, tok)
	}
	var keys []string
	messages := map[string]string{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		key, ok := tok.(string)
		if !ok {
			t.Fatalf("%s: want a string key, got %v", path, tok)
		}
		var value string
		if err := dec.Decode(&value); err != nil {
			t.Fatalf("%s: key %q: %v", path, key, err)
		}
		keys = append(keys, key)
		messages[key] = value
	}
	return keys, messages
}

// TestBuiltinMessageFilesStaySortedAndInSync keeps the four built-in language
// packs on one key set: same keys in the same byte order, and every key
// carries a message.
func TestBuiltinMessageFilesStaySortedAndInSync(t *testing.T) {
	baseKeys, _ := builtinMessageFile(t, LocaleEN)
	if len(baseKeys) < 100 {
		t.Fatalf("en base has %d keys, want at least 100", len(baseKeys))
	}
	for i := 1; i < len(baseKeys); i++ {
		if baseKeys[i-1] >= baseKeys[i] {
			t.Errorf("en keys are not sorted: %q comes before %q", baseKeys[i-1], baseKeys[i])
		}
	}
	for _, code := range []Locale{LocaleEN, LocaleZhTW, LocaleZhCN, LocaleJA} {
		keys, messages := builtinMessageFile(t, code)
		if len(messages) != len(keys) {
			t.Errorf("%s maps %d messages from %d entries, want no duplicate keys", code, len(messages), len(keys))
		}
		if len(keys) != len(baseKeys) {
			t.Errorf("%s has %d keys, want %d", code, len(keys), len(baseKeys))
		}
		for i, key := range baseKeys {
			if i < len(keys) && keys[i] != key {
				t.Errorf("%s key %d = %q, want %q (keys must match the English base in order)", code, i, keys[i], key)
			}
			value, ok := messages[key]
			if !ok {
				t.Errorf("%s is missing key %q", code, key)
				continue
			}
			if strings.TrimSpace(value) == "" {
				t.Errorf("%s has an empty message for %q", code, key)
			}
		}
	}
}
