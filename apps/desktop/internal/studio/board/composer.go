// Package board holds pure presentation layout and controls for the Studio
// task board overlays, keeping board geometry and widgets decoupled from
// *studio.Model.
package board

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Geometry of the board's floating New task composer panel.
const (
	ComposerWidth  = 460
	ComposerHeight = 148
	ComposerPad    = 12
	ComposerGap    = 8
)

// ComposerRect places the New task form under the stage header inside canvas,
// clamping its width to fit narrow windows.
func ComposerRect(canvas stage.Rect, margin float64) (stage.Rect, bool) {
	width := math.Min(ComposerWidth, canvas.Width-2*margin)
	if width <= 0 {
		return stage.Rect{}, false
	}
	return stage.Rect{
		X:      canvas.X + margin,
		Y:      canvas.Y + margin + float64(stage.HeaderHeight),
		Width:  width,
		Height: ComposerHeight,
	}, true
}

// ValidateTitle trims a candidate task title and reports whether it is
// non-empty.
func ValidateTitle(raw string) (string, bool) {
	title := strings.TrimSpace(raw)
	return title, title != ""
}

// NormalizePriority returns a valid protocol.Priority, defaulting to
// PriorityNormal when raw is empty or unrecognized.
func NormalizePriority(raw string) protocol.Priority {
	p := protocol.Priority(strings.ToLower(strings.TrimSpace(raw)))
	if p.IsValid() {
		return p
	}
	return protocol.PriorityNormal
}

// PriorityOptions returns the ordered priority choices shown in task forms.
func PriorityOptions() []protocol.Priority {
	return []protocol.Priority{
		protocol.PriorityLow,
		protocol.PriorityNormal,
		protocol.PriorityHigh,
		protocol.PriorityUrgent,
	}
}

// PriorityTitle returns the display word for a priority level.
func PriorityTitle(p protocol.Priority) string {
	switch NormalizePriority(string(p)) {
	case protocol.PriorityLow:
		return "Low"
	case protocol.PriorityHigh:
		return "High"
	case protocol.PriorityUrgent:
		return "Urgent"
	default:
		return "Normal"
	}
}

// StatusToneToken maps a work item status to the semantic palette token used
// by board badges and inspector accents.
func StatusToneToken(status protocol.WorkStatus) string {
	switch status {
	case protocol.WorkStatusDone:
		return "statusSuccess"
	case protocol.WorkStatusBlocked:
		return "signalRed"
	case protocol.WorkStatusReview:
		return "statusReview"
	case protocol.WorkStatusInProgress:
		return "accentBot"
	default:
		return "accentHoney"
	}
}

// ComposerProps supplies the narrow state and callbacks required to render the
// board's floating New task form.
type ComposerProps struct {
	Rect                   stage.Rect
	Draft                  *ui.Signal[string]
	Description            *ui.Signal[string]
	Priority               *ui.Signal[string]
	Placeholder            func() string
	DescriptionPlaceholder func() string
	PriorityLabel          func(protocol.Priority) string
	AddLabel               func() string
	CancelLabel            func() string
	OnSubmit               func()
	OnCancel               func()
}

// ComposerView renders the floating New task form using uikit primitives.
func ComposerView(th uikit.Theme, props ComposerProps) {
	placeholder := props.Placeholder
	if placeholder == nil {
		placeholder = func() string { return "Task title" }
	}
	descPlaceholder := props.DescriptionPlaceholder
	if descPlaceholder == nil {
		descPlaceholder = func() string { return "Description (optional)" }
	}
	priorityLabel := props.PriorityLabel
	if priorityLabel == nil {
		priorityLabel = PriorityTitle
	}
	addLabel := props.AddLabel
	if addLabel == nil {
		addLabel = func() string { return "Add task" }
	}
	cancelLabel := props.CancelLabel
	if cancelLabel == nil {
		cancelLabel = func() string { return "Cancel" }
	}
	ui.Column().Label("New task form").Style(
		s.Position(s.Absolute), s.Left(float32(props.Rect.X)), s.Top(float32(props.Rect.Y)),
		s.Width(float32(props.Rect.Width)), s.MinHeight(float32(props.Rect.Height)),
		s.Padding(ComposerPad), s.Gap(ComposerGap), s.Radius(uikit.CornerPanel), s.Overflow(s.Clip),
		s.Background(th.Token("bgElevated")), s.BorderWidth(1), s.BorderColor(th.Token("borderDefault")),
		uikit.PanelShadow(th),
	).Children(func() {
		ui.TextInput(props.Draft).Placeholder(placeholder).OnSubmit(props.OnSubmit).
			Label("Task title").AutoFocus().Style(s.Width(s.Fill), s.MinWidth(0))
		if props.Description != nil {
			ui.TextInput(props.Description).Placeholder(descPlaceholder).OnSubmit(props.OnSubmit).
				Label("Task description").Style(s.Width(s.Fill), s.MinWidth(0))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(ComposerGap), s.Align(s.Center), s.Wrap(true)).Children(func() {
			if props.Priority != nil {
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.Wrap(true)).Children(func() {
					for _, opt := range PriorityOptions() {
						p := opt
						uikit.PillButton(
							th,
							"Task priority "+PriorityTitle(p),
							func() string { return priorityLabel(p) },
							func() bool { return NormalizePriority(props.Priority.Get()) == p },
							func() { props.Priority.Set(string(p)) },
						)
					}
				})
			} else {
				ui.Box().Style(s.Grow(1))
			}
			ui.Row().Style(s.Gap(ComposerGap), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				uikit.PillButton(th, "Add task", addLabel, nil, props.OnSubmit)
				uikit.PillButton(th, "Cancel the new task", cancelLabel, nil, props.OnCancel)
			})
		})
	})
}
