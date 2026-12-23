package sidebar

import (
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// family builds sessions from "id" and "id<parent" in the order given.
func family(specs ...string) Config {
	var cfg Config
	for _, spec := range specs {
		id, parent, _ := strings.Cut(spec, "<")
		cfg.Sessions = append(cfg.Sessions, Session{ID: id, Title: id, Tier: protocol.TierLead, ParentID: parent})
	}
	return cfg
}

// outline writes the session rows the way they show: a nested one behind a
// dash, and the last of a group behind a plus.
func outline(c *Controller) string {
	var out []string
	sections := c.Sections()
	for _, row := range sections[len(sections)-1].Rows {
		switch {
		case row.LastNested:
			out = append(out, "+"+row.ID)
		case row.Nested:
			out = append(out, "-"+row.ID)
		default:
			out = append(out, row.ID)
		}
	}
	return strings.Join(out, " ")
}

func TestDispatchedSessionsShowBelowTheirOwn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		specs []string
		want  string
	}{
		{"none", []string{"a", "b"}, "a b"},
		{"apart in the list", []string{"a", "b", "c<a", "d<b", "e<a"}, "a -c +e b +d"},
		{"before their parent", []string{"c<a", "b", "a"}, "b a +c"},
		{"follow a parent that moved", []string{"b", "a", "c<a"}, "b a +c"},
		{"parent is gone", []string{"a", "c<gone"}, "a c"},
		{"own parent", []string{"a<a", "b"}, "a b"},
		{"circle", []string{"a<b", "b<a", "c"}, "a b c"},
		{"below a circle", []string{"a<b", "b<a", "c<a", "d<c"}, "a -c +d b"},
		{"deeper levels", []string{"a", "b<a", "c<b", "d<c", "e"}, "a -b -c +d e"},
		{"deeper below a missing one", []string{"b<gone", "c<b"}, "b +c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewController(family(tc.specs...))
			if err != nil {
				t.Fatal(err)
			}
			if got := outline(c); got != tc.want {
				t.Errorf("list = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFoldingSurvivesAReloadAndKeepsTheOpenSessionInSight(t *testing.T) {
	c, err := NewController(family("a", "b<a", "c<a", "d"))
	if err != nil {
		t.Fatal(err)
	}
	c.SetFolded("a", true)
	if got := outline(c); got != "a d" {
		t.Fatalf("folded list = %q", got)
	}
	if err := c.Reload(family("d", "a", "b<a", "c<a", "e<a")); err != nil {
		t.Fatal(err)
	}
	if got := outline(c); got != "d a" {
		t.Errorf("list after a reload = %q, want it still folded", got)
	}
	if _, err := c.Select("c"); err != nil {
		t.Fatal(err)
	}
	if got := outline(c); got != "d a +c" {
		t.Errorf("list with a hidden session open = %q, want its row alone", got)
	}
	if _, err := c.Select("d"); err != nil {
		t.Fatal(err)
	}
	if got := outline(c); got != "d a" {
		t.Errorf("list after leaving it = %q, want it hidden again", got)
	}
	// Another project comes and goes.
	if err := c.Reload(family("x")); err != nil {
		t.Fatal(err)
	}
	if err := c.Reload(family("a", "b<a")); err != nil {
		t.Fatal(err)
	}
	if got := outline(c); got != "a" {
		t.Errorf("list back in the project = %q, want it still folded", got)
	}
	c.SetFolded("a", false)
	if got := outline(c); got != "a +b" {
		t.Errorf("unfolded list = %q", got)
	}
}

func TestAFoldedRowStandsForWhatItHides(t *testing.T) {
	cfg := family("a", "b<a", "c<a", "d<b")
	cfg.Sessions[0].Unread = 1
	cfg.Sessions[1].Unread = 2
	cfg.Sessions[1].Running = true
	cfg.Sessions[2].Unread = 4
	cfg.Sessions[3].Running = true
	c, err := NewController(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first := func() Row {
		sections := c.Sections()
		return sections[len(sections)-1].Rows[0]
	}
	if row := first(); row.Badge.Count != 1 || row.Dispatched != (Dispatched{Count: 3, Running: 2}) {
		t.Errorf("unfolded row = badge %d, %+v", row.Badge.Count, row.Dispatched)
	}
	c.SetFolded("a", true)
	if row := first(); row.Badge.Count != 7 || row.Dispatched.DotToken() != TokenStatusSuccess {
		t.Errorf("folded row = badge %d, dot %q", row.Badge.Count, row.Dispatched.DotToken())
	}
	if _, err := c.Select("c"); err != nil {
		t.Fatal(err)
	}
	if row := first(); row.Badge.Count != 3 {
		t.Errorf("badge = %d, want the count of the session in sight left to its own row", row.Badge.Count)
	}
	cfg.Sessions[3].Waiting = true
	if err := c.Reload(cfg); err != nil {
		t.Fatal(err)
	}
	if row := first(); row.Dispatched.DotToken() != TokenAccentHoney {
		t.Errorf("dot = %q, want waiting to win over working", row.Dispatched.DotToken())
	}
	if !slices.Contains(RequiredTokens(), first().Dispatched.DotToken()) {
		t.Error("the dot uses a colour the sidebar does not require")
	}
}

func TestDispatchedFromNamesTheSessionThatAsked(t *testing.T) {
	c, err := NewController(family("a", "b<a", "c<b", "d<gone", "x<y", "y<x"))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"a": "", "b": "a", "c": "b", "d": "", "x": "", "unknown": ""} {
		if from, ok := c.DispatchedFrom(id); from.ID != want || ok != (want != "") {
			t.Errorf("DispatchedFrom(%q) = %q, %t, want %q", id, from.ID, ok, want)
		}
	}
}
