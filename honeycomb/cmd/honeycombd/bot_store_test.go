package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// testBotClock is a clock that does not move, so a stored bot carries the time
// the test expects.
func testBotClock() func() time.Time {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	return func() time.Time { return at }
}

// newTestBotStore opens a bot store in a fresh data directory.
func newTestBotStore(t *testing.T) (*botStore, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots(%q) error = %v", dir, err)
	}
	return store, dir
}

// TestBotStoreStartsWithNoBots proves a fresh data directory holds no bot at
// all: no built-in bot, no seeded domain, no file and no folder the daemon made
// on its own.
func TestBotStoreStartsWithNoBots(t *testing.T) {
	store, dir := newTestBotStore(t)
	bots := store.List(client.BotListParams{})
	if bots == nil {
		t.Fatal("List of a fresh data directory = nil, want an empty slice")
	}
	if len(bots) != 0 {
		t.Fatalf("List of a fresh data directory = %+v, want no bot", bots)
	}
	if _, err := os.Stat(filepath.Join(dir, "bots.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bots.json after opening a fresh data directory = %v, want it not to exist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the bots folder after opening a fresh data directory = %v, want it not to exist", err)
	}
	// A data directory that was never written holds no bot for any filter.
	for _, filter := range []client.BotListParams{
		{Domain: "work"},
		{Kind: client.BotKindNative},
		{Enabled: new(bool)},
	} {
		if got := store.List(filter); len(got) != 0 {
			t.Fatalf("List(%+v) of a fresh data directory = %+v, want no bot", filter, got)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q) error = %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("a fresh data directory holds %v, want nothing", entries)
	}
}

// TestBotStoreCreateGetAndPersist proves a bot the person designed is stored
// with every field it carried, is read back, and survives a restart of the
// daemon that wrote it.
func TestBotStoreCreateGetAndPersist(t *testing.T) {
	store, dir := newTestBotStore(t)
	created, err := store.Create(client.BotCreateParams{
		Name:         "  Ledger  ",
		Description:  " keeps the books ",
		Avatar:       "🧾",
		Domain:       "work",
		SystemPrompt: "you keep the books",
		Agent:        "opencode",
		Account:      "acc-1",
		Options:      map[string]string{"model": "fast"},
	})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	if !strings.HasPrefix(created.ID, botIDPrefix) || !validBotID(created.ID) {
		t.Fatalf("the id of a minted bot = %q, want a %q prefix and a valid id", created.ID, botIDPrefix)
	}
	if created.Kind != client.BotKindNative {
		t.Errorf("Kind of a created bot = %q, want %q", created.Kind, client.BotKindNative)
	}
	if created.Name != "Ledger" || created.Description != "keeps the books" || created.Domain != "work" {
		t.Errorf("the texts of a created bot = %+v, want them trimmed", created)
	}
	if !created.Enabled {
		t.Error("a bot created without an answer about Enabled = disabled, want it enabled")
	}
	if created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Errorf("the times of a created bot = %v and %v, want the same stored time", created.CreatedAt, created.UpdatedAt)
	}
	// A bot with no domain and no options is an ordinary bot.
	plain, err := store.Create(client.BotCreateParams{Name: "Plain", Enabled: new(bool)})
	if err != nil {
		t.Fatalf("Create of a bot without a domain error = %v", err)
	}
	if plain.Domain != "" {
		t.Errorf("Domain of a bot created without one = %q, want it empty", plain.Domain)
	}
	if plain.Enabled {
		t.Error("a bot created with Enabled false = enabled, want it disabled")
	}
	if plain.ID == created.ID {
		t.Fatalf("two created bots share the id %q", plain.ID)
	}

	found, err := store.Get(created.ID)
	if err != nil {
		t.Fatalf("Get(%q) error = %v", created.ID, err)
	}
	if found.Name != created.Name || found.SystemPrompt != "you keep the books" || found.Options["model"] != "fast" {
		t.Fatalf("Get(%q) = %+v, want the stored bot", created.ID, found)
	}
	// A caller that changes what it was given does not change the store.
	found.Options["model"] = "changed"
	if again, err := store.Get(created.ID); err != nil || again.Options["model"] != "fast" {
		t.Fatalf("the options of the store after a caller changed its copy = %+v, %v", again.Options, err)
	}

	// A restart reads what the earlier daemon wrote.
	reopened, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots after a restart error = %v", err)
	}
	bots := reopened.List(client.BotListParams{})
	if len(bots) != 2 {
		t.Fatalf("List after a restart = %+v, want the two stored bots", bots)
	}
	if bots[0].ID != created.ID || bots[1].ID != plain.ID {
		t.Fatalf("List after a restart = %q and %q, want %q and %q", bots[0].ID, bots[1].ID, created.ID, plain.ID)
	}
	if bots[0].Name != "Ledger" || bots[0].Agent != "opencode" || bots[0].Account != "acc-1" || bots[0].Domain != "work" {
		t.Errorf("the bot read back after a restart = %+v, want the stored one", bots[0])
	}
	if !bots[0].Enabled || bots[1].Enabled {
		t.Errorf("the enabled flags after a restart = %v and %v, want true and false", bots[0].Enabled, bots[1].Enabled)
	}
	if !bots[0].CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt after a restart = %v, want %v", bots[0].CreatedAt, created.CreatedAt)
	}
}

// TestBotStoreCreateRefusesWhatItCannotStore proves a bot without a name, with a
// name another bot carries, or with an id the store will not use is refused, and
// that a refusal leaves nothing behind.
func TestBotStoreCreateRefusesWhatItCannotStore(t *testing.T) {
	store, dir := newTestBotStore(t)
	for _, name := range []string{"", "   ", "\t\n"} {
		if _, err := store.Create(client.BotCreateParams{Name: name}); err == nil {
			t.Fatalf("Create with the name %q succeeded, want it refused", name)
		}
	}
	if _, err := store.Create(client.BotCreateParams{Name: "Long", SystemPrompt: strings.Repeat("x", maxBotTextBytes+1)}); err == nil {
		t.Fatal("Create with a prompt longer than the limit succeeded, want it refused")
	}
	if _, err := store.Create(client.BotCreateParams{Name: strings.Repeat("n", maxBotNameBytes+1)}); err == nil {
		t.Fatal("Create with a name longer than the limit succeeded, want it refused")
	}
	if _, err := os.Stat(filepath.Join(dir, "bots.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bots.json after only refused creations = %v, want it not to exist", err)
	}

	picked, err := store.Create(client.BotCreateParams{ID: "My_Bot-1", Name: "Picked"})
	if err != nil {
		t.Fatalf("Create with an id the caller picked error = %v", err)
	}
	if picked.ID != "My_Bot-1" {
		t.Fatalf("the id of a bot the caller named = %q, want %q", picked.ID, "My_Bot-1")
	}
	if _, err := store.Create(client.BotCreateParams{ID: "My_Bot-1", Name: "Twice"}); !errors.Is(err, errBotExists) {
		t.Fatalf("Create with an id another bot carries error = %v, want %v", err, errBotExists)
	}
	for _, id := range badBotIDs() {
		if id == "" {
			// An empty id is the one Create reads as a request for an id of the
			// daemon's own, which the other tests cover; every other id below is
			// refused, never trimmed and never minted over.
			continue
		}
		if _, err := store.Create(client.BotCreateParams{ID: id, Name: "Bad"}); !errors.Is(err, errInvalidBotID) {
			t.Fatalf("Create with the id %q error = %v, want %v", id, err, errInvalidBotID)
		}
	}
	if bots := store.List(client.BotListParams{}); len(bots) != 1 {
		t.Fatalf("List after the refused creations = %+v, want the one stored bot", bots)
	}
}

// TestBotStoreUpdateFollowsPointerSemantics proves bot.update leaves a field it
// does not send untouched, clears a field it sends empty, refuses a name it
// clears, and keeps what it changed across a restart.
func TestBotStoreUpdateFollowsPointerSemantics(t *testing.T) {
	store, dir := newTestBotStore(t)
	created, err := store.Create(client.BotCreateParams{
		Name:         "Ledger",
		Description:  "keeps the books",
		Avatar:       "🧾",
		Domain:       "work",
		SystemPrompt: "you keep the books",
		Agent:        "opencode",
		Account:      "acc-1",
		Options:      map[string]string{"model": "fast"},
	})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	text := func(value string) *string { return &value }

	// Nothing sent changes nothing.
	unchanged, err := store.Update(client.BotUpdateParams{ID: created.ID})
	if err != nil {
		t.Fatalf("Update without a field error = %v", err)
	}
	if unchanged.Name != created.Name || unchanged.Domain != created.Domain || unchanged.Options["model"] != "fast" {
		t.Fatalf("Update without a field = %+v, want the stored bot", unchanged)
	}

	// A pointer to the empty string clears the field it names.
	cleared, err := store.Update(client.BotUpdateParams{
		ID:          created.ID,
		Description: text(""),
		Avatar:      text("   "),
		Domain:      text(""),
		Account:     text(""),
	})
	if err != nil {
		t.Fatalf("Update clearing fields error = %v", err)
	}
	if cleared.Description != "" || cleared.Avatar != "" || cleared.Domain != "" || cleared.Account != "" {
		t.Fatalf("Update with empty pointers = %+v, want the fields cleared", cleared)
	}
	if cleared.Name != "Ledger" || cleared.SystemPrompt != "you keep the books" || cleared.Agent != "opencode" {
		t.Fatalf("Update clearing other fields changed = %+v, want the rest untouched", cleared)
	}
	if cleared.Options["model"] != "fast" {
		t.Fatalf("Options after an update that sent none = %+v, want them untouched", cleared.Options)
	}

	// A field sent with a value replaces what was stored, and an empty map
	// clears the picked options.
	disabled := false
	changed, err := store.Update(client.BotUpdateParams{
		ID:           created.ID,
		Name:         text(" Ledger Two "),
		Domain:       text("life"),
		Agent:        text("claude"),
		Enabled:      &disabled,
		Options:      map[string]string{},
		SystemPrompt: text("you keep the books, twice"),
	})
	if err != nil {
		t.Fatalf("Update error = %v", err)
	}
	if changed.Name != "Ledger Two" || changed.Domain != "life" || changed.Agent != "claude" {
		t.Fatalf("Update with values = %+v, want them stored", changed)
	}
	if changed.Enabled {
		t.Error("Update with Enabled false = enabled, want it disabled")
	}
	if len(changed.Options) != 0 {
		t.Fatalf("Options after an update that sent an empty map = %+v, want none", changed.Options)
	}
	if !changed.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt after an update = %v, want %v", changed.CreatedAt, created.CreatedAt)
	}
	if !changed.UpdatedAt.Equal(created.UpdatedAt) {
		t.Errorf("UpdatedAt after an update = %v, want the time of the store", changed.UpdatedAt)
	}

	// A bot without a name is not one the person could find again.
	if _, err := store.Update(client.BotUpdateParams{ID: created.ID, Name: text("  ")}); err == nil {
		t.Fatal("Update clearing the name succeeded, want it refused")
	}
	if _, err := store.Update(client.BotUpdateParams{ID: "bot-missing", Name: text("Ghost")}); !errors.Is(err, errBotNotFound) {
		t.Fatalf("Update of an unknown bot error = %v, want %v", err, errBotNotFound)
	}
	for _, id := range badBotIDs() {
		if _, err := store.Update(client.BotUpdateParams{ID: id, Name: text("Bad")}); !errors.Is(err, errInvalidBotID) {
			t.Fatalf("Update with the id %q error = %v, want %v", id, err, errInvalidBotID)
		}
	}

	// The changed bot is what a restarted daemon reads.
	reopened, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots after a restart error = %v", err)
	}
	read, err := reopened.Get(created.ID)
	if err != nil {
		t.Fatalf("Get after a restart error = %v", err)
	}
	if read.Name != "Ledger Two" || read.Domain != "life" || read.Agent != "claude" || read.Enabled {
		t.Fatalf("the bot read back after a restart = %+v, want the updated one", read)
	}
}

// TestBotStoreListFilters proves a filter narrows the answer the way bot.list
// does and that every bot of this store is a native one.
func TestBotStoreListFilters(t *testing.T) {
	store, _ := newTestBotStore(t)
	work, err := store.Create(client.BotCreateParams{Name: "Work", Domain: "work"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	quiet, err := store.Create(client.BotCreateParams{Name: "Quiet", Domain: "work", Enabled: new(bool)})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	none, err := store.Create(client.BotCreateParams{Name: "None"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	enabled := true
	disabled := false
	cases := []struct {
		name   string
		filter client.BotListParams
		want   []string
	}{
		{"everything", client.BotListParams{}, []string{work.ID, quiet.ID, none.ID}},
		{"one domain", client.BotListParams{Domain: "work"}, []string{work.ID, quiet.ID}},
		{"a domain no bot carries", client.BotListParams{Domain: "home"}, nil},
		{"native", client.BotListParams{Kind: client.BotKindNative}, []string{work.ID, quiet.ID, none.ID}},
		{"an adapter", client.BotListParams{Kind: client.BotKindAdapter}, nil},
		{"enabled", client.BotListParams{Enabled: &enabled}, []string{work.ID, none.ID}},
		{"disabled", client.BotListParams{Enabled: &disabled}, []string{quiet.ID}},
		{"domain and enabled", client.BotListParams{Domain: "work", Enabled: &enabled}, []string{work.ID}},
	}
	for _, testCase := range cases {
		got := store.List(testCase.filter)
		ids := make([]string, 0, len(got))
		for _, bot := range got {
			ids = append(ids, bot.ID)
		}
		if strings.Join(ids, ",") != strings.Join(testCase.want, ",") {
			t.Errorf("List(%+v) = %v, want %v", testCase.filter, ids, testCase.want)
		}
	}
}

// TestBotStoreWorkspaceAndDeleteCleanup proves a bot works in a folder of its
// own below the data directory, that the folder is made for a stored bot alone,
// and that deleting the bot takes the folder with it without touching another.
func TestBotStoreWorkspaceAndDeleteCleanup(t *testing.T) {
	store, dir := newTestBotStore(t)
	kept, err := store.Create(client.BotCreateParams{Name: "Kept"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	doomed, err := store.Create(client.BotCreateParams{Name: "Doomed"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	workspace, err := store.EnsureWorkspace(doomed.ID)
	if err != nil {
		t.Fatalf("EnsureWorkspace(%q) error = %v", doomed.ID, err)
	}
	want := filepath.Join(dir, "bots", doomed.ID, "workspace")
	if workspace != want {
		t.Fatalf("EnsureWorkspace(%q) = %q, want %q", doomed.ID, workspace, want)
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		t.Fatalf("the workspace after EnsureWorkspace = %v, %v, want a folder", info, err)
	}
	// Asking twice is not an error and keeps what the bot already wrote.
	note := filepath.Join(workspace, "note.txt")
	if err := os.WriteFile(note, []byte("kept while the bot lives"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", note, err)
	}
	if again, err := store.EnsureWorkspace(doomed.ID); err != nil || again != workspace {
		t.Fatalf("EnsureWorkspace twice = %q, %v, want %q", again, err, workspace)
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("the file a bot wrote before EnsureWorkspace was called again = %v, want it kept", err)
	}
	keptWorkspace, err := store.EnsureWorkspace(kept.ID)
	if err != nil {
		t.Fatalf("EnsureWorkspace(%q) error = %v", kept.ID, err)
	}

	// The folder of a bot that is not stored is never made.
	unknown := filepath.Join(dir, "bots", "bot-unknown")
	if _, err := store.EnsureWorkspace("bot-unknown"); !errors.Is(err, errBotNotFound) {
		t.Fatalf("EnsureWorkspace of a bot that is not stored error = %v, want %v", err, errBotNotFound)
	}
	if _, err := os.Stat(unknown); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder of a bot that is not stored = %v, want it not to exist", err)
	}

	// Deleting the bot removes the bot and its folder, workspace included.
	removed, err := store.Delete(doomed.ID)
	if err != nil {
		t.Fatalf("Delete(%q) error = %v", doomed.ID, err)
	}
	if removed.ID != doomed.ID {
		t.Fatalf("Delete(%q) = %+v, want the removed bot", doomed.ID, removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "bots", doomed.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder of a deleted bot = %v, want it gone", err)
	}
	if _, err := store.Get(doomed.ID); !errors.Is(err, errBotNotFound) {
		t.Fatalf("Get of a deleted bot error = %v, want %v", err, errBotNotFound)
	}
	if _, err := store.Delete(doomed.ID); !errors.Is(err, errBotNotFound) {
		t.Fatalf("Delete of a bot that is already gone error = %v, want %v", err, errBotNotFound)
	}
	// The other bot keeps its bot, its folder and what it wrote.
	if _, err := os.Stat(keptWorkspace); err != nil {
		t.Fatalf("the workspace of another bot after a delete = %v, want it kept", err)
	}
	if _, err := store.Get(kept.ID); err != nil {
		t.Fatalf("Get of another bot after a delete error = %v", err)
	}
	// A restarted daemon reads the list without the deleted bot.
	reopened, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots after a restart error = %v", err)
	}
	if bots := reopened.List(client.BotListParams{}); len(bots) != 1 || bots[0].ID != kept.ID {
		t.Fatalf("List after a delete and a restart = %+v, want the kept bot alone", bots)
	}

	// RemoveBotDir removes the folder of a bot without touching the bot itself,
	// and reports a folder that is already gone as nothing to do.
	if err := store.RemoveBotDir(kept.ID); err != nil {
		t.Fatalf("RemoveBotDir(%q) error = %v", kept.ID, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bots", kept.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder after RemoveBotDir = %v, want it gone", err)
	}
	if err := store.RemoveBotDir(kept.ID); err != nil {
		t.Fatalf("RemoveBotDir of a folder that is gone error = %v, want no error", err)
	}
	if _, err := store.Get(kept.ID); err != nil {
		t.Fatalf("Get after RemoveBotDir error = %v, want the bot to stay", err)
	}
}

// badBotIDs are the identifiers a bot may not carry: one that would name
// something outside the bots folder, and one that is not an identifier at all.
func badBotIDs() []string {
	return []string{
		"",
		" ",
		".",
		"..",
		"../escaped",
		"../..",
		"a/b",
		"a\\b",
		"bots/../escaped",
		"/absolute",
		"C:\\escaped",
		"bot-1/../../escaped",
		"bot-1 ",
		" bot-1",
		"bot-1\n",
		"bot\x001",
		"-leading",
		"_leading",
		"bot.1",
		"bot 1",
		"bøt",
		strings.Repeat("a", maxBotIDLength+1),
	}
}

// TestBotStoreRefusesPathTraversalIDs proves no identifier can name a folder
// outside the bots folder of the data directory, whichever call carries it, and
// that nothing outside that folder is touched by a refusal.
func TestBotStoreRefusesPathTraversalIDs(t *testing.T) {
	store, dir := newTestBotStore(t)
	inside, err := store.Create(client.BotCreateParams{Name: "Inside"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	// A folder beside the bots folder stands for everything a traversal would
	// reach: it has to survive every call below.
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", outside, err)
	}
	sentinel := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", sentinel, err)
	}

	for _, id := range badBotIDs() {
		if _, err := store.Get(id); !errors.Is(err, errInvalidBotID) {
			t.Errorf("Get(%q) error = %v, want %v", id, err, errInvalidBotID)
		}
		if _, err := store.EnsureWorkspace(id); !errors.Is(err, errInvalidBotID) {
			t.Errorf("EnsureWorkspace(%q) error = %v, want %v", id, err, errInvalidBotID)
		}
		if err := store.RemoveBotDir(id); !errors.Is(err, errInvalidBotID) {
			t.Errorf("RemoveBotDir(%q) error = %v, want %v", id, err, errInvalidBotID)
		}
		if _, err := store.Delete(id); !errors.Is(err, errInvalidBotID) {
			t.Errorf("Delete(%q) error = %v, want %v", id, err, errInvalidBotID)
		}
		if id == "" {
			// An empty id asks Create for an id of the daemon's own and it mints
			// one, so it is the one id of this list that is not refused; a blank
			// one is refused like the rest.
			continue
		}
		if _, err := store.Create(client.BotCreateParams{ID: id, Name: "Bad"}); !errors.Is(err, errInvalidBotID) {
			t.Errorf("Create with the id %q error = %v, want %v", id, err, errInvalidBotID)
		}
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("the file beside the bots folder after the refused ids = %v, want it kept", err)
	}
	if _, err := store.Get(inside.ID); err != nil {
		t.Fatalf("Get of the stored bot after the refused ids error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "bots"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir of the bots folder error = %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != inside.ID {
			t.Fatalf("the bots folder holds %q, want only %q", entry.Name(), inside.ID)
		}
	}
}

// TestBotStoreRefusesAFolderItDidNotMake proves a link or a file in the place of
// a bot folder is reported instead of followed, so a removal never reaches
// outside the data directory.
func TestBotStoreRefusesAFolderItDidNotMake(t *testing.T) {
	store, dir := newTestBotStore(t)
	bot, err := store.Create(client.BotCreateParams{Name: "Bot"})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	botDir := filepath.Join(dir, "bots", bot.ID)
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", outside, err)
	}
	sentinel := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", sentinel, err)
	}

	// A file where the folder of the bot belongs is refused, not replaced. The
	// bots folder is made first: creating a bot never makes one, so this is the
	// one thing that stands in the place of the folder of the bot.
	if err := os.MkdirAll(filepath.Join(dir, "bots"), 0o700); err != nil {
		t.Fatalf("MkdirAll of the bots folder error = %v", err)
	}
	if err := os.WriteFile(botDir, []byte("not a folder"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", botDir, err)
	}
	if _, err := store.EnsureWorkspace(bot.ID); err == nil {
		t.Fatal("EnsureWorkspace over a file succeeded, want it refused")
	}
	if err := store.RemoveBotDir(bot.ID); err == nil {
		t.Fatal("RemoveBotDir over a file succeeded, want it refused")
	}
	if _, err := os.Stat(botDir); err != nil {
		t.Fatalf("the file in the place of the bot folder = %v, want it kept for a person to remove", err)
	}
	if err := os.Remove(botDir); err != nil {
		t.Fatalf("Remove(%q) error = %v", botDir, err)
	}

	// A link where the folder of the bot belongs is refused as well, and what it
	// leads to is never touched.
	if err := os.Symlink(outside, botDir); err != nil {
		t.Skipf("this file system makes no link: %v", err)
	}
	if _, err := store.EnsureWorkspace(bot.ID); err == nil {
		t.Fatal("EnsureWorkspace over a link succeeded, want it refused")
	}
	if err := store.RemoveBotDir(bot.ID); err == nil {
		t.Fatal("RemoveBotDir over a link succeeded, want it refused")
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("the file a link led to after RemoveBotDir = %v, want it kept", err)
	}
	if _, err := os.Lstat(botDir); err != nil {
		t.Fatalf("the link in the place of the bot folder = %v, want it left for a person to remove", err)
	}
}

// TestBotStoreReportsADamagedList proves a list this daemon would not have
// written is reported instead of taken for a first start, so no bot is dropped
// without a word.
func TestBotStoreReportsADamagedList(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bots.json")
	for _, raw := range []string{
		"",
		"{",
		"null",
		`{"bots":[{"id":"../escaped","name":"Bad"}]}`,
		`{"bots":[{"id":"bot-1","name":"Twice"},{"id":"bot-1","name":"Twice"}]}`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) error = %v", path, err)
		}
		if store, err := openBots(dir, testBotClock()); err == nil {
			t.Fatalf("openBots over the list %q = %+v, want it reported", raw, store)
		}
	}
	// A list this daemon wrote reads back, and a bot it holds keeps its id.
	if err := os.WriteFile(path, []byte(`{"bots":[{"id":"bot-1","name":"Kept","kind":"native","enabled":true}]}`), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
	store, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots over a stored list error = %v", err)
	}
	if bots := store.List(client.BotListParams{}); len(bots) != 1 || bots[0].ID != "bot-1" || bots[0].Name != "Kept" {
		t.Fatalf("List over a stored list = %+v, want the stored bot", bots)
	}
}

// TestBotStoreConcurrentReadsAndWrites proves many callers may read and change
// the store at once: every bot is stored once, the list on disk decodes, and no
// write leaves a temporary file behind.
func TestBotStoreConcurrentReadsAndWrites(t *testing.T) {
	store, dir := newTestBotStore(t)
	const writers = 12
	const readers = 8
	const rounds = 6

	var wg sync.WaitGroup
	ids := make([][]string, writers)
	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			made := make([]string, 0, rounds)
			for round := 0; round < rounds; round++ {
				created, err := store.Create(client.BotCreateParams{
					Name: fmt.Sprintf("Bot %d-%d", writer, round),
				})
				if err != nil {
					t.Errorf("Create in goroutine %d error = %v", writer, err)
					return
				}
				made = append(made, created.ID)
			}
			ids[writer] = made
		}(writer)
	}
	for reader := 0; reader < readers; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				for _, bot := range store.List(client.BotListParams{}) {
					if _, err := store.Get(bot.ID); err != nil && !errors.Is(err, errBotNotFound) {
						t.Errorf("Get(%q) error = %v", bot.ID, err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()

	seen := map[string]struct{}{}
	for _, made := range ids {
		for _, id := range made {
			if _, duplicate := seen[id]; duplicate {
				t.Fatalf("two created bots share the id %q", id)
			}
			seen[id] = struct{}{}
		}
	}
	bots := store.List(client.BotListParams{})
	if len(bots) != writers*rounds {
		t.Fatalf("List after %d concurrent creations = %d bots, want %d", writers*rounds, len(bots), writers*rounds)
	}

	// Every bot is on disk, and the list is one file with no temporary beside it.
	reopened, err := openBots(dir, testBotClock())
	if err != nil {
		t.Fatalf("openBots after the concurrent writes error = %v", err)
	}
	if got := len(reopened.List(client.BotListParams{})); got != writers*rounds {
		t.Fatalf("List after a restart = %d bots, want %d", got, writers*rounds)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q) error = %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("the data directory holds the temporary file %q after the writes", entry.Name())
		}
	}

	// Changing and deleting the same bots at once leaves what the calls that
	// answered asked for.
	var updates sync.WaitGroup
	for _, bot := range bots {
		updates.Add(1)
		go func(id string) {
			defer updates.Done()
			domain := "work"
			if _, err := store.Update(client.BotUpdateParams{ID: id, Domain: &domain}); err != nil {
				t.Errorf("Update(%q) error = %v", id, err)
			}
		}(bot.ID)
	}
	updates.Wait()
	if got := store.List(client.BotListParams{Domain: "work"}); len(got) != len(bots) {
		t.Fatalf("List of the bots that were changed at once = %d, want %d", len(got), len(bots))
	}
	var deletes sync.WaitGroup
	for _, bot := range bots {
		deletes.Add(1)
		go func(id string) {
			defer deletes.Done()
			if _, err := store.Delete(id); err != nil {
				t.Errorf("Delete(%q) error = %v", id, err)
			}
		}(bot.ID)
	}
	deletes.Wait()
	if got := store.List(client.BotListParams{}); len(got) != 0 {
		t.Fatalf("List after deleting every bot at once = %+v, want no bot", got)
	}
	if _, err := openBots(dir, testBotClock()); err != nil {
		t.Fatalf("openBots after deleting every bot error = %v", err)
	}
}
