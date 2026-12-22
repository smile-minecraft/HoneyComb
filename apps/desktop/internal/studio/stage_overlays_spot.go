package studio

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// spotWidgetWidth is the width of the spot widget card and spotWidgetMaxHeight
// how tall it may grow. A spot widget is a light parameter card, so it is sized
// once instead of following its content, and the card scrolls inside it.
const (
	spotWidgetWidth     = 420
	spotWidgetMaxHeight = 360
)

// openSpotWidget opens the parameter card of one spot widget artifact and
// clears the palette the user picked it from.
func (m *Model) openSpotWidget(artifactID string) {
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" {
		return
	}
	if _, held := m.genui.Artifact(artifactID); !held {
		return
	}
	m.paletteOpen.Set(false)
	m.spotWidgetID.Set(artifactID)
	// The palette field had the focus and the panel is closing, so the stage
	// takes the keyboard back: Escape closes the card the palette opened.
	m.focusStageCanvas()
	m.refresh()
}

// clearSpotWidget closes the spot widget card.
func (m *Model) clearSpotWidget() {
	if m.spotWidgetID.Peek() == "" {
		return
	}
	m.spotWidgetID.Set("")
	m.refresh()
}

// spotWidgetRect returns the placement of the spot widget card in canvas
// coordinates, and whether the card is up at all. The card is centered under the
// header and clamped to the stage, so every control in it stays inside
// the canvas on a wide font.
func (m *Model) spotWidgetRect() (stage.Rect, bool) {
	artifactID := m.spotWidgetID.Peek()
	if artifactID == "" {
		return stage.Rect{}, false
	}
	artifact, held := m.genui.Artifact(artifactID)
	if !held || artifact.SurfaceKind != protocol.UISurfaceSpotWidget {
		return stage.Rect{}, false
	}
	canvas := m.stageCanvasBounds()
	width := math.Min(spotWidgetWidth, canvas.Width-2*overlayMargin)
	top := canvas.Y + overlayMargin + float64(stage.HeaderHeight)
	height := canvas.Y + canvas.Height - overlayMargin - top
	if width <= 0 || height <= 0 {
		return stage.Rect{}, false
	}
	x := clampOverlayCoord(
		canvas.X+canvas.Width/2-width/2,
		canvas.X+overlayMargin,
		canvas.X+canvas.Width-overlayMargin-width,
	)
	return stage.Rect{X: x, Y: top, Width: width, Height: math.Min(height, spotWidgetMaxHeight)}, true
}

// stageSpotWidgetView draws the spot widget card the command palette opened: a
// floating parameter card over the stage, painted from the artifact the feed
// holds at compact density, so a patch the host streams repaints it in place.
func (m *Model) stageSpotWidgetView() {
	artifactID := m.spotWidgetID.Get()
	if artifactID == "" {
		return
	}
	artifact, held := m.genui.Artifact(artifactID)
	if !held || artifact.SurfaceKind != protocol.UISurfaceSpotWidget {
		return
	}
	rect, placed := m.spotWidgetRect()
	if !placed {
		return
	}
	ui.Column().Label("Spot widget").Style(
		s.Position(s.Absolute), s.Left(float32(rect.X)), s.Top(float32(rect.Y)),
		s.Width(float32(rect.Width)), s.Height(float32(rect.Height)),
		s.Padding(12), s.Gap(8), s.Radius(cornerPanel), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.35)}),
	).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Text(artifact.Title).Style(m.uiText(13, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.TextColor(m.tok("textPrimary"))))
			m.textButton("Close", func() bool { return false }, m.clearSpotWidget).Label("Close spot widget")
		})
		ui.ScrollView().Label("Spot widget card").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			m.genuiSurfaceCard(artifact, genuiDensityCompact)
		})
	})
}
