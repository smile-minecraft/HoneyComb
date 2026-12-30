package embeddedbee

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

const (
	// testModel is the model every conversation under test asks for.
	testModel = "local-test-model"
	// streamCount is how many conversations one bridge serves at once. It is
	// the fan out HoneyComb needs, served by a single shared broker.
	streamCount = 16
	// noteContent is the file content the fake model writes.
	noteContent = "hello from workbee"
)

// fakeModel is an OpenAI compatible streaming endpoint that answers one
// conversation deterministically: it asks for the write tool, then for the
// read tool, and finally reports what it did. Every decision is taken from the
// request itself, so concurrent conversations never share state.
type fakeModel struct {
	server  *httptest.Server
	writes  atomic.Int32
	reads   atomic.Int32
	answers atomic.Int32
}

func newFakeModel(t *testing.T) *fakeModel {
	t.Helper()
	model := &fakeModel{}
	model.server = httptest.NewServer(http.HandlerFunc(model.handle))
	t.Cleanup(model.server.Close)
	return model
}

func (m *fakeModel) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var request struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !request.Stream {
		http.Error(w, "expected a streaming request", http.StatusBadRequest)
		return
	}

	toolResults := 0
	for _, message := range request.Messages {
		if message.Role == "tool" {
			toolResults++
		}
	}

	chunks := make([]string, 0, 2)
	switch toolResults {
	case 0:
		m.writes.Add(1)
		chunks = append(chunks,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_write_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"note.txt\",\"content\":\"hello from workbee\"}"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":8}}`,
		)
	case 1:
		m.reads.Add(1)
		chunks = append(chunks,
			`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_read_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"note.txt\"}"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":26,"completion_tokens":6}}`,
		)
	default:
		m.answers.Add(1)
		chunks = append(chunks,
			`{"id":"chatcmpl-3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Wrote and read note.txt."},"finish_reason":null}]}`,
			`{"id":"chatcmpl-3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":8}}`,
		)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	for _, chunk := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", chunk)
		if flusher != nil {
			flusher.Flush()
		}
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// harness bundles a bridge, the one shared broker behind it and the data
// directory both of them use.
type harness struct {
	bridge  *Bridge
	broker  swarm.Broker
	dataDir string
}

// newHarness builds a shared broker whose bees answer through the fake model
// and one bridge over it.
func newHarness(t *testing.T, model *fakeModel) *harness {
	t.Helper()
	dataDir := t.TempDir()
	broker, err := swarm.NewBroker(swarm.Config{
		DataDir: dataDir,
		LLMFactory: swarm.LLMFactoryFrom(func(spec swarm.RunSpec) (swarm.ProviderConfig, bool, error) {
			if strings.TrimSpace(spec.Model) != testModel {
				return swarm.ProviderConfig{}, false, nil
			}
			return swarm.ProviderConfig{
				Provider: "openai",
				BaseURL:  model.server.URL,
				APIKey:   "test-key",
			}, true, nil
		}),
		MemoryProbe: func() (uint64, error) { return 1 << 40, nil },
	})
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	bridge, err := New(Config{Broker: broker, DataDir: dataDir})
	if err != nil {
		t.Fatalf("embeddedbee.New: %v", err)
	}
	t.Cleanup(func() { _ = bridge.Close(context.Background()) })
	return &harness{bridge: bridge, broker: broker, dataDir: dataDir}
}

// newACPClient wraps one bridge stream with the HoneyComb ACP host client, the
// way the daemon wraps the stdio streams of a provider process.
func newACPClient(t *testing.T, stream io.ReadWriteCloser, workingDir string) *acp.Client {
	t.Helper()
	caps, err := acp.DefaultMatrix().Lookup("workbee")
	if err != nil {
		t.Fatalf("lookup workbee capabilities: %v", err)
	}
	profile := acp.AgentProfile{
		ProviderID: caps.ID,
		Model:      testModel,
		WorkingDir: workingDir,
	}
	client, err := acp.NewClient(stream, caps, profile, acp.WithTempRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("acp.NewClient: %v", err)
	}
	return client
}

// runConversation drives one full ACP conversation: handshake, new session,
// one prompt that writes and reads a file, and the check of what it wrote.
func runConversation(ctx context.Context, client *acp.Client, workingDir string) error {
	handshake, err := client.Initialize(ctx)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if handshake.AgentInfo.Name != swarm.Name {
		return fmt.Errorf("agentInfo.name = %q, want %q", handshake.AgentInfo.Name, swarm.Name)
	}
	if !handshake.AgentCapabilities.LoadSession {
		return errors.New("handshake does not advertise session/load")
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session/new returned an empty session id")
	}
	result, err := client.Prompt(ctx, sessionID, "Write note.txt and read it back.")
	if err != nil {
		return fmt.Errorf("session/prompt: %w", err)
	}
	if result.StopReason != "end_turn" {
		return fmt.Errorf("stopReason = %q, want end_turn", result.StopReason)
	}
	written, err := os.ReadFile(filepath.Join(workingDir, "note.txt"))
	if err != nil {
		return fmt.Errorf("read the file the bee wrote: %w", err)
	}
	if string(written) != noteContent {
		return fmt.Errorf("note.txt = %q, want %q", written, noteContent)
	}
	return nil
}

func TestBridgeServesConcurrentConversationsOnOneBroker(t *testing.T) {
	model := newFakeModel(t)
	h := newHarness(t, model)

	// Nothing but the broker may execute: with an empty PATH no workbee child
	// process can be spawned, so a bridge that shelled out would fail here.
	t.Setenv("PATH", t.TempDir())
	if path, err := exec.LookPath("workbee"); err == nil {
		t.Fatalf("test setup: a workbee binary is still reachable at %s", path)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	workingDirs := make([]string, streamCount)
	clients := make([]*acp.Client, streamCount)
	for i := range workingDirs {
		workingDirs[i] = t.TempDir()
		stream, err := h.bridge.OpenStream(ctx, StreamParams{
			WorkingDir: workingDirs[i],
			Model:      testModel,
		})
		if err != nil {
			t.Fatalf("OpenStream(%d): %v", i, err)
		}
		clients[i] = newACPClient(t, stream, workingDirs[i])
		t.Cleanup(func() { _ = clients[i].Close() })
	}
	if got := h.bridge.ActiveSessions(); got != streamCount {
		t.Fatalf("ActiveSessions() = %d while every stream is open, want %d", got, streamCount)
	}

	var wg sync.WaitGroup
	failures := make(chan error, streamCount)
	for i := range clients {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := runConversation(ctx, clients[i], workingDirs[i]); err != nil {
				failures <- fmt.Errorf("conversation %d: %w", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if t.Failed() {
		return
	}

	if got := model.writes.Load(); got != streamCount {
		t.Errorf("the model was asked to write %d times, want %d", got, streamCount)
	}
	if got := model.reads.Load(); got != streamCount {
		t.Errorf("the model was asked to read %d times, want %d", got, streamCount)
	}
	if got := model.answers.Load(); got != streamCount {
		t.Errorf("the model answered %d conversations, want %d", got, streamCount)
	}
	if got := h.bridge.ActiveSessions(); got != streamCount {
		t.Fatalf("ActiveSessions() = %d after every conversation finished, want %d", got, streamCount)
	}

	for i, client := range clients {
		if err := client.Close(); err != nil {
			t.Fatalf("close conversation %d: %v", i, err)
		}
	}
	if got := h.bridge.ActiveSessions(); got != 0 {
		t.Fatalf("ActiveSessions() = %d after every stream closed, want 0", got)
	}
}

func TestBridgeResumesSessionFromSharedDataDir(t *testing.T) {
	model := newFakeModel(t)
	h := newHarness(t, model)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	workingDir := t.TempDir()

	first, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: workingDir, Model: testModel})
	if err != nil {
		t.Fatalf("OpenStream(first): %v", err)
	}
	firstClient := newACPClient(t, first, workingDir)
	t.Cleanup(func() { _ = firstClient.Close() })

	if _, err := firstClient.Initialize(ctx); err != nil {
		t.Fatalf("initialize(first): %v", err)
	}
	sessionID, err := firstClient.NewSession(ctx)
	if err != nil {
		t.Fatalf("session/new(first): %v", err)
	}
	if _, err := firstClient.Prompt(ctx, sessionID, "Write note.txt and read it back."); err != nil {
		t.Fatalf("session/prompt(first): %v", err)
	}
	if err := firstClient.Close(); err != nil {
		t.Fatalf("close(first): %v", err)
	}
	if got := h.bridge.ActiveSessions(); got != 0 {
		t.Fatalf("ActiveSessions() = %d after the first stream closed, want 0", got)
	}

	snapshotPath := filepath.Join(h.dataDir, "sessions", sessionID+".json")
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Fatalf("the first conversation did not persist its snapshot: %v", err)
	}

	// A second stream is a brand new in-process server: the only way it knows
	// the session is the snapshot in the shared data directory.
	second, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: workingDir, Model: testModel})
	if err != nil {
		t.Fatalf("OpenStream(second): %v", err)
	}
	secondClient := newACPClient(t, second, workingDir)
	t.Cleanup(func() { _ = secondClient.Close() })

	if _, err := secondClient.Initialize(ctx); err != nil {
		t.Fatalf("initialize(second): %v", err)
	}
	resumedID, err := secondClient.LoadSession(ctx, sessionID)
	if err != nil {
		t.Fatalf("session/load: %v", err)
	}
	if resumedID != sessionID {
		t.Fatalf("session/load returned %q, want %q", resumedID, sessionID)
	}
	if _, err := secondClient.Prompt(ctx, resumedID, "Write note.txt again."); err != nil {
		t.Fatalf("session/prompt(resumed): %v", err)
	}

	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read the resumed snapshot: %v", err)
	}
	var snapshot struct {
		SessionID string            `json:"sessionId"`
		Turns     []json.RawMessage `json:"turns"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode the resumed snapshot: %v", err)
	}
	if snapshot.SessionID != sessionID {
		t.Fatalf("snapshot sessionId = %q, want %q", snapshot.SessionID, sessionID)
	}
	// The resumed conversation continued the session instead of starting a new
	// one, so the history of the first turn is still there.
	if len(snapshot.Turns) != 2 {
		t.Fatalf("snapshot has %d turns, want 2", len(snapshot.Turns))
	}

	if err := secondClient.Close(); err != nil {
		t.Fatalf("close(second): %v", err)
	}
	if got := h.bridge.ActiveSessions(); got != 0 {
		t.Fatalf("ActiveSessions() = %d after every stream closed, want 0", got)
	}
}

func TestOpenStreamRejectsInvalidParams(t *testing.T) {
	h := newHarness(t, newFakeModel(t))
	ctx := context.Background()

	if _, err := h.bridge.OpenStream(ctx, StreamParams{}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("OpenStream(no working dir) = %v, want ErrInvalidParams", err)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	if _, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: missing}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("OpenStream(missing working dir) = %v, want ErrInvalidParams", err)
	}
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write a plain file: %v", err)
	}
	if _, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: file}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("OpenStream(file as working dir) = %v, want ErrInvalidParams", err)
	}
	if got := h.bridge.ActiveSessions(); got != 0 {
		t.Fatalf("ActiveSessions() = %d after rejected streams, want 0", got)
	}
}

func TestBridgeCloseStopsStreamsAndRejectsNewOnes(t *testing.T) {
	h := newHarness(t, newFakeModel(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	workingDirs := make([]string, 3)
	streams := make([]io.ReadWriteCloser, 3)
	for i := range streams {
		workingDirs[i] = t.TempDir()
		stream, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: workingDirs[i], Model: testModel})
		if err != nil {
			t.Fatalf("OpenStream(%d): %v", i, err)
		}
		streams[i] = stream
	}
	if got := h.bridge.ActiveSessions(); got != len(streams) {
		t.Fatalf("ActiveSessions() = %d, want %d", got, len(streams))
	}

	if err := h.bridge.Close(ctx); err != nil {
		t.Fatalf("Bridge.Close(): %v", err)
	}
	if got := h.bridge.ActiveSessions(); got != 0 {
		t.Fatalf("ActiveSessions() = %d after Bridge.Close, want 0", got)
	}
	if _, err := h.bridge.OpenStream(ctx, StreamParams{WorkingDir: t.TempDir(), Model: testModel}); !errors.Is(err, ErrClosed) {
		t.Fatalf("OpenStream after Bridge.Close = %v, want ErrClosed", err)
	}
	// Closing an already closed stream stays harmless.
	for i, stream := range streams {
		if err := stream.Close(); err != nil {
			t.Fatalf("Close(%d) = %v", i, err)
		}
	}
}

func TestStreamStopsWhenItsContextIsCancelled(t *testing.T) {
	h := newHarness(t, newFakeModel(t))
	ctx, cancel := context.WithCancel(context.Background())

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := h.bridge.OpenStream(streamCtx, StreamParams{WorkingDir: t.TempDir(), Model: testModel})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	if binary, ok := stream.(*Stream); !ok || binary == nil {
		t.Fatal("OpenStream did not return a *Stream")
	}

	cancelStream()
	waitFor(t, 10*time.Second, func() bool { return h.bridge.ActiveSessions() == 0 })

	// The pipe is closed with the stream, so a later read reports the end.
	buffer := make([]byte, 16)
	if _, err := stream.Read(buffer); err == nil {
		t.Fatal("Read on a closed stream returned no error")
	}
	cancel()
}

// waitFor polls cond until it holds or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition was not met within " + timeout.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
