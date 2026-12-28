package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// spotWidgetQuery reports whether one spot widget artifact answers a palette
// query. The match is a case folded substring of the artifact title or id, the
// same cheap rule the palette uses for its own rows, and an empty query lists
// every spot widget the host serves.
func spotWidgetQuery(artifact protocol.UIArtifact, query string) bool {
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(artifact.Title), query) {
		return true
	}
	return strings.Contains(strings.ToLower(artifact.ID), query)
}

// spotWidgetMatches returns the spot widget artifacts the palette offers for a
// query, in publication order. The palette reads them out of the feed instead
// of a second index, so a spot widget the host just published is findable on
// the frame that follows and one the host closed is gone.
func (m *Model) spotWidgetMatches(query string) []protocol.UIArtifact {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]protocol.UIArtifact, 0, 4)
	for _, artifact := range m.genui.artifactsOf(protocol.UISurfaceSpotWidget, "") {
		if spotWidgetQuery(artifact, needle) {
			out = append(out, artifact)
		}
	}
	return out
}

// acceptSpotWidgetFirst opens the first spot widget the palette lists when the
// shell command index has nothing to run for the query, so Enter reaches a spot
// widget the same way it reaches a command. It reports whether it consumed the
// accept.
func (m *Model) acceptSpotWidgetFirst() bool {
	if len(m.shell.Palette().Matches()) > 0 {
		return false
	}
	spots := m.spotWidgetMatches(m.paletteQuery.Peek())
	if len(spots) == 0 {
		return false
	}
	m.openSpotWidget(spots[0].ID)
	return true
}

// spotWidgetRow draws one spot widget row of the palette. A click opens the
// parameter card of the artifact over the stage.
func (m *Model) spotWidgetRow(artifact protocol.UIArtifact, active bool) {
	artifactID := artifact.ID
	row := asButton(ui.Row()).Label("Spot widget: "+artifact.Title).Style(
		s.Height(34), s.Padding(0, 16), s.Gap(10), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() { m.openSpotWidget(artifactID) })
	m.hoverFill(row, 0)
	row.Children(func() {
		ui.Text(artifact.Title).Style(m.bodyText(), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.TextColor(m.tok("textPrimary")))
		if artifact.WorkID != "" {
			ui.Text(artifact.WorkID).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
		ui.Text("SPOT").Style(m.codeText(11, s.SingleLine(true)), s.Padding(1, 6), s.Radius(4),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), s.TextColor(m.tok("textMuted")))
	})
}
