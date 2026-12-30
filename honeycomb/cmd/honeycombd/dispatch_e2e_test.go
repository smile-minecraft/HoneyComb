package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// These tests run the built honeycombd: it starts an agent, the agent starts the
// program it was told to, which is honeycombd again, and that one hands work out
// through the first.

// lockedBuffer collects what a process writes while a test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func buildHoneycombd(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "honeycombd")
	if goruntime.GOOS == "windows" {
		path += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", path, ".").CombinedOutput(); err != nil {
		t.Fatalf("build honeycombd: %v\n%s", err, out)
	}
	return path
}

// startBuiltDaemon runs a built honeycombd over a data directory and returns a
// client of it and the function that ends it.
func startBuiltDaemon(t *testing.T, binary, dataDir string, output *lockedBuffer) (*agentDaemon, func()) {
	t.Helper()
	socket := filepath.Join(shortSocketDir(t), testSocketName)
	cmd := exec.Command(binary, "-data-dir", dataDir, "-socket", socket, "-credential-key", "file", "-agent", AgentAuto)
	cmd.Stdout, cmd.Stderr = output, output
	// This one looks for agents by itself. TestMain put stand-ins for all of them
	// in front of PATH, so a test that lets it start any but the test agents fails.
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	d := &agentDaemon{t: t, testDaemon: &testDaemon{socket: socket, dir: dataDir, client: local}}
	stop := sync.OnceFunc(func() {
		_ = d.try(client.MethodSystemShutdown, nil, nil)
		select {
		case <-gone:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-gone
			t.Errorf("honeycombd did not end when it was asked to\n%s", output)
		}
		_ = local.Close()
	})
	t.Cleanup(stop)
	for deadline := time.Now().Add(20 * time.Second); d.try(client.MethodSystemHealth, nil, nil) != nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("honeycombd never answered\n%s", output)
		}
	}
	return d, stop
}

// says sends a line to a session and returns what its agent answered.
func (d *agentDaemon) says(id, line string) string {
	d.t.Helper()
	d.send(id, line)
	if state := d.rest(id); state.Error != "" {
		d.t.Fatalf("%q ended with %q", line, state.Error)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": id}, &messages)
	if last := messages[len(messages)-1]; last.Role == client.SessionRoleAgent {
		return last.Text
	}
	return ""
}

// tool has the agent of a session call a tool, and decodes what HoneyComb says in
// the answer.
func (d *agentDaemon) tool(id, name, arguments string, out any) {
	d.t.Helper()
	answer := d.says(id, "mcp call "+name+" "+arguments)
	facts, _, _ := strings.Cut(answer, "\n")
	if err := json.Unmarshal([]byte(facts), out); err != nil {
		d.t.Fatalf("%s %s answered %q", name, arguments, answer)
	}
}

// result has the agent of a session wait for a task, and returns how it stands
// and what its agent answered.
func (d *agentDaemon) result(id, taskID string) dispatchTask {
	d.t.Helper()
	answer := d.says(id, `mcp call get_task {"task_id":`+quoted(taskID)+`,"wait_seconds":20}`)
	facts, written, _ := strings.Cut(answer, "\n")
	var task dispatchTask
	if err := json.Unmarshal([]byte(facts), &task); err != nil {
		d.t.Fatalf("get_task answered %q", answer)
	}
	if _, block, ok := strings.Cut(written, "\n--- result of "+taskID+" "); ok {
		code, rest, _ := strings.Cut(block, "\n")
		task.Result, _, _ = strings.Cut(rest, "\n--- end "+code)
	}
	return task
}

func quoted(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

// callServer starts the dispatch server the way the agent was told to, or with
// another token, and calls one tool of it.
func callServer(t *testing.T, saved, token, tool, arguments string) string {
	t.Helper()
	var server struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Env     []struct{ Name, Value string }
	}
	raw, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &server); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, server.Command, server.Args...)
	cmd.Env = os.Environ()
	for _, variable := range server.Env {
		if variable.Name == dispatchTokenEnv && token != "" {
			variable.Value = token
		}
		cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("the dispatch server ended with %v", err)
		}
	}()
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments +
		`,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}` + "\n"
	if _, err := in.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Result struct {
			IsError bool                    `json:"isError"`
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.NewDecoder(out).Decode(&answer); err != nil || len(answer.Result.Content) != 1 {
		t.Fatalf("the dispatch server answered %+v, %v", answer, err)
	}
	if answer.Result.IsError {
		return "refused: " + answer.Result.Content[0].Text
	}
	return answer.Result.Content[0].Text
}

// TestDispatchThroughTheBuiltDaemon is the whole way work is handed out.
func TestDispatchThroughTheBuiltDaemon(t *testing.T) {
	for name, value := range agenttest.Env("") {
		t.Setenv(name, value)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, dataDir, output := buildHoneycombd(t), t.TempDir(), &lockedBuffer{}
	d, stop := startBuiltDaemon(t, binary, dataDir, output)
	for _, agent := range []client.ACPCustomAgent{
		{ID: "gardener", DisplayName: "Gardener", Command: self, SupportsSessionLoad: true, SupportsDynamicMCP: true},
		{ID: "hermit", DisplayName: "Hermit", Command: self, SupportsSessionLoad: true},
	} {
		d.call(client.MethodACPRegister, agent, nil)
	}
	d.root = gardenRepo(t, nil)
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	open := func(title, agent string) string {
		var session client.Session
		d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": title, "agent": agent}, &session)
		return session.ID
	}
	parent, other, hermit := open("Plan the garden", "gardener"), open("Something else", "gardener"), open("Alone", "hermit")

	// An agent that takes no MCP servers works as ever.
	if got := d.says(hermit, "mcp servers"); got != "servers:" {
		t.Errorf("an agent without MCP has %q", got)
	}
	if got := d.says(parent, "mcp servers"); got != "servers: "+dispatchServerName+", "+capServerName {
		t.Errorf("the parent has %q", got)
	}
	if got := d.says(parent, "mcp tools"); got != "tools: list_agents, start_task, start_swarm_batch, get_task, wait_tasks, send_message, steer_task, stop_task" {
		t.Errorf("the server has %q", got)
	}
	var agents struct {
		Agents []dispatchAgent `json:"agents"`
	}
	d.tool(parent, "list_agents", `{"agent":"gardener"}`, &agents)
	if len(agents.Agents) != 1 || agents.Agents[0].DefaultModel != "small" || len(agents.Agents[0].Models) != 2 {
		t.Errorf("list_agents = %+v", agents)
	}

	var task dispatchTask
	d.tool(parent, "start_task", `{"agent":"hermit","task":"say <wet> & red","title":"Water"}`, &task)
	task = d.result(parent, task.TaskID)
	if task.Status != taskDone || task.Result != "<wet> & red" || task.Agent != "hermit" || task.Title != "Water" {
		t.Errorf("the finished task = %+v", task)
	}
	if child, ok := d.listed(task.TaskID); !ok || child.ParentID != parent {
		t.Errorf("the child = %+v, %v", child, ok)
	}

	// A task has no dispatch server, even with an agent that could take one,
	// and the capability bridge of this computer it has out of the box.
	var inner dispatchTask
	d.tool(parent, "start_task", `{"agent":"gardener","task":"mcp servers","own_copy":true}`, &inner)
	inner = d.result(parent, inner.TaskID)
	if inner.Result != "servers: "+capServerName || inner.Folder == "" {
		t.Errorf("the task of a task = %+v", inner)
	}
	if got := d.says(other, `mcp call get_task {"task_id":`+quoted(task.TaskID)+`}`); !strings.HasPrefix(got, "refused: you handed out no task") {
		t.Errorf("a task of somebody else = %q", got)
	}
	if got := d.says(parent, `mcp call start_task {"agent":"hermit","task":"say hi","parent":"x"}`); !strings.HasPrefix(got, "refused: the arguments of start_task are not valid") {
		t.Errorf("an argument the tool does not have = %q", got)
	}

	// As many as may work, and one more; one of them is stopped by its parent.
	running := make([]dispatchTask, maxTasksPerSession)
	for i := range running {
		d.tool(parent, "start_task", `{"agent":"hermit","task":"hang"}`, &running[i])
	}
	if got := d.says(parent, `mcp call start_task {"agent":"hermit","task":"hang"}`); !strings.HasPrefix(got, "refused: 4 tasks of this conversation work already") {
		t.Errorf("one too many = %q", got)
	}
	var stopped dispatchTask
	d.tool(parent, "stop_task", `{"task_id":`+quoted(running[0].TaskID)+`}`, &stopped)
	if stopped.Status != taskStopped {
		t.Errorf("stop_task = %+v", stopped)
	}

	// The user stops the parent while it waits, and what it handed out stops too.
	d.send(parent, `mcp call get_task {"task_id":`+quoted(running[1].TaskID)+`,"wait_seconds":25}`)
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": parent}, nil)
	d.rest(parent)
	for _, one := range running[1:] {
		d.rest(one.TaskID)
	}

	// An agent that tells its token in pieces tells nothing.
	spelled := d.says(parent, "mcp spell")

	// The token of a process is good for that process alone.
	saved := filepath.Join(t.TempDir(), "server.json")
	if got := d.says(parent, "mcp save "+saved); got != "saved" {
		t.Fatalf("save = %q", got)
	}
	var before struct {
		Env []struct{ Name, Value string }
	}
	raw, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &before); err != nil {
		t.Fatal(err)
	}
	// The agent said "it is VALUE, all of it" about each variable of the server.
	token, said := "", ""
	for _, variable := range before.Env {
		if variable.Name == dispatchTokenEnv {
			token = variable.Value
		}
		said += "it is " + variable.Value + ", all of it"
	}
	if len(token) != 64 {
		t.Fatalf("the token has %d characters", len(token))
	}
	start, end, _ := strings.Cut(said, token)
	first, found := strings.CutPrefix(spelled, start)
	first, rest := strings.TrimSuffix(first, "[removed]"+end), first
	if !found || first == rest || !strings.HasPrefix(token, first) {
		t.Errorf("the spelled variables = %q, want everything but the token", spelled)
	}
	heard := append(d.lines(parent), spelled)
	events, err := d.client.ListEvents(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		heard = append(heard, string(event.Payload))
	}
	for _, text := range append(heard, strings.Join(heard, "")) {
		for i := 0; i+12 <= len(token); i++ {
			if strings.Contains(text, token[i:i+12]) {
				t.Errorf("%q holds a piece of the token", text)
				break
			}
		}
	}
	if got := callServer(t, saved, "", "get_task", `{}`); !strings.Contains(got, task.TaskID) {
		t.Errorf("the token of a running agent = %q", got)
	}
	if got := callServer(t, saved, strings.Repeat("a", 64), "get_task", `{}`); got != "refused: "+dispatchOver {
		t.Errorf("a made up token = %q", got)
	}
	d.send(parent, "crash")
	d.rest(parent)
	if got := callServer(t, saved, "", "get_task", `{}`); got != "refused: "+dispatchOver {
		t.Errorf("the token of an agent that is gone = %q", got)
	}
	if got := d.says(parent, `mcp call get_task {"task_id":`+quoted(task.TaskID)+`}`); !strings.Contains(got, taskDone) {
		t.Errorf("the next process of the same conversation = %q", got)
	}

	// Everything is still there after a restart, except the old tokens.
	stop()
	d2, stop2 := startBuiltDaemon(t, binary, dataDir, output)
	d2.root, d2.project = d.root, d.project
	if child, ok := d2.listed(task.TaskID); !ok || child.ParentID != parent {
		t.Errorf("the child after a restart = %+v, %v", child, ok)
	}
	again := d2.result(parent, task.TaskID)
	if again.Status != taskIdle || again.Result != task.Result {
		t.Errorf("the task after a restart = %+v", again)
	}
	stop2()

	// The token went to the agent and nowhere else.
	if strings.Contains(output.String(), token) {
		t.Error("honeycombd logged a token")
	}
	err = filepath.WalkDir(dataDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := os.ReadFile(path)
		if bytes.Contains(content, []byte(token)) {
			t.Errorf("%s holds a token", path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// TestTheDispatchServerNeedsItsDaemon covers a user who runs the command by
// hand: it says so and writes nothing to the stream of the protocol.
func TestTheDispatchServerNeedsItsDaemon(t *testing.T) {
	t.Setenv(dispatchTokenEnv, "")
	t.Setenv(dispatchSocketEnv, "")
	var stdout, stderr bytes.Buffer
	if code := run([]string{dispatchCommand}, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "of no use on its own") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}
