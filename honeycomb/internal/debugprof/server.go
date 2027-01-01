package debugprof

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The profile kinds this package serves and the hc CLI asks for.
const (
	// KindCPU records CPU time for a few seconds: /debug/pprof/profile.
	KindCPU = "cpu"
	// KindHeap reports the allocations that are still reachable.
	KindHeap = "heap"
	// KindGoroutine reports every goroutine and its stack.
	KindGoroutine = "goroutine"
	// KindMutex reports the contention on the mutexes the runtime samples.
	KindMutex = "mutex"
)

// DefaultCPUSeconds is how long one CPU profile records when the caller names
// no duration. It is the default of the pprof endpoint itself.
const DefaultCPUSeconds = 30

// DefaultMutexFraction is the sampling fraction the mutex profile runs with
// while the socket serves. The runtime keeps the mutex profile off by default,
// so a /debug/pprof/mutex request would otherwise return an empty profile; a
// fraction of one records every contention event, which is what an operator
// asking for the profile wants.
const DefaultMutexFraction = 1

// headerTimeout bounds how long a client may take to send its request.
const headerTimeout = 10 * time.Second

// ProfilePath maps a profile kind to the path of the socket that serves it.
// The CPU profile takes the seconds the recording lasts; the other kinds read
// the profile of the moment, so seconds is ignored for them.
func ProfilePath(kind string, seconds int) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindCPU:
		if seconds <= 0 {
			seconds = DefaultCPUSeconds
		}
		return fmt.Sprintf("/debug/pprof/profile?seconds=%d", seconds), nil
	case KindHeap:
		return "/debug/pprof/heap", nil
	case KindGoroutine:
		return "/debug/pprof/goroutine", nil
	case KindMutex:
		return "/debug/pprof/mutex", nil
	default:
		return "", fmt.Errorf("debugprof: unknown profile %q: use %s, %s, %s or %s", kind, KindCPU, KindHeap, KindGoroutine, KindMutex)
	}
}

// Handler returns the private mux of the profiler: the net/http/pprof
// handlers and nothing else. It is a mux of its own and never the
// DefaultServeMux of the process, so no other handler of the daemon is ever
// reachable through the profiling socket.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// Options configures one profiling socket.
type Options struct {
	// Path is the unix socket to listen on. Required, absolute and never a TCP
	// address; see ValidateSocketPath.
	Path string
	// MutexFraction turns the mutex profile on while the socket serves. Zero
	// selects DefaultMutexFraction, because the mutex profile is one of the
	// four endpoints this socket exists for and the runtime keeps it off.
	MutexFraction int
}

// Server is one profiling socket. It serves nothing until Start runs, and
// Close removes the socket file again.
type Server struct {
	path          string
	mutexFraction int

	mu   sync.Mutex
	ln   net.Listener
	info os.FileInfo
	srv  *http.Server
	// prevMutexFraction is the sampling fraction the process ran with before
	// Start turned the mutex profile on, restored by Close.
	prevMutexFraction int
	// mutexOn says whether Start turned the mutex profile on, so Close only
	// restores a setting this server changed.
	mutexOn bool
	closed  bool
}

// New validates opts and returns a server that is not serving yet. Nothing
// listens and no socket file exists until Start runs.
func New(opts Options) (*Server, error) {
	if err := ValidateSocketPath(opts.Path); err != nil {
		return nil, err
	}
	fraction := opts.MutexFraction
	if fraction <= 0 {
		fraction = DefaultMutexFraction
	}
	return &Server{path: strings.TrimSpace(opts.Path), mutexFraction: fraction}, nil
}

// Start binds the unix socket, protects it 0600 and serves the pprof endpoints
// on it until Close. The listener is a unix domain socket and never TCP, which
// Start checks instead of assuming.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("debugprof: the profiling server is closed")
	}
	if s.ln != nil {
		return errors.New("debugprof: the profiling server is already serving")
	}
	if err := prepareDir(s.path); err != nil {
		return err
	}
	if err := clearStaleSocket(s.path); err != nil {
		return err
	}
	ln, info, err := listenUnix(s.path)
	if err != nil {
		return err
	}
	if network := ln.Addr().Network(); network != "unix" {
		_ = ln.Close()
		_ = os.Remove(s.path)
		return fmt.Errorf("debugprof: the listener of %q is %s, want a unix domain socket", s.path, network)
	}
	// The mutex profile is off by default in the runtime, so it is turned on
	// here, for as long as the socket serves and only when someone asked for
	// the socket: a daemon without the flag never pays for the sampling.
	s.prevMutexFraction = runtime.SetMutexProfileFraction(s.mutexFraction)
	s.mutexOn = true
	s.ln = ln
	s.info = info
	s.srv = &http.Server{Handler: Handler(), ReadHeaderTimeout: headerTimeout}
	serve := s.srv
	go func() {
		// A closed listener ends the serve loop; there is nowhere to report
		// that to, and the daemon's own error channel is not this package's.
		_ = serve.Serve(ln)
	}()
	return nil
}

// Addr reports the address of the listening socket, or nil while the server is
// not serving. Its Network is always "unix".
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// SocketPath reports the path of the socket this server serves or served.
func (s *Server) SocketPath() string { return s.path }

// Close stops serving, removes the socket file this server created and
// restores the mutex sampling fraction the process ran with before Start. The
// path is removed only while it still names the file Start created, so a
// socket another process took over survives. Close is idempotent.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var firstErr error
	if s.srv != nil {
		if err := s.srv.Close(); err != nil && !errors.Is(err, net.ErrClosed) && firstErr == nil {
			firstErr = err
		}
		s.srv = nil
	}
	if s.ln != nil {
		if err := s.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) && firstErr == nil {
			firstErr = err
		}
		s.ln = nil
	}
	if s.mutexOn {
		runtime.SetMutexProfileFraction(s.prevMutexFraction)
		s.mutexOn = false
	}
	if s.info != nil {
		current, err := os.Lstat(s.path)
		if err == nil && os.SameFile(s.info, current) {
			if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
		}
		s.info = nil
	}
	return firstErr
}
