package agentsession

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// EvictIdleLRU lets the agent processes of up to maxToEvict resting sessions
// go, the one that has been quiet longest first, and reports how many it let
// go. It is what a daemon calls when the memory of the machine runs low: a
// heavy external agent holds hundreds of megabytes to gigabytes for as long as
// its process lives, and a conversation that rests does not need one.
//
// Only a session with nothing to lose is asked to let its process go: its agent
// rests, no message waits behind the turn, no question of the agent is open, no
// caller wants the conversation to start over and a process is really there.
// Nothing of the conversation goes with it: the stored transcript and the id
// the provider knows the conversation by stay, so the next message picks it up
// again, through LoadSession where the agent can and by a briefing from the
// transcript where it can not.
//
// It waits for the worker of every session it asks, so it must not be called
// from a callback of the manager (Publish, Announce, Ended), which runs on that
// very worker.
func (m *Manager) EvictIdleLRU(maxToEvict int) int {
	if maxToEvict <= 0 {
		return 0
	}
	evicted := 0
	for _, live := range m.restingProcesses() {
		if evicted >= maxToEvict {
			break
		}
		if live.evictProcess() {
			evicted++
		}
	}
	return evicted
}

// LiveProcessCount reports how many agent processes run right now, so a caller
// that watches the memory of the machine knows what there is to give.
func (m *Manager) LiveProcessCount() int {
	m.mu.Lock()
	sessions := slices.Collect(maps.Values(m.sessions))
	m.mu.Unlock()
	count := 0
	for _, live := range sessions {
		if live.processRunning() {
			count++
		}
	}
	return count
}

// restingProcesses lists the sessions whose agent process may be let go, the
// one that has been quiet longest first.
func (m *Manager) restingProcesses() []*session {
	m.mu.Lock()
	sessions := slices.Collect(maps.Values(m.sessions))
	m.mu.Unlock()
	type resting struct {
		live *session
		at   time.Time
	}
	found := make([]resting, 0, len(sessions))
	for _, live := range sessions {
		if at, ok := live.evictableAt(); ok {
			found = append(found, resting{live: live, at: at})
		}
	}
	slices.SortStableFunc(found, func(a, b resting) int {
		if order := a.at.Compare(b.at); order != 0 {
			return order
		}
		return strings.Compare(a.live.id, b.live.id)
	})
	out := make([]*session, 0, len(found))
	for _, one := range found {
		out = append(out, one.live)
	}
	return out
}

// evictProcess asks the worker of this session to let its agent process go and
// reports whether it did. Only the worker starts or closes a process, so the
// request travels the channel the work does, and the answer is what the worker
// found when it got there: a message that arrived meanwhile keeps the process
// it needs.
func (s *session) evictProcess() bool {
	s.mu.Lock()
	if !s.evictableLocked() {
		s.mu.Unlock()
		return false
	}
	done := make(chan bool, 1)
	s.evicts = append(s.evicts, done)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	select {
	case evicted := <-done:
		return evicted
	case <-s.done:
		return false
	}
}

// takeEvict answers the callers that want the resting agent process let go. The
// process goes only when the session really has nothing to lose, so a message
// that arrived while the request waited is answered by the process that is
// still there. It reports whether a process was closed.
func (s *session) takeEvict() bool {
	s.mu.Lock()
	waiters := s.evicts
	s.evicts = nil
	evict := len(waiters) > 0 && s.evictableLocked()
	s.mu.Unlock()
	if len(waiters) == 0 {
		return false
	}
	if evict {
		s.hangUp()
	}
	for _, done := range waiters {
		done <- evict
	}
	return evict
}

// evictableAt reports whether the agent process of this session may be let go
// now, and when the session last had work.
func (s *session) evictableAt() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.evictableLocked() {
		return time.Time{}, false
	}
	return s.lastActiveAt, true
}

// evictableLocked says that the session holds a live process and has nothing to
// lose with it: the agent rests, no message waits behind the turn, no question
// of the agent is open, no caller wants the conversation to start over and the
// session is not going away. The caller holds the mutex.
func (s *session) evictableLocked() bool {
	return s.processUp && !s.closed && !s.active && s.status == StatusIdle &&
		len(s.queue) == 0 && len(s.questions) == 0 && len(s.resets) == 0
}

// processRunning reports whether the session holds a live agent process.
func (s *session) processRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.processUp
}

// setProcessUp records that the process of this session came up or went. The
// worker calls it under the mutex, so what another goroutine reads of it never
// touches the process itself.
func (s *session) setProcessUp(up bool) {
	s.mu.Lock()
	s.processUp = up
	s.mu.Unlock()
}

// rememberIdleTimeout keeps how long the launch of the live process lets it
// rest, zero for the timeout of the manager.
func (s *session) rememberIdleTimeout(timeout time.Duration) {
	s.mu.Lock()
	s.idleTimeout = timeout
	s.mu.Unlock()
}

// idleFor is how long the agent process of this session survives without work:
// what the launch of it asked for, or what the manager is set to.
func (s *session) idleFor() time.Duration {
	s.mu.Lock()
	timeout := s.idleTimeout
	s.mu.Unlock()
	if timeout > 0 {
		return timeout
	}
	return s.m.cfg.IdleTimeout
}
