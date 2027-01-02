package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// call sends one request and decodes its result.
func call(t *testing.T, started *testDaemon, method string, params, out any) {
	t.Helper()
	raw, err := started.client.Call(testContext(t), method, params)
	if err != nil {
		t.Fatalf("%s error = %v", method, err)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %s: %v (%s)", method, err, raw)
	}
}

// eventTypes lists the gateway event types after seq.
func eventTypes(t *testing.T, started *testDaemon, after int64) []string {
	t.Helper()
	events, err := started.client.ListEvents(testContext(t), after)
	if err != nil {
		t.Fatalf("ListEvents error = %v", err)
	}
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func containsType(types []string, want string) bool {
	for _, got := range types {
		if got == want {
			return true
		}
	}
	return false
}

// TestStudioProjectsAndWorkFlowThroughTheSocket registers a project, creates
// and moves a work item, and checks every step lands on the event stream.
func TestStudioProjectsAndWorkFlowThroughTheSocket(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := t.TempDir()

	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Studio", "rootPath": root}, &project)
	if project.ID == "" || project.Name != "Studio" {
		t.Fatalf("project.register = %+v", project)
	}
	var projects []engine.Project
	call(t, started, client.MethodProjectList, nil, &projects)
	if len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("project.list = %+v, want the registered project", projects)
	}

	var plan engine.Work
	call(t, started, client.MethodWorkCreate, engine.CreateWorkInput{ProjectID: project.ID, Kind: "plan", Title: "Studio plan"}, &plan)
	var task engine.Work
	call(t, started, client.MethodWorkCreate, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "Draw the rail", ParentID: plan.WorkID, Acceptance: []string{"rail draws"},
	}, &task)
	status := "in_progress"
	owner := "claude-code"
	var moved engine.Work
	call(t, started, client.MethodWorkUpdate, engine.UpdateWorkInput{
		WorkID: task.WorkID, ExpectedVersion: task.Version, Actor: owner, Status: &status, Owner: &owner,
	}, &moved)
	if moved.Status != status {
		t.Fatalf("work.update status = %q, want %q", moved.Status, status)
	}
	var items []engine.Work
	call(t, started, client.MethodWorkList, map[string]string{"projectId": project.ID}, &items)
	if len(items) != 2 {
		t.Fatalf("work.list = %d items, want the plan and the task", len(items))
	}
	var detail engine.WorkDetail
	call(t, started, client.MethodWorkGet, map[string]string{"workId": task.WorkID}, &detail)
	if detail.Work.Title != "Draw the rail" {
		t.Fatalf("work.get = %+v", detail.Work)
	}

	types := eventTypes(t, started, 0)
	if !containsType(types, eventProjectRegistered) || !containsType(types, eventWorkChanged) {
		t.Fatalf("events = %v, want project.registered and work.changed", types)
	}

	if _, err := started.client.Call(testContext(t), client.MethodProjectRegister, map[string]string{"name": "x", "rootPath": filepath.Join(root, "missing")}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("project.register of a missing root error = %v, want invalid params", err)
	}
}

// TestStudioSessionsPersistAndBroadcastMessages pins the session transcript:
// a sent message is stored, broadcast, and still there after a restart.
func TestStudioSessionsPersistAndBroadcastMessages(t *testing.T) {
	dir := t.TempDir()
	socketDir := shortSocketDir(t)
	start := func() *testDaemon {
		return startTestDaemon(t, func(cfg *Config) {
			cfg.DataDir = dir
			cfg.SocketPath = filepath.Join(socketDir, testSocketName)
		})
	}
	first := start()
	var session client.Session
	call(t, first, client.MethodSessionCreate, client.SessionCreate{ProjectID: "honeycomb", Title: "Studio native app"}, &session)
	if session.ID == "" || session.Tier != defaultSessionTier {
		t.Fatalf("session.create = %+v", session)
	}
	var other client.Session
	call(t, first, client.MethodSessionCreate, client.SessionCreate{ProjectID: "honeycomb", Title: "Release notes"}, &other)

	var message client.SessionMessage
	call(t, first, client.MethodSessionSend, client.SessionSend{SessionID: session.ID, Text: "繁體中文訊息 hello"}, &message)
	if message.Role != client.SessionRoleUser || message.Text != "繁體中文訊息 hello" {
		t.Fatalf("session.send = %+v", message)
	}
	var otherMessages []client.SessionMessage
	call(t, first, client.MethodSessionMessages, map[string]string{"sessionId": other.ID}, &otherMessages)
	if len(otherMessages) != 0 {
		t.Fatalf("the other session holds %d messages, want its own empty transcript", len(otherMessages))
	}
	if !containsType(eventTypes(t, first, 0), eventSessionMessage) {
		t.Fatal("session.send published no session.message event")
	}
	if _, err := first.client.Call(testContext(t), client.MethodSessionSend, client.SessionSend{SessionID: "ghost", Text: "x"}); rpcCode(err) != codeNotFound {
		t.Fatalf("session.send to an unknown session error = %v, want not found", err)
	}
	if err := first.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	second := start()
	var sessions []client.Session
	call(t, second, client.MethodSessionList, map[string]string{"projectId": "honeycomb"}, &sessions)
	if len(sessions) != 2 || sessions[0].MessageCount != 1 {
		t.Fatalf("session.list after restart = %+v", sessions)
	}
	var messages []client.SessionMessage
	call(t, second, client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 1 || messages[0].Text != "繁體中文訊息 hello" {
		t.Fatalf("session.messages after restart = %+v", messages)
	}
}

// TestStudioSessionRenameAndDelete pins session.rename and session.delete:
// the stored record and its transcript leave the session index and the
// transcript file, both changes land on the event stream, and the project
// folder is never touched.
func TestStudioSessionRenameAndDelete(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := projectFolder(t, "garden")
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root}, &project)

	var doomed, kept client.Session
	call(t, started, client.MethodSessionCreate, client.SessionCreate{ProjectID: project.ID, Title: "Doomed"}, &doomed)
	call(t, started, client.MethodSessionCreate, client.SessionCreate{ProjectID: project.ID, Title: "Kept"}, &kept)
	call(t, started, client.MethodSessionSend, client.SessionSend{SessionID: doomed.ID, Text: "remember me"}, nil)

	var renamed client.Session
	call(t, started, client.MethodSessionRename, client.SessionRename{SessionID: doomed.ID, Title: "  Renamed  "}, &renamed)
	if renamed.ID != doomed.ID || renamed.Title != "Renamed" || renamed.ProjectID != project.ID {
		t.Fatalf("session.rename = %+v, want the trimmed title on the same session", renamed)
	}
	var sessions []client.Session
	call(t, started, client.MethodSessionList, map[string]string{"projectId": project.ID}, &sessions)
	if len(sessions) != 2 || sessions[0].ID != doomed.ID || sessions[0].Title != "Renamed" {
		t.Fatalf("session.list after rename = %+v", sessions)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionRename, client.SessionRename{SessionID: doomed.ID, Title: " "}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("session.rename with an empty title error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionRename, client.SessionRename{SessionID: "ghost", Title: "x"}); rpcCode(err) != codeNotFound {
		t.Fatalf("session.rename of an unknown session error = %v, want not found", err)
	}

	var deleted client.SessionDeleteResult
	call(t, started, client.MethodSessionDelete, map[string]string{"sessionId": doomed.ID}, &deleted)
	if !deleted.OK || deleted.ID != doomed.ID {
		t.Fatalf("session.delete = %+v, want an acknowledgement", deleted)
	}
	sessions = nil
	call(t, started, client.MethodSessionList, map[string]string{"projectId": project.ID}, &sessions)
	if len(sessions) != 1 || sessions[0].ID != kept.ID {
		t.Fatalf("session.list after delete = %+v, want only the kept session", sessions)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionMessages, map[string]string{"sessionId": doomed.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("session.messages after delete error = %v, want not found", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionDelete, map[string]string{"sessionId": doomed.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("second session.delete error = %v, want not found", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionDelete, map[string]string{"sessionId": " "}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("session.delete without an id error = %v, want invalid params", err)
	}

	// The store keeps one index and one transcript per session, so the deleted
	// session has to be gone from both while the kept one is still indexed, and
	// the whole sessions file is never rewritten again.
	store, err := sessionstore.Open(testContext(t), sessionstore.Options{
		IndexPath:     filepath.Join(started.dir, sessionsIndexFileName),
		TranscriptDir: filepath.Join(started.dir, sessionsTranscriptDir),
		LegacyPath:    filepath.Join(started.dir, sessionsFileName),
	})
	if err != nil {
		t.Fatalf("open the session store: %v", err)
	}
	defer func() { _ = store.Close() }()
	stored, err := store.Sessions(testContext(t))
	if err != nil {
		t.Fatalf("read the session store: %v", err)
	}
	if len(stored) != 1 || stored[0].Session.ID != kept.ID {
		t.Fatalf("the session store holds %+v, want only the kept session", stored)
	}
	for _, snapshot := range stored {
		if snapshot.Session.Title == "Renamed" {
			t.Fatalf("the session store still holds the deleted session: %+v", snapshot.Session)
		}
	}
	transcripts, err := os.ReadDir(filepath.Join(started.dir, sessionsTranscriptDir))
	if err != nil {
		t.Fatalf("read the transcript directory: %v", err)
	}
	for _, entry := range transcripts {
		if strings.HasPrefix(entry.Name(), doomed.ID+"-") {
			t.Fatalf("the transcript of the deleted session is still there: %s", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(started.dir, sessionsFileName)); !os.IsNotExist(err) {
		t.Fatalf("sessions.json is written again: %v", err)
	}
	if roses, err := os.ReadFile(filepath.Join(root, "roses.txt")); err != nil || string(roses) != "red\n" {
		t.Fatalf("project file after delete = %q, %v, want it untouched", roses, err)
	}

	events, err := started.client.ListEvents(testContext(t), 0)
	if err != nil {
		t.Fatalf("ListEvents error = %v", err)
	}
	var sawRenamed, sawDeleted bool
	for _, event := range events {
		switch event.Type {
		case eventSessionRenamed:
			sawRenamed = true
			if !strings.Contains(string(event.Payload), `"title":"Renamed"`) || !strings.Contains(string(event.Payload), doomed.ID) {
				t.Errorf("session.renamed payload = %s, want the session id and new title", event.Payload)
			}
		case eventSessionDeleted:
			sawDeleted = true
			if !strings.Contains(string(event.Payload), `"sessionId":"`+doomed.ID+`"`) || !strings.Contains(string(event.Payload), `"projectId":"`+project.ID+`"`) {
				t.Errorf("session.deleted payload = %s, want the session and project ids", event.Payload)
			}
		}
	}
	if !sawRenamed || !sawDeleted {
		t.Fatalf("events = %v, want both session.renamed and session.deleted", eventTypes(t, started, 0))
	}
}

// TestStudioDeletesARunningSessionAndStopsItsAgent pins that session.delete
// stops the live agent of a working session before removing the record, while
// other sessions and the project folder stay as they were.
func TestStudioDeletesARunningSessionAndStopsItsAgent(t *testing.T) {
	d := startAgentDaemon(t)
	roses := filepath.Join(d.root, "roses.txt")
	before, err := os.ReadFile(roses)
	if err != nil {
		t.Fatal(err)
	}
	var doomed, kept client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Doomed"}, &doomed)
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Kept"}, &kept)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": doomed.ID, "text": "hang"}, nil)
	deadline := time.Now().Add(20 * time.Second)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": doomed.ID}, &state)
		if state.Draft != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent never started: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var deleted client.SessionDeleteResult
	d.call(client.MethodSessionDelete, map[string]string{"sessionId": doomed.ID}, &deleted)
	if !deleted.OK || deleted.ID != doomed.ID {
		t.Fatalf("session.delete = %+v, want an acknowledgement", deleted)
	}
	if err := d.try(client.MethodSessionState, map[string]string{"sessionId": doomed.ID}, nil); rpcCode(err) != codeNotFound {
		t.Fatalf("session.state of a deleted session error = %v, want not found", err)
	}
	var sessions []client.Session
	d.call(client.MethodSessionList, map[string]string{"projectId": d.project.ID}, &sessions)
	if len(sessions) != 1 || sessions[0].ID != kept.ID {
		t.Fatalf("session.list after delete = %+v, want only the kept session", sessions)
	}
	reopened, err := loadSessions(filepath.Join(d.dir, sessionsFileName), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if _, ok := reopened.Find(doomed.ID); ok {
		t.Fatalf("%s still holds the deleted session %s", sessionsFileName, doomed.ID)
	}
	after, err := os.ReadFile(roses)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("project file after delete = %q, want unchanged %q", after, before)
	}
	if !containsType(eventTypes(t, d.testDaemon, 0), eventSessionDeleted) {
		t.Fatal("session.delete published no session.deleted event")
	}

	d.call(client.MethodSessionSend, map[string]string{"sessionId": kept.ID, "text": "say still here"}, nil)
	if state := d.rest(kept.ID); state.Status != agentsession.StatusIdle {
		t.Fatalf("kept session state after delete = %+v, want idle", state)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": kept.ID}, &messages)
	if len(messages) != 2 || !strings.Contains(messages[1].Text, "still here") {
		t.Fatalf("kept session transcript = %+v", messages)
	}
}

// TestStudioNotificationsCountIntoTheBadge pins notifications.push and list.
func TestStudioNotificationsCountIntoTheBadge(t *testing.T) {
	started := startTestDaemon(t, nil)
	var item client.NotificationItem
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Review ready", ProjectID: "honeycomb", Level: "warning"}, &item)
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Build failed", Level: "error"}, nil)
	var feed []client.NotificationItem
	call(t, started, client.MethodNotificationsList, nil, &feed)
	if len(feed) != 2 || feed[0].Title != "Build failed" || !feed[0].Alert {
		t.Fatalf("notifications.list = %+v, want the newest first", feed)
	}
	var badge protocol.NotificationBadgeState
	call(t, started, client.MethodNotificationBadgeState, nil, &badge)
	if badge.TotalUnread != 2 || badge.ByProject["honeycomb"] != 1 || !badge.HasAlert {
		t.Fatalf("badge = %+v", badge)
	}
	if !containsType(eventTypes(t, started, 0), eventNotificationCreated) {
		t.Fatal("notifications.push published no notification.created event")
	}
	if _, err := started.client.Call(testContext(t), client.MethodNotificationsPush, client.NotificationPush{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("notifications.push without a title error = %v", err)
	}
}

// TestStudioBotListIsEmptyOnACleanDataDirectory pins the zero default bots
// rule: a data directory with no bot adapter configured serves no bot at all,
// and the answer is an empty JSON array instead of null.
func TestStudioBotListIsEmptyOnACleanDataDirectory(t *testing.T) {
	started := startTestDaemon(t, nil)
	raw, err := started.client.Call(testContext(t), client.MethodBotList, nil)
	if err != nil {
		t.Fatalf("bot.list error = %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != "[]" {
		t.Fatalf("bot.list = %s, want an empty array", got)
	}
}

// TestStudioBotListReportsEveryServedDomain pins bot.list when an adapter is
// mounted: the domain it serves is reported online with that adapter and no
// other domain is invented.
func TestStudioBotListReportsEveryServedDomain(t *testing.T) {
	adapter := &fakeAdapter{name: bot.AdapterDiscord, domains: []bot.Domain{bot.DomainWork}}
	botGateway, err := bot.NewGateway(bot.GatewayConfig{Adapters: []bot.BotAdapter{adapter}})
	if err != nil {
		t.Fatalf("bot.NewGateway() error = %v", err)
	}
	started := startTestDaemon(t, func(cfg *Config) { cfg.Bot = botGateway })
	var bots []client.BotInfo
	call(t, started, client.MethodBotList, nil, &bots)
	if len(bots) != 1 {
		t.Fatalf("bot.list = %+v, want only the domain the adapter serves", bots)
	}
	if bots[0].Domain != string(bot.DomainWork) || !bots[0].Online {
		t.Fatalf("bot.list = %+v, want the work bot online", bots[0])
	}
	if len(bots[0].Adapters) != 1 || bots[0].Adapters[0] != bot.AdapterDiscord {
		t.Fatalf("bot.list adapters = %+v, want the mounted discord adapter", bots[0].Adapters)
	}
}

// TestStudioBotsAndUsage pins bot.list and usage.report then get.
func TestStudioBotsAndUsage(t *testing.T) {
	started := startTestDaemon(t, nil)
	if _, err := started.client.Call(testContext(t), client.MethodUsageGet, map[string]string{"sessionId": "s1"}); rpcCode(err) != codeNotFound {
		t.Fatalf("usage.get before a report error = %v", err)
	}
	snap := protocol.UsageAndContextSnapshot{
		SessionID: "s1", ProjectID: "honeycomb",
		Context: protocol.ContextThreshold{UsedTokens: 40000, MaxTokens: 200000},
	}
	call(t, started, client.MethodUsageReport, snap, nil)
	var got protocol.UsageAndContextSnapshot
	call(t, started, client.MethodUsageGet, map[string]string{"sessionId": "s1"}, &got)
	if got.Context.UsedTokens != 40000 || got.UpdatedAt.IsZero() {
		t.Fatalf("usage.get = %+v", got)
	}
}

// TestAPairedDeviceNeverReadsTheWorkingCopyOfAUsageSnapshot proves the git
// summary of a usage snapshot names the branch of a working copy but never the
// folder it lives in to a paired device, while the local socket reads it.
func TestAPairedDeviceNeverReadsTheWorkingCopyOfAUsageSnapshot(t *testing.T) {
	started := startTestDaemon(t, nil)
	worktree := filepath.Join(t.TempDir(), "copy")
	snap := protocol.UsageAndContextSnapshot{
		SessionID: "s1", ProjectID: "honeycomb",
		Context: protocol.ContextThreshold{UsedTokens: 40000, MaxTokens: 200000},
		Git: &protocol.GitStatusSummary{
			Branch: "honeycomb/roses", WorktreePath: worktree, Ahead: 1, UncommittedFiles: 2,
		},
		UpdatedAt: time.Now().UTC(),
	}
	call(t, started, client.MethodUsageReport, snap, nil)
	params, err := json.Marshal(map[string]string{"sessionId": "s1"})
	if err != nil {
		t.Fatal(err)
	}

	localAnswer, err := started.daemon.handleUsageGet(testContext(t), params)
	if err != nil {
		t.Fatalf("usage.get on the local socket error = %v", err)
	}
	local := localAnswer.(protocol.UsageAndContextSnapshot)
	if local.Git == nil || local.Git.WorktreePath != worktree {
		t.Fatalf("usage.get on the local socket = %+v, want the working copy %q", local.Git, worktree)
	}
	localAnswer, err = started.daemon.handleUsageGet(
		gateway.WithIdentity(testContext(t), gateway.LocalIdentity()), params)
	if err != nil {
		t.Fatalf("usage.get with the local identity error = %v", err)
	}
	if got := localAnswer.(protocol.UsageAndContextSnapshot); got.Git == nil || got.Git.WorktreePath != worktree {
		t.Fatalf("usage.get with the local identity = %+v, want the working copy %q", got.Git, worktree)
	}

	phoneAnswer, err := started.daemon.handleUsageGet(
		gateway.WithIdentity(testContext(t), gateway.DeviceIdentity("device-1", "Phone")), params)
	if err != nil {
		t.Fatalf("usage.get from a paired device error = %v", err)
	}
	phone := phoneAnswer.(protocol.UsageAndContextSnapshot)
	if phone.Git == nil {
		t.Fatalf("usage.get from a paired device lost the git summary: %+v", phone)
	}
	if err := phone.Validate(); err != nil {
		t.Errorf("a paired device cannot use the snapshot it reads: %v", err)
	}
	if phone.Git.WorktreePath != "" {
		t.Errorf("a paired device read the working copy %q", phone.Git.WorktreePath)
	}
	if phone.Git.Branch != "honeycomb/roses" || phone.Git.UncommittedFiles != 2 {
		t.Errorf("the summary of a paired device = %+v, want the branch and counts", phone.Git)
	}
	if local.Git == phone.Git {
		t.Error("the answer of a paired device and the local one point at one summary")
	}
}

// studioPluginManifest is a sobek plugin with a channel, a surface and a
// command, the shape the Studio renders through pluginui.
const studioPluginManifest = `id = "com.example.scorecard"
name = "Scorecard"
version = "0.3.0"
runtime = "sobek"
entry = "main.js"

[permissions]
ui = ["channel.register", "surface.register", "command.register", "ui.render"]

[[contributes.channels]]
id = "scorecard-channel"
section = "plugins"
title = "Scorecard"
icon = "assets/icon.svg"

[[contributes.surfaces]]
id = "scorecard-surface"
title = "Scorecard"

[[contributes.commands]]
id = "scorecard.refresh"
title = "Refresh scorecard"
`

const studioPluginSource = `register({
  onCommand: function (name, payload) { return { command: name, refreshed: true }; },
  onRender: function (surfaceId, payload) {
    return { id: "root", type: "stack", children: [
      { id: "title", type: "badge", text: "Score " + (payload && payload.score ? payload.score : 0) },
      { id: "refresh", type: "button", text: "Refresh", actionId: "scorecard.refresh" }
    ] };
  }
});
`

// writeStudioPlugin installs the scorecard plugin into a data directory.
func writeStudioPlugin(t *testing.T, dataDir string) {
	t.Helper()
	dir := filepath.Join(dataDir, pluginsDirName, "com.example.scorecard")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFileName), []byte(studioPluginManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte(studioPluginSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o750); err != nil {
		t.Fatal(err)
	}
	icon := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M4 4h16v16H4z" fill="none" stroke="currentColor" stroke-width="1.5"/></svg>`
	if err := os.WriteFile(filepath.Join(dir, "assets", "icon.svg"), []byte(icon), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestStudioPluginContributionsRenderAndCommand enables a real sobek plugin
// and drives its surface and command through the socket.
func TestStudioPluginContributionsRenderAndCommand(t *testing.T) {
	dir := t.TempDir()
	writeStudioPlugin(t, dir)
	started := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	call(t, started, client.MethodPluginEnable, map[string]string{"id": "com.example.scorecard"}, nil)

	var listed []client.PluginContributions
	call(t, started, client.MethodPluginContributions, nil, &listed)
	if len(listed) != 1 || listed[0].State != string(plugins.StateEnabled) {
		t.Fatalf("plugin.contributions = %+v", listed)
	}
	got := listed[0].Contributes
	if len(got.Channels) != 1 || len(got.Surfaces) != 1 || len(got.Commands) != 1 || got.Surfaces[0].ID != "scorecard-surface" {
		t.Fatalf("contributions = %+v", got)
	}

	var node protocol.DeclarativeUINode
	call(t, started, client.MethodPluginRender, map[string]any{"surfaceId": "scorecard-surface", "payload": map[string]int{"score": 7}}, &node)
	if node.ID != "root" || len(node.Children) != 2 || node.Children[0].Text != "Score 7" {
		t.Fatalf("plugin.render = %+v", node)
	}
	var result struct {
		Result map[string]any `json:"result"`
	}
	call(t, started, client.MethodPluginCommand, map[string]string{"commandId": "scorecard.refresh"}, &result)
	if result.Result["refreshed"] != true {
		t.Fatalf("plugin.command = %+v", result)
	}
	if !containsType(eventTypes(t, started, 0), eventPluginChanged) {
		t.Fatal("plugin.enable published no plugin.changed event")
	}
	if _, err := started.client.Call(testContext(t), client.MethodPluginRender, map[string]string{"surfaceId": "ghost"}); rpcCode(err) != codeNotFound {
		t.Fatalf("plugin.render of an unknown surface error = %v", err)
	}
}

// dialPTY opens the /pty/{id} websocket over the daemon's unix socket.
func dialPTY(t *testing.T, socket, id string) *websocket.Conn {
	t.Helper()
	httpClient := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
	}}
	conn, _, err := websocket.Dial(testContext(t), "ws://honeycombd/pty/"+id, &websocket.DialOptions{HTTPClient: httpClient})
	if err != nil {
		t.Fatalf("dial /pty/%s: %v", id, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// ptyTestShell returns the command, arguments and stdin line the PTY test drives:
// a POSIX shell that reports its size with stty, or on Windows a compiled Go
// probe that reports the console size ConPTY applied.
func ptyTestShell(t *testing.T) (command string, args []string, input string) {
	t.Helper()
	if goruntime.GOOS != "windows" {
		return "/bin/sh", nil, "stty size; echo pty-round-trip\n"
	}
	out := filepath.Join(t.TempDir(), "consolesize.exe")
	build := exec.Command("go", "build", "-o", out, "../../internal/pty/testdata/consolesize")
	if combined, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the console size probe: %v\n%s", err, combined)
	}
	return out, nil, "size\r\n"
}

// TestStudioPTYStreamsInputOutputAndResize starts a real shell on a PTY and
// drives it over the gateway websocket.
func TestStudioPTYStreamsInputOutputAndResize(t *testing.T) {
	started := startTestDaemon(t, nil)
	command, args, input := ptyTestShell(t)
	var session client.PTYSession
	call(t, started, client.MethodPTYStart, client.PTYStart{Command: command, Args: args, Dir: t.TempDir(), Cols: 100, Rows: 30}, &session)
	if session.ID == "" || session.Path != "/pty/"+session.ID || session.Cols != 100 {
		t.Fatalf("pty.start = %+v", session)
	}
	conn := dialPTY(t, started.socket, session.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`)); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(input)); err != nil {
		t.Fatalf("write: %v", err)
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "40 120") || !strings.Contains(output.String(), "pty-round-trip") {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v (output %q)", err, output.String())
		}
		if typ == websocket.MessageBinary {
			output.Write(data)
		}
	}
	call(t, started, client.MethodPTYClose, map[string]string{"id": session.ID}, nil)
	if _, err := started.client.Call(testContext(t), client.MethodPTYClose, map[string]string{"id": session.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("second pty.close error = %v, want not found", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodPTYStart, client.PTYStart{Dir: filepath.Join(t.TempDir(), "missing")}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("pty.start in a missing dir error = %v", err)
	}
}

// TestStudioWritesStayOffTheAuthenticatedListener proves the remote listener
// serves the Studio reads and the writes a paired device has - opening a
// session of a project of this computer, posting a plain text message of its
// own user and driving a terminal of such a project - while every other write
// stays on the local socket. A method no daemon registers at all, like a write
// of a project file, is named here too: the allow-list alone never serves a
// method nothing answers.
func TestStudioWritesStayOffTheAuthenticatedListener(t *testing.T) {
	started := startTestDaemon(t, nil)
	handler := started.daemon.RemoteHandler()
	for _, method := range []string{
		client.MethodSessionRename, client.MethodSessionDelete,
		client.MethodPluginCommand, client.MethodWorkCreate, client.MethodSystemShutdown,
		client.MethodRemoteGatewayGet, client.MethodRemoteGatewaySet,
		"project.file.write", "project.file.delete",
	} {
		if !remoteMethodMissing(t, handler, started, method) {
			t.Errorf("%s is served on the authenticated listener", method)
		}
	}
	for _, method := range []string{
		client.MethodProjectList, client.MethodSessionCreate, client.MethodSessionSend,
		client.MethodProjectFiles, client.MethodProjectFileRead,
		client.MethodPTYStart, client.MethodPTYClose,
	} {
		if remoteMethodMissing(t, handler, started, method) {
			t.Errorf("%s is missing on the authenticated listener", method)
		}
	}
}

// remoteMethodMissing reports whether the remote handler answers method not
// found for a paired device.
func remoteMethodMissing(t *testing.T, handler http.Handler, started *testDaemon, method string) bool {
	t.Helper()
	code, _, err := started.daemon.Pairing().CreatePairingCode("probe")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := started.daemon.Pairing().Exchange(code, "probe")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{}}`)
	req, _ := http.NewRequest(http.MethodPost, "/rpc", body)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.Error != nil && resp.Error.Code == client.CodeMethodNotFound
}

// TestLoadSessionsImportsTheLegacySessionsFile pins the one-time migration: a
// data directory an older daemon left with a sessions.json opens with the same
// sessions and transcripts, the file it consumed is kept as sessions.json.bak so
// the directory can go back, and a corrupt file is reported instead of quietly
// replaced.
func TestLoadSessionsImportsTheLegacySessionsFile(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]any{
		"sessions": []map[string]any{{
			"session": map[string]any{
				"id": "session-1", "projectId": "proj-1", "title": "the legacy session",
				"tier": "lead", "agent": "codex",
				"createdAt": "2026-01-02T03:04:05Z", "updatedAt": "2026-01-02T03:04:05Z",
			},
			"resumeId": "resume-1",
			"messages": []map[string]any{{
				"id": "msg-1", "sessionId": "session-1", "role": "user", "author": "You",
				"text": "the legacy message", "createdAt": "2026-01-02T03:05:06Z",
			}},
		}},
		"nextId": 3,
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("encode the legacy sessions: %v", err)
	}
	path := filepath.Join(dir, sessionsFileName)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write %s: %v", sessionsFileName, err)
	}

	store, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sessions := store.List("")
	if len(sessions) != 1 || sessions[0].ID != "session-1" || sessions[0].Title != "the legacy session" {
		t.Fatalf("List() = %+v, want the legacy session", sessions)
	}
	messages, err := store.Messages("session-1", 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].Text != "the legacy message" {
		t.Fatalf("Messages() = %+v, want the legacy message", messages)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("sessions.json is still there after the import: %v", err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read the legacy backup: %v", err)
	}
	if string(backup) != string(raw) {
		t.Fatalf("the backup holds %d bytes, want the %d bytes that were imported", len(backup), len(raw))
	}

	// Starting again over the same data directory finds the same sessions.
	again, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("second loadSessions() error = %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if sessions := again.List(""); len(sessions) != 1 || sessions[0].ID != "session-1" {
		t.Fatalf("List() after a second load = %+v, want the single legacy session", sessions)
	}

	// A corrupt sessions.json is reported and left where it is.
	broken := filepath.Join(t.TempDir(), sessionsFileName)
	if err := os.WriteFile(broken, []byte("{ this is not sessions"), 0o600); err != nil {
		t.Fatalf("write the corrupt sessions file: %v", err)
	}
	if _, err := loadSessions(broken, time.Now); err == nil {
		t.Fatal("loadSessions() accepted a corrupt sessions.json, want an error")
	}
	if _, err := os.Stat(broken); err != nil {
		t.Fatalf("the corrupt sessions.json was removed: %v", err)
	}
}

// TestSessionStoreAppendsToTheTranscriptInsteadOfRewritingIt pins the shape of a
// write: a message is appended to the transcript of its session, so the bytes of
// the earlier messages stay where they are and the whole sessions file is never
// written again.
func TestSessionStoreAppendsToTheTranscriptInsteadOfRewritingIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessionsFileName)
	store, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	reserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "appending"})
	if err != nil {
		t.Fatalf("Reserve() error = %v", err)
	}
	session, _, err := store.Add(reserved, &client.SessionSend{Text: "the first message"})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	transcripts, err := os.ReadDir(filepath.Join(dir, sessionsTranscriptDir))
	if err != nil {
		t.Fatalf("read the transcript directory: %v", err)
	}
	if len(transcripts) != 1 {
		t.Fatalf("the transcript directory holds %d files, want the one transcript of %s", len(transcripts), session.ID)
	}
	before, err := os.ReadFile(filepath.Join(dir, sessionsTranscriptDir, transcripts[0].Name()))
	if err != nil {
		t.Fatalf("read the transcript: %v", err)
	}
	if strings.Count(string(before), "\n") != 1 {
		t.Fatalf("the transcript holds %d lines after one message, want 1", strings.Count(string(before), "\n"))
	}

	if _, err := store.Send(client.SessionSend{SessionID: session.ID, Text: "the second message"}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, sessionsTranscriptDir, transcripts[0].Name()))
	if err != nil {
		t.Fatalf("read the transcript: %v", err)
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatal("the second message rewrote the transcript, want it appended")
	}
	if strings.Count(string(after), "\n") != 2 {
		t.Fatalf("the transcript holds %d lines after two messages, want 2", strings.Count(string(after), "\n"))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("sessions.json is written again: %v", err)
	}

	// The messages are on disk, so a daemon starting again reads them back.
	reopened, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("second loadSessions() error = %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	messages, err := reopened.Messages(session.ID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 2 || messages[0].Text != "the first message" || messages[1].Text != "the second message" {
		t.Fatalf("Messages() = %+v, want both messages back from the transcript", messages)
	}
}

// TestSessionStoreClearRewritesTheTranscriptEmpty pins that clearing a
// conversation empties its transcript on disk as well, and that the next message
// starts it again.
func TestSessionStoreClearRewritesTheTranscriptEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessionsFileName)
	store, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	reserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "clearing"})
	if err != nil {
		t.Fatalf("Reserve() error = %v", err)
	}
	session, _, err := store.Add(reserved, &client.SessionSend{Text: "before the clear"})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if _, err := store.clearConversation(session.ID); err != nil {
		t.Fatalf("clearConversation() error = %v", err)
	}

	transcripts, err := os.ReadDir(filepath.Join(dir, sessionsTranscriptDir))
	if err != nil {
		t.Fatalf("read the transcript directory: %v", err)
	}
	for _, entry := range transcripts {
		raw, err := os.ReadFile(filepath.Join(dir, sessionsTranscriptDir, entry.Name()))
		if err != nil {
			t.Fatalf("read the transcript: %v", err)
		}
		if len(raw) != 0 {
			t.Fatalf("the transcript holds %d bytes after the conversation was cleared, want it empty", len(raw))
		}
	}
	messages, err := store.Messages(session.ID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("Messages() = %+v, want the cleared session to hold none", messages)
	}

	if _, err := store.Send(client.SessionSend{SessionID: session.ID, Text: "after the clear"}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	messages, err = store.Messages(session.ID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].Text != "after the clear" {
		t.Fatalf("Messages() = %+v, want the message sent after the clear", messages)
	}
}

// TestSessionStoreCloseFlushesTheTranscript pins that closing the store syncs
// what was appended, so a daemon that stops right after a message leaves the
// message on the disk.
func TestSessionStoreCloseFlushesTheTranscript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessionsFileName)
	store, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}

	reserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "closing"})
	if err != nil {
		t.Fatalf("Reserve() error = %v", err)
	}
	session, _, err := store.Add(reserved, &client.SessionSend{Text: "the last word"})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, err := store.Send(client.SessionSend{SessionID: session.ID, Text: "too late"}, nil); err == nil {
		t.Fatal("Send() after Close() succeeded, want an error")
	}

	reopened, err := loadSessions(path, time.Now)
	if err != nil {
		t.Fatalf("loadSessions() after the close error = %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	messages, err := reopened.Messages(session.ID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].Text != "the last word" {
		t.Fatalf("Messages() = %+v, want the message that was flushed", messages)
	}
}

func TestStudioProjectRemoveUnregistersOnlyAndEmitsEvent(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := projectFolder(t, "orchard")
	sentinel := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("intact"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "orchard", "rootPath": root}, &project)

	var sess client.Session
	call(t, started, client.MethodSessionCreate, client.SessionCreate{ProjectID: project.ID, Title: "Old session"}, &sess)

	var removed client.ProjectRemoveResult
	call(t, started, client.MethodProjectRemove, client.ProjectRemoveParams{ProjectID: project.ID}, &removed)
	if !removed.OK || removed.ID != project.ID {
		t.Fatalf("project.remove = %+v", removed)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("project.remove touched local file %q: %v", sentinel, err)
	}
	if !containsType(eventTypes(t, started, 0), eventProjectRemoved) {
		t.Fatal("project.remove published no project.removed event")
	}
	var sessionsAfter []client.Session
	call(t, started, client.MethodSessionList, map[string]string{"projectId": project.ID}, &sessionsAfter)
	if len(sessionsAfter) != 0 {
		t.Fatalf("sessions after project.remove = %+v, want empty", sessionsAfter)
	}
	var projects []engine.Project
	call(t, started, client.MethodProjectList, nil, &projects)
	for _, p := range projects {
		if p.ID == project.ID {
			t.Fatalf("removed project %q still returned by project.list", project.ID)
		}
	}
}
