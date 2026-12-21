package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Identifiers of the GenUI fixture the remote device tests render: one inline
// card with a button that exposes a resolved navigation action.
const (
	remoteGenUISessionID  = "sess_remote_genui"
	remoteGenUIArtifactID = "art_remote_genui"
	remoteGenUIStackID    = "stack_remote_genui"
	remoteGenUIButtonID   = "btn_remote_genui"
	remoteGenUIActionID   = "act_remote_genui_open"
)

// remoteGenUIDevice is one paired device: the bearer token it presents and the
// id the daemon resolved for it.
type remoteGenUIDevice struct {
	token    string
	deviceID string
}

// remoteGenUINavigateArtifact is one inline card the mobile subset renders: a
// button whose resolved action is a client side navigation, so the host settles
// the tap without waiting for a supervision tree.
func remoteGenUINavigateArtifact(sessionID, artifactID string) protocol.UIArtifact {
	return protocol.UIArtifact{
		ID:          artifactID,
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   "prj_genui",
		SessionID:   sessionID,
		WorkID:      "work_genui",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       "Rollout status",
		Tree: protocol.DeclarativeUINode{
			ID:    remoteGenUIStackID,
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
			Children: []protocol.DeclarativeUINode{{
				ID:       remoteGenUIButtonID,
				Type:     protocol.UINodeButton,
				Text:     "Open the rollout",
				ActionID: remoteGenUIActionID,
				Props:    json.RawMessage(`{"variant":"primary"}`),
			}},
		},
		ResolvedActions: []protocol.UIResolvedAction{{
			ActionID: remoteGenUIActionID,
			Label:    "Open the rollout",
			Target:   protocol.UIActionTargetUINavigate,
		}},
	}
}

// pairRemoteGenUIDevice pairs one device with the daemon and returns the token
// it presents and the id the pairing gave it.
func pairRemoteGenUIDevice(t *testing.T, daemon *Daemon, name string) remoteGenUIDevice {
	t.Helper()
	code, _, err := daemon.Pairing().CreatePairingCode(name)
	if err != nil {
		t.Fatalf("CreatePairingCode() error = %v", err)
	}
	token, device, err := daemon.Pairing().Exchange(code, name)
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if token == "" || device.ID == "" {
		t.Fatalf("Exchange() = %q / %+v, want a token and a device", token, device)
	}
	return remoteGenUIDevice{token: token, deviceID: device.ID}
}

// remoteGenUIServer serves the authenticated listener of the daemon over a TCP
// loopback origin, which is what a paired phone talks to.
func remoteGenUIServer(t *testing.T, daemon *Daemon) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(daemon.RemoteHandler())
	t.Cleanup(server.Close)
	return server
}

// remoteGenUIClient builds the production remote client of one paired device
// against a loopback origin.
func remoteGenUIClient(t *testing.T, baseURL, token string) *client.RemoteClient {
	t.Helper()
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               baseURL,
		Token:                 token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	return remote
}

// remoteGenUIRPCError is the JSON-RPC error object of one raw gateway answer.
type remoteGenUIRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// remoteGenUIRPCAnswer is one raw gateway answer, so a test can assert the HTTP
// status and the JSON-RPC error code an unverified device is refused with.
type remoteGenUIRPCAnswer struct {
	HTTPStatus int
	Result     json.RawMessage
	Error      *remoteGenUIRPCError
}

// remoteGenUICall posts one JSON-RPC request to the authenticated listener with
// the token it is given, which may be empty.
func remoteGenUICall(t *testing.T, baseURL, token, method string, params any) remoteGenUIRPCAnswer {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("encode the %s request: %v", method, err)
	}
	request, err := http.NewRequest(http.MethodPost, baseURL+"/rpc", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build the %s request: %v", method, err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s over the authenticated listener: %v", method, err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the %s answer: %v", method, err)
	}
	answer := remoteGenUIRPCAnswer{HTTPStatus: response.StatusCode}
	var envelope struct {
		Result json.RawMessage      `json:"result"`
		Error  *remoteGenUIRPCError `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode the %s answer %q: %v", method, raw, err)
	}
	answer.Result = envelope.Result
	answer.Error = envelope.Error
	return answer
}

// TestRemoteDeviceDispatchesAGenUIActionOverTCPLoopback is the end to end path
// of a paired phone: the authenticated listener of honeycombd serves
// genui.dispatchAction over TCP loopback, the device presents the token of its
// pairing, and the answer is the acknowledgement of the GenUI runtime.
func TestRemoteDeviceDispatchesAGenUIActionOverTCPLoopback(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	device := pairRemoteGenUIDevice(t, daemon, "phone")
	server := remoteGenUIServer(t, daemon)
	rendered, err := daemon.GenUI().Render(ctx, remoteGenUINavigateArtifact(remoteGenUISessionID, remoteGenUIArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	remote := remoteGenUIClient(t, server.URL, device.token)
	ack, err := remote.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_remote_click",
		ArtifactID:      remoteGenUIArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          remoteGenUIButtonID,
		ActionID:        remoteGenUIActionID,
		Target:          protocol.UIActionTargetUINavigate,
		Actor:           "human:operator",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction() over the authenticated listener error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("device ack = %+v, want the delivered navigation", ack)
	}
	if ack.RequestID != "req_remote_click" {
		t.Fatalf("device ack request id = %q, want the request id it sent", ack.RequestID)
	}
}

// TestRemoteDeviceActionIsRecordedUnderTheDeviceIdentity checks that the actor
// of a device action is the identity the gateway authenticated: the actor the
// event claims for itself is overwritten, and the audit trail names the device.
func TestRemoteDeviceActionIsRecordedUnderTheDeviceIdentity(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	device := pairRemoteGenUIDevice(t, daemon, "phone")
	server := remoteGenUIServer(t, daemon)
	rendered, err := daemon.GenUI().Render(ctx, remoteGenUINavigateArtifact(remoteGenUISessionID, remoteGenUIArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	remote := remoteGenUIClient(t, server.URL, device.token)
	if _, err := remote.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_remote_identity",
		ArtifactID:      remoteGenUIArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          remoteGenUIButtonID,
		ActionID:        remoteGenUIActionID,
		Target:          protocol.UIActionTargetUINavigate,
		Actor:           "local",
		Timestamp:       testTime,
	}); err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}

	audit := genuiAuditRecords(t, daemon.events)
	if len(audit) != 1 {
		t.Fatalf("audit records = %d, want the one device action", len(audit))
	}
	if want := "device:" + device.deviceID; audit[0].Actor != want {
		t.Fatalf("audit actor = %q, want the paired device identity %q", audit[0].Actor, want)
	}
	if audit[0].Actor == "local" || audit[0].Actor == "human:operator" {
		t.Fatalf("audit actor = %q, want the device identity instead of the claimed actor", audit[0].Actor)
	}
}

// remoteGenUIDispatchEvent is the tap a device raises on the fixture card.
func remoteGenUIDispatchEvent(requestID string, version int) protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      remoteGenUIArtifactID,
		ArtifactVersion: version,
		NodeID:          remoteGenUIButtonID,
		ActionID:        remoteGenUIActionID,
		Target:          protocol.UIActionTargetUINavigate,
		Actor:           "human:operator",
		Timestamp:       testTime,
	}
}

// TestRemoteGatewayRefusesUnverifiedAndRevokedDeviceTokens proves the device
// boundary: a request without a token, with a token the daemon never issued and
// with the token of a revoked device are all refused before the GenUI runtime
// sees them.
func TestRemoteGatewayRefusesUnverifiedAndRevokedDeviceTokens(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	server := remoteGenUIServer(t, daemon)
	paired := pairRemoteGenUIDevice(t, daemon, "phone")
	revoked := pairRemoteGenUIDevice(t, daemon, "tablet")
	if err := daemon.Pairing().Revoke(revoked.deviceID); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
	rendered, err := daemon.GenUI().Render(ctx, remoteGenUINavigateArtifact(remoteGenUISessionID, remoteGenUIArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	settledSeq := daemon.events.LastSeq()

	cases := []struct {
		name  string
		token string
	}{
		{name: "no token", token: ""},
		{name: "unknown token", token: "hcdev_not-a-token-this-daemon-issued"},
		{name: "revoked device", token: revoked.token},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := remoteGenUICall(t, server.URL, tc.token, client.MethodGenUIDispatchAction,
				remoteGenUIDispatchEvent("req_refused_"+strings.ReplaceAll(tc.name, " ", "_"), rendered.Revision))
			if answer.HTTPStatus != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 for %s", answer.HTTPStatus, tc.name)
			}
			if answer.Error == nil || answer.Error.Code != -32001 {
				t.Fatalf("error = %+v, want the unauthorized code -32001", answer.Error)
			}
		})
	}

	// None of the refused requests reached the runtime: no event of the log was
	// written and no audit record exists.
	if after := daemon.events.LastSeq(); after != settledSeq {
		t.Fatalf("event log last seq = %d, want the %d the refusals left behind", after, settledSeq)
	}
	if audit := genuiAuditRecords(t, daemon.events); len(audit) != 0 {
		t.Fatalf("audit records = %d, want none for refused devices", len(audit))
	}
	// The device of the same pairing that was not revoked still gets through, so
	// the refusals are the revoked token and not the listener.
	remote := remoteGenUIClient(t, server.URL, paired.token)
	ack, err := remote.DispatchGenUIAction(ctx, remoteGenUIDispatchEvent("req_paired_click", rendered.Revision))
	if err != nil {
		t.Fatalf("DispatchGenUIAction() of the paired device error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("paired device ack = %+v, want delivered", ack)
	}
}

// TestRemoteDeviceActionFollowsTheRuntimeRulesOfALocalOperator proves a device
// action is not a shortcut: the repeat of one requestId replays the first ack,
// a target that does not match the resolved action is denied, an artifact
// version ahead of the current revision is an error ack, and a decision on a
// card that already left pending answers already_resolved. Every answer is the
// one the local operator gets for the same event.
func TestRemoteDeviceActionFollowsTheRuntimeRulesOfALocalOperator(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	server := remoteGenUIServer(t, daemon)
	device := pairRemoteGenUIDevice(t, daemon, "phone")
	remote := remoteGenUIClient(t, server.URL, device.token)
	local := genuiTestClient(t, daemon)
	rendered, err := daemon.GenUI().Render(ctx, remoteGenUINavigateArtifact(remoteGenUISessionID, remoteGenUIArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	click := remoteGenUIDispatchEvent("req_remote_rules", rendered.Revision)
	first, err := remote.DispatchGenUIAction(ctx, click)
	if err != nil {
		t.Fatalf("DispatchGenUIAction() of the device error = %v", err)
	}
	if first.Status != protocol.UIActionAckDelivered {
		t.Fatalf("device ack = %+v, want delivered", first)
	}
	replayed, err := remote.DispatchGenUIAction(ctx, click)
	if err != nil {
		t.Fatalf("the repeated device dispatch error = %v", err)
	}
	if replayed != first {
		t.Fatalf("the repeated requestId answered %+v, want the %+v it answered first", replayed, first)
	}
	if audit := genuiAuditRecords(t, daemon.events); len(audit) != 1 {
		t.Fatalf("audit records = %d, want the repeat not to route a second time", len(audit))
	}

	claimed := remoteGenUIDispatchEvent("req_remote_claim", rendered.Revision)
	claimed.Target = protocol.UIActionTargetAgentReply
	deviceDenied, err := remote.DispatchGenUIAction(ctx, claimed)
	if err != nil {
		t.Fatalf("the mismatched target dispatch error = %v", err)
	}
	localClaimed := claimed
	localClaimed.RequestID = "req_local_claim"
	operatorDenied, err := local.DispatchGenUIAction(ctx, localClaimed)
	if err != nil {
		t.Fatalf("the local mismatched target dispatch error = %v", err)
	}
	if deviceDenied.Status != protocol.UIActionAckDenied || operatorDenied.Status != protocol.UIActionAckDenied {
		t.Fatalf("mismatched target answered device %+v and local %+v, want both denied", deviceDenied, operatorDenied)
	}

	ahead := remoteGenUIDispatchEvent("req_remote_ahead", rendered.Revision+5)
	deviceAhead, err := remote.DispatchGenUIAction(ctx, ahead)
	if err != nil {
		t.Fatalf("the stale version dispatch error = %v", err)
	}
	localAhead := ahead
	localAhead.RequestID = "req_local_ahead"
	operatorAhead, err := local.DispatchGenUIAction(ctx, localAhead)
	if err != nil {
		t.Fatalf("the local stale version dispatch error = %v", err)
	}
	if deviceAhead.Status != protocol.UIActionAckError || operatorAhead.Status != protocol.UIActionAckError {
		t.Fatalf("a version ahead answered device %+v and local %+v, want both an error ack", deviceAhead, operatorAhead)
	}

}

// TestRemoteGatewayKeepsClosingASurfaceOnTheTrustedSocket proves the boundary
// the device action opened stops at the action: genui.closeSurface is still
// only served on the trusted socket, so a paired device cannot retire the card
// of another participant.
func TestRemoteGatewayKeepsClosingASurfaceOnTheTrustedSocket(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	server := remoteGenUIServer(t, daemon)
	device := pairRemoteGenUIDevice(t, daemon, "phone")
	remote := remoteGenUIClient(t, server.URL, device.token)
	if _, err := daemon.GenUI().Render(ctx, remoteGenUINavigateArtifact(remoteGenUISessionID, remoteGenUIArtifactID)); err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	_, err := remote.CloseGenUISurface(ctx, remoteGenUIArtifactID)
	if err == nil {
		t.Fatal("CloseGenUISurface() over the authenticated listener succeeded, want method not found")
	}
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("CloseGenUISurface() error = %v, want a JSON-RPC error", err)
	}
	if rpcErr.Code != -32601 {
		t.Fatalf("CloseGenUISurface() error = %+v, want method not found -32601", rpcErr)
	}
	answer := remoteGenUICall(t, server.URL, device.token, client.MethodGenUICloseSurface, protocol.GenUICloseSurfaceRequest{ArtifactID: remoteGenUIArtifactID})
	if answer.Error == nil || answer.Error.Code != -32601 {
		t.Fatalf("raw closeSurface answer = %+v, want method not found", answer.Error)
	}

	// The artifact is still served: the refusal left the surface alone.
	snapshot, err := remote.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != remoteGenUIArtifactID {
		t.Fatalf("snapshot artifacts = %+v, want the %s the device could not close", snapshot.Artifacts, remoteGenUIArtifactID)
	}
}

// TestRemoteDeviceDecisionOnAnAlreadyResolvedCardAnswersAlreadyResolved seeds a
// card that a runtime with an applying router decided, reopens the daemon on the
// same store and raises the same decision from a paired device. The answer is
// already_resolved and the card stays approved, exactly as for the local
// operator, so a phone cannot approve a card a second time.
func TestRemoteDeviceDecisionOnAnAlreadyResolvedCardAnswersAlreadyResolved(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	store, err := genui.NewFileStore(filepath.Join(dir, genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	seed, err := genui.NewRuntime(store,
		genui.WithClock(func() time.Time { return testTime }),
		genui.WithActionRouter(genui.ActionRouterFunc(genuiDecidingRouter)))
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	rendered, err := seed.Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	applied, err := seed.HandleAction(ctx, "human:seed", protocol.UIActionEvent{
		RequestID:       "req_decided_once",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:seed",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if applied.Status != protocol.UIActionAckDelivered {
		t.Fatalf("seeded decision ack = %+v, want delivered", applied)
	}

	daemon := genuiTestDaemon(t, dir, &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	server := remoteGenUIServer(t, daemon)
	device := pairRemoteGenUIDevice(t, daemon, "phone")
	remote := remoteGenUIClient(t, server.URL, device.token)
	local := genuiTestClient(t, daemon)
	decision := func(requestID, actor string) protocol.UIActionEvent {
		return protocol.UIActionEvent{
			RequestID:       requestID,
			ArtifactID:      genuiTestArtifactID,
			ArtifactVersion: rendered.Revision,
			NodeID:          genuiTestApprovalID,
			ActionID:        genuiTestApproveAct,
			Target:          protocol.UIActionTargetApprovalDecision,
			Actor:           actor,
			Timestamp:       testTime,
		}
	}

	deviceAgain, err := remote.DispatchGenUIAction(ctx, decision("req_remote_decided_twice", "human:operator"))
	if err != nil {
		t.Fatalf("the device decision on a decided card error = %v", err)
	}
	if deviceAgain.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("device decision ack = %+v, want already_resolved", deviceAgain)
	}
	if deviceAgain.UpdatedRevision != 0 {
		t.Fatalf("device decision updated revision = %d, want 0", deviceAgain.UpdatedRevision)
	}
	operatorAgain, err := local.DispatchGenUIAction(ctx, decision("req_local_decided_twice", "local"))
	if err != nil {
		t.Fatalf("the local decision on a decided card error = %v", err)
	}
	if operatorAgain.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("local decision ack = %+v, want already_resolved", operatorAgain)
	}
	if records := genuiAuditRecords(t, daemon.events); len(records) != 0 {
		t.Fatalf("audit records = %+v, want none: a resolved approval never reaches the router", records)
	}

	snapshot, err := remote.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if got := approvalStatusOf(t, artifactByID(t, snapshot, genuiTestArtifactID)); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the device decision = %q, want the card still approved", got)
	}
}
