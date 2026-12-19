package mcpclient

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
)

// blockingStream is an io.ReadWriteCloser whose Read blocks until Close and
// then fails. It stands in for a server stream that dies while a Close is in
// flight, so the reader goroutine and Close race into fail together.
type blockingStream struct {
	closed chan struct{}
	once   sync.Once
}

// newBlockingStream returns a stream whose reads wait for Close.
func newBlockingStream() *blockingStream {
	return &blockingStream{closed: make(chan struct{})}
}

// Read blocks until Close is called and then reports a broken pipe.
func (b *blockingStream) Read([]byte) (int, error) {
	<-b.closed
	return 0, io.ErrClosedPipe
}

// Write accepts every payload; the stdio tests never inspect written bytes.
func (b *blockingStream) Write(p []byte) (int, error) { return len(p), nil }

// Close unblocks Read at most once.
func (b *blockingStream) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

// seedPending registers n waiters the way Call does, which widens the window
// between the fail state transition and the done channel shutdown.
func seedPending(transport *stdioTransport, n int) {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	for id := int64(1); id <= int64(n); id++ {
		transport.pending[id] = make(chan rpcMessage, 1)
	}
}

// startBlockingTransport builds a transport over a blocking stream and returns
// it together with that stream.
func startBlockingTransport(t *testing.T) (*stdioTransport, *blockingStream) {
	t.Helper()
	stream := newBlockingStream()
	transport, err := newStdioTransport(stream, DefaultMaxMessageBytes)
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	return transport, stream
}

// TestStdioTransportFailIsSafeUnderConcurrentCallers drives fail from several
// goroutines released by one barrier. A done channel closed outside the state
// transition lets two callers both observe an open channel and panic with
// "close of closed channel".
func TestStdioTransportFailIsSafeUnderConcurrentCallers(t *testing.T) {
	const (
		rounds  = 300
		callers = 8
	)
	for round := 0; round < rounds; round++ {
		transport, _ := startBlockingTransport(t)
		seedPending(transport, 64)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(callers)
		for caller := 0; caller < callers; caller++ {
			go func() {
				defer wg.Done()
				<-start
				transport.fail(errors.New("injected stdio failure"))
			}()
		}
		close(start)
		wg.Wait()

		if err := transport.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
}

// TestStdioTransportCloseRacesWithReadFailure reproduces the production race:
// Close shuts the stream down while the reader goroutine is unblocking, so both
// the read loop and Close enter fail at the same time.
func TestStdioTransportCloseRacesWithReadFailure(t *testing.T) {
	const rounds = 300
	for round := 0; round < rounds; round++ {
		transport, stream := startBlockingTransport(t)
		seedPending(transport, 64)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if err := transport.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			// Closing the stream wakes the reader, which fails the transport
			// on its own path.
			_ = stream.Close()
		}()
		close(start)
		wg.Wait()

		if err := transport.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	}
}

// TestStdioTransportFailKeepsFirstErrorAndWakesWaiters pins the semantics the
// deduplicated shutdown has to preserve.
func TestStdioTransportFailKeepsFirstErrorAndWakesWaiters(t *testing.T) {
	transport, _ := startBlockingTransport(t)

	first := make(chan rpcMessage, 1)
	second := make(chan rpcMessage, 1)
	transport.mu.Lock()
	transport.pending[1] = first
	transport.pending[2] = second
	transport.mu.Unlock()

	cause := errors.New("first failure wins")
	transport.fail(cause)
	transport.fail(errors.New("later failure is ignored"))

	transport.mu.Lock()
	gotErr, closed, remaining := transport.err, transport.closed, len(transport.pending)
	transport.mu.Unlock()
	if !errors.Is(gotErr, cause) {
		t.Fatalf("retained error = %v, want %v", gotErr, cause)
	}
	if !closed {
		t.Fatal("transport is not marked closed after fail")
	}
	if remaining != 0 {
		t.Fatalf("pending waiters left after fail = %d, want 0", remaining)
	}

	for name, ch := range map[string]chan rpcMessage{"first": first, "second": second} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatalf("pending channel %q still delivers a response after fail", name)
			}
		default:
			t.Fatalf("pending channel %q was not closed by fail", name)
		}
	}

	select {
	case <-transport.done:
	default:
		t.Fatal("done channel is still open after fail")
	}

	if err := transport.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := transport.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := transport.Call(context.Background(), methodListTools, nil); !errors.Is(err, cause) {
		t.Fatalf("Call after fail = %v, want %v", err, cause)
	}
}
