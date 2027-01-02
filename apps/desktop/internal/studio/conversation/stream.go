package conversation

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Stream layout metrics shared between the conversation stream and Studio shell.
const (
	StreamPadding  = 18
	StreamSide     = 24
	StreamGap      = 16
	Avatar         = 36
	AvatarGap      = 12
	Gutter         = Avatar + AvatarGap
	StepIcon       = 14
	StepGap        = 8
	ComposerInset  = 16
	ComposerField  = 78
	ComposerLines  = 8
	ComposerHeight = ComposerInset + ComposerField
	StatusInset    = ComposerHeight + 12
	JumpThreshold  = 24
	PageShare      = 0.9
	ThumbWidth     = 6
	ThumbMin       = 24
	ThumbInset     = 4
)

// EntryID returns the stable identifier for one transcript entry.
func EntryID(entry stage.ConversationEntry) string {
	switch entry.Kind {
	case stage.EntryBotMessage:
		return entry.Message.ID
	case stage.EntryWorkGroup:
		return entry.Group.ID
	case stage.EntryUIArtifact:
		return entry.Artifact.ArtifactID
	default:
		return ""
	}
}

// VerdictToken maps a subagent review verdict to a semantic palette token.
func VerdictToken(verdict protocol.ReviewVerdict) string {
	switch verdict {
	case protocol.VerdictApprove:
		return "statusSuccess"
	case protocol.VerdictConcerns:
		return "statusReview"
	case protocol.VerdictReject:
		return "signalRed"
	default:
		return "textMuted"
	}
}

// ScrollThumbMetrics computes the vertical position and height of the
// conversation scrollbar thumb inside the viewport.
func ScrollThumbMetrics(height, span, offset float32) (top, thumbHeight float32, shown bool) {
	if height <= 0 || span <= 0 {
		return 0, 0, false
	}
	limit := height - span
	if limit <= 0 {
		return 0, 0, false
	}
	thumbHeight = span * span / height
	if thumbHeight < ThumbMin {
		thumbHeight = ThumbMin
	}
	room := span - thumbHeight
	if offset < 0 {
		offset = 0
	}
	if offset > limit {
		offset = limit
	}
	top = room * (1 - offset/limit)
	return top, thumbHeight, true
}

// GenUIAckRefused reports whether an action acknowledgement represents a
// rejection or failure.
func GenUIAckRefused(ack protocol.UIActionAck) bool {
	switch ack.Status {
	case protocol.UIActionAckDenied, protocol.UIActionAckSessionInactive, protocol.UIActionAckError:
		return true
	default:
		return false
	}
}

// GenUIAckReason extracts the human-readable failure reason from an ack.
func GenUIAckReason(ack protocol.UIActionAck, format func(string, ...any) string) string {
	if message := strings.TrimSpace(ack.Message); message != "" {
		return message
	}
	if format != nil {
		return format("The host refused the action (%s)", string(ack.Status))
	}
	return "The host refused the action (" + string(ack.Status) + ")"
}

// GenUIApprovalNode walks a declarative UI tree to find the approval node
// matching approvalID and decodes its props.
func GenUIApprovalNode(node protocol.DeclarativeUINode, approvalID string) (string, protocol.ApprovalProps, bool) {
	if node.Type == protocol.UINodeApproval && len(node.Props) > 0 {
		var props protocol.ApprovalProps
		if err := json.Unmarshal(node.Props, &props); err == nil && props.ApprovalID == approvalID {
			return node.ID, props, true
		}
	}
	for _, child := range node.Children {
		if nodeID, props, found := GenUIApprovalNode(child, approvalID); found {
			return nodeID, props, true
		}
	}
	return "", protocol.ApprovalProps{}, false
}

// Chip renders a compact pill badge in the conversation stream.
func Chip(th uikit.Theme, label, token string) {
	ui.Row().Label(label).Style(
		s.MinHeight(22), s.Padding(2, 10), s.Radius(uikit.CornerPill), s.NoShrink(true),
		s.Justify(s.Center), s.Align(s.Center),
		s.Background(th.ChipFill(token)),
	).Children(func() {
		ui.Text(label).Style(
			th.TextAttr(10, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(th.Token("textPrimary"))),
		)
	})
}

// ScrollThumbView renders the slim floating conversation scrollbar thumb.
func ScrollThumbView(th uikit.Theme, label string, top, height float32) {
	ui.Box().Label(label).Style(
		s.Position(s.Absolute), s.Right(ThumbInset), s.Width(ThumbWidth),
		s.Top(top), s.Height(height), s.Radius(ThumbWidth/2), s.NoShrink(true),
		s.Background(th.Token("borderStrong")),
	)
}

// JumpToBottomButton renders the floating button that returns the reader to the
// tail of the conversation stream.
func JumpToBottomButton(th uikit.Theme, label string, icon func(), onClick func()) {
	button := uikit.AsButton(ui.Row()).Label(label).Tooltip(label).Style(
		s.Position(s.Absolute), s.Right(StreamSide), s.Bottom(StreamPadding),
		s.Height(32), s.Padding(0, 12), s.Gap(6), s.NoShrink(true),
		s.Align(s.Center), s.Radius(uikit.CornerControl), s.Cursor(s.CursorPointer),
		s.Background(th.Token("bgElevated")), s.BorderWidth(1), s.BorderColor(th.Token("borderDefault")),
		uikit.PanelShadow(th),
	).OnClick(onClick)
	uikit.HoverFill(button, th, uikit.CornerControl)
	button.Children(func() {
		if icon != nil {
			icon()
		}
		ui.Text(label).Style(
			th.TextAttr(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(th.Token("textSecondary"))),
		)
	})
}

// EmptyView renders the welcome header shown in an empty conversation.
func EmptyView(th uikit.Theme, title, body string, icon func()) {
	ui.Column().Style(s.Gap(6), s.Padding(0, 0, 6, 0), s.MaxWidth(560)).Children(func() {
		ui.Row().Children(func() {
			if icon != nil {
				icon()
			}
		})
		ui.Text(title).Style(th.TextAttr(22, s.FontWeight(s.Bold), s.SingleLine(false)), s.TextColor(th.Token("textPrimary")))
		ui.Text(body).Style(th.TextAttr(13, s.SingleLine(false)), s.TextColor(th.Token("textSecondary")))
	})
}

// ResultCard renders a subagent result card inside an open work group.
func ResultCard(th uikit.Theme, label string, result protocol.SubagentResultCard, icon func()) {
	role := strings.TrimSpace(string(result.Role))
	model := strings.TrimSpace(result.Model)
	ui.Column().Label(label).Style(
		s.Margin(4, 0, 0, StepIcon+StepGap), s.Padding(14), s.Radius(uikit.CornerCard),
		s.Background(th.Token("bgSurface")), s.Gap(6), uikit.CardShadow(th),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if icon != nil {
				icon()
			}
			ui.Text(result.Title).Style(
				th.TextAttr(12, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(th.Token("textPrimary"))),
			)
			if result.DurationMs > 0 {
				ui.Text(stage.FormatDuration(result.DurationMs)).Style(
					th.MetaAttr(), s.FontFeatures("tnum"), s.TextColor(th.Token("textMuted")),
				)
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if result.Verdict != "" {
				Chip(th, string(result.Verdict), VerdictToken(result.Verdict))
			}
			if role != "" {
				ui.Text(role).Style(th.MetaAttr(), s.NoShrink(true), s.TextColor(th.Token("textMuted")))
			}
			if model != "" {
				ui.Text(model).Style(th.MetaAttr(), s.MinWidth(0), s.TextColor(th.Token("textMuted")))
			}
		})
		if result.Summary != "" {
			ui.Text(result.Summary).Style(
				th.TextAttr(12, s.SingleLine(false), s.TextColor(th.Token("textSecondary"))),
			)
		}
	})
}
