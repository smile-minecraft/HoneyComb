package i18n

import "testing"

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
