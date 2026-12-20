package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// notificationActionArtifact builds one notification_action artifact bound to a
// notification by its id, with the micro action a WorkBee offers on the alert.
func notificationActionArtifact(t *testing.T, notificationID string) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          "genui-notification-" + notificationID,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		WorkID:      notificationID,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierSubagent,
		Title:       "Daemon link blocked",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    "notif-root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":6}`),
			Children: []protocol.DeclarativeUINode{{
				ID:       "notif-retry",
				Type:     protocol.UINodeButton,
				Text:     "Restart the daemon link",
				ActionID: "notif-retry",
			}},
		},
		ResolvedActions: []protocol.UIResolvedAction{{
			ActionID: "notif-retry",
			Target:   protocol.UIActionTargetAgentReply,
		}},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("notification artifact is not valid: %v", err)
	}
	return artifact
}

// TestNotificationAlertEmbedsGenuiMicroActions proves a high priority alert of
// the notification center carries the WorkBee's micro actions: the artifact the
// host bound to the alert paints in its row, and its button answers through the
// existing GenUI dispatch pipeline with the delivered ack and no lock left held.
// A warning notification gets no micro actions even when an artifact names it.
func TestNotificationAlertEmbedsGenuiMicroActions(t *testing.T) {
	model, tt := newTestWindow(t)
	alert := notificationActionArtifact(t, "n-blocked")
	warning := notificationActionArtifact(t, "n-review")
	warning.Title = "Review reminder"
	if !model.genui.Upsert("", alert) {
		t.Fatal("the alert artifact was refused by the feed")
	}
	if !model.genui.Upsert("", warning) {
		t.Fatal("the warning artifact was refused by the feed")
	}

	click(t, tt, "Notifications")
	if !tt.HasText("Notification center") {
		t.Fatal("the bell did not open the notification center")
	}
	if !tt.HasText(alert.Title) {
		t.Fatalf("the alert row does not embed the micro actions %q: %q", alert.Title, tt.Texts())
	}
	if tt.HasText(warning.Title) {
		t.Error("a warning notification embedded micro actions, which only an alert carries")
	}

	click(t, tt, "Restart the daemon link")
	if got := model.genui.LastActionLine(alert.ID); got != string(protocol.UIActionAckDelivered) {
		t.Fatalf("the micro action outcome = %q, want the delivered ack", got)
	}
	if model.genuiState.Artifact(alert.ID).Pending(genuiClickScope("notif-retry")) {
		t.Error("the micro action left its in-flight lock held")
	}
	tt.Frame()
	if !tt.HasText("Last event: " + string(protocol.UIActionAckDelivered)) {
		t.Errorf("the alert does not report the answered micro action: %q", tt.Texts())
	}
}
