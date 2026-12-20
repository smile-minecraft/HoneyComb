package stage

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Lens names one data projection of the hex map. A lens changes what the map
// colours and annotates; it never changes which tiles exist, and it never moves
// the view on its own.
type Lens string

const (
	// LensStatus is the resting projection: the tile keeps the state styling of
	// its hex tile state and carries no annotation.
	LensStatus Lens = "status"
	// LensRisk projects the risk level the work item carries.
	LensRisk Lens = "risk"
	// LensTokenCost projects the token usage the desktop attributes to the work
	// item.
	LensTokenCost Lens = "token_cost"
	// LensCriticalPath projects what blocks the work item.
	LensCriticalPath Lens = "critical_path"
)

// lensOrder lists the lenses in the order the switcher shows them.
var lensOrder = []Lens{LensStatus, LensRisk, LensTokenCost, LensCriticalPath}

// ErrUnknownLens is returned for a lens the stage does not project.
var ErrUnknownLens = errors.New("stage: unknown hex map lens")

// LensValues returns every lens in switcher order.
func LensValues() []Lens { return append([]Lens(nil), lensOrder...) }

// IsValid reports whether l is a defined lens.
func (l Lens) IsValid() bool {
	for _, defined := range lensOrder {
		if l == defined {
			return true
		}
	}
	return false
}

// Label returns the switcher label of the lens.
func (l Lens) Label() string {
	switch l {
	case LensStatus:
		return "Status"
	case LensRisk:
		return "Risk"
	case LensTokenCost:
		return "Token Cost"
	case LensCriticalPath:
		return "Critical Path"
	default:
		return ""
	}
}

// LensNoData is the label a tile shows while the desktop holds no data for the
// active lens. A lens never invents a value to fill the gap.
const LensNoData = "no data"

// LensData is the per-work data the desktop already holds, keyed by work id.
// The protocol hex tile carries no risk, token or dependency field, so the
// projection reads what the window knows from the work items and the usage
// panel instead of asking the protocol to carry it.
type LensData struct {
	// Risk is the risk level of each work item.
	Risk map[string]protocol.RiskLevel
	// DependsOn lists the work items each work item depends on.
	DependsOn map[string][]string
	// Done marks the work items that finished, so a dependency on one of them
	// is no longer outstanding.
	Done map[string]bool
	// Tokens is the token usage attributed to each work item.
	Tokens map[string]int64
}

// LensCell is the projection of one tile under the active lens.
type LensCell struct {
	// Lens is the projection the cell was computed for.
	Lens Lens
	// Label is the annotation the tile draws under its title.
	Label string
	// Token is the semantic token the annotation and the tile outline use.
	Token Token
	// Known reports whether the desktop holds data for the tile. A cell that
	// is not known draws LensNoData instead of a value.
	Known bool
	// Alert reports a projection the user should notice: a high risk, a blocked
	// work item or one that waits on outstanding work.
	Alert bool
}

// Text returns what the tile draws under its title.
func (c LensCell) Text() string {
	if !c.Known {
		return LensNoData
	}
	return c.Label
}

// projectLensCell projects the desktop data onto one tile. It reports a cell
// with Known false whenever the data holds nothing for the tile, so the map
// shows the explicit no data label rather than a fabricated number.
func projectLensCell(lens Lens, tile protocol.HexTile, data LensData) LensCell {
	cell := LensCell{Lens: lens}
	switch lens {
	case LensRisk:
		risk, ok := data.Risk[tile.WorkID]
		if !ok || risk == "" {
			return cell
		}
		cell.Known = true
		cell.Label = string(risk)
		switch risk {
		case protocol.RiskHigh:
			cell.Token, cell.Alert = TokenDanger, true
		case protocol.RiskMedium:
			cell.Token = TokenHoney
		default:
			cell.Token = TokenTextSecondary
		}
		return cell
	case LensTokenCost:
		tokens, ok := data.Tokens[tile.WorkID]
		if !ok {
			return cell
		}
		cell.Known = true
		cell.Label = compactTokens(tokens)
		cell.Token = TokenHoney
		return cell
	case LensCriticalPath:
		if tile.State == protocol.HexTileBlocked {
			cell.Known = true
			cell.Label = "blocked"
			cell.Token, cell.Alert = TokenDanger, true
			return cell
		}
		deps, ok := data.DependsOn[tile.WorkID]
		if !ok {
			return cell
		}
		waiting := 0
		for _, dep := range deps {
			if !data.Done[dep] {
				waiting++
			}
		}
		cell.Known = true
		if waiting == 0 {
			cell.Label = "clear"
			cell.Token = TokenTextSecondary
			return cell
		}
		cell.Label = fmt.Sprintf("waiting %d", waiting)
		cell.Token, cell.Alert = TokenReview, true
		return cell
	}
	return cell
}

// compactTokens formats a token count the way the tile annotation shows it.
func compactTokens(tokens int64) string {
	switch {
	case tokens >= 1_000_000:
		return strconv.FormatFloat(float64(tokens)/1_000_000, 'f', 1, 64) + "M"
	case tokens >= 1_000:
		return strconv.FormatFloat(float64(tokens)/1_000, 'f', 1, 64) + "k"
	default:
		return strconv.FormatInt(tokens, 10)
	}
}

// lensTilePaint is the paint of one tile polygon under a lens.
type lensTilePaint struct {
	tag         string
	fill        Token
	fillOpacity float64
	stroke      Token
	strokeWidth float64
	text        Token
}

// tilePaintFor resolves the paint of one tile. The status lens keeps the
// state styling of the tile exactly as it was; every other lens recolours the
// tile with its projection and leaves a tile without data on the hairline, so a
// gap in the data reads as a gap and not as a value.
func tilePaintFor(geo hexTileState, lens Lens) lensTilePaint {
	paint := lensTilePaint{
		tag:         "hex.tile." + string(geo.Tile.State),
		fill:        geo.Style.Fill,
		fillOpacity: geo.Style.FillOpacity,
		stroke:      geo.Style.Stroke,
		strokeWidth: geo.Style.StrokeWidth,
		text:        geo.Style.Text,
	}
	if lens == LensStatus {
		return paint
	}
	paint.tag = "hex.tile.lens." + string(lens)
	paint.text = TokenTextPrimary
	if !geo.Cell.Known {
		paint.fill, paint.fillOpacity = TokenSurface, 0.55
		paint.stroke, paint.strokeWidth = TokenHairline, 1
		return paint
	}
	paint.fill, paint.fillOpacity = geo.Cell.Token, 0.22
	paint.stroke, paint.strokeWidth = geo.Cell.Token, 1.5
	if geo.Cell.Alert {
		paint.strokeWidth = 2.5
	}
	return paint
}

// lensLabelToken is the text token of the lens annotation of a tile.
func lensLabelToken(cell LensCell) Token {
	if !cell.Known || cell.Token == TokenNone {
		return TokenTextMuted
	}
	return cell.Token
}

// Lens returns the projection the hex map currently draws.
func (v *HexMapView) Lens() Lens { return v.lens }

// SetLens switches the projection and recomputes the tile cells. It refuses a
// lens the stage does not project.
func (v *HexMapView) SetLens(lens Lens) error {
	if !lens.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownLens, string(lens))
	}
	if v.lens == lens {
		return nil
	}
	v.lens = lens
	v.rebuild()
	return nil
}

// LensData returns the per-work data the projection reads.
func (v *HexMapView) LensData() LensData { return v.lensData }

// SetLensData replaces the per-work data the projection reads and recomputes
// the tile cells.
func (v *HexMapView) SetLensData(data LensData) {
	v.lensData = LensData{
		Risk:      copyRiskLevels(data.Risk),
		DependsOn: copyDependencies(data.DependsOn),
		Done:      copyFlags(data.Done),
		Tokens:    copyTokens(data.Tokens),
	}
	v.rebuild()
}

// Cell returns the projection of one tile coordinate under the active lens.
func (v *HexMapView) Cell(coord protocol.AxialCoord) (LensCell, bool) {
	for _, geo := range v.tiles {
		if geo.Tile.Coord == coord {
			return geo.Cell, true
		}
	}
	return LensCell{}, false
}

func copyRiskLevels(in map[string]protocol.RiskLevel) map[string]protocol.RiskLevel {
	if in == nil {
		return nil
	}
	out := make(map[string]protocol.RiskLevel, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func copyDependencies(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for key, value := range in {
		out[key] = append([]string(nil), value...)
	}
	return out
}

func copyFlags(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func copyTokens(in map[string]int64) map[string]int64 {
	if in == nil {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
