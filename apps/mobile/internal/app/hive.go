package app

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// HexSize is the radius in points of one tile of the mini hex map.
const HexSize = 44.0

// hexStartAngleDegrees is the vertex angle of the first corner of an upright
// (pointy-top) hexagon. The remaining corners step sixty degrees from it.
const hexStartAngleDegrees = -90.0

// Point is a 2D point in the mini hex map coordinate space, in points.
type Point struct {
	X float64
	Y float64
}

// BeeCard is the compact info card shown when the operator taps a WorkBee
// marker on the hex map.
type BeeCard struct {
	// RunID identifies the bee run.
	RunID string
	// Name is the bee display name.
	Name string
	// Role is the run role of the bee.
	Role string
	// Variant selects the WorkBee logo variant of the marker.
	Variant protocol.BeeVisualVariant
	// Model is the model the bee runs on, when reported.
	Model string
	// CurrentStep is the step the bee is executing, when reported.
	CurrentStep string
	// Status is the runtime state of the bee.
	Status protocol.WorkBeeStatus
	// Elapsed is how long the bee has been working.
	Elapsed time.Duration
	// ElapsedText renders Elapsed as a compact label.
	ElapsedText string
	// BranchName is the git branch the bee works on, when reported.
	BranchName string
	// PRURL is the pull request the bee opened, when reported.
	PRURL string
	// ContextPercent is the context window usage of the bee, when reported.
	ContextPercent float64
	// Steps is the number of steps the bee has taken, when reported.
	Steps int
	// MaxSteps is the step budget of the bee, when reported.
	MaxSteps int
	// Action is the activity the bee is performing, when reported.
	Action string
	// IsLead reports whether the bee leads the run.
	IsLead bool
	// Accent is the marker accent token of the bee variant.
	Accent Token
	// StatusToken is the status dot token of the bee status.
	StatusToken Token
}

// HexTileView is the projected geometry and render state of one task hexagon.
type HexTileView struct {
	// WorkID is the task shown on the tile.
	WorkID string
	// ShortTitle is the tile label.
	ShortTitle string
	// State is the work state of the tile.
	State protocol.HexTileState
	// Coord is the axial coordinate of the tile.
	Coord protocol.AxialCoord
	// Center is the tile center in map coordinates.
	Center Point
	// Corners are the six vertices of the upright hexagon.
	Corners []Point
	// Bee is the bee working inside the tile, when one is present.
	Bee *BeeCard
	// Fill is the tile background token.
	Fill Token
	// Border is the tile border token of the work state.
	Border Token
	// Label is the tile label token.
	Label Token
}

// HiveLayout is the upright, tightly packed mini hex projection of one plan.
type HiveLayout struct {
	// Size is the hexagon radius the map was projected with.
	Size float64
	// Width is the projected width in points.
	Width float64
	// Height is the projected height in points.
	Height float64
	// Offset is the translation subtracted from raw axial centers so the map
	// starts at the origin.
	Offset Point
	// Tiles are the projected tiles ordered by row and then by column.
	Tiles []HexTileView
}

// layoutHive projects an axial hex map into upright pointy-top hexagons that
// are packed vertically: every row steps three quarters of a tile down and half
// a tile sideways, so neighbouring rows touch without a gap.
func layoutHive(snapshot protocol.PlanHexMapSnapshot, size float64) HiveLayout {
	layout := HiveLayout{Size: size, Tiles: make([]HexTileView, 0, len(snapshot.Tiles))}
	if len(snapshot.Tiles) == 0 || size <= 0 {
		return layout
	}
	tileWidth := math.Sqrt(3) * size
	tileHeight := 2 * size

	type placement struct {
		tile   protocol.HexTile
		center Point
	}
	placements := make([]placement, 0, len(snapshot.Tiles))
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)

	for _, tile := range snapshot.Tiles {
		center := Point{
			X: tileWidth * (float64(tile.Coord.Q) + float64(tile.Coord.R)/2),
			Y: tileHeight * 0.75 * float64(tile.Coord.R),
		}
		minX = math.Min(minX, center.X)
		minY = math.Min(minY, center.Y)
		maxX = math.Max(maxX, center.X)
		maxY = math.Max(maxY, center.Y)
		placements = append(placements, placement{tile: tile, center: center})
	}

	// Shift the projection so the leftmost and topmost corner sits at the origin.
	layout.Offset = Point{X: minX - tileWidth/2, Y: minY - tileHeight/2}
	layout.Width = (maxX - minX) + tileWidth
	layout.Height = (maxY - minY) + tileHeight

	sort.Slice(placements, func(i, j int) bool {
		if placements[i].tile.Coord.R != placements[j].tile.Coord.R {
			return placements[i].tile.Coord.R < placements[j].tile.Coord.R
		}
		return placements[i].tile.Coord.Q < placements[j].tile.Coord.Q
	})

	for _, placed := range placements {
		center := Point{
			X: placed.center.X - layout.Offset.X,
			Y: placed.center.Y - layout.Offset.Y,
		}
		layout.Tiles = append(layout.Tiles, HexTileView{
			WorkID:     placed.tile.WorkID,
			ShortTitle: placed.tile.ShortTitle,
			State:      placed.tile.State,
			Coord:      placed.tile.Coord,
			Center:     center,
			Corners:    hexCorners(center, size),
			Bee:        beeCard(placed.tile.Bee),
			Fill:       TokenBgElevated,
			Border:     hexBorderToken(placed.tile.State),
			Label:      TokenTextPrimary,
		})
	}
	return layout
}

// hexCorners returns the six vertices of an upright hexagon around center.
func hexCorners(center Point, size float64) []Point {
	corners := make([]Point, 6)
	for i := range corners {
		angle := (hexStartAngleDegrees + float64(60*i)) * math.Pi / 180
		corners[i] = Point{
			X: center.X + size*math.Cos(angle),
			Y: center.Y + size*math.Sin(angle),
		}
	}
	return corners
}

// hexBorderToken returns the border token of a tile work state: honey for work
// in flight, blue for review, red for blocked, emerald for sealed work and a
// neutral border for open work.
func hexBorderToken(state protocol.HexTileState) Token {
	switch state {
	case protocol.HexTileInProgress:
		return TokenAccentHoney
	case protocol.HexTileReview:
		return TokenStatusReview
	case protocol.HexTileBlocked:
		return TokenSignalRed
	case protocol.HexTileDone:
		return TokenStatusSuccess
	default:
		return TokenBorderDefault
	}
}

// beeCard projects one WorkBee instance into its compact info card.
func beeCard(bee *protocol.WorkBeeInstance) *BeeCard {
	if bee == nil {
		return nil
	}
	elapsed := time.Duration(bee.ElapsedMs) * time.Millisecond
	return &BeeCard{
		RunID:          bee.RunID,
		Name:           bee.Name,
		Role:           bee.Role,
		Variant:        bee.Variant,
		Model:          bee.Model,
		CurrentStep:    bee.CurrentStep,
		Status:         bee.Status,
		Elapsed:        elapsed,
		ElapsedText:    FormatElapsed(elapsed),
		BranchName:     bee.BranchName,
		PRURL:          bee.PRURL,
		ContextPercent: bee.ContextPercent,
		Steps:          int(bee.Steps),
		MaxSteps:       int(bee.MaxSteps),
		Action:         bee.Action,
		IsLead:         bee.IsLead,
		Accent:         beeAccent(bee.Variant),
		StatusToken:    beeStatusToken(bee.Status),
	}
}

// beeAccent returns the marker accent token of a WorkBee visual variant.
func beeAccent(variant protocol.BeeVisualVariant) Token {
	switch variant {
	case protocol.BeeVisualWorkerAmber:
		return TokenAccentHoney
	case protocol.BeeVisualReviewerBlue:
		return TokenAccentBot
	default:
		return TokenTextMuted
	}
}

// beeStatusToken returns the status dot token of a WorkBee status, on the same
// semantic scale as the task state it works on: honey while running, blue while
// reviewing, red when blocked and neutral when paused.
func beeStatusToken(status protocol.WorkBeeStatus) Token {
	switch status {
	case protocol.WorkBeeStatusRunning:
		return TokenAccentHoney
	case protocol.WorkBeeStatusReviewing:
		return TokenStatusReview
	case protocol.WorkBeeStatusBlocked:
		return TokenSignalRed
	case protocol.WorkBeeStatusPaused:
		return TokenTextMuted
	default:
		return TokenTextMuted
	}
}

// FormatElapsed renders a bee duration as a compact label, for example "0s",
// "42s", "3m 07s", or "1h 02m".
func FormatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	seconds := total % 60
	minutes := (total / 60) % 60
	hours := total / 3600
	switch {
	case hours > 0:
		return fmt.Sprintf("%dh %02dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm %02ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// AxialCoordAt returns the tile coordinate under a map point.
func (l HiveLayout) AxialCoordAt(p Point) protocol.AxialCoord {
	if l.Size <= 0 {
		return protocol.AxialCoord{}
	}
	x := (p.X + l.Offset.X) / l.Size
	y := (p.Y + l.Offset.Y) / l.Size
	q := (math.Sqrt(3)/3)*x - y/3
	r := (2.0 / 3.0) * y
	return roundAxial(q, r)
}

// roundAxial rounds fractional axial coordinates to the nearest hexagon.
func roundAxial(q, r float64) protocol.AxialCoord {
	cubeX := q
	cubeZ := r
	cubeY := -cubeX - cubeZ
	rx := math.Round(cubeX)
	ry := math.Round(cubeY)
	rz := math.Round(cubeZ)
	dx := math.Abs(rx - cubeX)
	dy := math.Abs(ry - cubeY)
	dz := math.Abs(rz - cubeZ)
	switch {
	case dx > dy && dx > dz:
		rx = -ry - rz
	case dy > dz:
		ry = -rx - rz
	default:
		rz = -rx - ry
	}
	return protocol.AxialCoord{Q: int(rx), R: int(rz)}
}

// TileAt returns the tile at one axial coordinate.
func (l HiveLayout) TileAt(coord protocol.AxialCoord) (HexTileView, bool) {
	for _, tile := range l.Tiles {
		if tile.Coord == coord {
			return tile, true
		}
	}
	return HexTileView{}, false
}

// TileAtPoint returns the tile that contains a map point.
func (l HiveLayout) TileAtPoint(p Point) (HexTileView, bool) {
	return l.TileAt(l.AxialCoordAt(p))
}

// hasRun reports whether a tile carries the bee of a run.
func (l HiveLayout) hasRun(runID string) bool {
	for _, tile := range l.Tiles {
		if tile.Bee != nil && tile.Bee.RunID == runID {
			return true
		}
	}
	return false
}

// clone returns a copy of the layout that shares no memory with the original.
func (l HiveLayout) clone() HiveLayout {
	out := l
	out.Tiles = make([]HexTileView, len(l.Tiles))
	for i, tile := range l.Tiles {
		cloned := tile
		cloned.Corners = append([]Point(nil), tile.Corners...)
		if tile.Bee != nil {
			bee := *tile.Bee
			cloned.Bee = &bee
		}
		out.Tiles[i] = cloned
	}
	return out
}

// HiveState is the state of the Hive tab: the projected plan hex map and the
// currently selected bee card.
type HiveState struct {
	mu            sync.RWMutex
	snapshot      protocol.PlanHexMapSnapshot
	layout        HiveLayout
	selectedRunID string
}

// NewHiveState returns an empty Hive tab state.
func NewHiveState() *HiveState { return &HiveState{} }

// ApplySnapshot validates one plan snapshot and re-projects the mini hex map.
// The current selection survives while its bee is still on the map.
func (s *HiveState) ApplySnapshot(snapshot protocol.PlanHexMapSnapshot) error {
	if err := snapshot.Validate(); err != nil {
		return fmt.Errorf("app: hex map snapshot: %w", err)
	}
	layout := layoutHive(snapshot, HexSize)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot = snapshot
	s.layout = layout
	if s.selectedRunID != "" && !layout.hasRun(s.selectedRunID) {
		s.selectedRunID = ""
	}
	return nil
}

// Snapshot returns the last applied plan snapshot.
func (s *HiveState) Snapshot() protocol.PlanHexMapSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

// PlanTitle returns the title of the projected plan.
func (s *HiveState) PlanTitle() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot.PlanTitle
}

// Layout returns the projected mini hex map.
func (s *HiveState) Layout() HiveLayout {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.layout.clone()
}

// Tap selects the bee under a map point and returns its info card. A tap on an
// empty tile or on empty canvas clears the selection.
func (s *HiveState) Tap(p Point) (BeeCard, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tile, ok := s.layout.TileAtPoint(p)
	if !ok || tile.Bee == nil {
		s.selectedRunID = ""
		return BeeCard{}, false
	}
	s.selectedRunID = tile.Bee.RunID
	return *tile.Bee, true
}

// SelectWork selects the bee of one tile by work id.
func (s *HiveState) SelectWork(workID string) (BeeCard, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tile := range s.layout.Tiles {
		if tile.WorkID != workID {
			continue
		}
		if tile.Bee == nil {
			s.selectedRunID = ""
			return BeeCard{}, false
		}
		s.selectedRunID = tile.Bee.RunID
		return *tile.Bee, true
	}
	s.selectedRunID = ""
	return BeeCard{}, false
}

// ClearSelection drops the selected bee card.
func (s *HiveState) ClearSelection() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selectedRunID = ""
}

// Selected returns the info card of the selected bee.
func (s *HiveState) Selected() (BeeCard, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.selectedRunID == "" {
		return BeeCard{}, false
	}
	for _, tile := range s.layout.Tiles {
		if tile.Bee != nil && tile.Bee.RunID == s.selectedRunID {
			return *tile.Bee, true
		}
	}
	return BeeCard{}, false
}
