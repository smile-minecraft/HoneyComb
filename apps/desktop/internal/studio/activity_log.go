package studio

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Strip a session checkout prefix only, never rewrite the original command.
var sessionPath = regexp.MustCompile(`(?:\.\./)*(?:/|[A-Za-z]:/)?(?:[^/\s]+/)*worktrees/sessions/[^/\s]+/`)

func activitySummary(step protocol.TurnWorkStep) (string, string) {
	label := strings.TrimSpace(step.Label)
	detail := stepDetailLine(step.Detail)
	if name, ok := strings.CutPrefix(label, "MCP Tool "); ok {
		if detail == name {
			detail = ""
		}
		label = strings.ReplaceAll(strings.TrimSpace(name), "_", " ")
	}
	if label == "File" && step.FilePath != "" {
		label += " " + step.FilePath
	}
	if strings.HasPrefix(detail, "{") || strings.HasPrefix(detail, "[{") || strings.HasPrefix(detail, "[\"") {
		// Stream previews can be cut off mid-object. Only surface known text fields.
		var result struct {
			Summary string
			Error   string
			Message string
		}
		raw := detail
		detail = ""
		if json.Unmarshal([]byte(raw), &result) == nil {
			for _, v := range []string{result.Error, result.Summary, result.Message} {
				if strings.TrimSpace(v) != "" {
					detail = stepDetailLine(v)
					break
				}
			}
		}
	}
	label = sessionPath.ReplaceAllString(label, "")
	detail = sessionPath.ReplaceAllString(detail, "")
	if detail == label || strings.HasSuffix(label, " "+detail) {
		detail = ""
	}
	return label, detail
}

// Keep the latest activity visible even for a long running turn. Earlier
// rows are reachable without scrolling the transcript away from the reply.
func (m *Model) activityLog(steps []protocol.TurnWorkStep) {
	if len(steps) == 0 {
		return
	}
	const visible = 8
	rows := func() {
		for _, step := range steps {
			label, detail := activitySummary(step)
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(22), s.Gap(conversationStepGap), s.Align(s.Center)).Children(func() {
				m.iconView(conversationStepIconName(step), conversationStepIcon, conversationStepToken(step.Status))
				ui.Text(label).Style(m.uiText(12, s.SingleLine(true), s.TextColor(m.tok("textSecondary"))), s.MinWidth(0), s.Shrink(1)).TooltipTruncated()
				if detail != "" {
					ui.Text(detail).Style(m.uiText(11, s.SingleLine(true), s.TextColor(m.tok("textMuted"))), s.Grow(1), s.Basis(0), s.MinWidth(0)).TooltipTruncated()
				} else {
					ui.Box().Style(s.Grow(1))
				}
				if step.DurationMs > 0 {
					duration := stage.FormatDuration(step.DurationMs)
					if step.DurationMs < 1000 {
						duration = fmt.Sprintf("%d ms", step.DurationMs)
					}
					ui.Text(duration).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
			})
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 11), s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		if len(steps) <= visible {
			rows()
			return
		}
		ui.ScrollView().FollowEnd().Label("Activity history").Style(s.Width(s.Fill), s.Height(22*visible)).Children(rows)
	})
}
