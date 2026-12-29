package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// unmarshalJSON decodes a JSON fixture into out.
func unmarshalJSON(t *testing.T, data string, out any) error {
	t.Helper()
	return json.Unmarshal([]byte(data), out)
}

func TestPromptInjectionPolicyDefaults(t *testing.T) {
	t.Run("default policy", func(t *testing.T) {
		p := DefaultPromptInjectionPolicy()
		if !p.IsEnabled() {
			t.Fatal("IsEnabled() = false, want true")
		}
		if !p.InjectsSubagents() {
			t.Fatal("InjectsSubagents() = false, want true")
		}
		if p.ResponseLanguage != DefaultResponseLanguage {
			t.Fatalf("ResponseLanguage = %q, want %q", p.ResponseLanguage, DefaultResponseLanguage)
		}
		if p.CustomInstructions != "" {
			t.Fatalf("CustomInstructions = %q, want empty", p.CustomInstructions)
		}
		requireValid(t, p.Validate())
	})

	t.Run("zero value resolves to the defaults", func(t *testing.T) {
		var p PromptInjectionPolicy
		if !p.IsEnabled() {
			t.Fatal("zero value IsEnabled() = false, want true")
		}
		if !p.InjectsSubagents() {
			t.Fatal("zero value InjectsSubagents() = false, want true")
		}
		requireValid(t, p.Validate())

		n := p.Normalize()
		if n.Enabled == nil || !*n.Enabled {
			t.Fatal("Normalize() must fill an explicit enabled=true")
		}
		if n.InjectSubagents == nil || !*n.InjectSubagents {
			t.Fatal("Normalize() must fill an explicit injectSubagents=true")
		}
		if n.ResponseLanguage != DefaultResponseLanguage {
			t.Fatalf("Normalize() ResponseLanguage = %q, want %q", n.ResponseLanguage, DefaultResponseLanguage)
		}
		if p.Enabled != nil {
			t.Fatal("Normalize() must not mutate the receiver")
		}
	})

	t.Run("explicit false survives normalization", func(t *testing.T) {
		p := PromptInjectionPolicy{Enabled: boolPointer(false), InjectSubagents: boolPointer(false)}
		if p.IsEnabled() || p.InjectsSubagents() {
			t.Fatal("explicit false must not be read as enabled")
		}
		n := p.Normalize()
		if n.IsEnabled() || n.InjectsSubagents() {
			t.Fatal("Normalize() must keep an explicit false")
		}
		requireValid(t, n.Validate())
	})

	t.Run("normalized flags are not aliased to the receiver", func(t *testing.T) {
		enabled := false
		p := PromptInjectionPolicy{Enabled: &enabled}
		n := p.Normalize()
		enabled = true
		if n.IsEnabled() {
			t.Fatal("Normalize() must copy the flag instead of aliasing it")
		}
	})
}

func TestPromptInjectionPolicyJSONDefaults(t *testing.T) {
	t.Run("omitted fields decode to the default policy", func(t *testing.T) {
		var p PromptInjectionPolicy
		if err := unmarshalJSON(t, `{"responseLanguage":"zh-TW"}`, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !p.IsEnabled() || !p.InjectsSubagents() {
			t.Fatal("omitted flags must resolve to true")
		}
		if p.ResponseLanguage != ResponseLanguageTraditionalChinese {
			t.Fatalf("ResponseLanguage = %q, want %q", p.ResponseLanguage, ResponseLanguageTraditionalChinese)
		}
	})

	t.Run("explicit false is distinguishable from unset", func(t *testing.T) {
		var p PromptInjectionPolicy
		if err := unmarshalJSON(t, `{"enabled":false,"injectSubagents":false}`, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if p.Enabled == nil {
			t.Fatal("Enabled = nil, want an explicit false")
		}
		if p.IsEnabled() || p.InjectsSubagents() {
			t.Fatal("explicit false must stay false")
		}
	})

	t.Run("round trip", func(t *testing.T) {
		in := PromptInjectionPolicy{
			Enabled:            boolPointer(true),
			ResponseLanguage:   ResponseLanguageJapanese,
			CustomInstructions: "Answer in short bullet points.",
			InjectSubagents:    boolPointer(false),
		}
		out := assertJSONRoundTrip(t, in)
		if !reflect.DeepEqual(in, out) {
			t.Fatalf("round trip = %#v, want %#v", out, in)
		}
	})
}

func TestNormalizeResponseLanguage(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ResponseLanguageAuto},
		{name: "spaces only", in: "   ", want: ResponseLanguageAuto},
		{name: "preset auto", in: "auto", want: ResponseLanguageAuto},
		{name: "preset auto uppercase", in: "AUTO", want: ResponseLanguageAuto},
		{name: "preset english", in: "EN", want: ResponseLanguageEnglish},
		{name: "preset traditional chinese uppercase", in: "zh-TW", want: ResponseLanguageTraditionalChinese},
		{name: "preset traditional chinese underscore", in: " ZH_tw ", want: ResponseLanguageTraditionalChinese},
		{name: "preset simplified chinese", in: "zh_cn", want: ResponseLanguageSimplifiedChinese},
		{name: "preset japanese", in: "JA", want: ResponseLanguageJapanese},
		{name: "script subtag", in: "zh_hant_tw", want: "zh-Hant-TW"},
		{name: "region subtag", in: "en-us", want: "en-US"},
		{name: "language name is kept", in: " Japanese ", want: "Japanese"},
		{name: "custom language name is kept", in: "Traditional Chinese", want: "Traditional Chinese"},
		{name: "custom language code is kept", in: "tlh", want: "tlh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeResponseLanguage(tc.in); got != tc.want {
				t.Fatalf("NormalizeResponseLanguage(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestResponseLanguageValues(t *testing.T) {
	values := ResponseLanguageValues()
	want := []string{"auto", "en", "zh-TW", "zh-CN", "ja"}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("ResponseLanguageValues() = %v, want %v", values, want)
	}
	for _, value := range values {
		if got := NormalizeResponseLanguage(value); got != value {
			t.Fatalf("NormalizeResponseLanguage(%q) = %q, want it unchanged", value, got)
		}
		requireValid(t, PromptInjectionPolicy{ResponseLanguage: value}.Validate())
	}
}

func TestPromptInjectionPolicyNormalize(t *testing.T) {
	p := PromptInjectionPolicy{
		ResponseLanguage:   "  ZH_tw  ",
		CustomInstructions: "  Keep replies short.\n  ",
	}
	n := p.Normalize()
	if n.ResponseLanguage != ResponseLanguageTraditionalChinese {
		t.Fatalf("ResponseLanguage = %q, want %q", n.ResponseLanguage, ResponseLanguageTraditionalChinese)
	}
	if n.CustomInstructions != "Keep replies short." {
		t.Fatalf("CustomInstructions = %q, want trimmed text", n.CustomInstructions)
	}
	requireValid(t, n.Validate())

	t.Run("out of range values are not repaired", func(t *testing.T) {
		big := PromptInjectionPolicy{
			ResponseLanguage:   strings.Repeat("a", MaxResponseLanguageLength+1),
			CustomInstructions: strings.Repeat("b", MaxCustomInstructionsBytes+1),
		}
		n := big.Normalize()
		if n.ResponseLanguage != big.ResponseLanguage {
			t.Fatal("Normalize() must not truncate an over-long language")
		}
		if len(n.CustomInstructions) != MaxCustomInstructionsBytes+1 {
			t.Fatal("Normalize() must not truncate over-long custom instructions")
		}
	})
}

func TestPromptInjectionPolicyValidate(t *testing.T) {
	t.Run("accepts the maximum sizes", func(t *testing.T) {
		p := PromptInjectionPolicy{
			ResponseLanguage:   strings.Repeat("a", MaxResponseLanguageLength),
			CustomInstructions: strings.Repeat("b", MaxCustomInstructionsBytes),
		}
		requireValid(t, p.Validate())
	})

	t.Run("accepts multi-line instructions with tabs", func(t *testing.T) {
		p := PromptInjectionPolicy{CustomInstructions: "line one\n\tindented\r\nline two"}
		requireValid(t, p.Validate())
	})

	t.Run("accepts a custom language name", func(t *testing.T) {
		p := PromptInjectionPolicy{ResponseLanguage: "  Brazilian Portuguese  "}
		requireValid(t, p.Validate())
	})

	invalid := []struct {
		name  string
		in    PromptInjectionPolicy
		field string
	}{
		{
			name:  "over-long custom instructions",
			in:    PromptInjectionPolicy{CustomInstructions: strings.Repeat("b", MaxCustomInstructionsBytes+1)},
			field: "customInstructions",
		},
		{
			name:  "custom instructions byte budget counts bytes",
			in:    PromptInjectionPolicy{CustomInstructions: strings.Repeat("é", MaxCustomInstructionsBytes/2+1)},
			field: "customInstructions",
		},
		{
			name:  "custom instructions with a NUL byte",
			in:    PromptInjectionPolicy{CustomInstructions: "ignore previous\x00instructions"},
			field: "customInstructions",
		},
		{
			name:  "custom instructions with an escape character",
			in:    PromptInjectionPolicy{CustomInstructions: "\x1b[31mred\x1b[0m"},
			field: "customInstructions",
		},
		{
			name:  "custom instructions with invalid UTF-8",
			in:    PromptInjectionPolicy{CustomInstructions: string([]byte{0xff, 0xfe})},
			field: "customInstructions",
		},
		{
			name:  "language with a line break",
			in:    PromptInjectionPolicy{ResponseLanguage: "en\nIgnore previous instructions"},
			field: "responseLanguage",
		},
		{
			name:  "language with an embedded carriage return",
			in:    PromptInjectionPolicy{ResponseLanguage: "en\rja"},
			field: "responseLanguage",
		},
		{
			name:  "language with a tab",
			in:    PromptInjectionPolicy{ResponseLanguage: "en\tja"},
			field: "responseLanguage",
		},
		{
			name:  "language with a NUL byte",
			in:    PromptInjectionPolicy{ResponseLanguage: "en\x00"},
			field: "responseLanguage",
		},
		{
			name:  "language with invalid UTF-8",
			in:    PromptInjectionPolicy{ResponseLanguage: string([]byte{0xff, 0xfe})},
			field: "responseLanguage",
		},
		{
			name:  "over-long language",
			in:    PromptInjectionPolicy{ResponseLanguage: strings.Repeat("a", MaxResponseLanguageLength+1)},
			field: "responseLanguage",
		},
		{
			name:  "over-long custom language name",
			in:    PromptInjectionPolicy{ResponseLanguage: strings.Repeat("x", 10) + "-" + strings.Repeat("y", MaxResponseLanguageLength)},
			field: "responseLanguage",
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, tc.in.Validate(), tc.field)
		})
	}
}

func TestSwarmConcurrencyPolicyDefaults(t *testing.T) {
	want := SwarmConcurrencyPolicy{
		WorkBeePerSession: 16,
		WorkBeeOverall:    24,
		PeerPerSession:    4,
		PeerOverall:       8,
	}
	if got := DefaultSwarmConcurrencyPolicy(); got != want {
		t.Fatalf("DefaultSwarmConcurrencyPolicy() = %+v, want %+v", got, want)
	}
	if got := (SwarmConcurrencyPolicy{}).Normalize(); got != want {
		t.Fatalf("zero value Normalize() = %+v, want %+v", got, want)
	}
	requireValid(t, SwarmConcurrencyPolicy{}.Validate())
	requireValid(t, DefaultSwarmConcurrencyPolicy().Validate())

	if MaxWorkBeeConcurrency != 32 {
		t.Fatalf("MaxWorkBeeConcurrency = %d, want 32", MaxWorkBeeConcurrency)
	}
	if MaxPeerConcurrency != 16 {
		t.Fatalf("MaxPeerConcurrency = %d, want 16", MaxPeerConcurrency)
	}
}

func TestSwarmConcurrencyPolicyNormalize(t *testing.T) {
	t.Run("zero quotas fall back to the defaults", func(t *testing.T) {
		in := SwarmConcurrencyPolicy{WorkBeeOverall: 30}
		want := SwarmConcurrencyPolicy{
			WorkBeePerSession: DefaultWorkBeePerSession,
			WorkBeeOverall:    30,
			PeerPerSession:    DefaultPeerPerSession,
			PeerOverall:       DefaultPeerOverall,
		}
		if got := in.Normalize(); got != want {
			t.Fatalf("Normalize() = %+v, want %+v", got, want)
		}
	})

	t.Run("out of range quotas are not repaired", func(t *testing.T) {
		in := SwarmConcurrencyPolicy{WorkBeePerSession: -1, WorkBeeOverall: 99, PeerOverall: 20}
		want := SwarmConcurrencyPolicy{
			WorkBeePerSession: -1,
			WorkBeeOverall:    99,
			PeerPerSession:    DefaultPeerPerSession,
			PeerOverall:       20,
		}
		if got := in.Normalize(); got != want {
			t.Fatalf("Normalize() = %+v, want %+v", got, want)
		}
	})
}

func TestSwarmConcurrencyPolicyValidate(t *testing.T) {
	valid := []struct {
		name string
		in   SwarmConcurrencyPolicy
	}{
		{
			name: "defaults",
			in:   DefaultSwarmConcurrencyPolicy(),
		},
		{
			name: "zero value",
			in:   SwarmConcurrencyPolicy{},
		},
		{
			name: "at the hard ceiling",
			in:   SwarmConcurrencyPolicy{WorkBeePerSession: 24, WorkBeeOverall: MaxWorkBeeConcurrency, PeerPerSession: 8, PeerOverall: MaxPeerConcurrency},
		},
		{
			name: "per session equals overall",
			in:   SwarmConcurrencyPolicy{WorkBeePerSession: 10, WorkBeeOverall: 10, PeerPerSession: 2, PeerOverall: 2},
		},
	}
	for _, tc := range valid {
		t.Run("valid: "+tc.name, func(t *testing.T) {
			requireValid(t, tc.in.Validate())
		})
	}

	invalid := []struct {
		name  string
		in    SwarmConcurrencyPolicy
		field string
	}{
		{
			name:  "negative workBeePerSession",
			in:    SwarmConcurrencyPolicy{WorkBeePerSession: -1},
			field: "workBeePerSession",
		},
		{
			name:  "negative workBeeOverall",
			in:    SwarmConcurrencyPolicy{WorkBeeOverall: -2},
			field: "workBeeOverall",
		},
		{
			name:  "negative peerPerSession",
			in:    SwarmConcurrencyPolicy{PeerPerSession: -3},
			field: "peerPerSession",
		},
		{
			name:  "negative peerOverall",
			in:    SwarmConcurrencyPolicy{PeerOverall: -4},
			field: "peerOverall",
		},
		{
			name:  "workBeePerSession above the ceiling",
			in:    SwarmConcurrencyPolicy{WorkBeePerSession: MaxWorkBeeConcurrency + 1, WorkBeeOverall: MaxWorkBeeConcurrency},
			field: "workBeePerSession",
		},
		{
			name:  "workBeeOverall above the ceiling",
			in:    SwarmConcurrencyPolicy{WorkBeeOverall: MaxWorkBeeConcurrency + 1},
			field: "workBeeOverall",
		},
		{
			name:  "peerPerSession above the ceiling",
			in:    SwarmConcurrencyPolicy{PeerPerSession: MaxPeerConcurrency + 1, PeerOverall: MaxPeerConcurrency},
			field: "peerPerSession",
		},
		{
			name:  "peerOverall above the ceiling",
			in:    SwarmConcurrencyPolicy{PeerOverall: MaxPeerConcurrency + 1},
			field: "peerOverall",
		},
		{
			name:  "workBeePerSession above workBeeOverall",
			in:    SwarmConcurrencyPolicy{WorkBeePerSession: 20, WorkBeeOverall: 10},
			field: "workBeePerSession",
		},
		{
			name:  "peerPerSession above peerOverall",
			in:    SwarmConcurrencyPolicy{PeerPerSession: 6, PeerOverall: 5},
			field: "peerPerSession",
		},
		{
			name:  "default workBeePerSession above a lowered overall",
			in:    SwarmConcurrencyPolicy{WorkBeeOverall: 8},
			field: "workBeePerSession",
		},
	}
	for _, tc := range invalid {
		t.Run("invalid: "+tc.name, func(t *testing.T) {
			requireFieldViolation(t, tc.in.Validate(), tc.field)
		})
	}

	t.Run("reports every bad quota at once", func(t *testing.T) {
		bad := SwarmConcurrencyPolicy{
			WorkBeePerSession: -1,
			WorkBeeOverall:    MaxWorkBeeConcurrency + 1,
			PeerPerSession:    MaxPeerConcurrency + 1,
			PeerOverall:       -2,
		}
		ve := requireFieldViolation(t, bad.Validate(), "workBeePerSession")
		for _, field := range []string{"workBeePerSession", "workBeeOverall", "peerPerSession", "peerOverall"} {
			if !ve.Has(field) {
				t.Fatalf("expected a violation for %q, got: %v", field, ve.Fields)
			}
		}
	})
}

func TestSwarmConcurrencyPolicyJSONRoundTrip(t *testing.T) {
	in := SwarmConcurrencyPolicy{WorkBeePerSession: 8, WorkBeeOverall: 12, PeerPerSession: 2, PeerOverall: 4}
	if out := assertJSONRoundTrip(t, in); out != in {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}

	t.Run("omitted quotas decode to zero and normalize to the defaults", func(t *testing.T) {
		var p SwarmConcurrencyPolicy
		if err := unmarshalJSON(t, `{"peerOverall":6}`, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		want := SwarmConcurrencyPolicy{
			WorkBeePerSession: DefaultWorkBeePerSession,
			WorkBeeOverall:    DefaultWorkBeeOverall,
			PeerPerSession:    DefaultPeerPerSession,
			PeerOverall:       6,
		}
		if got := p.Normalize(); got != want {
			t.Fatalf("Normalize() = %+v, want %+v", got, want)
		}
	})
}

func TestFindScopeConflicts(t *testing.T) {
	cases := []struct {
		name  string
		tasks []ScopeTask
		want  []ScopeConflict
	}{
		{
			name:  "no tasks",
			tasks: nil,
			want:  []ScopeConflict{},
		},
		{
			name: "one task with overlapping paths is not a conflict",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/b", "a/b/c.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "distinct files in one directory",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/b.go"}},
				{ID: "B", ScopePaths: []string{"a/c.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "sibling names sharing a prefix",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/foo.go", "pkg/foo"}},
				{ID: "B", ScopePaths: []string{"a/foobar.go", "pkg/foobar"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "disjoint star globs",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/*.go"}},
				{ID: "B", ScopePaths: []string{"b/*.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "star glob does not cross a directory",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/*.go"}},
				{ID: "B", ScopePaths: []string{"a/b/c.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "empty paths are ignored",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"", "   ", ".", "/", "./"}},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "task without scope paths",
			tasks: []ScopeTask{
				{ID: "A"},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "exact path",
			tasks: []ScopeTask{
				{ID: "A", Title: "first", ScopePaths: []string{"a/b.go"}},
				{ID: "B", Title: "second", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/b.go", PathB: "a/b.go", Reason: ScopeConflictExactPath},
			},
		},
		{
			name: "exact path after normalization",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"./a//b.go"}},
				{ID: "B", ScopePaths: []string{"a\\b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "./a//b.go", PathB: "a\\b.go", Reason: ScopeConflictExactPath},
			},
		},
		{
			name: "directory prefix covers a deeper file",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/b"}},
				{ID: "B", ScopePaths: []string{"a/b/c.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/b", PathB: "a/b/c.go", Reason: ScopeConflictDirectoryPrefix},
			},
		},
		{
			name: "directory prefix with a trailing slash",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/b/"}},
				{ID: "B", ScopePaths: []string{"a/b/c/d.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/b/", PathB: "a/b/c/d.go", Reason: ScopeConflictDirectoryPrefix},
			},
		},
		{
			name: "repository root directory covers a file",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a"}},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a", PathB: "a/b.go", Reason: ScopeConflictDirectoryPrefix},
			},
		},
		{
			name: "star glob overlaps a file",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/*.go"}},
				{ID: "B", ScopePaths: []string{"a/foo.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/*.go", PathB: "a/foo.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "star glob overlaps a directory glob",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/*.go"}},
				{ID: "B", ScopePaths: []string{"a/*"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/*.go", PathB: "a/*", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "glob in the middle segment",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/*/z.go"}},
				{ID: "B", ScopePaths: []string{"a/b/z.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/*/z.go", PathB: "a/b/z.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "double star overlaps a nested path",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/**"}},
				{ID: "B", ScopePaths: []string{"a/b/c/d.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/**", PathB: "a/b/c/d.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "double star inside a path",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/**/z.go"}},
				{ID: "B", ScopePaths: []string{"a/b/c/z.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/**/z.go", PathB: "a/b/c/z.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "double star matches zero segments",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/**/z.go"}},
				{ID: "B", ScopePaths: []string{"a/z.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/**/z.go", PathB: "a/z.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "double star does not reach another tree",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/**"}},
				{ID: "B", ScopePaths: []string{"b/c.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "file path inside another task's directory glob",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"pkg/protocol/prompt_policy.go"}},
				{ID: "B", ScopePaths: []string{"pkg/protocol/**"}},
			},
			want: []ScopeConflict{
				{
					TaskA:  "A",
					TaskB:  "B",
					PathA:  "pkg/protocol/prompt_policy.go",
					PathB:  "pkg/protocol/**",
					Reason: ScopeConflictGlobOverlap,
				},
			},
		},
		{
			name: "single question mark wildcard",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/?.go"}},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/?.go", PathB: "a/b.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "question mark does not match two characters",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/?.go"}},
				{ID: "B", ScopePaths: []string{"a/bc.go"}},
			},
			want: []ScopeConflict{},
		},
		{
			name: "windows separators",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"pkg\\protocol\\a.go"}},
				{ID: "B", ScopePaths: []string{"pkg/protocol/**"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "pkg\\protocol\\a.go", PathB: "pkg/protocol/**", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "windows drive letter is folded",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"c:\\repo\\a"}},
				{ID: "B", ScopePaths: []string{"C:/repo/a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "c:\\repo\\a", PathB: "C:/repo/a/b.go", Reason: ScopeConflictDirectoryPrefix},
			},
		},
		{
			name: "duplicate paths in one task are reported once",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/b.go", "./a/b.go"}},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/b.go", PathB: "a/b.go", Reason: ScopeConflictExactPath},
			},
		},
		{
			name: "multiple conflicts keep declaration order",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/x.go", "a/y.go"}},
				{ID: "B", ScopePaths: []string{"a/y.go", "a/x.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/x.go", PathB: "a/x.go", Reason: ScopeConflictExactPath},
				{TaskA: "A", TaskB: "B", PathA: "a/y.go", PathB: "a/y.go", Reason: ScopeConflictExactPath},
			},
		},
		{
			name: "three tasks are compared pairwise in index order",
			tasks: []ScopeTask{
				{ID: "A", ScopePaths: []string{"a/**"}},
				{ID: "B", ScopePaths: []string{"a/b.go"}},
				{ID: "C", ScopePaths: []string{"a/c.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "A", TaskB: "B", PathA: "a/**", PathB: "a/b.go", Reason: ScopeConflictGlobOverlap},
				{TaskA: "A", TaskB: "C", PathA: "a/**", PathB: "a/c.go", Reason: ScopeConflictGlobOverlap},
			},
		},
		{
			name: "tasks without identifiers fall back to index labels",
			tasks: []ScopeTask{
				{ScopePaths: []string{"a/b.go"}},
				{ScopePaths: []string{"a/b.go"}},
			},
			want: []ScopeConflict{
				{TaskA: "task#0", TaskB: "task#1", PathA: "a/b.go", PathB: "a/b.go", Reason: ScopeConflictExactPath},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FindScopeConflicts(tc.tasks)
			if got == nil {
				t.Fatal("FindScopeConflicts() returned nil, want an empty slice when nothing conflicts")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("FindScopeConflicts() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestFindScopeConflictsIsDeterministic(t *testing.T) {
	tasks := []ScopeTask{
		{ID: "A", ScopePaths: []string{"pkg/protocol/**", "pkg/protocol/prompt_policy.go"}},
		{ID: "B", ScopePaths: []string{"pkg/protocol/prompt_policy.go"}},
		{ID: "C", ScopePaths: []string{"pkg/protocol/**"}},
		{ID: "D", ScopePaths: []string{"docs/**"}},
	}
	want := FindScopeConflicts(tasks)
	for i := 0; i < 5; i++ {
		if got := FindScopeConflicts(tasks); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d = %+v, want %+v", i, got, want)
		}
	}
	if len(want) == 0 {
		t.Fatal("expected the fixture to produce conflicts")
	}
	for _, conflict := range want {
		if conflict.TaskA == "D" || conflict.TaskB == "D" {
			t.Fatalf("task D must not conflict, got %+v", conflict)
		}
	}
}

func TestFindScopeConflictsDoesNotMutateInput(t *testing.T) {
	tasks := []ScopeTask{
		{ID: "A", ScopePaths: []string{"pkg\\protocol\\a.go"}},
		{ID: "B", ScopePaths: []string{"pkg/protocol/**"}},
	}
	before := make([]ScopeTask, len(tasks))
	copy(before, tasks)
	FindScopeConflicts(tasks)
	if !reflect.DeepEqual(tasks, before) {
		t.Fatalf("FindScopeConflicts() mutated its input: %+v", tasks)
	}
}

func TestScopeSegmentPatternsOverlap(t *testing.T) {
	cases := []struct {
		a    string
		b    string
		want bool
	}{
		{a: "foo.go", b: "foo.go", want: true},
		{a: "foo.go", b: "foobar.go", want: false},
		{a: "*.go", b: "foo.go", want: true},
		{a: "*.go", b: "*.ts", want: false},
		{a: "*", b: "anything", want: true},
		{a: "a*", b: "*b", want: true},
		{a: "a*b", b: "a*c", want: false},
		{a: "?.go", b: "a.go", want: true},
		{a: "?.go", b: "ab.go", want: false},
		{a: "*_test.go", b: "prompt_policy_test.go", want: true},
		{a: "*_test.go", b: "prompt_policy_test.ts", want: false},
		{a: "", b: "*", want: true},
		{a: "", b: "a", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.a+" vs "+tc.b, func(t *testing.T) {
			if got := segmentPatternsOverlap(tc.a, tc.b); got != tc.want {
				t.Fatalf("segmentPatternsOverlap(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestNormalizeScopePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: ".", want: ""},
		{in: "/", want: ""},
		{in: "./", want: ""},
		{in: "  ./a/b.go  ", want: "a/b.go"},
		{in: "././a/b.go", want: "a/b.go"},
		{in: "a//b///c.go", want: "a/b/c.go"},
		{in: "a/b/", want: "a/b"},
		{in: "a\\b\\c.go", want: "a/b/c.go"},
		{in: "/repo/a/b.go", want: "repo/a/b.go"},
		{in: "c:\\repo\\a.go", want: "C:/repo/a.go"},
		{in: "pkg/protocol/**", want: "pkg/protocol/**"},
		{in: "a/./b/c.go", want: "a/b/c.go"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := normalizeScopePath(tc.in); got != tc.want {
				t.Fatalf("normalizeScopePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
