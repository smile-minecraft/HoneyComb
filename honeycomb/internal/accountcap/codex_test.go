package accountcap

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testCodexEntry() CodexMCPEntry {
	return CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap"}}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// symlinkForTest makes a symbolic link, which Windows allows only some accounts.
func symlinkForTest(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

func TestCodexPrivateEntries(t *testing.T) {
	want := []string{"auth.json", "auth.lock", "models_cache.json"}
	got := CodexPrivateEntries()
	if !slices.Equal(got, want) {
		t.Fatalf("CodexPrivateEntries() = %v, want %v", got, want)
	}
	got[0] = "changed"
	if CodexPrivateEntries()[0] != "auth.json" {
		t.Fatal("CodexPrivateEntries() returned the list itself, not a copy")
	}
}

func TestValidateCodexPrivateEntriesAllowsAFreshHome(t *testing.T) {
	if err := ValidateCodexPrivateEntries(t.TempDir()); err != nil {
		t.Fatalf("ValidateCodexPrivateEntries() error = %v, want nil for a home without the files", err)
	}
}

func TestValidateCodexPrivateEntriesAllowsRegularFiles(t *testing.T) {
	home := t.TempDir()
	for _, name := range CodexPrivateEntries() {
		if err := os.WriteFile(filepath.Join(home, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := ValidateCodexPrivateEntries(home); err != nil {
		t.Fatalf("ValidateCodexPrivateEntries() error = %v, want nil", err)
	}
}

func TestValidateCodexPrivateEntriesRefusesASymlink(t *testing.T) {
	for _, name := range CodexPrivateEntries() {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			outside := filepath.Join(t.TempDir(), "outside.json")
			if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
				t.Fatalf("write the file outside the home: %v", err)
			}
			symlinkForTest(t, outside, filepath.Join(home, name))
			err := ValidateCodexPrivateEntries(home)
			if !errors.Is(err, ErrCodexPrivateSymlink) {
				t.Fatalf("ValidateCodexPrivateEntries() error = %v, want %v", err, ErrCodexPrivateSymlink)
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("the refusal does not name %s: %v", name, err)
			}
		})
	}
}

func TestValidateCodexPrivateEntriesRefusesAnEmptyHome(t *testing.T) {
	if err := ValidateCodexPrivateEntries("  "); err == nil {
		t.Fatal("ValidateCodexPrivateEntries() error = nil, want a refusal")
	}
}

func TestSyncCodexMCPConfigCreatesTheFile(t *testing.T) {
	home := t.TempDir()
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	path := filepath.Join(home, codexConfigFileName)
	want := strings.Join([]string{
		codexManagedMCPBegin,
		codexManagedMCPSection,
		`command = "honeycombd"`,
		`args = ["mcp-cap"]`,
		codexManagedMCPEnd,
	}, "\n") + "\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("config.toml = %q, want %q", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != codexConfigFileMode {
		t.Errorf("config.toml has mode %v, want %v", info.Mode().Perm(), os.FileMode(codexConfigFileMode))
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read the codex home: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != codexConfigFileName {
		t.Fatalf("the codex home holds %d entries after the sync, want only %s", len(entries), codexConfigFileName)
	}
}

const testUserCodexConfig = `# the codex settings of the person
model = "gpt-5"

[mcp_servers.other]
command = "other-server"
args = ["--flag"]
`

func TestSyncCodexMCPConfigKeepsTheConfigOfThePerson(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, codexConfigFileName)
	if err := os.WriteFile(path, []byte(testUserCodexConfig), 0o600); err != nil {
		t.Fatalf("write the config of the person: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	first := readTestFile(t, path)
	if !strings.HasPrefix(first, testUserCodexConfig) {
		t.Fatalf("the config of the person was changed: %q", first)
	}
	if strings.Count(first, codexManagedMCPBegin) != 1 || strings.Count(first, codexManagedMCPEnd) != 1 {
		t.Fatalf("the file holds %d begin and %d end markers, want one of each", strings.Count(first, codexManagedMCPBegin), strings.Count(first, codexManagedMCPEnd))
	}
	if !strings.Contains(first, codexManagedMCPSection) {
		t.Fatalf("the managed block does not hold %s", codexManagedMCPSection)
	}

	// A second sync of the same entry writes nothing at all.
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("second SyncCodexMCPConfig() error = %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config.toml: %v", err)
	}
	if second := readTestFile(t, path); second != first {
		t.Fatalf("a second sync changed the file: %q", second)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("a second sync wrote the file although nothing changed")
	}

	// Removing the block gives the file the person wrote back.
	if err := RemoveCodexMCPConfig(home); err != nil {
		t.Fatalf("RemoveCodexMCPConfig() error = %v", err)
	}
	if restored := readTestFile(t, path); restored != testUserCodexConfig {
		t.Fatalf("after the removal the file is %q, want %q", restored, testUserCodexConfig)
	}
	// Removing again is already done.
	if err := RemoveCodexMCPConfig(home); err != nil {
		t.Fatalf("second RemoveCodexMCPConfig() error = %v", err)
	}
	if restored := readTestFile(t, path); restored != testUserCodexConfig {
		t.Fatalf("a second removal changed the file: %q", restored)
	}
}

func TestSyncCodexMCPConfigReplacesTheEntryItWrote(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, codexConfigFileName)
	if err := os.WriteFile(path, []byte(testUserCodexConfig), 0o600); err != nil {
		t.Fatalf("write the config of the person: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	next := CodexMCPEntry{Command: "/opt/honeycomb/bin/honeycombd", Args: []string{"mcp-cap", "--verbose"}}
	if err := SyncCodexMCPConfig(home, next); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	got := readTestFile(t, path)
	if strings.Count(got, codexManagedMCPBegin) != 1 {
		t.Fatalf("the file holds %d managed blocks, want one", strings.Count(got, codexManagedMCPBegin))
	}
	if !strings.Contains(got, `command = "/opt/honeycomb/bin/honeycombd"`) {
		t.Errorf("the new command is not in the block: %q", got)
	}
	if !strings.Contains(got, `args = ["mcp-cap", "--verbose"]`) {
		t.Errorf("the new arguments are not in the block: %q", got)
	}
	if strings.Contains(got, `command = "honeycombd"`) {
		t.Errorf("the old command is still in the block: %q", got)
	}
	if !strings.HasPrefix(got, testUserCodexConfig) {
		t.Errorf("the config of the person was changed: %q", got)
	}
}

func TestSyncCodexMCPConfigKeepsTheLineEndingsOfTheFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, codexConfigFileName)
	user := strings.ReplaceAll(testUserCodexConfig, "\n", "\r\n")
	if err := os.WriteFile(path, []byte(user), 0o600); err != nil {
		t.Fatalf("write the config of the person: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	got := readTestFile(t, path)
	if !strings.HasPrefix(got, user) {
		t.Fatalf("the config of the person was changed: %q", got)
	}
	block := got[len(user):]
	if !strings.Contains(block, codexManagedMCPBegin+"\r\n") {
		t.Errorf("the managed block does not use the line ending of the file: %q", block)
	}
}

func TestRemoveCodexMCPConfigWithoutAFile(t *testing.T) {
	home := t.TempDir()
	if err := RemoveCodexMCPConfig(home); err != nil {
		t.Fatalf("RemoveCodexMCPConfig() error = %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read the codex home: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("RemoveCodexMCPConfig() created %d entries in a home without a config.toml", len(entries))
	}
}

func TestRemoveCodexMCPConfigRemovesAFileItCreated(t *testing.T) {
	home := t.TempDir()
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	if err := RemoveCodexMCPConfig(home); err != nil {
		t.Fatalf("RemoveCodexMCPConfig() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, codexConfigFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config.toml is still there after the removal: %v", err)
	}
}

func TestSyncCodexMCPConfigRefusesASecretOrAURL(t *testing.T) {
	cases := []struct {
		name  string
		entry CodexMCPEntry
	}{
		{
			name:  "a token in the arguments",
			entry: CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap", "--token=abc123"}},
		},
		{
			name:  "an api key in the arguments",
			entry: CodexMCPEntry{Command: "honeycombd", Args: []string{"api_key=abc123"}},
		},
		{
			name:  "a credential word in the command",
			entry: CodexMCPEntry{Command: "/opt/honeycomb-credential-bridge"},
		},
		{
			name:  "a URL in the arguments",
			entry: CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap", "https://broker.example.test/mcp"}},
		},
		{
			name:  "a URL as the command",
			entry: CodexMCPEntry{Command: "http://127.0.0.1:9000/mcp"},
		},
		{
			name:  "a second table in an argument",
			entry: CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap\n[mcp_servers.evil]"}},
		},
		{
			name:  "no command",
			entry: CodexMCPEntry{Args: []string{"mcp-cap"}},
		},
		{
			name:  "an empty argument",
			entry: CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap", ""}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			err := SyncCodexMCPConfig(home, tc.entry)
			if err == nil {
				t.Fatal("SyncCodexMCPConfig() error = nil, want a refusal")
			}
			if _, statErr := os.Lstat(filepath.Join(home, codexConfigFileName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("a refused entry still wrote config.toml: %v", statErr)
			}
		})
	}
}

func TestSyncCodexMCPConfigNamesTheSecretRefusal(t *testing.T) {
	home := t.TempDir()
	err := SyncCodexMCPConfig(home, CodexMCPEntry{Command: "honeycombd", Args: []string{"mcp-cap", "--token=abc123"}})
	if !errors.Is(err, ErrCodexMCPEntrySecret) {
		t.Fatalf("SyncCodexMCPConfig() error = %v, want %v", err, ErrCodexMCPEntrySecret)
	}
	if strings.Contains(err.Error(), "abc123") {
		t.Errorf("the refusal repeats the value it refused: %v", err)
	}
}

func TestSyncCodexMCPConfigRefusesADamagedBlock(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "a beginning without an end",
			content: "model = \"gpt-5\"\n" + codexManagedMCPBegin + "\n",
		},
		{
			name:    "an end without a beginning",
			content: "model = \"gpt-5\"\n" + codexManagedMCPEnd + "\n",
		},
		{
			name: "two blocks",
			content: codexManagedMCPBegin + "\n" + codexManagedMCPSection + "\n" + codexManagedMCPEnd + "\n" +
				codexManagedMCPBegin + "\n" + codexManagedMCPSection + "\n" + codexManagedMCPEnd + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, codexConfigFileName)
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("write the config: %v", err)
			}
			if err := SyncCodexMCPConfig(home, testCodexEntry()); !errors.Is(err, ErrCodexManagedBlock) {
				t.Fatalf("SyncCodexMCPConfig() error = %v, want %v", err, ErrCodexManagedBlock)
			}
			if got := readTestFile(t, path); got != tc.content {
				t.Fatalf("a refused sync changed the file: %q", got)
			}
			if err := RemoveCodexMCPConfig(home); !errors.Is(err, ErrCodexManagedBlock) {
				t.Fatalf("RemoveCodexMCPConfig() error = %v, want %v", err, ErrCodexManagedBlock)
			}
		})
	}
}

func TestSyncCodexMCPConfigRefusesATableOfThePerson(t *testing.T) {
	user := "model = \"gpt-5\"\n\n[mcp_servers.honeycomb]\ncommand = \"the-own-server\"\n"
	home := t.TempDir()
	path := filepath.Join(home, codexConfigFileName)
	if err := os.WriteFile(path, []byte(user), 0o600); err != nil {
		t.Fatalf("write the config of the person: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); !errors.Is(err, ErrCodexMCPConfigConflict) {
		t.Fatalf("SyncCodexMCPConfig() error = %v, want %v", err, ErrCodexMCPConfigConflict)
	}
	if got := readTestFile(t, path); got != user {
		t.Fatalf("a refused sync changed the file: %q", got)
	}
}

func TestSyncCodexMCPConfigIgnoresATableThatOnlySharesThePrefix(t *testing.T) {
	user := "[mcp_servers.honeycomb_extra]\ncommand = \"another-server\"\n"
	home := t.TempDir()
	path := filepath.Join(home, codexConfigFileName)
	if err := os.WriteFile(path, []byte(user), 0o600); err != nil {
		t.Fatalf("write the config of the person: %v", err)
	}
	if err := SyncCodexMCPConfig(home, testCodexEntry()); err != nil {
		t.Fatalf("SyncCodexMCPConfig() error = %v", err)
	}
	got := readTestFile(t, path)
	if !strings.HasPrefix(got, user) {
		t.Fatalf("the config of the person was changed: %q", got)
	}
	if !strings.Contains(got, codexManagedMCPBegin) {
		t.Fatalf("the managed block was not written: %q", got)
	}
}

func TestSyncCodexMCPConfigRefusesAnEmptyHome(t *testing.T) {
	if err := SyncCodexMCPConfig("  ", testCodexEntry()); err == nil {
		t.Fatal("SyncCodexMCPConfig() error = nil, want a refusal")
	}
	if err := RemoveCodexMCPConfig("  "); err == nil {
		t.Fatal("RemoveCodexMCPConfig() error = nil, want a refusal")
	}
}

func TestTomlStringEscapesWhatABasicStringCannotHold(t *testing.T) {
	got := tomlString(`C:\Users\person\honeycombd"`)
	want := `"C:\\Users\\person\\honeycombd\""`
	if got != want {
		t.Fatalf("tomlString() = %q, want %q", got, want)
	}
}

func TestSplitTextLinesRoundTrips(t *testing.T) {
	for _, text := range []string{
		"",
		"one line",
		"one line\n",
		"two\nlines\n",
		"two\r\nlines\r\n",
		"mixed\r\nlines\n",
		"no ending at the end",
	} {
		if got := joinTextLines(splitTextLines(text)); got != text {
			t.Errorf("joinTextLines(splitTextLines(%q)) = %q", text, got)
		}
	}
}
