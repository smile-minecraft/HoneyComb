package app

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// Palette errors.
var (
	// ErrInvalidCommand reports a command without an id or a title.
	ErrInvalidCommand = errors.New("app: a command needs an id and a title")
	// ErrDuplicateCommand reports two commands sharing one id.
	ErrDuplicateCommand = errors.New("app: duplicate command id")
	// ErrNoCommand reports an accept without a highlighted match.
	ErrNoCommand = errors.New("app: no command highlighted")
)

// DefaultPaletteLimit bounds how many matches the palette renders.
const DefaultPaletteLimit = 50

// Command is one entry of the Cmd/Ctrl+K command palette. Built-in navigation
// commands and plugin contributed commands live in the same index.
type Command struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Category   string `json:"category,omitempty"`
	Keybinding string `json:"keybinding,omitempty"`
	PluginID   string `json:"pluginId,omitempty"`
	// Run executes the command. It is nil for commands the host dispatches by
	// id instead of executing inline.
	Run func() error `json:"-"`
}

// Match is one fuzzy search hit.
type Match struct {
	Command Command `json:"command"`
	Score   int     `json:"score"`
}

// Palette is the fuzzy command index. Titles are folded to lower case rune
// slices once at registration, so a search is a tight loop over preallocated
// slices and filtering a thousand commands stays far below a millisecond.
type Palette struct {
	commands []Command
	titles   [][]rune
	full     [][]rune
	ids      map[string]struct{}
}

// NewPalette builds an empty command index.
func NewPalette() *Palette {
	return &Palette{ids: map[string]struct{}{}}
}

// Register adds a command to the index.
func (p *Palette) Register(command Command) error {
	id := strings.TrimSpace(command.ID)
	if id == "" || strings.TrimSpace(command.Title) == "" {
		return fmt.Errorf("%w: id=%q title=%q", ErrInvalidCommand, command.ID, command.Title)
	}
	if _, dup := p.ids[id]; dup {
		return fmt.Errorf("%w: %q", ErrDuplicateCommand, id)
	}
	command.ID = id
	p.ids[id] = struct{}{}
	p.commands = append(p.commands, command)
	p.titles = append(p.titles, foldRunes(command.Title))
	p.full = append(p.full, foldRunes(command.Category+" "+command.Title))
	return nil
}

// Sync makes commands the only ones whose id starts with prefix, as when the
// sessions they open changed: one that is gone leaves, one that is there keeps
// its place, and new ones come last.
func (p *Palette) Sync(prefix string, commands []Command) error {
	next := NewPalette()
	fresh := make(map[string]Command, len(commands))
	for _, command := range commands {
		if !strings.HasPrefix(command.ID, prefix) {
			return fmt.Errorf("%w: id=%q is not one of %q", ErrInvalidCommand, command.ID, prefix)
		}
		fresh[command.ID] = command
	}
	for _, command := range p.commands {
		if strings.HasPrefix(command.ID, prefix) {
			replacement, ok := fresh[command.ID]
			if !ok {
				continue
			}
			command = replacement
		}
		if err := next.Register(command); err != nil {
			return err
		}
	}
	for _, command := range commands {
		if _, there := next.ids[command.ID]; there {
			continue
		}
		if err := next.Register(command); err != nil {
			return err
		}
	}
	*p = *next
	return nil
}

// Len returns the number of indexed commands.
func (p *Palette) Len() int { return len(p.commands) }

// Commands returns every command in registration order.
func (p *Palette) Commands() []Command {
	return append([]Command(nil), p.commands...)
}

// Search returns the best fuzzy matches for query, best score first. An empty
// query returns the first limit commands in registration order so opening the
// palette always shows something to arrow through.
func (p *Palette) Search(query string, limit int) []Match {
	if limit <= 0 {
		limit = DefaultPaletteLimit
	}
	needle := foldRunes(strings.TrimSpace(query))
	if len(needle) == 0 {
		count := len(p.commands)
		if count > limit {
			count = limit
		}
		out := make([]Match, 0, count)
		for i := 0; i < count; i++ {
			out = append(out, Match{Command: p.commands[i]})
		}
		return out
	}
	matches := make([]Match, 0, 16)
	for i := range p.commands {
		score, ok := fuzzyScore(needle, p.titles[i])
		if !ok {
			alt, altOK := fuzzyScore(needle, p.full[i])
			if !altOK {
				continue
			}
			score = alt - 8
		}
		matches = append(matches, Match{Command: p.commands[i], Score: score})
	}
	sort.Slice(matches, func(a, b int) bool {
		if matches[a].Score != matches[b].Score {
			return matches[a].Score > matches[b].Score
		}
		return matches[a].Command.Title < matches[b].Command.Title
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

// Lookup finds a registered command by id.
func (p *Palette) Lookup(id string) (Command, bool) {
	for _, command := range p.commands {
		if command.ID == id {
			return command, true
		}
	}
	return Command{}, false
}

// foldRunes flattens a string to its lower case runes.
func foldRunes(value string) []rune {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	out := make([]rune, 0, len(trimmed))
	for _, r := range trimmed {
		out = append(out, unicode.ToLower(r))
	}
	return out
}

// fuzzyScore scores needle as a subsequence of haystack. Contiguous runs and
// word boundaries score higher, gaps and late first matches score lower.
func fuzzyScore(needle, haystack []rune) (int, bool) {
	if len(needle) == 0 {
		return 0, true
	}
	if len(needle) > len(haystack) {
		return 0, false
	}
	score := 0
	qi := 0
	last := -2
	var previous rune
	for i := 0; i < len(haystack) && qi < len(needle); i++ {
		current := haystack[i]
		if current != needle[qi] {
			previous = current
			continue
		}
		switch {
		case i == last+1:
			score += 12
		default:
			score -= i - last - 1
		}
		if i == 0 || isWordBoundary(previous) {
			score += 9
		}
		if last < 0 {
			score -= i
		}
		last = i
		qi++
		previous = current
	}
	if qi < len(needle) {
		return 0, false
	}
	return score + 1, true
}

// isWordBoundary reports whether r separates words in a command title.
func isWordBoundary(r rune) bool {
	switch r {
	case ' ', '-', '_', '/', '.', ':', ',':
		return true
	default:
		return false
	}
}

// PaletteController owns the open state, the query and the highlighted row of
// the command palette overlay.
type PaletteController struct {
	palette     *Palette
	open        bool
	query       string
	matches     []Match
	cursor      int
	limit       int
	lastRunID   string
	lastRunFail error
}

// NewPaletteController builds the palette overlay over an index.
func NewPaletteController(palette *Palette) *PaletteController {
	return &PaletteController{palette: palette, limit: DefaultPaletteLimit}
}

// Open shows the palette with an empty query.
func (c *PaletteController) Open() {
	c.open = true
	c.query = ""
	c.cursor = 0
	c.refresh()
}

// Close hides the palette.
func (c *PaletteController) Close() {
	c.open = false
	c.matches = nil
	c.cursor = 0
}

// IsOpen reports whether the palette overlay is visible.
func (c *PaletteController) IsOpen() bool { return c.open }

// Query returns the current query text.
func (c *PaletteController) Query() string { return c.query }

// SetQuery replaces the query and recomputes the matches.
func (c *PaletteController) SetQuery(query string) {
	c.query = query
	c.cursor = 0
	c.refresh()
}

// AppendQuery appends typed text to the query.
func (c *PaletteController) AppendQuery(text string) { c.SetQuery(c.query + text) }

// Backspace drops the last rune of the query.
func (c *PaletteController) Backspace() {
	runes := []rune(c.query)
	if len(runes) == 0 {
		return
	}
	c.SetQuery(string(runes[:len(runes)-1]))
}

// Matches returns the current match list.
func (c *PaletteController) Matches() []Match { return append([]Match(nil), c.matches...) }

// Cursor returns the highlighted row index.
func (c *PaletteController) Cursor() int { return c.cursor }

// Move highlights the row delta positions away, clamped to the match list.
func (c *PaletteController) Move(delta int) {
	if len(c.matches) == 0 {
		c.cursor = 0
		return
	}
	next := c.cursor + delta
	switch {
	case next < 0:
		next = 0
	case next >= len(c.matches):
		next = len(c.matches) - 1
	}
	c.cursor = next
}

// refresh recomputes the matches for the current query.
func (c *PaletteController) refresh() {
	if c.palette == nil {
		c.matches = nil
		return
	}
	c.matches = c.palette.Search(c.query, c.limit)
	if c.cursor >= len(c.matches) {
		c.cursor = 0
	}
}

// Accept runs the highlighted command and closes the palette.
func (c *PaletteController) Accept() (Command, error) {
	if len(c.matches) == 0 || c.cursor < 0 || c.cursor >= len(c.matches) {
		return Command{}, ErrNoCommand
	}
	command := c.matches[c.cursor].Command
	c.lastRunID = command.ID
	c.lastRunFail = nil
	if command.Run != nil {
		if err := command.Run(); err != nil {
			c.lastRunFail = err
			return command, err
		}
	}
	c.Close()
	return command, nil
}

// LastRun reports the id of the command accepted last.
func (c *PaletteController) LastRun() string { return c.lastRunID }

// LastError reports the error of the last accepted command, if any.
func (c *PaletteController) LastError() error { return c.lastRunFail }
