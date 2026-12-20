package deck

import (
	"encoding/json"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The demo artifacts stand in for the artifacts a live honeycombd serves: they
// carry the same protocol shape, so the deck paths that open, patch, pin and
// close a surface and the Side Chat card paths run against data the host could
// have produced.
const (
	// DemoEphemeralArtifactID names the demo ephemeral surface of the deck.
	DemoEphemeralArtifactID = "art_demo_release_gates"
	// DemoSideChatCardID names the demo compact card of the Side Chat surface.
	DemoSideChatCardID = "art_demo_release_checklist"
)

// demoArtifactTime is the fixed timestamp of every demo artifact, so a demo
// surface renders the same bytes on every run.
func demoArtifactTime() time.Time { return time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC) }

// demoNode builds one declarative node of a demo tree, encoding its props from
// the typed prop bag the renderer validates them against.
func demoNode(id string, nodeType protocol.UINodeType, text, actionID string, props pluginui.Props, children ...protocol.DeclarativeUINode) protocol.DeclarativeUINode {
	node := protocol.DeclarativeUINode{
		ID:       id,
		Type:     nodeType,
		Text:     text,
		ActionID: actionID,
		Children: children,
	}
	if raw, err := json.Marshal(props); err == nil && string(raw) != "{}" {
		node.Props = raw
	}
	return node
}

// DemoEphemeralArtifact is the agent-opened surface the demo workspace puts in
// the deck: a release gate report with a pending approval and a refresh action,
// so the demo covers opening, patching, pinning and closing one surface.
func DemoEphemeralArtifact() protocol.UIArtifact {
	stamp := demoArtifactTime()
	return protocol.UIArtifact{
		ID:          DemoEphemeralArtifactID,
		SurfaceKind: protocol.UISurfaceEphemeralSurface,
		ProjectID:   "demo-project",
		SessionID:   "demo-session",
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierBot,
		Title:       "Release gates",
		Revision:    1,
		TTLSeconds:  900,
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "release.refresh", Target: protocol.UIActionTargetAgentReply, Label: "Refresh the gates"},
			{ActionID: "release.approve", Target: protocol.UIActionTargetApprovalDecision, Label: "Approve the release"},
			{ActionID: "release.reject", Target: protocol.UIActionTargetApprovalDecision, Label: "Reject the release"},
		},
		Tree: demoNode("ephemeral_root", protocol.UINodeStack, "", "",
			pluginui.Props{Direction: "vertical", Gap: 10},
			demoNode("ephemeral_header", protocol.UINodeStack, "", "",
				pluginui.Props{Direction: "horizontal", Align: "center", Gap: 8},
				demoNode("ephemeral_badge", protocol.UINodeBadge, "release ready", "",
					pluginui.Props{Token: pluginui.TokenStatusOK}),
				demoNode("ephemeral_metric", protocol.UINodeMetric, "", "",
					pluginui.Props{Label: "Gates green", Value: "2", Unit: "of 3", Delta: "one to go", Trend: protocol.UIMetricTrendUp}),
			),
			demoNode("ephemeral_summary", protocol.UINodeMarkdown, "", "",
				pluginui.Props{Content: "Two gates stand between this branch and the release."}),
			demoNode("ephemeral_progress", protocol.UINodeProgress, "", "",
				pluginui.Props{Label: "Release checks", Percent: 66, Markers: []float64{50, 100}, Tone: string(protocol.UIToneInfo)}),
			demoNode("ephemeral_gates", protocol.UINodeTable, "", "",
				pluginui.Props{
					Columns: []pluginui.Column{
						{Key: "gate", Title: "Gate"},
						{Key: "state", Title: "State"},
						{Key: "owner", Title: "Owner"},
					},
					Rows: []pluginui.TableRow{
						{Cells: map[string]string{"gate": "Unit tests", "state": "green", "owner": "build"}},
						{Cells: map[string]string{"gate": "Desktop smoke", "state": "green", "owner": "workbee"}},
						{Cells: map[string]string{"gate": "Release notes", "state": "pending", "owner": "scribe"}},
					},
				}),
			demoNode("ephemeral_approval", protocol.UINodeApproval, "", "",
				pluginui.Props{
					ApprovalID:      "ap_demo_release_gates",
					Title:           "Approve the release",
					Summary:         "Publishing the release tags the branch and notifies the team.",
					Risk:            protocol.ApprovalRiskMedium,
					Status:          protocol.ApprovalStatusPending,
					ApproveActionID: "release.approve",
					RejectActionID:  "release.reject",
				}),
			demoNode("ephemeral_actions", protocol.UINodeStack, "", "",
				pluginui.Props{Direction: "horizontal", Gap: 8},
				demoNode("ephemeral_refresh", protocol.UINodeButton, "Refresh gates", "release.refresh",
					pluginui.Props{Variant: "primary", Enabled: true}),
			),
		),
	}
}

// SyncDemoWorkspace keeps the demo workspace artifacts in step with the data
// mode the window reports. Entering the demo workspace seeds the demo ephemeral
// surface and the demo Side Chat card once, and leaving it retires them, so a
// live deck never shows demo data and a demo deck never opens empty. It reports
// whether it changed the deck.
//
// The seeded surface does not take the focus from the tab the user is on, and a
// demo surface the user closed stays closed: the mode switch is what brings the
// demo artifacts back, not the next frame.
func (d *Deck) SyncDemoWorkspace(demo bool) bool {
	if d.demoSeeded == demo {
		return false
	}
	d.demoSeeded = demo
	if !demo {
		// The demo artifacts leave with the workspace they belong to, so a pin
		// on demo data never blocks the switch to live data. The retirement is
		// its own path: a pinned surface is closed by the user explicitly, and
		// nothing else claims that. See RetireDemoWorkspace.
		d.RetireDemoWorkspace()
		return true
	}
	previous := d.active
	if _, err := d.OpenEphemeralSurface(DemoEphemeralArtifact()); err == nil {
		if previous != "" && d.active != previous {
			_ = d.Activate(previous)
		}
	}
	_ = d.ShareSideChatCard(DemoSideChatCardArtifact())
	return true
}

// RetireDemoWorkspace removes the demo workspace artifacts from the deck: the
// ephemeral surface, whatever pin state it is in, and the compact Side Chat
// card. It is what a data mode switch calls, not a close the user asked for,
// so it never passes for the explicit close a pinned surface needs.
func (d *Deck) RetireDemoWorkspace() {
	d.retireEphemeralSurface(DemoEphemeralArtifactID)
	_ = d.CloseSideChatCard(DemoSideChatCardID)
}

// DemoSideChatCardArtifact is the compact GenUI card the demo Side Chat surface
// shows beside its messages: an inline artifact whose density is the compact
// one, carrying the same pending approval so the card can be answered from the
// Side Chat.
func DemoSideChatCardArtifact() protocol.UIArtifact {
	stamp := demoArtifactTime()
	return protocol.UIArtifact{
		ID:          DemoSideChatCardID,
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   "demo-project",
		SessionID:   "demo-session",
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierBot,
		Title:       "Release checklist",
		Revision:    1,
		TTLSeconds:  900,
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "checklist.approve", Target: protocol.UIActionTargetApprovalDecision, Label: "Approve the checklist"},
			{ActionID: "checklist.reject", Target: protocol.UIActionTargetApprovalDecision, Label: "Reject the checklist"},
			{ActionID: "checklist.reopen", Target: protocol.UIActionTargetAgentReply, Label: "Ask for a re-check"},
		},
		Tree: demoNode("card_root", protocol.UINodeStack, "", "",
			pluginui.Props{Direction: "vertical", Gap: 8},
			demoNode("card_badge", protocol.UINodeBadge, "one gate open", "",
				pluginui.Props{Token: pluginui.TokenStatusReview}),
			demoNode("card_summary", protocol.UINodeMarkdown, "", "",
				pluginui.Props{Content: "Release notes are the last open gate."}),
			demoNode("card_approval", protocol.UINodeApproval, "", "",
				pluginui.Props{
					ApprovalID:      "ap_demo_release_checklist",
					Title:           "Ship the checklist",
					Summary:         "Confirming lets the agent finish the release notes gate.",
					Risk:            protocol.ApprovalRiskLow,
					Status:          protocol.ApprovalStatusPending,
					ApproveActionID: "checklist.approve",
					RejectActionID:  "checklist.reject",
				}),
			demoNode("card_reopen", protocol.UINodeButton, "Ask for a re-check", "checklist.reopen",
				pluginui.Props{Variant: "secondary", Enabled: true}),
		),
	}
}
