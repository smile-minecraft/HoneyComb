package acp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// registryTestServer serves body with status and records the last request.
type registryTestServer struct {
	server *httptest.Server
	mu     sync.Mutex
	method string
	accept string
	path   string
}

func newRegistryTestServer(t *testing.T, status int, body string) *registryTestServer {
	t.Helper()
	recorder := &registryTestServer{}
	recorder.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.method = r.Method
		recorder.accept = r.Header.Get("Accept")
		recorder.path = r.URL.Path
		recorder.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(recorder.server.Close)
	return recorder
}

func (s *registryTestServer) url() string { return s.server.URL + "/registry.json" }

func (s *registryTestServer) client() *http.Client { return s.server.Client() }

func (s *registryTestServer) lastRequest() (method, accept, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.method, s.accept, s.path
}

// alwaysFoundLookPath reports every command as installed.
func alwaysFoundLookPath(string) (string, error) {
	return "/usr/local/bin/agent", nil
}

// neverFoundLookPath reports every command as missing.
func neverFoundLookPath(string) (string, error) {
	return "", errors.New("not found in PATH")
}

func writeFakeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		// exec.LookPath on Windows only finds names with an executable
		// extension, so the fake command needs one there.
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("writing fake executable %q: %v", path, err)
	}
	return path
}

func TestDefaultRegistryEntriesCatalog(t *testing.T) {
	entries := DefaultRegistryEntries()
	if len(entries) < 15 {
		t.Fatalf("DefaultRegistryEntries() len = %d, want at least 15", len(entries))
	}

	seen := make(map[string]bool, len(entries))
	featured := 0
	for _, entry := range entries {
		if err := entry.Validate(); err != nil {
			t.Errorf("entry %q is invalid: %v", entry.ID, err)
		}
		if seen[entry.ID] {
			t.Errorf("entry id %q is duplicated", entry.ID)
		}
		seen[entry.ID] = true
		if entry.DisplayName == "" {
			t.Errorf("entry %q has no display name", entry.ID)
		}
		if entry.Description == "" {
			t.Errorf("entry %q has no description", entry.ID)
		}
		if entry.Homepage == "" {
			t.Errorf("entry %q has no homepage", entry.ID)
		}
		if len(entry.Tags) == 0 {
			t.Errorf("entry %q has no tags", entry.ID)
		}
		if entry.Category == "" {
			t.Errorf("entry %q has no category", entry.ID)
		}
		if entry.Source != RegistrySourceBuiltin {
			t.Errorf("entry %q source = %q, want %q", entry.ID, entry.Source, RegistrySourceBuiltin)
		}
		if entry.Featured {
			featured++
		}
	}
	if featured == 0 {
		t.Error("DefaultRegistryEntries() has no featured entry")
	}

	for _, id := range DefaultMatrix().IDs() {
		if !seen[id] {
			t.Errorf("standard provider %q is missing from the registry snapshot", id)
		}
	}
	for _, id := range []string{"gemini", "goose", "cline", "kiro", "cursor-agent"} {
		if !seen[id] {
			t.Errorf("community agent %q is missing from the registry snapshot", id)
		}
	}
	for _, id := range []string{"aider", "roo", "zed", "iflow"} {
		if seen[id] {
			t.Errorf("removed agent %q is still in the registry snapshot", id)
		}
	}

	// Every call hands out an independent snapshot.
	entries[0].Tags = append(entries[0].Tags, "mutated")
	fresh := DefaultRegistryEntries()
	if slices.Contains(fresh[0].Tags, "mutated") {
		t.Fatal("mutating the snapshot leaked into DefaultRegistryEntries()")
	}
}

// TestEveryCatalogEntryTheMatrixKnowsRunsItsOwnCommand pins the agreement of the
// two lists: a provider the capability matrix declares runs the command the
// catalog names for the same agent, so a person reads one command everywhere.
func TestEveryCatalogEntryTheMatrixKnowsRunsItsOwnCommand(t *testing.T) {
	matrix := DefaultMatrix()
	for _, entry := range DefaultRegistryEntries() {
		caps, err := matrix.Lookup(entry.ID)
		if err != nil {
			continue
		}
		if caps.Command != entry.Command || !slices.Equal(caps.Args, entry.Args) {
			t.Errorf("provider %q runs %q %v, want the command of the catalog %q %v",
				entry.ID, caps.Command, caps.Args, entry.Command, entry.Args)
		}
	}
}

func TestRegistryLookupAndRegister(t *testing.T) {
	registry := DefaultRegistry()
	if registry.Len() < 15 {
		t.Fatalf("DefaultRegistry().Len() = %d, want at least 15", registry.Len())
	}

	if entry, err := registry.Lookup("claude"); err != nil || entry.Command != "claude-agent-acp" {
		t.Fatalf("Lookup(claude) = (%+v, %v), want command claude-agent-acp", entry, err)
	}
	if entry, err := registry.Lookup("claude"); err != nil || len(entry.LegacyCommands) != 1 ||
		entry.LegacyCommands[0].Command != "claude-code-acp" || len(entry.LegacyCommands[0].Args) != 0 {
		t.Fatalf("Lookup(claude) = (%+v, %v), want legacy command claude-code-acp", entry, err)
	}
	if _, err := registry.Lookup("does-not-exist"); !errors.Is(err, ErrUnknownRegistryEntry) {
		t.Fatalf("Lookup(unknown) error = %v, want ErrUnknownRegistryEntry", err)
	}

	before := registry.Len()
	if err := registry.Register(RegistryEntry{ID: "broken"}); !errors.Is(err, ErrInvalidRegistryEntry) {
		t.Fatalf("Register(broken) error = %v, want ErrInvalidRegistryEntry", err)
	}
	if registry.Len() != before {
		t.Fatalf("Len() after rejected registration = %d, want %d", registry.Len(), before)
	}

	if err := registry.Register(RegistryEntry{ID: "local-agent", DisplayName: "Local Agent", Command: "local-agent"}); err != nil {
		t.Fatalf("Register(local-agent) error: %v", err)
	}
	entry, err := registry.Lookup("local-agent")
	if err != nil {
		t.Fatalf("Lookup(local-agent) error: %v", err)
	}
	if entry.Source != RegistrySourceBuiltin {
		t.Fatalf("source = %q, want %q", entry.Source, RegistrySourceBuiltin)
	}
	if registry.Len() != before+1 {
		t.Fatalf("Len() = %d, want %d", registry.Len(), before+1)
	}

	entries := registry.Entries()
	if !slices.IsSortedFunc(entries, func(a, b RegistryEntry) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatal("Entries() is not sorted by id")
	}
	entries[0].Tags = append(entries[0].Tags, "mutated")
	entries[0].Args = append(entries[0].Args, "--mutated")
	again, err := registry.Lookup(entries[0].ID)
	if err != nil {
		t.Fatalf("Lookup() after mutation error: %v", err)
	}
	if slices.Contains(again.Tags, "mutated") || slices.Contains(again.Args, "--mutated") {
		t.Fatal("mutating an Entries() result leaked into the registry")
	}
}

func TestRegistrySearchRanking(t *testing.T) {
	registry := DefaultRegistry()
	cases := []struct {
		name  string
		query string
		want  string
	}{
		{"exact id", "claude", "claude"},
		{"case insensitive query", "CLAUDE", "claude"},
		{"display name prefix", "open", "opencode"},
		{"another exact id", "codex", "codex"},
		{"command match", "codex-acp", "codex"},
		{"workbee", "workbee", "workbee"},
		{"amp", "amp", "amp"},
		{"gemini", " Gemini ", "gemini"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := registry.Search(tc.query, SearchOptions{})
			if len(results) == 0 {
				t.Fatalf("Search(%q) returned no results", tc.query)
			}
			if results[0].ID != tc.want {
				t.Fatalf("Search(%q) first = %q, want %q", tc.query, results[0].ID, tc.want)
			}
		})
	}

	if results := registry.Search("zzz-nothing-matches", SearchOptions{}); len(results) != 0 {
		t.Fatalf("Search(unknown) = %+v, want no results", results)
	}

	all := registry.Search("", SearchOptions{})
	if len(all) != registry.Len() {
		t.Fatalf("Search(\"\") len = %d, want %d", len(all), registry.Len())
	}
	featuredCount := 0
	for _, entry := range all {
		if entry.Featured {
			featuredCount++
		}
	}
	for i, entry := range all {
		if i < featuredCount && !entry.Featured {
			t.Fatalf("results[%d] = %q is not featured, want featured entries first", i, entry.ID)
		}
		if i >= featuredCount && entry.Featured {
			t.Fatalf("results[%d] = %q is featured, want it in the leading block", i, entry.ID)
		}
	}
}

func TestRegistrySearchFilters(t *testing.T) {
	registry := DefaultRegistry()

	byTag := registry.Search("", SearchOptions{Tags: []string{"anthropic"}})
	if len(byTag) != 1 || byTag[0].ID != "claude" {
		t.Fatalf("Search(tags=anthropic) = %+v, want only claude", byTag)
	}
	byTagUpper := registry.Search("", SearchOptions{Tags: []string{"ANTHROPIC", "CLI"}})
	if len(byTagUpper) != 1 || byTagUpper[0].ID != "claude" {
		t.Fatalf("Search(tags=ANTHROPIC,CLI) = %+v, want only claude", byTagUpper)
	}
	if none := registry.Search("", SearchOptions{Tags: []string{"anthropic", "google"}}); len(none) != 0 {
		t.Fatalf("Search(tags=anthropic,google) = %+v, want no results", none)
	}
	if none := registry.Search("", SearchOptions{Tags: []string{"python"}}); len(none) != 0 {
		t.Fatalf("Search(tags=python) = %+v, want no results after removing aider", none)
	}

	if byCategory := registry.Search("", SearchOptions{Category: "editor"}); len(byCategory) != 0 {
		t.Fatalf("Search(category=editor) = %+v, want no results after removing zed", byCategory)
	}
	byCategory := registry.Search("", SearchOptions{Category: "COMMUNITY"})
	if len(byCategory) == 0 {
		t.Fatal("Search(category=COMMUNITY) returned no entries")
	}
	for _, entry := range byCategory {
		if entry.Category != "community" {
			t.Fatalf("Search(category=COMMUNITY) returned %q with category %q", entry.ID, entry.Category)
		}
	}

	if installed := registry.Search("", SearchOptions{InstalledOnly: true}); len(installed) != 0 {
		t.Fatalf("Search(installedOnly) before probing = %+v, want no results", installed)
	}
	registry.DetectInstalled(func(name string) (string, error) {
		if name == "claude-agent-acp" || name == "workbee" {
			return "/usr/local/bin/" + name, nil
		}
		return "", errors.New("not found")
	})
	installed := registry.Search("", SearchOptions{InstalledOnly: true})
	if len(installed) != 2 || installed[0].ID != "claude" || installed[1].ID != "workbee" {
		t.Fatalf("Search(installedOnly) = %+v, want claude and workbee", installed)
	}

	limited := registry.Search("", SearchOptions{Limit: 3})
	if len(limited) != 3 {
		t.Fatalf("Search(limit=3) len = %d, want 3", len(limited))
	}
	combined := registry.Search("acp", SearchOptions{Tags: []string{"honeycomb"}})
	if len(combined) != 1 || combined[0].ID != "workbee" {
		t.Fatalf("Search(acp, tags=honeycomb) = %+v, want only workbee", combined)
	}
}

func TestRegistryFetchRemoteArrayPayload(t *testing.T) {
	registry := DefaultRegistry()
	baseLen := registry.Len()
	registry.DetectInstalled(func(name string) (string, error) {
		if name == "claude-agent-acp" {
			return "/usr/local/bin/claude-agent-acp", nil
		}
		return "", errors.New("not found")
	})

	payload := `[
		{"id":"remote-agent","displayName":"Remote Agent","description":"fetched from the network","command":"remote-agent","args":["acp"],"tags":["acp","remote"],"category":"community"},
		{"id":"claude","displayName":"Claude Code","command":"claude-code-acp-next"}
	]`
	server := newRegistryTestServer(t, http.StatusOK, payload)

	merged, err := registry.FetchRemote(t.Context(), server.url(), server.client())
	if err != nil {
		t.Fatalf("FetchRemote() error: %v", err)
	}
	if len(merged) != baseLen+1 {
		t.Fatalf("FetchRemote() len = %d, want %d", len(merged), baseLen+1)
	}
	if !slices.IsSortedFunc(merged, func(a, b RegistryEntry) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatal("FetchRemote() result is not sorted by id")
	}
	if _, ok := registry.Lookup("gemini"); ok != nil {
		t.Fatalf("FetchRemote() dropped the bundled catalog entry gemini: %v", ok)
	}

	remote, err := registry.Lookup("remote-agent")
	if err != nil {
		t.Fatalf("Lookup(remote-agent) error: %v", err)
	}
	if remote.Source != RegistrySourceRemote {
		t.Fatalf("remote-agent source = %q, want %q", remote.Source, RegistrySourceRemote)
	}
	if !slices.Equal(remote.Args, []string{"acp"}) {
		t.Fatalf("remote-agent args = %v, want [acp]", remote.Args)
	}

	claude, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if claude.Command != "claude-code-acp-next" {
		t.Fatalf("claude command = %q, want claude-code-acp-next", claude.Command)
	}
	if claude.Source != RegistrySourceRemote {
		t.Fatalf("claude source = %q, want %q", claude.Source, RegistrySourceRemote)
	}
	if claude.Installed {
		t.Fatal("claude.Installed = true, want false when remote changed command")
	}

	method, accept, path := server.lastRequest()
	if method != http.MethodGet {
		t.Errorf("request method = %q, want GET", method)
	}
	if !strings.Contains(accept, "application/json") {
		t.Errorf("request Accept = %q, want application/json", accept)
	}
	if path != "/registry.json" {
		t.Errorf("request path = %q, want /registry.json", path)
	}
}

func TestRegistryFetchRemotePreservesCustomAndSanitizesFields(t *testing.T) {
	registry := DefaultRegistry()
	registry.DetectInstalled(func(name string) (string, error) {
		if name == "opencode" {
			return "/usr/local/bin/opencode", nil
		}
		return "", errors.New("not found")
	})

	if err := registry.RegisterCustom(CustomAgentSpec{
		ID:          " claude ",
		DisplayName: " My Custom Claude ",
		Command:     " /usr/local/bin/my-claude ",
		Args:        []string{"--acp"},
	}); err != nil {
		t.Fatalf("RegisterCustom(claude) error: %v", err)
	}

	payload := `[
		{"id":" claude ","displayName":"Remote Claude","command":"claude-remote","installed":true,"source":"custom"},
		{"id":"opencode","displayName":"OpenCode Remote","command":"opencode","installed":false,"source":"builtin"},
		{"id":"new-remote","displayName":"New Remote","command":"new-remote","installed":true,"source":"custom"}
	]`
	server := newRegistryTestServer(t, http.StatusOK, payload)
	if _, err := registry.FetchRemote(t.Context(), server.url(), server.client()); err != nil {
		t.Fatalf("FetchRemote() error: %v", err)
	}

	// Custom override must remain active after remote sync.
	claude, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if claude.Source != RegistrySourceCustom || claude.Command != "/usr/local/bin/my-claude" {
		t.Fatalf("custom override was clobbered by FetchRemote: %+v", claude)
	}

	// Same command preserves local Installed=true and enforces Source=remote.
	oc, err := registry.Lookup("opencode")
	if err != nil {
		t.Fatalf("Lookup(opencode) error: %v", err)
	}
	if !oc.Installed || oc.Source != RegistrySourceRemote {
		t.Fatalf("opencode after FetchRemote = %+v, want Installed=true Source=remote", oc)
	}

	// Untrusted remote fields must be sanitized.
	nr, err := registry.Lookup("new-remote")
	if err != nil {
		t.Fatalf("Lookup(new-remote) error: %v", err)
	}
	if nr.Installed || nr.Source != RegistrySourceRemote {
		t.Fatalf("new-remote after FetchRemote = %+v, want Installed=false Source=remote", nr)
	}

	// Removing custom override restores the latest remote entry.
	if err := registry.RemoveCustom(" claude "); err != nil {
		t.Fatalf("RemoveCustom(claude) error: %v", err)
	}
	restored, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) after RemoveCustom error: %v", err)
	}
	if restored.Source != RegistrySourceRemote || restored.Command != "claude-remote" || restored.Installed {
		t.Fatalf("restored claude = %+v, want latest remote entry with Installed=false", restored)
	}

	// Invalid CustomAgentSpec.Profile must fail validation.
	if _, err := (CustomAgentSpec{ID: "bad"}).Profile("/tmp"); err == nil {
		t.Fatal("Profile() on spec without command succeeded, want error")
	}

	// Matrix.RegisterCustom normalizes padded IDs consistently.
	m := DefaultMatrix()
	if err := m.RegisterCustom(CustomAgentSpec{ID: " padded-agent ", Command: " padded-cmd "}); err != nil {
		t.Fatalf("Matrix.RegisterCustom() error: %v", err)
	}
	list := m.ListCustom()
	if len(list) != 1 || list[0].ID != "padded-agent" || list[0].Command != "padded-cmd" {
		t.Fatalf("Matrix.ListCustom() = %+v, want normalized id and command", list)
	}
}

func TestRegistryFetchRemoteEnvelopePayload(t *testing.T) {
	registry := NewRegistry()
	payload := `{"entries":[{"id":"envelope-agent","displayName":"Envelope Agent","command":"envelope-agent"}]}`
	server := newRegistryTestServer(t, http.StatusOK, payload)

	merged, err := registry.FetchRemote(t.Context(), server.url(), server.client())
	if err != nil {
		t.Fatalf("FetchRemote() error: %v", err)
	}
	if len(merged) != 1 || merged[0].ID != "envelope-agent" {
		t.Fatalf("FetchRemote() = %+v, want only envelope-agent", merged)
	}
	if merged[0].Source != RegistrySourceRemote {
		t.Fatalf("source = %q, want %q", merged[0].Source, RegistrySourceRemote)
	}
	if registry.Len() != 1 {
		t.Fatalf("registry len = %d, want 1", registry.Len())
	}

	empty := NewRegistry()
	server = newRegistryTestServer(t, http.StatusOK, `{"entries":[]}`)
	if _, err := empty.FetchRemote(t.Context(), server.url(), server.client()); err != nil {
		t.Fatalf("FetchRemote(empty entries) error: %v", err)
	}
	if empty.Len() != 0 {
		t.Fatalf("registry len = %d, want 0", empty.Len())
	}
}

func TestRegistryFetchRemoteErrors(t *testing.T) {
	failurePayloads := []struct {
		name   string
		status int
		body   string
	}{
		{"server error", http.StatusInternalServerError, "boom"},
		{"not found", http.StatusNotFound, "{}"},
		{"malformed json", http.StatusOK, "not json"},
		{"empty body", http.StatusOK, ""},
		{"missing entries field", http.StatusOK, `{"version":"1.0.0"}`},
		{"entry without command", http.StatusOK, `[{"id":"broken"}]`},
		{"entry without id", http.StatusOK, `[{"command":"broken"}]`},
	}
	for _, tc := range failurePayloads {
		t.Run(tc.name, func(t *testing.T) {
			registry := DefaultRegistry()
			before := registry.Len()
			server := newRegistryTestServer(t, tc.status, tc.body)
			if _, err := registry.FetchRemote(t.Context(), server.url(), server.client()); !errors.Is(err, ErrRegistryFetch) {
				t.Fatalf("FetchRemote() error = %v, want ErrRegistryFetch", err)
			}
			if registry.Len() != before {
				t.Fatalf("Len() = %d after a failed fetch, want %d", registry.Len(), before)
			}
		})
	}

	t.Run("invalid endpoint", func(t *testing.T) {
		registry := DefaultRegistry()
		for _, endpoint := range []string{"", "   ", "not-a-url", "ftp://example.com/registry.json", "http://", "file:///tmp/registry.json"} {
			if _, err := registry.FetchRemote(t.Context(), endpoint, nil); !errors.Is(err, ErrInvalidRegistryEndpoint) {
				t.Fatalf("FetchRemote(%q) error = %v, want ErrInvalidRegistryEndpoint", endpoint, err)
			}
		}
	})

	t.Run("missing context", func(t *testing.T) {
		registry := DefaultRegistry()
		var missing context.Context
		if _, err := registry.FetchRemote(missing, "http://127.0.0.1:1/registry.json", nil); !errors.Is(err, ErrRegistryFetch) {
			t.Fatalf("FetchRemote(nil ctx) error = %v, want ErrRegistryFetch", err)
		}
	})

	t.Run("unreachable endpoint", func(t *testing.T) {
		registry := DefaultRegistry()
		server := newRegistryTestServer(t, http.StatusOK, "[]")
		url := server.url()
		client := server.client()
		server.server.Close()
		if _, err := registry.FetchRemote(t.Context(), url, client); !errors.Is(err, ErrRegistryFetch) {
			t.Fatalf("FetchRemote(closed server) error = %v, want ErrRegistryFetch", err)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		registry := DefaultRegistry()
		server := newRegistryTestServer(t, http.StatusOK, "[]")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := registry.FetchRemote(ctx, server.url(), server.client()); !errors.Is(err, ErrRegistryFetch) {
			t.Fatalf("FetchRemote(cancelled ctx) error = %v, want ErrRegistryFetch", err)
		}
	})
}

func TestRegistryEntryResolveCommand(t *testing.T) {
	entry := RegistryEntry{
		ID:             "antigravity",
		Command:        "agy",
		Args:           []string{"acp", "--process-per-session"},
		LegacyCommands: []LegacyCommand{{Command: "antigravity", Args: []string{"acp"}}},
	}

	command, args, ok := entry.ResolveCommand(func(name string) (string, error) {
		if name == "antigravity" {
			return "/usr/local/bin/antigravity", nil
		}
		return "", errors.New("not found")
	})
	if !ok || command != "antigravity" || !slices.Equal(args, []string{"acp"}) {
		t.Fatalf("ResolveCommand(legacy) = (%q, %v, %v), want antigravity [acp] true", command, args, ok)
	}

	command, args, ok = entry.ResolveCommand(func(name string) (string, error) {
		if name == "agy" {
			return "/usr/local/bin/agy", nil
		}
		return "", errors.New("not found")
	})
	if !ok || command != "agy" || !slices.Equal(args, []string{"acp", "--process-per-session"}) {
		t.Fatalf("ResolveCommand(current) = (%q, %v, %v), want agy with its current args", command, args, ok)
	}

	if command, args, ok := entry.ResolveCommand(neverFoundLookPath); ok || command != "" || args != nil {
		t.Fatalf("ResolveCommand(missing) = (%q, %v, %v), want no command", command, args, ok)
	}
}

func TestRegistryDetectInstalled(t *testing.T) {
	registry := NewRegistry(
		RegistryEntry{ID: "workbee", DisplayName: "WorkBee", Command: "workbee", Args: []string{"acp"}},
		RegistryEntry{ID: "claude", DisplayName: "Claude Code", Command: "claude-agent-acp", LegacyCommands: []LegacyCommand{{Command: "claude-code-acp"}}},
		RegistryEntry{ID: "pi", DisplayName: "Pi", Command: "pi-acp"},
	)
	probed := make(map[string]int)
	found := registry.DetectInstalled(func(name string) (string, error) {
		probed[name]++
		if name == "workbee" || name == "claude-code-acp" {
			return "/usr/local/bin/" + name, nil
		}
		return "", errors.New("not found")
	})

	if len(found) != 2 || found[0].ID != "claude" || found[1].ID != "workbee" {
		t.Fatalf("DetectInstalled() = %+v, want claude then workbee", found)
	}
	for _, entry := range found {
		if !entry.Installed {
			t.Fatalf("entry %q is not marked installed", entry.ID)
		}
	}
	for _, name := range []string{"claude-agent-acp", "claude-code-acp", "workbee", "pi-acp"} {
		if probed[name] != 1 {
			t.Errorf("command %q probed %d times, want 1", name, probed[name])
		}
	}

	pi, err := registry.Lookup("pi")
	if err != nil {
		t.Fatalf("Lookup(pi) error: %v", err)
	}
	if pi.Installed {
		t.Fatal("pi.Installed = true, want false")
	}
	claude, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if !claude.Installed {
		t.Fatal("claude.Installed = false, want the probe result cached")
	}
	if got := registry.Search("", SearchOptions{InstalledOnly: true}); len(got) != 2 {
		t.Fatalf("Search(installedOnly) len = %d, want 2", len(got))
	}

	// A second probe clears stale results.
	if none := registry.DetectInstalled(neverFoundLookPath); len(none) != 0 {
		t.Fatalf("DetectInstalled(neverFound) = %+v, want no results", none)
	}
	if got := registry.Search("", SearchOptions{InstalledOnly: true}); len(got) != 0 {
		t.Fatalf("Search(installedOnly) after re-probe len = %d, want 0", len(got))
	}
}

func TestRegistryDetectInstalledDefaultLookPath(t *testing.T) {
	binDir := t.TempDir()
	writeFakeExecutable(t, binDir, "workbee")
	t.Setenv("PATH", binDir)

	registry := NewRegistry(
		RegistryEntry{ID: "workbee", DisplayName: "WorkBee", Command: "workbee", Args: []string{"acp"}},
		RegistryEntry{ID: "claude", DisplayName: "Claude Code", Command: "claude-agent-acp"},
	)
	found := registry.DetectInstalled(nil)
	if len(found) != 1 || found[0].ID != "workbee" {
		t.Fatalf("DetectInstalled(nil) = %+v, want only workbee", found)
	}
	if !found[0].Installed {
		t.Fatal("DetectInstalled(nil) did not mark workbee as installed")
	}
	claude, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if claude.Installed {
		t.Fatal("claude.Installed = true, want false")
	}
}

func TestRegistryCustomAgents(t *testing.T) {
	registry := DefaultRegistry()
	baseLen := registry.Len()

	invalid := []CustomAgentSpec{
		{Command: "agent"},
		{ID: "agent"},
		{ID: "   ", Command: "agent"},
		{ID: "bad id", Command: "agent"},
		{ID: "agent", Command: "   "},
		{ID: "agent", Command: "agent", Env: map[string]string{"  ": "1"}},
	}
	for _, spec := range invalid {
		if err := registry.RegisterCustom(spec); !errors.Is(err, ErrInvalidCustomAgent) {
			t.Fatalf("RegisterCustom(%+v) error = %v, want ErrInvalidCustomAgent", spec, err)
		}
	}
	if registry.Len() != baseLen {
		t.Fatalf("Len() = %d after rejected custom agents, want %d", registry.Len(), baseLen)
	}
	if customs := registry.ListCustom(); len(customs) != 0 {
		t.Fatalf("ListCustom() = %+v, want none", customs)
	}
	if err := registry.RemoveCustom("unknown-agent"); !errors.Is(err, ErrUnknownCustomAgent) {
		t.Fatalf("RemoveCustom(unknown) error = %v, want ErrUnknownCustomAgent", err)
	}

	spec := CustomAgentSpec{
		ID:          "my-agent",
		Description: "A local ACP agent",
		Command:     "/opt/acp/my-agent",
		Args:        []string{"--acp", "--stdio"},
		Env:         map[string]string{"MY_AGENT_TOKEN": "local"},
	}
	if err := registry.RegisterCustom(spec); err != nil {
		t.Fatalf("RegisterCustom(my-agent) error: %v", err)
	}
	if registry.Len() != baseLen+1 {
		t.Fatalf("Len() = %d, want %d", registry.Len(), baseLen+1)
	}
	entry, err := registry.Lookup("my-agent")
	if err != nil {
		t.Fatalf("Lookup(my-agent) error: %v", err)
	}
	if entry.Source != RegistrySourceCustom || entry.Category != RegistryCategoryCustom {
		t.Fatalf("custom entry = %+v, want custom source and category", entry)
	}
	if entry.DisplayName != "my-agent" {
		t.Fatalf("DisplayName = %q, want the id as fallback", entry.DisplayName)
	}
	if !slices.Equal(entry.Args, spec.Args) {
		t.Fatalf("Args = %v, want %v", entry.Args, spec.Args)
	}
	if !slices.Contains(entry.Tags, "custom") {
		t.Fatalf("Tags = %v, want a custom tag", entry.Tags)
	}
	if results := registry.Search("my-agent", SearchOptions{}); len(results) == 0 || results[0].ID != "my-agent" {
		t.Fatalf("Search(my-agent) = %+v, want the custom agent first", results)
	}

	customs := registry.ListCustom()
	if len(customs) != 1 || customs[0].ID != spec.ID {
		t.Fatalf("ListCustom() = %+v, want the registered spec", customs)
	}
	customs[0].Args[0] = "--mutated"
	customs[0].Env["MY_AGENT_TOKEN"] = "mutated"
	again := registry.ListCustom()
	if again[0].Args[0] != "--acp" || again[0].Env["MY_AGENT_TOKEN"] != "local" {
		t.Fatal("mutating a ListCustom() result leaked into the registry")
	}

	// A custom agent can override a bundled entry, and removing it restores the
	// bundled declaration.
	override := CustomAgentSpec{ID: "claude", DisplayName: "Claude Custom", Command: "/opt/acp/claude-custom", Args: []string{"acp"}}
	if err := registry.RegisterCustom(override); err != nil {
		t.Fatalf("RegisterCustom(claude) error: %v", err)
	}
	overridden, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if overridden.Command != "/opt/acp/claude-custom" || overridden.Source != RegistrySourceCustom {
		t.Fatalf("overridden claude = %+v, want the custom command", overridden)
	}
	if len(registry.ListCustom()) != 2 {
		t.Fatalf("ListCustom() len = %d, want 2", len(registry.ListCustom()))
	}
	// Registering the override twice keeps the original bundled entry restorable.
	if err := registry.RegisterCustom(override); err != nil {
		t.Fatalf("RegisterCustom(claude) second error: %v", err)
	}
	if err := registry.RemoveCustom("claude"); err != nil {
		t.Fatalf("RemoveCustom(claude) error: %v", err)
	}
	restored, err := registry.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) after removal error: %v", err)
	}
	if restored.Command != "claude-agent-acp" || restored.Source != RegistrySourceBuiltin {
		t.Fatalf("restored claude = %+v, want the bundled declaration", restored)
	}
	if restored.DisplayName != "Claude Code" {
		t.Fatalf("restored DisplayName = %q, want Claude Code", restored.DisplayName)
	}

	if err := registry.RemoveCustom("my-agent"); err != nil {
		t.Fatalf("RemoveCustom(my-agent) error: %v", err)
	}
	if _, err := registry.Lookup("my-agent"); !errors.Is(err, ErrUnknownRegistryEntry) {
		t.Fatalf("Lookup(my-agent) after removal error = %v, want ErrUnknownRegistryEntry", err)
	}
	if registry.Len() != baseLen {
		t.Fatalf("Len() = %d after removing custom agents, want %d", registry.Len(), baseLen)
	}
	if err := registry.RemoveCustom("my-agent"); !errors.Is(err, ErrUnknownCustomAgent) {
		t.Fatalf("RemoveCustom(my-agent) second error = %v, want ErrUnknownCustomAgent", err)
	}
}

func TestCustomAgentSpecValidate(t *testing.T) {
	valid := CustomAgentSpec{
		ID:                     "local-agent",
		DisplayName:            "Local Agent",
		Description:            "A local ACP agent",
		Command:                "/opt/acp/local-agent",
		Args:                   []string{"--acp"},
		Env:                    map[string]string{"LOCAL_AGENT_MODE": "stdio"},
		SupportsSessionLoad:    true,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: true,
		SupportsThoughtLevel:   true,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	caps := valid.ProviderCapabilities()
	if err := caps.Validate(); err != nil {
		t.Fatalf("ProviderCapabilities().Validate() error = %v, want nil", err)
	}
	if caps.ID != valid.ID || caps.DisplayName != valid.DisplayName || caps.Command != valid.Command {
		t.Fatalf("ProviderCapabilities() = %+v, want the spec identity", caps)
	}
	if !slices.Equal(caps.Args, valid.Args) {
		t.Fatalf("ProviderCapabilities() args = %v, want %v", caps.Args, valid.Args)
	}
	if !caps.SupportsSessionLoad || !caps.SupportsDynamicMCP || !caps.SupportsModelSelection || !caps.SupportsThoughtLevel {
		t.Fatalf("ProviderCapabilities() = %+v, want every capability flag carried over", caps)
	}

	fallback := CustomAgentSpec{ID: "anon-agent", Command: "anon-agent"}
	if got := fallback.ProviderCapabilities(); got.DisplayName != "anon-agent" {
		t.Fatalf("DisplayName = %q, want the id as fallback", got.DisplayName)
	}

	invalid := []struct {
		name string
		spec CustomAgentSpec
	}{
		{"missing id", CustomAgentSpec{Command: "agent"}},
		{"blank id", CustomAgentSpec{ID: "   ", Command: "agent"}},
		{"whitespace in id", CustomAgentSpec{ID: "local agent", Command: "agent"}},
		{"missing command", CustomAgentSpec{ID: "agent"}},
		{"blank command", CustomAgentSpec{ID: "agent", Command: "  "}},
		{"empty env key", CustomAgentSpec{ID: "agent", Command: "agent", Env: map[string]string{"  ": "1"}}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.spec.Validate(); !errors.Is(err, ErrInvalidCustomAgent) {
				t.Fatalf("Validate() error = %v, want ErrInvalidCustomAgent", err)
			}
		})
	}

	profile, err := valid.Profile(t.TempDir())
	if err != nil {
		t.Fatalf("Profile() error: %v", err)
	}
	if profile.ProviderID != valid.ID {
		t.Fatalf("profile providerId = %q, want %q", profile.ProviderID, valid.ID)
	}
	if profile.Env["LOCAL_AGENT_MODE"] != "stdio" {
		t.Fatalf("profile env = %v, want the spec environment", profile.Env)
	}
	profile.Env["LOCAL_AGENT_MODE"] = "mutated"
	if fresh, err := valid.Profile(t.TempDir()); err != nil || fresh.Env["LOCAL_AGENT_MODE"] != "stdio" {
		t.Fatalf("mutating a profile leaked into the spec: %v", fresh.Env)
	}
	if _, err := valid.Profile("  "); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("Profile(blank dir) error = %v, want ErrInvalidProfile", err)
	}
}

func TestRegistryEntryCustomSpec(t *testing.T) {
	registry := DefaultRegistry()
	entry, err := registry.Lookup("gemini")
	if err != nil {
		t.Fatalf("Lookup(gemini) error: %v", err)
	}
	spec := entry.CustomSpec()
	if err := spec.Validate(); err != nil {
		t.Fatalf("CustomSpec().Validate() error: %v", err)
	}
	if spec.ID != "gemini" || spec.Command != "gemini" || spec.DisplayName != "Gemini CLI" {
		t.Fatalf("CustomSpec() = %+v, want the catalog entry", spec)
	}
	if !slices.Equal(spec.Args, entry.Args) {
		t.Fatalf("CustomSpec() args = %v, want %v", spec.Args, entry.Args)
	}
	spec.Args[0] = "--mutated"
	if entry.Args[0] != "--acp" {
		t.Fatal("mutating the converted spec leaked into the catalog entry")
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	registry := DefaultRegistry()
	registry.DetectInstalled(func(name string) (string, error) {
		if name == "workbee" {
			return "/usr/local/bin/workbee", nil
		}
		return "", errors.New("not found")
	})
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			id := "custom-agent-" + string(rune('a'+worker))
			for i := 0; i < 25; i++ {
				_ = registry.Search("agent", SearchOptions{Limit: 5})
				_ = registry.Entries()
				_ = registry.Len()
				if err := registry.RegisterCustom(CustomAgentSpec{ID: id, Command: "acp-" + id}); err != nil {
					t.Errorf("RegisterCustom() error: %v", err)
					return
				}
				_ = registry.ListCustom()
				registry.DetectInstalled(alwaysFoundLookPath)
				if err := registry.RemoveCustom(id); err != nil {
					t.Errorf("RemoveCustom() error: %v", err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
}

func TestMatrixRegisterCustomAgent(t *testing.T) {
	matrix := DefaultMatrix()
	baseLen := matrix.Len()
	if baseLen != 9 {
		t.Fatalf("DefaultMatrix().Len() = %d, want 9", baseLen)
	}

	invalid := []CustomAgentSpec{
		{Command: "agent"},
		{ID: "agent"},
		{ID: "bad id", Command: "agent"},
		{ID: "agent", Command: "  "},
		{ID: "agent", Command: "agent", Env: map[string]string{"": "1"}},
	}
	for _, spec := range invalid {
		if err := matrix.RegisterCustom(spec); !errors.Is(err, ErrInvalidCustomAgent) {
			t.Fatalf("RegisterCustom(%+v) error = %v, want ErrInvalidCustomAgent", spec, err)
		}
	}
	if matrix.Len() != baseLen {
		t.Fatalf("Len() = %d after rejected custom agents, want %d", matrix.Len(), baseLen)
	}
	if err := matrix.RemoveCustom("nope"); !errors.Is(err, ErrUnknownCustomAgent) {
		t.Fatalf("RemoveCustom(nope) error = %v, want ErrUnknownCustomAgent", err)
	}

	spec := CustomAgentSpec{
		ID:                     "my-acp",
		Description:            "A local ACP agent",
		Command:                "/opt/acp/my-acp",
		Args:                   []string{"--acp"},
		Env:                    map[string]string{"MY_ACP_MODE": "1"},
		SupportsSessionLoad:    true,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: true,
		SupportsThoughtLevel:   false,
	}
	if err := matrix.RegisterCustom(spec); err != nil {
		t.Fatalf("RegisterCustom(my-acp) error: %v", err)
	}
	if matrix.Len() != baseLen+1 {
		t.Fatalf("Len() = %d, want %d", matrix.Len(), baseLen+1)
	}
	caps, err := matrix.Lookup("my-acp")
	if err != nil {
		t.Fatalf("Lookup(my-acp) error: %v", err)
	}
	if caps.DisplayName != "my-acp" {
		t.Fatalf("DisplayName = %q, want the id as fallback", caps.DisplayName)
	}
	if caps.Command != spec.Command || !slices.Equal(caps.Args, spec.Args) {
		t.Fatalf("capabilities = %+v, want command %q and args %v", caps, spec.Command, spec.Args)
	}
	if !caps.SupportsSessionLoad || !caps.SupportsDynamicMCP || !caps.SupportsModelSelection || caps.SupportsThoughtLevel {
		t.Fatalf("capability flags = %+v, want the spec values", caps)
	}
	// A custom agent relies on the provider independent default vocabulary.
	if kind, ok := caps.EventKind("tool_call"); !ok || kind != protocol.StreamEventToolCall {
		t.Fatalf("EventKind(tool_call) = (%q, %v), want the default vocabulary", kind, ok)
	}

	customs := matrix.ListCustom()
	if len(customs) != 1 || customs[0].ID != spec.ID {
		t.Fatalf("ListCustom() = %+v, want the registered spec", customs)
	}
	customs[0].Args[0] = "--mutated"
	customs[0].Env["MY_ACP_MODE"] = "mutated"
	again := matrix.ListCustom()
	if again[0].Args[0] != "--acp" || again[0].Env["MY_ACP_MODE"] != "1" {
		t.Fatal("mutating a ListCustom() result leaked into the matrix")
	}

	// A custom agent can override a standard provider, and removing it restores
	// the standard declaration.
	override := CustomAgentSpec{ID: "claude", DisplayName: "Claude Custom", Command: "/opt/acp/claude-custom", Args: []string{"acp"}}
	if err := matrix.RegisterCustom(override); err != nil {
		t.Fatalf("RegisterCustom(claude) error: %v", err)
	}
	overridden, err := matrix.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) error: %v", err)
	}
	if overridden.Command != "/opt/acp/claude-custom" || overridden.DisplayName != "Claude Custom" {
		t.Fatalf("overridden claude = %+v, want the custom declaration", overridden)
	}
	if matrix.Len() != baseLen+1 {
		t.Fatalf("Len() = %d after overriding claude, want %d", matrix.Len(), baseLen+1)
	}
	if err := matrix.RegisterCustom(override); err != nil {
		t.Fatalf("RegisterCustom(claude) second error: %v", err)
	}
	if err := matrix.RemoveCustom("claude"); err != nil {
		t.Fatalf("RemoveCustom(claude) error: %v", err)
	}
	restored, err := matrix.Lookup("claude")
	if err != nil {
		t.Fatalf("Lookup(claude) after removal error: %v", err)
	}
	if restored.Command != "claude-agent-acp" || restored.DisplayName != "Claude Code" {
		t.Fatalf("restored claude = %+v, want the standard declaration", restored)
	}
	if _, ok := restored.EventKind("tool_use"); !ok {
		t.Fatal("restored claude lost its streaming event map")
	}

	if err := matrix.RemoveCustom("my-acp"); err != nil {
		t.Fatalf("RemoveCustom(my-acp) error: %v", err)
	}
	if _, err := matrix.Lookup("my-acp"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("Lookup(my-acp) after removal error = %v, want ErrUnknownProvider", err)
	}
	if matrix.Len() != baseLen {
		t.Fatalf("Len() = %d after removing custom agents, want %d", matrix.Len(), baseLen)
	}
	if len(matrix.ListCustom()) != 0 {
		t.Fatalf("ListCustom() = %+v, want none", matrix.ListCustom())
	}
}

func TestMatrixCustomAgentConcurrentAccess(t *testing.T) {
	matrix := DefaultMatrix()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			id := "custom-" + string(rune('a'+worker))
			for i := 0; i < 25; i++ {
				if err := matrix.RegisterCustom(CustomAgentSpec{ID: id, Command: "acp-" + id}); err != nil {
					t.Errorf("RegisterCustom() error: %v", err)
					return
				}
				if _, err := matrix.Lookup(id); err != nil {
					t.Errorf("Lookup() error: %v", err)
					return
				}
				_ = matrix.ListCustom()
				if err := matrix.RemoveCustom(id); err != nil {
					t.Errorf("RemoveCustom() error: %v", err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
}

func TestCustomAgentStartsACPClient(t *testing.T) {
	spec := CustomAgentSpec{
		ID:                  "custom-mock",
		DisplayName:         "Custom Mock Agent",
		Command:             os.Args[0],
		Env:                 map[string]string{mockServerEnv: "1", mockLoadSessionEnv: "1"},
		SupportsSessionLoad: true,
	}
	profile, err := spec.Profile(t.TempDir())
	if err != nil {
		t.Fatalf("Profile() error: %v", err)
	}
	if profile.ProviderID != spec.ID {
		t.Fatalf("profile providerId = %q, want %q", profile.ProviderID, spec.ID)
	}
	if profile.Env[mockServerEnv] != "1" {
		t.Fatalf("profile env = %v, want the spec environment applied", profile.Env)
	}

	client, err := Start(t.Context(), spec.ProviderCapabilities(), profile, WithTempRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	result, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if !result.AgentCapabilities.LoadSession {
		t.Fatal("AgentCapabilities.LoadSession = false, want the mock session/load capability")
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if sessionID == "" {
		t.Fatal("NewSession() returned an empty session id")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
}

// officialACPRegistryPayload is a trimmed copy of the official ACP Registry v1
// document: an "agents" array carrying icon URLs and launch distributions.
const officialACPRegistryPayload = `{
	"version": "1.0.0",
	"agents": [
		{
			"id": "claude-acp",
			"name": "Claude Agent",
			"description": "Anthropic Claude Code over ACP.",
			"icon": "https://cdn.agentclientprotocol.com/registry/v1/latest/claude-acp.svg",
			"website": "https://claude.com/product/claude-code",
			"repository": "https://github.com/anthropics/claude-agent-acp",
			"distribution": {
				"npx": {"package": "@agentclientprotocol/claude-agent-acp@latest", "args": ["--experimental"], "env": {}}
			}
		},
		{
			"id": "goose",
			"name": "Goose",
			"description": "Block Goose local agent.",
			"icon": "goose.svg",
			"repository": "https://github.com/block/goose",
			"distribution": {
				"uvx": {"package": "goose-acp", "args": []},
				"binary": {
					"linux-x86_64": {"archive": "https://example.test/goose.tar.gz", "cmd": "./goose", "args": ["acp"]}
				}
			}
		},
		{
			"id": "no-launch",
			"name": "No Launch",
			"description": "Publishes no distribution at all.",
			"icon": "no-launch.svg"
		}
	]
}`

func TestDefaultRegistryEntriesCarryOfficialACPRegistryIcons(t *testing.T) {
	official := map[string]string{
		"amp":          "amp-acp.svg",
		"antigravity":  "antigravity-acp.svg",
		"claude":       "claude-acp.svg",
		"cline":        "cline.svg",
		"codex":        "codex-acp.svg",
		"cursor-agent": "cursor.svg",
		"gemini":       "gemini.svg",
		"goose":        "goose.svg",
		"kimi":         "kimi-code.svg",
		"kiro":         "kiro.svg",
		"opencode":     "opencode.svg",
		"pi":           "pi-acp.svg",
		"qwen":         "qwen-code.svg",
	}
	entries := DefaultRegistryEntries()
	for id, file := range official {
		entry, ok := findRegistryEntry(entries, id)
		if !ok {
			t.Fatalf("builtin entry %q is missing from DefaultRegistryEntries", id)
		}
		want := DefaultACPRegistryIconBaseURL + file
		if entry.Icon != want {
			t.Errorf("entry %q icon = %q, want %q", id, entry.Icon, want)
		}
		if !strings.HasPrefix(entry.Icon, "https://") {
			t.Errorf("entry %q icon %q is not an https URL", id, entry.Icon)
		}
	}

	for _, id := range []string{"omp", "openclaw", "workbee"} {
		entry, ok := findRegistryEntry(entries, id)
		if !ok {
			t.Fatalf("builtin entry %q is missing from DefaultRegistryEntries", id)
		}
		if entry.Icon != "" {
			t.Errorf("entry %q icon = %q, want empty: the official ACP Registry does not list it", id, entry.Icon)
		}
	}

	if !strings.HasPrefix(DefaultACPRegistryURL, "https://") || !strings.HasSuffix(DefaultACPRegistryURL, "/registry.json") {
		t.Errorf("DefaultACPRegistryURL = %q, want the official https registry document", DefaultACPRegistryURL)
	}
	if !strings.HasSuffix(DefaultACPRegistryIconBaseURL, "/") {
		t.Errorf("DefaultACPRegistryIconBaseURL = %q, want a directory prefix", DefaultACPRegistryIconBaseURL)
	}
}

func findRegistryEntry(entries []RegistryEntry, id string) (RegistryEntry, bool) {
	for _, entry := range entries {
		if entry.ID == id {
			return entry, true
		}
	}
	return RegistryEntry{}, false
}

func TestRegistryFetchRemoteOfficialACPRegistryPayload(t *testing.T) {
	registry := NewRegistry()
	server := newRegistryTestServer(t, http.StatusOK, officialACPRegistryPayload)

	merged, err := registry.FetchRemote(t.Context(), server.url(), server.client())
	if err != nil {
		t.Fatalf("FetchRemote() error: %v", err)
	}
	if len(merged) != 2 {
		t.Fatalf("FetchRemote() = %+v, want the two launchable official agents", merged)
	}

	claude, err := registry.Lookup("claude-acp")
	if err != nil {
		t.Fatalf("Lookup(claude-acp) error: %v", err)
	}
	if claude.DisplayName != "Claude Agent" {
		t.Errorf("claude-acp displayName = %q, want Claude Agent", claude.DisplayName)
	}
	if claude.Icon != "https://cdn.agentclientprotocol.com/registry/v1/latest/claude-acp.svg" {
		t.Errorf("claude-acp icon = %q, want the official CDN URL", claude.Icon)
	}
	if claude.Command != "npx" {
		t.Errorf("claude-acp command = %q, want npx", claude.Command)
	}
	if !slices.Equal(claude.Args, []string{"-y", "@agentclientprotocol/claude-agent-acp@latest", "--experimental"}) {
		t.Errorf("claude-acp args = %v, want the npx launch", claude.Args)
	}
	if claude.Homepage != "https://claude.com/product/claude-code" {
		t.Errorf("claude-acp homepage = %q, want its website", claude.Homepage)
	}
	if claude.Category != RegistryCategoryCommunity {
		t.Errorf("claude-acp category = %q, want %q", claude.Category, RegistryCategoryCommunity)
	}
	if claude.Source != RegistrySourceRemote {
		t.Errorf("claude-acp source = %q, want %q", claude.Source, RegistrySourceRemote)
	}

	goose, err := registry.Lookup("goose")
	if err != nil {
		t.Fatalf("Lookup(goose) error: %v", err)
	}
	if goose.Icon != DefaultACPRegistryIconBaseURL+"goose.svg" {
		t.Errorf("goose icon = %q, want the relative icon resolved against the CDN root", goose.Icon)
	}
	if goose.Homepage != "https://github.com/block/goose" {
		t.Errorf("goose homepage = %q, want its repository", goose.Homepage)
	}
	if goose.Command != "uvx" && goose.Command != "goose" {
		t.Errorf("goose command = %q, want the uvx or native binary launch", goose.Command)
	}

	if _, err := registry.Lookup("no-launch"); !errors.Is(err, ErrUnknownRegistryEntry) {
		t.Errorf("Lookup(no-launch) error = %v, want ErrUnknownRegistryEntry: an entry without a launch is dropped", err)
	}
}

func TestOfficialDistributionCommandArgs(t *testing.T) {
	distribution := officialDistribution{
		Npx: &officialPackage{Package: "amp-acp@latest", Args: []string{"--acp"}},
		Uvx: &officialPackage{Package: "goose-acp"},
		Binary: map[string]officialBinary{
			"darwin-aarch64": {Cmd: "./amp-acp", Args: []string{"--acp"}},
			"linux-x86_64":   {Cmd: "./amp-acp", Args: nil},
		},
	}

	command, args := distribution.commandArgs("darwin", "arm64")
	if command != "amp-acp" || !slices.Equal(args, []string{"--acp"}) {
		t.Errorf("commandArgs(darwin, arm64) = (%q, %v), want the native binary", command, args)
	}

	command, args = distribution.commandArgs("windows", "amd64")
	if command != "npx" || !slices.Equal(args, []string{"-y", "amp-acp@latest", "--acp"}) {
		t.Errorf("commandArgs(windows, amd64) = (%q, %v), want the npx launch", command, args)
	}

	packageOnly := officialDistribution{Uvx: &officialPackage{Package: "goose-acp", Args: []string{" "}}}
	command, args = packageOnly.commandArgs("darwin", "arm64")
	if command != "uvx" || !slices.Equal(args, []string{"goose-acp"}) {
		t.Errorf("commandArgs(uvx) = (%q, %v), want uvx goose-acp", command, args)
	}

	empty := officialDistribution{}
	if command, args := empty.commandArgs("linux", "amd64"); command != "" || args != nil {
		t.Errorf("commandArgs(empty) = (%q, %v), want no launch", command, args)
	}
}
