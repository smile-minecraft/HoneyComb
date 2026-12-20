package studio

import (
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// notificationActionMatch reports whether one GenUI micro-action artifact
// belongs to one notification. A notification is an app level alert with an id,
// a channel and a title, and an artifact is bound to it when the host names the
// notification in the artifact id or in its work id, or when both carry the
// same title. Anything looser would attach the micro actions of one alert to
// every other alert in the drawer.
func notificationActionMatch(artifact protocol.UIArtifact, item app.Notification) bool {
	if artifact.SurfaceKind != protocol.UISurfaceNotificationAction {
		return false
	}
	if id := strings.TrimSpace(item.ID); id != "" && (artifact.ID == id || strings.TrimSpace(artifact.WorkID) == id) {
		return true
	}
	title := strings.TrimSpace(item.Title)
	return title != "" && strings.EqualFold(strings.TrimSpace(artifact.Title), title)
}

// notificationGenuiActions returns the GenUI micro-action artifacts one
// notification carries, in publication order.
func (m *Model) notificationGenuiActions(item app.Notification) []protocol.UIArtifact {
	out := make([]protocol.UIArtifact, 0, 2)
	for _, artifact := range m.genui.artifactsOf(protocol.UISurfaceNotificationAction, "") {
		if notificationActionMatch(artifact, item) {
			out = append(out, artifact)
		}
	}
	return out
}

// notificationGenuiBlock draws the micro actions a high priority alert embeds.
// The buttons are the artifact's own: they render through the shared GenUI
// renderer and dispatch through the transcript pipeline with its request ids, so
// an answer reaches the host once however often the button is clicked.
func (m *Model) notificationGenuiBlock(item app.Notification) {
	if item.Severity != app.SeverityAlert {
		return
	}
	for _, artifact := range m.notificationGenuiActions(item) {
		m.genuiSurfaceCard(artifact, genuiDensityCompact)
	}
}
