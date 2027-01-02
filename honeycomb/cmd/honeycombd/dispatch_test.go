package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mcpstdio"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// taskCaller speaks to the daemon the way the dispatch server of one session does.
type taskCaller struct {
	d       *agentDaemon
	token   string
	session client.Session
}

// callerOf gives a session a token of its own, as the start of its agent would.
func (d *agentDaemon) callerOf(session client.Session) *taskCaller {
	d.t.Helper()
	token, _, err := d.daemon.dispatch.issue(session.ID)
	if err != nil {
		d.t.Fatal(err)
	}
	return &taskCaller{d: d, token: token, session: session}
}

func (d *agentDaemon) open(title string) client.Session {
	d.t.Helper()
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": title, "agent": "tester"}, &session)
	return session
}

func (c *taskCaller) try(method string, p dispatchParams, out any) error {
	c.d.t.Helper()
	p.Token = c.token
	return c.d.try(method, p, out)
}

func (c *taskCaller) task(method string, p dispatchParams) dispatchTask {
	c.d.t.Helper()
	var task dispatchTask
	if err := c.try(method, p, &task); err != nil {
		c.d.t.Fatalf("%s: %v", method, err)
	}
	return task
}

func (c *taskCaller) start(text string) dispatchTask {
	c.d.t.Helper()
	return c.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: text})
}

// get reads one task of a parent and waits for it to settle, up to wait
// seconds. The daemon answers such a call when the task settled or when the
// wait is over, so the call itself is given the time it asked the daemon for:
// the shorter bound of an ordinary call would report a deadline while the task
// still works instead of the answer the wait was for.
func (c *taskCaller) get(id string, wait int) dispatchTask {
	c.d.t.Helper()
	p := dispatchParams{TaskID: id, WaitSeconds: wait}
	p.Token = c.token
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout+time.Duration(max(wait, 0))*time.Second)
	defer cancel()
	var task dispatchTask
	if err := c.d.callWithin(ctx, methodDispatchTask, p, &task); err != nil {
		c.d.t.Fatalf("%s: %v", methodDispatchTask, err)
	}
	return task
}

// refused fails the test unless a call is turned down with these words.
func (c *taskCaller) refused(method string, p dispatchParams, code int, words string) {
	c.d.t.Helper()
	if err := c.try(method, p, nil); rpcCode(err) != code || !strings.Contains(err.Error(), words) {
		c.d.t.Errorf("%s = %v, want error %d with %q", method, err, code, words)
	}
}

func (d *agentDaemon) listed(id string) (client.Session, bool) {
	d.t.Helper()
	var sessions []client.Session
	d.call(client.MethodSessionList, map[string]string{"projectId": d.project.ID}, &sessions)
	for _, session := range sessions {
		if session.ID == id {
			return session, true
		}
	}
	return client.Session{}, false
}

// TestATaskIsAConversationOfItsOwn follows one task: what the parent reads about
// it, what the user finds, and another message to it.
func TestATaskIsAConversationOfItsOwn(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	started := parent.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: "  Water the roses.\nsay They are wet.", Model: "big"})
	if started.TaskID == "" || started.Title != "Water the roses." || started.Agent != "tester" || started.Folder != "" {
		t.Fatalf("started = %+v", started)
	}
	done := parent.get(started.TaskID, 20)
	if done.Status != taskDone || done.Result != "They are wet." {
		t.Fatalf("done = %+v", done)
	}
	child, ok := d.listed(started.TaskID)
	if !ok || child.ParentID != parent.session.ID || child.ProjectID != d.project.ID || child.Options["model"] != "big" {
		t.Fatalf("child = %+v", child)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": child.ID}, &messages)
	if len(messages) != 2 || messages[0].Role != client.SessionRoleUser || messages[0].Author != "Test Agent" {
		t.Errorf("transcript = %+v, want the task in the name of the agent that wrote it", messages)
	}

	again := parent.task(methodDispatchSend, dispatchParams{TaskID: child.ID, Text: "model"})
	if again.TaskID != child.ID {
		t.Errorf("send = %+v", again)
	}
	if got := parent.get(child.ID, 20); got.Status != taskDone || got.Result != "big low" {
		t.Errorf("after another message = %+v", got)
	}
	var list struct {
		Tasks []dispatchTask `json:"tasks"`
	}
	if err := parent.try(methodDispatchTask, dispatchParams{}, &list); err != nil || len(list.Tasks) != 1 || list.Tasks[0].Result != "" {
		t.Errorf("tasks = %+v, %v", list, err)
	}
	if got := parent.task(methodDispatchStop, dispatchParams{TaskID: child.ID}); got.Status != taskDone {
		t.Errorf("stopping a finished task = %+v", got)
	}
}

func TestTheAgentsAndTheirModels(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	var answer struct {
		Agents []dispatchAgent `json:"agents"`
	}
	if err := parent.try(methodDispatchAgents, dispatchParams{Agent: "tester"}, &answer); err != nil {
		t.Fatal(err)
	}
	want := dispatchAgent{ID: "tester", Name: "Test Agent", DefaultModel: "small", Models: []dispatchModel{{"small", "Small"}, {"big", "Big"}}}
	if len(answer.Agents) != 1 || fmt.Sprint(answer.Agents[0]) != fmt.Sprint(want) {
		t.Errorf("agents = %+v, want %+v", answer.Agents, want)
	}
	if err := parent.try(methodDispatchAgents, dispatchParams{}, &answer); err != nil || len(answer.Agents) == 0 {
		t.Errorf("every agent = %+v, %v", answer.Agents, err)
	}
}

// TestAnAgentWithManyModelsIsCutShort covers an agent that reaches many vendors.
func TestAnAgentWithManyModelsIsCutShort(t *testing.T) {
	option := client.AgentOption{ID: "model", Category: client.AgentOptionModel}
	for i := range 500 {
		option.Choices = append(option.Choices, client.AgentOptionChoice{Value: fmt.Sprintf("vendor/m%03d", i), Name: fmt.Sprintf("Model %d", i)})
	}
	asked := &modelQuestion{options: []client.AgentOption{option}}
	for _, tc := range []struct {
		alone         bool
		search        string
		listed, other int
	}{
		{false, "", maxListedModels, 500 - maxListedModels},
		{true, "", maxFoundModels, 500 - maxFoundModels},
		{true, " VENDOR/M49", 10, 0},
		{true, "model 499", 1, 0},
		{true, "none of them", 0, 0},
	} {
		var agent dispatchAgent
		agent.describeModels(asked, tc.alone, tc.search)
		if len(agent.Models) != tc.listed || agent.MoreModels != tc.other || (agent.Note != "") != (tc.other > 0) {
			t.Errorf("alone %v, search %q: %d models, %d more, note %q", tc.alone, tc.search, len(agent.Models), agent.MoreModels, agent.Note)
		}
	}
}

func TestATaskThatCanNotStartIsRefused(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	for name, tc := range map[string]struct {
		p     dispatchParams
		words string
	}{
		"no agent":      {dispatchParams{Text: "say hi"}, "tester"},
		"unknown agent": {dispatchParams{Agent: "gardener", Text: "say hi"}, `"gardener" is not known; the agents here are`},
		"no task":       {dispatchParams{Agent: "tester", Text: " \n"}, "empty"},
		"huge task":     {dispatchParams{Agent: "tester", Text: strings.Repeat("x", maxMessageBytes+1)}, "at most"},
		"unknown model": {dispatchParams{Agent: "tester", Text: "say hi", Model: "huge"}, `no model "huge"; it has small, big`},
		"no repository": {dispatchParams{Agent: "tester", Text: "say hi", OwnCopy: true}, ""},
	} {
		if err := parent.try(methodDispatchStart, tc.p, nil); err == nil || !strings.Contains(err.Error(), tc.words) {
			t.Errorf("%s: %v, want an error with %q", name, err, tc.words)
		}
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Errorf("a refused task left %+v behind", children)
	}
	if taken := d.placesTaken(parent.session.ID); taken != 0 {
		t.Errorf("refused tasks still hold %d places", taken)
	}
}

// TestOnlyTheParentReachesATask covers who a caller is: the session its token
// belongs to, whatever else it says.
func TestOnlyTheParentReachesATask(t *testing.T) {
	d := startAgentDaemon(t)
	parent, other := d.callerOf(d.open("Plan the garden")), d.callerOf(d.open("Something else"))
	task := parent.start("say done")
	parent.get(task.TaskID, 20)

	for _, method := range []string{methodDispatchTask, methodDispatchSend, methodDispatchStop} {
		other.refused(method, dispatchParams{TaskID: task.TaskID, Text: "say mine"}, codeNotFound, "you handed out no task")
		parent.refused(method, dispatchParams{TaskID: other.session.ID, Text: "say mine"}, codeNotFound, "you handed out no task")
	}
	child, _ := d.listed(task.TaskID)
	d.callerOf(child).refused(methodDispatchStart, dispatchParams{Agent: "tester", Text: "say deeper"}, codeRefused, "handed out itself")

	for name, token := range map[string]string{"none": "", "made up": strings.Repeat("0", 64), "an id": parent.session.ID} {
		forged := &taskCaller{d: d, token: token, session: parent.session}
		for _, method := range []string{methodDispatchAgents, methodDispatchStart, methodDispatchTask, methodDispatchSend, methodDispatchStop} {
			if err := forged.try(method, dispatchParams{Agent: "tester", Text: "say hi", TaskID: task.TaskID}, nil); !errors.Is(err, client.ErrUnauthorized) {
				t.Errorf("%s with token %s = %v, want unauthorized", method, name, err)
			}
		}
	}
	d.call(client.MethodSessionDelete, map[string]string{"sessionId": parent.session.ID}, nil)
	if err := parent.try(methodDispatchTask, dispatchParams{}, nil); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("a caller whose session was deleted = %v, want unauthorized", err)
	}
}

// TestDispatchStaysOffTheAuthenticatedListener keeps a phone away from all of
// it.
func TestDispatchStaysOffTheAuthenticatedListener(t *testing.T) {
	started := startTestDaemon(t, nil)
	for _, method := range []string{
		methodDispatchAgents, methodDispatchStart, methodDispatchTask, methodDispatchSend, methodDispatchStop, client.MethodAgentDispatchSet,
	} {
		if !remoteMethodMissing(t, started.daemon.RemoteHandler(), started, method) {
			t.Errorf("%s is served on the authenticated listener", method)
		}
	}
}

// TestOnlySoManyTasksAtATime starts more tasks than may work, all at once.
func TestOnlySoManyTasksAtATime(t *testing.T) {
	d := startAgentDaemon(t)
	parents := []*taskCaller{d.callerOf(d.open("One")), d.callerOf(d.open("Two")), d.callerOf(d.open("Three"))}
	burst := func(c *taskCaller) (started []string, errs []error) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range maxTasksPerSession + 2 {
			wg.Go(func() {
				var task dispatchTask
				err := c.try(methodDispatchStart, dispatchParams{Agent: "tester", Text: "hang"}, &task)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				started = append(started, task.TaskID)
			})
		}
		wg.Wait()
		return started, errs
	}
	var first string
	for _, parent := range parents[:2] {
		started, errs := burst(parent)
		if len(started) != maxTasksPerSession || len(errs) != 2 {
			t.Fatalf("%d tasks started, errors %v", len(started), errs)
		}
		for _, err := range errs {
			if rpcCode(err) != codeRefused || !strings.Contains(err.Error(), "4 tasks of this conversation work already") {
				t.Errorf("one too many = %v", err)
			}
		}
		if got := len(d.daemon.sessions.Children(parent.session.ID)); got != maxTasksPerSession {
			t.Errorf("%d conversations, want no empty one", got)
		}
		first = started[0]
	}
	parents[2].refused(methodDispatchStart, dispatchParams{Agent: "tester", Text: "hang"}, codeRefused, "8 tasks work already in the peer pool in all conversations")
	// A message to a task that works needs no new place.
	parents[1].task(methodDispatchSend, dispatchParams{TaskID: first, Text: "say later"})
	if got := parents[1].task(methodDispatchStop, dispatchParams{TaskID: first}); got.Status != taskStopped {
		t.Errorf("stopped = %+v", got)
	}
	parents[2].start("hang")
	parents[1].refused(methodDispatchSend, dispatchParams{TaskID: first, Text: "say on"}, codeRefused, "8 tasks")
	for _, parent := range parents {
		d.daemon.stopHandedOut(parent.session.ID)
	}
}

// TestStoppingAParentStopsWhatItHandedOut also covers the exception: the task
// the user works with goes on, and is still the user's to stop.
func TestStoppingAParentStopsWhatItHandedOut(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	left, taken := parent.start("hang"), parent.start("say ready")
	parent.get(taken.TaskID, 20)
	d.send(taken.TaskID, "hang")
	parent.refused(methodDispatchSend, dispatchParams{TaskID: taken.TaskID, Text: "say no"}, codeRefused, "the user works with this agent now")
	parent.refused(methodDispatchStop, dispatchParams{TaskID: taken.TaskID}, codeRefused, "only the user can stop it")
	if got := parent.get(taken.TaskID, 0); got.Status != taskRunning || !strings.Contains(got.Note, "the user works") {
		t.Errorf("a task the user took over = %+v", got)
	}

	// The parent rests, but what it handed out does not: stopping it is no error.
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": parent.session.ID}, nil)
	if got := parent.get(left.TaskID, 20); got.Status != taskStopped {
		t.Errorf("the task of a stopped parent = %+v", got)
	}
	if got := parent.get(taken.TaskID, 0); got.Status != taskRunning {
		t.Errorf("the turn of the user was stopped with the parent: %+v", got)
	}
	if err := d.try(client.MethodSessionCancel, map[string]string{"sessionId": parent.session.ID}, nil); err == nil {
		t.Error("stopping a parent with nothing left to stop was no error")
	}
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": taken.TaskID}, nil)
	d.rest(taken.TaskID)
	parent.task(methodDispatchSend, dispatchParams{TaskID: taken.TaskID, Text: "say back"})
	if got := parent.get(taken.TaskID, 20); got.Status != taskDone || got.Result != "back" {
		t.Errorf("after the user was done = %+v", got)
	}
}

// TestDeletingAParentLeavesItsTasks turns them into ordinary conversations.
func TestDeletingAParentLeavesItsTasks(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	task := parent.start("hang")
	d.call(client.MethodSessionDelete, map[string]string{"sessionId": parent.session.ID}, nil)
	child, ok := d.listed(task.TaskID)
	if !ok || child.ParentID != "" {
		t.Fatalf("child = %+v, %v, want it without a parent", child, ok)
	}
	if !d.daemon.agents.Busy()[child.ID] {
		t.Error("the task was stopped with the deletion of its parent")
	}
	// Now it is the user's alone, and may hand out work itself.
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": child.ID}, nil)
	d.rest(child.ID)
	d.callerOf(child).start("say hello")
}

// TestATaskWorksWhereItsParentWorks covers both kinds of folder: that of the
// parent, and a copy that starts from what the parent committed.
func TestATaskWorksWhereItsParentWorks(t *testing.T) {
	d := startGardenDaemon(t, nil)
	owner := createCopy(t, d, "Roses", map[string]any{"agent": "tester"})
	parent := d.callerOf(owner)
	if err := os.WriteFile(filepath.Join(owner.Worktree.Path, "tulips.txt"), []byte("yellow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitIn(t, owner.Worktree.Path, "tulips")

	shared := parent.start("write shared.txt here")
	if got := parent.get(shared.TaskID, 20); got.Status != taskDone || got.Folder != "" {
		t.Fatalf("shared = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(owner.Worktree.Path, "shared.txt")); err != nil {
		t.Errorf("the task did not work in the copy of its parent: %v", err)
	}
	own := parent.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: "write own.txt here", OwnCopy: true})
	if own.Folder == "" || own.Folder == owner.Worktree.Path || own.Branch == "" {
		t.Fatalf("own = %+v", own)
	}
	parent.get(own.TaskID, 20)
	for _, name := range []string{"own.txt", "tulips.txt"} {
		if _, err := os.Stat(filepath.Join(own.Folder, name)); err != nil {
			t.Errorf("the copy of the task has no %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(owner.Worktree.Path, "own.txt")); err == nil {
		t.Error("the task with a copy wrote into that of its parent")
	}

	// The copy is still worked in, so deleting its owner asks first even though
	// nothing in it would be lost.
	commitIn(t, owner.Worktree.Path, "shared")
	var asked client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: owner.ID}, &asked)
	if asked.OK || asked.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("deleting the owner of a shared copy = %+v, want a question", asked)
	}
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: owner.ID, Worktree: client.SessionWorktreeKeep}, &asked)
	if !asked.OK {
		t.Fatalf("delete = %+v", asked)
	}
	d.send(shared.TaskID, "write after.txt here")
	d.rest(shared.TaskID)
	if _, err := os.Stat(filepath.Join(owner.Worktree.Path, "after.txt")); err != nil {
		t.Errorf("the task lost its folder with its parent: %v", err)
	}
}

// TestTheUserTurnsDispatchOff covers both directions of the switch, and that it
// is kept.
func TestTheUserTurnsDispatchOff(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	state, err := d.client.AgentDispatch(testContext(t))
	if err != nil || !state.Enabled {
		t.Fatalf("agent.dispatch.get = %+v, %v, want it on", state, err)
	}
	if state, err = d.client.SetAgentDispatch(testContext(t), false); err != nil || state.Enabled {
		t.Fatalf("agent.dispatch.set = %+v, %v", state, err)
	}
	parent.refused(methodDispatchAgents, dispatchParams{}, codeRefused, "turned off")
	if err := d.try(client.MethodAgentDispatchSet, map[string]any{}, nil); rpcCode(err) != codeInvalidParams {
		t.Errorf("a set without a value = %v", err)
	}
	d = reopen(t, d)
	if d.daemon.settings.AgentDispatch() {
		t.Error("the switch was forgotten")
	}
	without := d.open("No dispatch")
	d.send(without.ID, "mcp servers")
	d.rest(without.ID)
	// The capability bridge is offered to every conversation, whether or not a
	// server is handed out, so a conversation with dispatch off keeps it and
	// loses the dispatch server alone.
	if got := d.daemon.lastReply(without.ID); got != "servers: "+capServerName {
		t.Errorf("an agent with dispatch off has %q, want the capability bridge alone", got)
	}
}

// dispatchToolsOf hands a test the tools of the dispatch server of one
// conversation, wired the way runDispatchServer wires them: the token of the
// conversation goes into every payload and the answer is worded for the model.
func dispatchToolsOf(d *agentDaemon, caller *taskCaller) map[string]mcpstdio.Tool {
	tools := dispatchTools(func(ctx context.Context, method string, payload any) (string, error) {
		answer, err := d.client.Call(ctx, method, withDispatchToken(payload, caller.token))
		if err != nil {
			return "", dispatchFailure(err)
		}
		return dispatchAnswer(method, answer)
	})
	named := make(map[string]mcpstdio.Tool, len(tools))
	for _, tool := range tools {
		named[tool.Name] = tool
	}
	return named
}

// toolFacts calls one tool of the dispatch server and reports the JSON the
// daemon answered, without the words another agent wrote beside it.
func toolFacts(t *testing.T, tool mcpstdio.Tool, arguments map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatalf("marshal the arguments of %s: %v", tool.Name, err)
	}
	text, err := tool.Call(testContext(t), raw)
	if err != nil {
		t.Fatalf("%s: %v", tool.Name, err)
	}
	facts, _, _ := strings.Cut(text, "\n\nAnother agent wrote")
	return facts
}

// TestTheDispatchServerHandsOutAWaveWithTwoTools drives the two tools of the
// swarm the way a lead does: one start_swarm_batch call opens a whole wave of
// tasks and one wait_tasks call converges it.
func TestTheDispatchServerHandsOutAWaveWithTwoTools(t *testing.T) {
	d := startAgentDaemon(t)
	caller := d.callerOf(d.open("Plan the garden"))
	tools := dispatchToolsOf(d, caller)
	for _, name := range []string{"start_swarm_batch", "wait_tasks"} {
		if _, ok := tools[name]; !ok {
			t.Fatalf("the dispatch server offers no %q", name)
		}
	}
	started := toolFacts(t, tools["start_swarm_batch"], map[string]any{
		"agent":    "tester",
		"own_copy": false,
		"tasks": []map[string]any{
			{"task": "say the roses are wet", "scope_paths": []string{"garden/roses.md"}},
			{"task": "say the lilies are dry", "scope_paths": []string{"garden/lilies.md"}},
		},
	})
	var batch swarmBatchResult
	if err := json.Unmarshal([]byte(started), &batch); err != nil {
		t.Fatalf("the answer of start_swarm_batch = %q, %v", started, err)
	}
	if len(batch.Tasks) != 2 || len(batch.Failed) != 0 {
		t.Fatalf("start_swarm_batch = %s, want two tasks and no failure", started)
	}
	if batch.Pool.WorkBee.LimitPerSession != protocol.DefaultWorkBeePerSession {
		t.Errorf("the WorkBee pool allows %d tasks of one conversation, want %d", batch.Pool.WorkBee.LimitPerSession, protocol.DefaultWorkBeePerSession)
	}
	ids := []string{batch.Tasks[0].TaskID, batch.Tasks[1].TaskID}
	waited := toolFacts(t, tools["wait_tasks"], map[string]any{"task_ids": ids, "mode": "all", "wait_seconds": 20})
	var wait swarmWaitResult
	if err := json.Unmarshal([]byte(waited), &wait); err != nil {
		t.Fatalf("the answer of wait_tasks = %q, %v", waited, err)
	}
	if wait.Mode != "all" || !wait.Settled || len(wait.Running) != 0 || len(wait.Tasks) != 2 {
		t.Fatalf("wait_tasks = %s, want a settled wave of two tasks", waited)
	}
	for _, task := range wait.Tasks {
		if task.Status != taskDone {
			t.Errorf("the task %s ended %+v, want it done", task.TaskID, task)
		}
	}
}

// TestABatchOfTasksThatShareAFileIsRefusedWhole pins that the wave the tool
// hands out is checked before any of it starts: a batch whose tasks could write
// the same file starts nothing, and the answer names the file they share.
func TestABatchOfTasksThatShareAFileIsRefusedWhole(t *testing.T) {
	d := startAgentDaemon(t)
	caller := d.callerOf(d.open("Plan the garden"))
	tools := dispatchToolsOf(d, caller)
	raw, err := json.Marshal(map[string]any{
		"agent":    "tester",
		"own_copy": false,
		"tasks": []map[string]any{
			{"task": "say the roses are wet", "scope_paths": []string{"garden/roses.md"}},
			{"task": "say the roses are dry", "scope_paths": []string{"garden/roses.md"}},
		},
	})
	if err != nil {
		t.Fatalf("marshal the arguments: %v", err)
	}
	if _, err := tools["start_swarm_batch"].Call(testContext(t), raw); err == nil {
		t.Fatal("a batch of two tasks that share a file started")
	} else if !strings.Contains(err.Error(), "roses.md") {
		t.Errorf("the refusal = %v, want it to name the shared file", err)
	}
	if got := len(d.daemon.sessions.Children(caller.session.ID)); got != 0 {
		t.Errorf("the batch left %d conversations behind, want none", got)
	}
}

// TestTheDispatchQuotaIsStoredAndAppliedAtOnce pins the switch of the two pools:
// a quota the person sets is kept in the settings of the daemon, is the one this
// boot enforces from that moment on, and is the one the next boot starts with.
func TestTheDispatchQuotaIsStoredAndAppliedAtOnce(t *testing.T) {
	d := startAgentDaemon(t)
	want := protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 5, WorkBeeOverall: 9, PeerPerSession: 2, PeerOverall: 3}
	raw, err := d.client.Call(testContext(t), client.MethodDispatchQuotaSet, want)
	if err != nil {
		t.Fatalf("dispatch.quota.set error = %v", err)
	}
	var view client.DispatchQuotaView
	if err := callUnmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view.Policy != want.Normalize() {
		t.Fatalf("dispatch.quota.set = %+v, want %+v", view.Policy, want.Normalize())
	}
	if got := d.daemon.dispatch.swarm().policy(); got != want.Normalize() {
		t.Fatalf("the pools of this boot allow %+v, want %+v", got, want.Normalize())
	}
	// A task started after the call is held to the new quota of its pool and not
	// to the one this boot started with.
	caller := d.callerOf(d.open("Plan the garden"))
	first := caller.start("hang")
	second := caller.start("hang")
	caller.refused(methodDispatchStart, dispatchParams{Agent: "tester", Text: "hang"}, codeRefused, "2 tasks of this conversation work already")
	caller.task(methodDispatchStop, dispatchParams{TaskID: first.TaskID})
	caller.task(methodDispatchStop, dispatchParams{TaskID: second.TaskID})
	// The next boot starts with the quota that was stored.
	d = reopen(t, d)
	if got := d.daemon.dispatch.swarm().policy(); got != want.Normalize() {
		t.Fatalf("the next boot allows %+v, want %+v", got, want.Normalize())
	}
}

// pairedDeviceOf switches the remote listener on, pairs one device over it and
// reports the client that device speaks with.
func pairedDeviceOf(t *testing.T, h *gatewayHarness) *client.RemoteClient {
	t.Helper()
	ctx := testContext(t)
	addr := freeLoopbackAddr(t)
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}
	raw, err := h.local.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "phone"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := callUnmarshal(raw, &code); err != nil {
		t.Fatal(err)
	}
	anon, err := client.NewLocalClient(client.LocalConfig{Address: addr})
	if err != nil {
		t.Fatalf("anonymous loopback client error = %v", err)
	}
	paired, err := anon.PairingExchange(ctx, code.Code, "phone")
	_ = anon.Close()
	if err != nil {
		t.Fatalf("pairing.exchange error = %v", err)
	}
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               "http://" + addr,
		Token:                 paired.Token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	return remote
}

// TestAPairedDeviceNeverSetsTheQuotaOrThePolicy pins the far side of the switch:
// the gateway of paired devices answers a write with the same method-not-found
// it answers for a method it never heard of, so a device that arrived over the
// network never changes how this computer prompts or how wide it fans out. The
// read side of the switch stays open: the same device reads the policy, the
// preview of the Prelude and the quota.
func TestAPairedDeviceNeverSetsTheQuotaOrThePolicy(t *testing.T) {
	h := newGatewayHarness(t, t.TempDir())
	defer h.close()
	remote := pairedDeviceOf(t, h)
	ctx := testContext(t)
	before := h.daemon.settings.swarmQuota()
	policy, err := remote.PromptSettings(ctx)
	if err != nil {
		t.Fatalf("a paired device reading the prompt settings = %v", err)
	}
	want := h.daemon.promptSettingsView().Policy
	if got := policy.Policy; got.IsEnabled() != want.IsEnabled() ||
		got.InjectsSubagents() != want.InjectsSubagents() ||
		got.ResponseLanguage != want.ResponseLanguage ||
		got.CustomInstructions != want.CustomInstructions {
		t.Errorf("a paired device read the policy %+v, want %+v", got, want)
	}
	preview, err := remote.PreviewPrompt(ctx, client.PromptPreviewRequest{Role: "worker"})
	if err != nil {
		t.Fatalf("a paired device previewing the Prelude = %v", err)
	}
	if strings.TrimSpace(preview.Rendered) == "" {
		t.Error("a paired device previewed an empty Prelude")
	}
	quota, err := remote.DispatchQuota(ctx)
	if err != nil {
		t.Fatalf("a paired device reading the swarm quota = %v", err)
	}
	if quota.Policy != before {
		t.Errorf("a paired device read the quota %+v, want %+v", quota.Policy, before)
	}
	for _, call := range []struct {
		method string
		params any
	}{
		{client.MethodDispatchQuotaSet, protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 1, WorkBeeOverall: 1, PeerPerSession: 1, PeerOverall: 1}},
		{client.MethodPromptSettingsSet, protocol.DefaultPromptInjectionPolicy()},
	} {
		_, err := remote.Call(ctx, call.method, call.params)
		if err == nil || !strings.Contains(err.Error(), "method not found") {
			t.Errorf("a paired device calling %s = %v, want the method not found answer", call.method, err)
		}
	}
	if got := h.daemon.settings.swarmQuota(); got != before {
		t.Errorf("the quota of this computer = %+v, want it untouched at %+v", got, before)
	}
}

func TestTaskTitle(t *testing.T) {
	long := strings.Repeat("é", 80)
	for _, tc := range []struct{ title, text, want string }{
		{" Water  the\nroses ", "x", "Water the roses"},
		{"", "\n\n First line \nsecond", "First line"},
		{"", long, strings.Repeat("é", maxTaskTitleRunes-1) + "…"},
	} {
		if got := taskTitle(tc.title, tc.text); got != tc.want {
			t.Errorf("taskTitle(%q, %q) = %q, want %q", tc.title, tc.text, got, tc.want)
		}
	}
}

// TestAWaitEndsWhenTheTaskAsksTheUser returns to the parent instead of waiting
// for an answer it can not give.
func TestAWaitEndsWhenTheTaskAsksTheUser(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	task := parent.start("ask")
	awaitPermission(t, d, task.TaskID)
	begun := time.Now()
	got := parent.get(task.TaskID, 1)
	if got.Status != taskWaiting || got.Question != "Run a command" {
		t.Errorf("task = %+v", got)
	}
	if waited := time.Since(begun); waited < 900*time.Millisecond || waited > 10*time.Second {
		t.Errorf("a wait of a second for a task that waits already took %v", waited)
	}
	state := awaitPermission(t, d, task.TaskID)
	d.call(client.MethodSessionPermissionRespond, map[string]string{"sessionId": task.TaskID, "permissionId": state.Permissions[0].ID, "choiceId": "once"}, nil)
	if got := parent.get(task.TaskID, 20); got.Status != taskDone || got.Result != "answer: once" {
		t.Errorf("after the answer = %+v", got)
	}
}

// TestAWaitGoesOnWhileTheTaskAsksTheUser pins what a wait for a task means: a
// task that waits for the user in its own conversation has not come to rest,
// because its agent goes on as soon as the answer comes. The wait of get_task
// therefore lasts until the task ends or the time is up, and the answer names
// the question.
func TestAWaitGoesOnWhileTheTaskAsksTheUser(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	task := parent.start("ask")
	begun := time.Now()
	got := parent.get(task.TaskID, 1)
	if got.Status != taskWaiting || got.Question == "" {
		t.Errorf("task = %+v, want it waiting for the user and naming the question", got)
	}
	if waited := time.Since(begun); waited < 900*time.Millisecond {
		t.Errorf("a wait of a second for a task that asks the user ended after %v, want the whole second", waited)
	}
}

// TestATaskNamesTheScopeALaterWaveIsCheckedAgainst hands one task out with the
// scope paths it may touch: a wave that would write the same file while that
// task works is refused whole, so the scope of a single task is part of the
// same check the scope of a batch is held to.
func TestATaskNamesTheScopeALaterWaveIsCheckedAgainst(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	raw, err := json.Marshal(map[string]any{
		"token": parent.token, "agent": "tester", "text": "hang", "scopePaths": []string{"worker/a.go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.daemon.handleDispatchStart(context.Background(), raw)
	if err != nil {
		t.Fatalf("a task with a scope of its own = %v", err)
	}
	task, ok := out.(dispatchTask)
	if !ok || task.TaskID == "" {
		t.Fatalf("the task = %+v, want the one that started", out)
	}
	d.until("the task works", func() bool {
		now, err := d.daemon.taskNow(task.TaskID)
		return err == nil && now.Status == taskRunning
	})

	_, err = swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"worker/a.go"}},
	}})
	if swarmCode(err) != codeRefused {
		t.Fatalf("a wave that writes the file of a task that works = %v, want a refusal", err)
	}
	other := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"worker/b.go"}},
	}})
	if len(other.Tasks) != 1 {
		t.Errorf("the wave that touches another file started %d tasks, want one", len(other.Tasks))
	}
}
