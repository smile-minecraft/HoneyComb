// Package embeddedbee runs WorkBee ACP conversations inside the HoneyComb
// daemon.
//
// HoneyComb dispatches many bees at once. Spawning one workbee child process
// per conversation gives every conversation its own pool of model connections,
// its own file cache, its own concurrency window and its own exit gate, which
// is what makes sixteen to thirty two conversations expensive. This package
// keeps the same Agent Client Protocol surface, the same session snapshots and
// the same session/load resume, but serves every conversation from the one
// swarm.Broker the daemon already owns:
//
//   - a Bridge wraps one shared broker and the shared data directory;
//   - OpenStream starts one lightweight ACP server goroutine per conversation
//     on an in-memory full duplex pipe pair, so no OS process is spawned;
//   - every conversation still carries its own worktree, model, MCP servers,
//     careful mode and run policy, which travel as the run defaults of that
//     stream;
//   - the ACP client of the daemon talks to the returned stream exactly as it
//     talks to a provider subprocess over stdio.
//
// Closing a stream stops its server and releases every goroutine it started
// without touching the conversations that run on the same broker.
package embeddedbee

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/execgate"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/acpbridge"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// DefaultShutdownTimeout bounds how long a stream close waits for the runs of
// an in-flight prompt to settle, and how long Bridge.Close waits for the
// streams of the bridge.
const DefaultShutdownTimeout = acpbridge.DefaultShutdownTimeout

// Sentinel errors returned by the bridge. Callers compare with errors.Is.
var (
	// ErrInvalidConfig reports a bridge configuration that cannot be used.
	ErrInvalidConfig = errors.New("embeddedbee: invalid config")
	// ErrInvalidParams reports stream parameters that cannot be served.
	ErrInvalidParams = errors.New("embeddedbee: invalid stream params")
	// ErrClosed reports an OpenStream call on a bridge that was closed.
	ErrClosed = errors.New("embeddedbee: bridge is closed")
)

// Config configures a Bridge.
type Config struct {
	// Broker executes the prompts of every conversation of the bridge. It is
	// required and shared: the bridge never builds a broker of its own.
	Broker swarm.Broker
	// DataDir holds the session snapshots of every stream under
	// <DataDir>/sessions, so a conversation survives the stream that opened it
	// and a later stream resumes it with session/load. Empty keeps every
	// session in memory only.
	DataDir string
	// AgentName, AgentTitle and AgentVersion identify the server in the ACP
	// initialize handshake. Empty selects the WorkBee defaults.
	AgentName    string
	AgentTitle   string
	AgentVersion string
	// ProtocolVersion is the ACP revision reported by initialize. Zero selects
	// the documented default.
	ProtocolVersion int
	// ShutdownTimeout bounds how long a stream close waits for the runs of an
	// in-flight prompt to settle. Zero selects DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
	// OwnBroker makes Close release Broker as well, after every stream of the
	// bridge stopped. It is off by default: the embedding daemon owns the
	// shared broker and keeps using it for other work.
	OwnBroker bool
	// HeavyExecGate is the daemon wide gate the heavy compile and test presets
	// of the conversations of this bridge queue behind. Empty selects
	// execgate.Process, the gate the daemon of this process built for its heavy
	// commands, so a preset build of an embedded bee and a server side
	// verification share one set of slots instead of starting together. A host
	// that never built a gate of its own throttles nothing, which is what a
	// standalone broker wants.
	HeavyExecGate *execgate.Gate
}

// StreamParams binds one ACP conversation to the shared broker.
type StreamParams struct {
	// WorkingDir is the worktree the bees of the conversation work in. It is
	// required and has to be an existing directory: it is the write boundary of
	// the conversation, the default scope is "**" below it.
	WorkingDir string
	// Model is the model every run of the conversation asks for. Empty keeps
	// the environment driven default of the broker.
	Model string
	// MCPServers are the MCP servers exposed to the conversation.
	MCPServers []protocol.MCPServerSpec
	// LocalIPC opts the runs of the conversation into macOS local IPC:
	// loopback sockets, unix sockets in writable directories and PTYs. It is
	// never read from a prompt parameter.
	LocalIPC bool
	// Careful is the careful mode a new session of the conversation starts
	// with. A client can pick another value for its session.
	Careful bool
	// ProjectID, WorkID and BranchName attribute the runs of the conversation.
	ProjectID  string
	WorkID     string
	BranchName string
	// Role is the bee role of the conversation. Empty selects the worker role.
	Role protocol.SubagentRole
	// ScopePaths and AllowedPresets bound what the bees may write and which
	// commands they may run. Empty selects the documented defaults.
	ScopePaths     []string
	AllowedPresets []string
	// Budget bounds the steps and the token budget of every run.
	Budget swarm.BudgetSpec
	// TelemetrySink and EventSink receive the run records and the stream
	// events of the conversation. Nil drops them.
	TelemetrySink protocol.TelemetrySink
	EventSink     protocol.EventSink
}

// normalized validates the parameters and copies their slices, so a caller
// cannot change a running stream by keeping a reference to them.
func (p StreamParams) normalized() (StreamParams, error) {
	out := p
	out.WorkingDir = strings.TrimSpace(out.WorkingDir)
	if out.WorkingDir == "" {
		return StreamParams{}, fmt.Errorf("%w: workingDir is required", ErrInvalidParams)
	}
	info, err := os.Stat(out.WorkingDir)
	if err != nil {
		return StreamParams{}, fmt.Errorf("%w: workingDir %q: %w", ErrInvalidParams, out.WorkingDir, err)
	}
	if !info.IsDir() {
		return StreamParams{}, fmt.Errorf("%w: workingDir %q is not a directory", ErrInvalidParams, out.WorkingDir)
	}
	out.MCPServers = append([]protocol.MCPServerSpec(nil), p.MCPServers...)
	out.ScopePaths = append([]string(nil), p.ScopePaths...)
	out.AllowedPresets = append([]string(nil), p.AllowedPresets...)
	return out, nil
}

// Bridge serves in-process WorkBee ACP conversations on one shared broker.
// It is safe for concurrent use.
type Bridge struct {
	cfg Config

	mu      sync.Mutex
	streams map[*Stream]struct{}
	closed  bool

	// restoreHeavyGuard puts back the heavy execution guard that was installed
	// for this process before the bridge installed its own. It is nil when the
	// bridge installed none.
	restoreHeavyGuard func()
}

// New validates cfg and builds a bridge. It starts no goroutine and touches no
// stream until OpenStream is called.
func New(cfg Config) (*Bridge, error) {
	if cfg.Broker == nil {
		return nil, fmt.Errorf("%w: broker is required", ErrInvalidConfig)
	}
	cfg.DataDir = strings.TrimSpace(cfg.DataDir)
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = DefaultShutdownTimeout
	}
	if cfg.HeavyExecGate == nil {
		cfg.HeavyExecGate = execgate.Process()
	}
	bridge := &Bridge{cfg: cfg, streams: make(map[*Stream]struct{})}
	// The presets of every conversation of this bridge run through the sandbox
	// of the process, which is where the WorkBee preset runner takes its heavy
	// execution slot. Installing the daemon gate there is what makes a preset
	// compile and a hivework_verify_run wait for each other.
	if cfg.HeavyExecGate != nil {
		bridge.restoreHeavyGuard = swarm.SetProcessHeavyExecGuard(cfg.HeavyExecGate)
	}
	return bridge, nil
}

// OpenStream starts one ACP conversation on the shared broker and returns the
// client end of its in-memory full duplex stream.
//
// The returned stream behaves like the stdio stream of a workbee process: the
// caller writes JSON-RPC requests into it and reads the responses and the
// session/update notifications out of it. Closing the stream, or cancelling
// ctx, stops that conversation and leaves every other conversation of the
// bridge running.
func (b *Bridge) OpenStream(ctx context.Context, params StreamParams) (io.ReadWriteCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := params.normalized()
	if err != nil {
		return nil, err
	}

	// inReader is the server input the client end writes into; outWriter is
	// the server output the client end reads from.
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()

	server, err := acpbridge.New(b.serverConfig(resolved, inReader, outWriter))
	if err != nil {
		closePipes(inReader, inWriter, outReader, outWriter)
		return nil, fmt.Errorf("embeddedbee: open stream: %w", err)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	stream := &Stream{
		bridge:        b,
		server:        server,
		cancel:        cancel,
		serverInput:   inReader,
		clientOutput:  inWriter,
		clientInput:   outReader,
		serverOutput:  outWriter,
		serveFinished: make(chan struct{}),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		cancel()
		closePipes(inReader, inWriter, outReader, outWriter)
		_ = server.Close()
		return nil, ErrClosed
	}
	b.streams[stream] = struct{}{}
	b.mu.Unlock()

	go stream.serve(streamCtx)
	return stream, nil
}

// ActiveSessions reports how many conversations the bridge serves right now.
func (b *Bridge) ActiveSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.streams)
}

// Close stops every stream of the bridge and waits until their servers ended,
// or until ctx is done. It does not close the shared broker unless Config
// .OwnBroker asked for it. Close is idempotent; a second call reports the
// outcome of the first one as done.
func (b *Bridge) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	streams := make([]*Stream, 0, len(b.streams))
	for stream := range b.streams {
		streams = append(streams, stream)
	}
	b.mu.Unlock()

	closed := make(chan struct{}, len(streams))
	for _, stream := range streams {
		go func(s *Stream) {
			_ = s.Close()
			closed <- struct{}{}
		}(stream)
	}
	for range streams {
		select {
		case <-closed:
		case <-ctx.Done():
			return fmt.Errorf("embeddedbee: close bridge: %w", ctx.Err())
		}
	}
	if b.restoreHeavyGuard != nil {
		b.restoreHeavyGuard()
		b.restoreHeavyGuard = nil
	}
	if b.cfg.OwnBroker {
		if err := b.cfg.Broker.Close(ctx); err != nil {
			return fmt.Errorf("embeddedbee: close broker: %w", err)
		}
	}
	return nil
}

// serverConfig builds the ACP server configuration of one conversation. The
// broker and the data directory are shared, everything a conversation decides
// for itself travels as the run defaults of its server.
func (b *Bridge) serverConfig(params StreamParams, in io.Reader, out io.Writer) acpbridge.Config {
	return acpbridge.Config{
		Broker:          b.cfg.Broker,
		DataDir:         b.cfg.DataDir,
		AgentName:       b.cfg.AgentName,
		AgentTitle:      b.cfg.AgentTitle,
		AgentVersion:    b.cfg.AgentVersion,
		ProtocolVersion: b.cfg.ProtocolVersion,
		ShutdownTimeout: b.cfg.ShutdownTimeout,
		In:              in,
		Out:             out,
		Defaults: acpbridge.RunDefaults{
			Model:          params.Model,
			WorktreePath:   params.WorkingDir,
			BranchName:     params.BranchName,
			ProjectID:      params.ProjectID,
			WorkID:         params.WorkID,
			Role:           params.Role,
			ScopePaths:     params.ScopePaths,
			AllowedPresets: params.AllowedPresets,
			LocalIPC:       params.LocalIPC,
			Careful:        params.Careful,
			Budget:         params.Budget,
			MCPServers:     params.MCPServers,
			TelemetrySink:  params.TelemetrySink,
			EventSink:      params.EventSink,
		},
	}
}

// release drops a stream from the active set once its server ended.
func (b *Bridge) release(stream *Stream) {
	b.mu.Lock()
	delete(b.streams, stream)
	b.mu.Unlock()
}

// Stream is the client end of one in-process ACP conversation. It implements
// io.ReadWriteCloser, so an ACP client uses it where it otherwise uses the
// stdio stream of a provider process.
type Stream struct {
	bridge *Bridge
	server *acpbridge.Server
	cancel context.CancelFunc

	// serverInput is the reading end of the pipe the client writes into.
	serverInput *io.PipeReader
	// clientOutput is the writing end the client writes into.
	clientOutput *io.PipeWriter
	// clientInput is the reading end the client reads from.
	clientInput *io.PipeReader
	// serverOutput is the writing end the server writes into.
	serverOutput *io.PipeWriter

	serveFinished chan struct{}
	closeOnce     sync.Once
}

// Read reads the bytes the server wrote: the JSON-RPC responses and the
// session/update notifications of the conversation.
func (s *Stream) Read(p []byte) (int, error) {
	if s.clientInput == nil {
		return 0, io.ErrClosedPipe
	}
	return s.clientInput.Read(p)
}

// Write hands one chunk of JSON-RPC requests to the server.
func (s *Stream) Write(p []byte) (int, error) {
	if s.clientOutput == nil {
		return 0, io.ErrClosedPipe
	}
	return s.clientOutput.Write(p)
}

// Close stops the conversation: the server ends its input, cancels the run of
// an in-flight prompt and waits for it to settle. It is idempotent and returns
// only after the server goroutine of the stream returned, so no goroutine of
// this conversation outlives it. Other conversations of the same bridge and
// the shared broker keep running.
func (s *Stream) Close() error {
	s.closeOnce.Do(func() {
		// Cancelling the context of the server cancels the runs of an
		// in-flight prompt; closing the client end of the input pipe ends the
		// read loop of the server as well.
		s.cancel()
		_ = s.clientInput.Close()
		_ = s.clientOutput.Close()
		_ = s.server.Close()
		<-s.serveFinished
		_ = s.serverInput.Close()
		_ = s.serverOutput.Close()
		s.bridge.release(s)
	})
	return nil
}

// serve runs the ACP server of the stream until its input ends or its context
// is done, and stops the stream when the caller cancels that context.
func (s *Stream) serve(ctx context.Context) {
	defer close(s.serveFinished)
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-s.serveFinished:
		}
	}()
	_ = s.server.Serve(ctx)
}

// closePipes releases both ends of both pipes of a stream that never started.
func closePipes(closers ...io.Closer) {
	for _, closer := range closers {
		_ = closer.Close()
	}
}
