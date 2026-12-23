package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

// paletteFixture builds a palette with built-in style commands.
func paletteFixture(t *testing.T) *Palette {
	t.Helper()
	palette := NewPalette()
	commands := []Command{
		{ID: "stage.hexMap", Title: "Show Hex Map", Category: "Stage"},
		{ID: "stage.kanban", Title: "Show Kanban Board", Category: "Stage"},
		{ID: "surface.terminal", Title: "Open Terminal Surface", Category: "Surfaces"},
		{ID: "surface.browser", Title: "Open Browser Surface", Category: "Surfaces"},
		{ID: "theme.select.midnight-plum-dark", Title: "Theme: Midnight Plum Dark", Category: "Appearance"},
		{ID: "plugin:board-notes:notes.open", Title: "Open Board Notes", Category: "Plugins", PluginID: "board-notes"},
	}
	for _, command := range commands {
		if err := palette.Register(command); err != nil {
			t.Fatalf("register %q: %v", command.ID, err)
		}
	}
	return palette
}

func TestPaletteRegisterRejectsInvalidCommands(t *testing.T) {
	palette := NewPalette()
	table := []struct {
		name     string
		commands []Command
		wantErr  error
	}{
		{name: "missing id", commands: []Command{{Title: "No id"}}, wantErr: ErrInvalidCommand},
		{name: "missing title", commands: []Command{{ID: "no-title"}}, wantErr: ErrInvalidCommand},
		{name: "duplicate id", commands: []Command{{ID: "dup", Title: "First"}, {ID: "dup", Title: "Second"}}, wantErr: ErrDuplicateCommand},
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			index := NewPalette()
			var err error
			for _, command := range tc.commands {
				err = index.Register(command)
				if err != nil {
					break
				}
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Register returned %v, want %v", err, tc.wantErr)
			}
		})
	}
	if palette.Len() != 0 {
		t.Fatalf("a rejected registration must not enter the index, got %d", palette.Len())
	}
}

func TestPaletteSearchRanksTheBestMatchFirst(t *testing.T) {
	palette := paletteFixture(t)
	table := []struct {
		query string
		want  string
	}{
		{query: "kb", want: "stage.kanban"},
		{query: "kanban", want: "stage.kanban"},
		{query: "term", want: "surface.terminal"},
		{query: "open board", want: "plugin:board-notes:notes.open"},
		{query: "midnight", want: "theme.select.midnight-plum-dark"},
	}
	for _, tc := range table {
		t.Run(tc.query, func(t *testing.T) {
			matches := palette.Search(tc.query, 10)
			if len(matches) == 0 {
				t.Fatalf("query %q returned no matches", tc.query)
			}
			if matches[0].Command.ID != tc.want {
				t.Fatalf("query %q ranked %q first, want %q", tc.query, matches[0].Command.ID, tc.want)
			}
			for i := 1; i < len(matches); i++ {
				if matches[i-1].Score < matches[i].Score {
					t.Fatalf("query %q returned unsorted scores: %d < %d", tc.query, matches[i-1].Score, matches[i].Score)
				}
			}
		})
	}
	if matches := palette.Search("zzzz-not-there", 10); len(matches) != 0 {
		t.Fatalf("a query with no subsequence must return nothing, got %d", len(matches))
	}
}

func TestPaletteEmptyQueryReturnsCommandsInOrder(t *testing.T) {
	palette := paletteFixture(t)
	matches := palette.Search("   ", 3)
	if len(matches) != 3 {
		t.Fatalf("empty query returned %d matches, want the limit of 3", len(matches))
	}
	if matches[0].Command.ID != "stage.hexMap" || matches[1].Command.ID != "stage.kanban" || matches[2].Command.ID != "surface.terminal" {
		t.Fatalf("empty query must keep registration order, got %q, %q, %q",
			matches[0].Command.ID, matches[1].Command.ID, matches[2].Command.ID)
	}
	if all := palette.Search("", 0); len(all) != 6 {
		t.Fatalf("limit 0 must fall back to the default limit, got %d", len(all))
	}
}

func TestPaletteSearchStaysUnderFiveMilliseconds(t *testing.T) {
	palette := NewPalette()
	const total = 1000
	for i := 0; i < total; i++ {
		command := Command{
			ID:       fmt.Sprintf("plugin:automation:step-%04d", i),
			Title:    fmt.Sprintf("Run Automation Step %d", i),
			Category: "Automation",
		}
		if err := palette.Register(command); err != nil {
			t.Fatalf("register command %d: %v", i, err)
		}
	}
	if palette.Len() != total {
		t.Fatalf("index holds %d commands, want %d", palette.Len(), total)
	}
	queries := []string{"ras", "run step", "automation 999", "step 420", "s9", "no-such-command"}
	// Warm the index once so the measurement covers the steady state filtering
	// cost rather than the first-pass allocation of the match buffer.
	for _, query := range queries {
		matches := palette.Search(query, 20)
		if query != "no-such-command" && len(matches) == 0 {
			t.Fatalf("query %q must match at least one command", query)
		}
	}
	// Measure batches instead of single calls and keep the fastest batch: the
	// clock on Windows advances on clock interrupts, and a shared runner can be
	// preempted mid-call, so single-call timings pick up scheduling noise that
	// says nothing about the filtering cost itself. The 5ms budget per query
	// is unchanged.
	const iterations = 100
	const batches = 3
	var slowestAverage time.Duration
	for _, query := range queries {
		best := time.Duration(0)
		for b := 0; b < batches; b++ {
			start := time.Now()
			for i := 0; i < iterations; i++ {
				palette.Search(query, 20)
			}
			elapsed := time.Since(start)
			if best == 0 || elapsed < best {
				best = elapsed
			}
		}
		average := best / iterations
		if average > slowestAverage {
			slowestAverage = average
		}
		if budget := paletteSearchBudget(); average > budget {
			t.Fatalf("query %q averaged %v over %d filtered runs, want under %v", query, average, iterations, budget)
		}
	}
	t.Logf("filtering %d commands stayed under the %v budget; slowest per-query average across %d filtered runs was %v", total, paletteSearchBudget(), iterations, slowestAverage)
}

func BenchmarkPaletteSearch1000Commands(b *testing.B) {
	palette := NewPalette()
	for i := 0; i < 1000; i++ {
		command := Command{
			ID:       fmt.Sprintf("plugin:automation:step-%04d", i),
			Title:    fmt.Sprintf("Run Automation Step %d", i),
			Category: "Automation",
		}
		if err := palette.Register(command); err != nil {
			b.Fatalf("register command %d: %v", i, err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		palette.Search("run step", 20)
	}
}

func TestPaletteControllerTypingHighlightAndAccept(t *testing.T) {
	ran := 0
	palette := paletteFixture(t)
	if err := palette.Register(Command{ID: "test.counter", Title: "Count A Run", Category: "Test", Run: func() error {
		ran++
		return nil
	}}); err != nil {
		t.Fatalf("register counter command: %v", err)
	}
	controller := NewPaletteController(palette)
	if controller.IsOpen() {
		t.Fatal("the palette must start closed")
	}
	controller.Open()
	if !controller.IsOpen() {
		t.Fatal("Open must show the palette")
	}
	if len(controller.Matches()) == 0 {
		t.Fatal("opening the palette must show commands")
	}
	controller.SetQuery("count")
	controller.Move(5)
	if controller.Cursor() != 0 {
		t.Fatalf("Move must clamp to the match list, got cursor %d", controller.Cursor())
	}
	controller.AppendQuery(" run")
	if controller.Query() != "count run" {
		t.Fatalf("AppendQuery produced %q", controller.Query())
	}
	controller.Backspace()
	if controller.Query() != "count ru" {
		t.Fatalf("Backspace produced %q", controller.Query())
	}
	command, err := controller.Accept()
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if command.ID != "test.counter" || ran != 1 {
		t.Fatalf("Accept ran %q (%d times), want test.counter once", command.ID, ran)
	}
	if controller.LastRun() != "test.counter" || controller.LastError() != nil {
		t.Fatalf("Accept did not record the run: %q %v", controller.LastRun(), controller.LastError())
	}
	if controller.IsOpen() {
		t.Fatal("Accept must close the palette")
	}

	controller.SetQuery("nothing-matches-this")
	if _, err := controller.Accept(); !errors.Is(err, ErrNoCommand) {
		t.Fatalf("Accept without a match returned %v, want %v", err, ErrNoCommand)
	}

	failing := NewPalette()
	if err := failing.Register(Command{ID: "test.fail", Title: "Fail Later", Run: func() error {
		return errors.New("boom")
	}}); err != nil {
		t.Fatalf("register failing command: %v", err)
	}
	broken := NewPaletteController(failing)
	broken.Open()
	if _, err := broken.Accept(); err == nil {
		t.Fatal("a failing command must surface its error")
	}
	if broken.LastError() == nil {
		t.Fatal("a failing command must be recorded as the last error")
	}
	if !broken.IsOpen() {
		t.Fatal("a failing command keeps the palette open so the user can retry")
	}
}

func TestShellRegistersBuiltinAndPluginCommands(t *testing.T) {
	shell := newTestShell(t)
	index := shell.Index()
	if index.Len() < 20 {
		t.Fatalf("the shell index holds %d commands, want the built-in set plus plugin contributions", index.Len())
	}
	mustExist := []string{
		"stage.hexMap", "stage.kanban", "stage.conversation",
		"surface.browser", "surface.terminal", "surface.files", "surface.diff",
		"surface.pullRequest", "surface.linkedItems", "surface.device", "surface.sideChat",
		"layout.toggleSidebar", "layout.toggleUsage", "layout.toggleDeck",
		"notifications.open", "settings.open", "theme.preserveHoney",
		"theme.select." + theme.PresetMidnightPlumDarkID,
		"theme.select." + customHoneyThemeID,
		"plugin:board-notes:notes.open",
		"plugin:deploy-bridge:deploy.now",
	}
	for _, id := range mustExist {
		if _, ok := index.Lookup(id); !ok {
			t.Fatalf("the command index is missing %q", id)
		}
	}
	for _, command := range index.Commands() {
		if strings.TrimSpace(command.Title) == "" {
			t.Fatalf("command %q has no title", command.ID)
		}
	}
	if matches := index.Search("theme midnight", 10); len(matches) == 0 {
		t.Fatal("the theme commands must be searchable by name")
	}
}

func TestSyncKeepsTheIndexInStep(t *testing.T) {
	palette := NewPalette()
	for _, command := range []Command{
		{ID: "open.a", Title: "Open A"}, {ID: "theme", Title: "Theme"}, {ID: "open.b", Title: "Open B"},
	} {
		if err := palette.Register(command); err != nil {
			t.Fatal(err)
		}
	}
	if err := palette.Sync("open.", []Command{{ID: "open.c", Title: "Open C"}, {ID: "open.a", Title: "Open Roses"}}); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, command := range palette.Commands() {
		titles = append(titles, command.Title)
	}
	if got := strings.Join(titles, ", "); got != "Open Roses, Theme, Open C" {
		t.Errorf("commands = %q", got)
	}
	if got := palette.Search("Open B", 0); len(got) != 0 {
		t.Errorf("a command that left is found: %+v", got)
	}
	if err := palette.Sync("open.", []Command{{ID: "theme", Title: "Theme"}}); !errors.Is(err, ErrInvalidCommand) {
		t.Errorf("a command of another prefix = %v, want it refused", err)
	}
	if palette.Len() != 3 {
		t.Errorf("a refused sync leaves %d commands, want the 3 there were", palette.Len())
	}
}
