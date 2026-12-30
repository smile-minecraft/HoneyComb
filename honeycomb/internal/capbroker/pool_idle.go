package capbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// WithIdleTTL sets how long a pooled upstream may stay unused before EvictIdle
// closes it. The default is zero, which disables idle sleeping so a pool
// without an explicit timeout keeps every upstream alive.
func WithIdleTTL(d time.Duration) PoolOption {
	return func(p *Pool) { p.idleTTL = d }
}

// SetIdleTTL changes the idle timeout of a running pool. A value of zero or
// less disables idle sleeping again.
func (p *Pool) SetIdleTTL(d time.Duration) {
	p.mu.Lock()
	p.idleTTL = d
	p.mu.Unlock()
}

// idleTTLValue reads the configured idle timeout.
func (p *Pool) idleTTLValue() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.idleTTL
}

// EvictIdle closes the upstream of every server that has been unused for at
// least the idle timeout and returns how many connections were closed.
//
// A connection with a request in flight (ListTools, CallTool or Ping) is never
// closed, so a call that outlives the idle timeout still completes on its
// original upstream. The tool list of an evicted server is remembered, so a
// sleeping entry keeps answering ListTools without relaunching the upstream;
// the next CallTool wakes it again through Acquire.
func (p *Pool) EvictIdle() int {
	ttl := p.idleTTLValue()
	if ttl <= 0 {
		return 0
	}
	now := p.now()
	evicted := 0
	for _, name := range p.Names() {
		entry, err := p.entry(name)
		if err != nil {
			continue
		}
		entry.mu.Lock()
		conn := entry.conn
		if conn == nil || entry.inFlight > 0 || entry.dropped || entry.retired || entry.lastUsed.IsZero() || now.Sub(entry.lastUsed) < ttl {
			entry.mu.Unlock()
			continue
		}
		entry.conn = nil
		entry.tools = nil
		entry.toolsAt = time.Time{}
		entry.mu.Unlock()
		if err := conn.Close(); err != nil {
			entry.mu.Lock()
			entry.lastErr = err
			entry.mu.Unlock()
		}
		evicted++
	}
	return evicted
}

// ActiveCount reports how many pooled servers currently hold a live upstream
// connection. A sleeping server is not counted, so comparing it against
// Names() shows how many upstreams EvictIdle released.
func (p *Pool) ActiveCount() int {
	active := 0
	for _, name := range p.Names() {
		entry, err := p.entry(name)
		if err != nil {
			continue
		}
		entry.mu.Lock()
		if entry.conn != nil {
			active++
		}
		entry.mu.Unlock()
	}
	return active
}

// acquireInFlight returns the entry's live upstream and marks it in flight
// under the same lock, so EvictIdle can never close a connection between
// acquisition and use. Every successful call must be paired with endUse.
func (p *Pool) acquireInFlight(ctx context.Context, entry *poolEntry) (Upstream, error) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.retired {
		return nil, fmt.Errorf("%w: %s", ErrUnknownServer, entry.name)
	}
	conn := entry.conn
	if conn == nil {
		var err error
		conn, err = p.launchLocked(ctx, entry)
		if err != nil {
			return nil, err
		}
	}
	entry.inFlight++
	entry.lastUsed = p.now()
	return conn, nil
}

// endUse records that a request finished, which restarts the idle countdown.
func (e *poolEntry) endUse(now time.Time) {
	e.mu.Lock()
	if e.inFlight > 0 {
		e.inFlight--
	}
	e.lastUsed = now
	e.mu.Unlock()
}

// sleepingLocked reports whether the entry is idle-sleeping: it has no live
// upstream but was neither dropped nor retired. The caller holds entry.mu.
func (e *poolEntry) sleepingLocked() bool {
	return e.conn == nil && !e.dropped && !e.retired
}

// pingEntry acquires the entry's upstream, probes it and releases the in-flight
// guard, so EvictIdle never closes a connection in the middle of a health
// check. The returned upstream is non-nil whenever the probe ran.
func (p *Pool) pingEntry(ctx context.Context, entry *poolEntry) (Upstream, error) {
	conn, err := p.acquireInFlight(ctx, entry)
	if err != nil {
		return nil, err
	}
	err = conn.Ping(ctx)
	entry.endUse(p.now())
	return conn, err
}

// cloneTools copies a tool list so a caller can never mutate a cached schema.
func cloneTools(tools []ToolDescriptor) []ToolDescriptor {
	if len(tools) == 0 {
		return nil
	}
	out := make([]ToolDescriptor, len(tools))
	for i, tool := range tools {
		out[i] = tool
		if tool.InputSchema != nil {
			out[i].InputSchema = append(json.RawMessage(nil), tool.InputSchema...)
		}
	}
	return out
}
