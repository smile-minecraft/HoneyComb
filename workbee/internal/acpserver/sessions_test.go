package acpserver

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// newBoundedStore builds a store with its own data directory and a session
// limit.
func newBoundedStore(t *testing.T, limit int) *sessionStore {
	t.Helper()
	store, err := newSessionStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	store.setLimit(limit)
	return store
}

// sessionWithID builds one idle session state.
func sessionWithID(id string) *sessionState {
	now := time.Now()
	return newSessionState(SessionSnapshot{SessionID: id, CreatedAt: now, UpdatedAt: now})
}

// liveIDs reports the ids the store keeps in memory.
func liveIDs(store *sessionStore) map[string]bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	ids := make(map[string]bool, len(store.sessions))
	for id := range store.sessions {
		ids[id] = true
	}
	return ids
}

// assertConsistent checks that the session map, the index and the recency order
// still describe the same set of sessions.
func assertConsistent(t *testing.T, store *sessionStore) {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.sessions) != len(store.index) || len(store.index) != store.recency.Len() {
		t.Fatalf("store drifted: sessions=%d index=%d recency=%d", len(store.sessions), len(store.index), store.recency.Len())
	}
	for id, element := range store.index {
		value, _ := element.Value.(string)
		if value != id {
			t.Fatalf("index entry %q points at %q", id, value)
		}
		if _, ok := store.sessions[id]; !ok {
			t.Fatalf("index entry %q has no session", id)
		}
	}
}

func TestSessionStoreDefaultsToBoundedMemory(t *testing.T) {
	store, err := newSessionStore("", time.Now)
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	if store.limit != defaultMaxSessions {
		t.Fatalf("default limit = %d, want %d", store.limit, defaultMaxSessions)
	}

	for i := 0; i < defaultMaxSessions*2; i++ {
		store.add(sessionWithID(fmt.Sprintf("session-%03d", i)))
	}

	if got := store.size(); got != defaultMaxSessions {
		t.Fatalf("in-memory sessions = %d, want %d", got, defaultMaxSessions)
	}
	live := liveIDs(store)
	if live["session-000"] {
		t.Fatal("the oldest session stayed in memory")
	}
	if !live[fmt.Sprintf("session-%03d", defaultMaxSessions*2-1)] {
		t.Fatal("the newest session was evicted")
	}
	assertConsistent(t, store)
}

func TestSessionStoreKeepsEverySessionWithoutALimit(t *testing.T) {
	store, err := newSessionStore("", time.Now)
	if err != nil {
		t.Fatalf("newSessionStore: %v", err)
	}
	store.setLimit(0)
	for i := 0; i < defaultMaxSessions*2; i++ {
		store.add(sessionWithID(fmt.Sprintf("session-%03d", i)))
	}
	if got := store.size(); got != defaultMaxSessions*2 {
		t.Fatalf("in-memory sessions = %d, want %d", got, defaultMaxSessions*2)
	}
	assertConsistent(t, store)
}

func TestSessionStoreEvictsLeastRecentlyUsed(t *testing.T) {
	store := newBoundedStore(t, 3)
	for _, id := range []string{"session-a", "session-b", "session-c"} {
		store.add(sessionWithID(id))
	}
	// Addressing session-a makes session-b the coldest one.
	if _, ok := store.lookup("session-a"); !ok {
		t.Fatal("session-a is missing before the eviction")
	}

	store.add(sessionWithID("session-d"))

	live := liveIDs(store)
	if live["session-b"] {
		t.Fatal("the least recently used session survived")
	}
	for _, id := range []string{"session-a", "session-c", "session-d"} {
		if !live[id] {
			t.Fatalf("%s was evicted", id)
		}
	}
	if got := store.size(); got != 3 {
		t.Fatalf("in-memory sessions = %d, want 3", got)
	}
	assertConsistent(t, store)
}

func TestSessionStoreNeverEvictsActiveSession(t *testing.T) {
	store := newBoundedStore(t, 2)
	store.add(sessionWithID("session-a"))
	store.add(sessionWithID("session-b"))
	active, ok := store.lookup("session-a")
	if !ok {
		t.Fatal("session-a is missing before the run")
	}
	if _, reserved := active.beginRun("run-1"); !reserved {
		t.Fatal("session-a refused the run")
	}

	store.add(sessionWithID("session-c"))

	live := liveIDs(store)
	if !live["session-a"] {
		t.Fatal("the session with a run in flight was evicted")
	}
	if live["session-b"] {
		t.Fatal("the idle session was not evicted")
	}
	if _, ok := store.lookup("session-b"); ok {
		t.Fatal("session-b is still in memory")
	}

	// Once the run settled the session is cold again and the next add may
	// release it.
	active.clearActiveRun("run-1")
	store.add(sessionWithID("session-d"))
	live = liveIDs(store)
	if live["session-a"] {
		t.Fatal("the settled session stayed in memory after the store grew")
	}
	for _, id := range []string{"session-c", "session-d"} {
		if !live[id] {
			t.Fatalf("%s was evicted", id)
		}
	}
	assertConsistent(t, store)
}

func TestSessionStoreEvictRefusesActiveSession(t *testing.T) {
	store := newBoundedStore(t, 4)
	session := sessionWithID("session-a")
	store.add(session)
	if err := store.save(session); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, reserved := session.beginRun("run-1"); !reserved {
		t.Fatal("session-a refused the run")
	}

	if store.evict("session-a") {
		t.Fatal("evict released a session with a run in flight")
	}
	if _, ok := store.lookup("session-a"); !ok {
		t.Fatal("the session with a run in flight left memory")
	}

	session.clearActiveRun("run-1")
	if !store.evict("session-a") {
		t.Fatal("evict refused an idle session")
	}
	if _, ok := store.lookup("session-a"); ok {
		t.Fatal("the evicted session is still in memory")
	}
	if _, err := os.Stat(store.snapshotPath("session-a")); err != nil {
		t.Fatalf("snapshot after eviction: %v", err)
	}
	if store.evict("session-a") {
		t.Fatal("evict reported a session that is already gone")
	}
	assertConsistent(t, store)
}

func TestSessionStoreRemoveReleasesClosedSession(t *testing.T) {
	store := newBoundedStore(t, 4)
	session := sessionWithID("session-a")
	store.add(session)
	if err := store.save(session); err != nil {
		t.Fatalf("save: %v", err)
	}

	if !store.remove("session-a") {
		t.Fatal("remove refused an idle session")
	}
	if got := store.size(); got != 0 {
		t.Fatalf("in-memory sessions = %d, want 0", got)
	}
	if store.remove("session-a") {
		t.Fatal("remove reported a session that is already gone")
	}
	if _, err := os.Stat(store.snapshotPath("session-a")); err != nil {
		t.Fatalf("snapshot after removal: %v", err)
	}
	assertConsistent(t, store)
}

func TestSessionStoreReloadsEvictedSessionFromDisk(t *testing.T) {
	store := newBoundedStore(t, 2)
	cold := sessionWithID("session-old")
	cold.appendTurn(Turn{Prompt: "first prompt", RunID: "run-1", State: "completed"}, time.Now())
	store.add(cold)
	if err := store.save(cold); err != nil {
		t.Fatalf("save: %v", err)
	}
	store.add(sessionWithID("session-mid"))
	store.add(sessionWithID("session-new"))

	if _, ok := store.lookup("session-old"); ok {
		t.Fatal("the cold session stayed in memory")
	}

	reloaded, err := store.load("session-old")
	if err != nil {
		t.Fatalf("load after eviction: %v", err)
	}
	snapshot := reloaded.Snapshot()
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].Prompt != "first prompt" {
		t.Fatalf("reloaded turns = %+v, want the persisted turn", snapshot.Turns)
	}
	if _, ok := store.lookup("session-old"); !ok {
		t.Fatal("the reloaded session was not registered in memory")
	}
	if got := store.size(); got != 2 {
		t.Fatalf("in-memory sessions = %d, want 2", got)
	}
	assertConsistent(t, store)
}

func TestSessionStoreEvictionStaysConsistentUnderLoad(t *testing.T) {
	const limit = 8
	const workers = 8
	store := newBoundedStore(t, limit)

	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				id := fmt.Sprintf("session-%d-%02d", worker, i)
				session := sessionWithID(id)
				store.add(session)
				store.lookup(id)
				if _, reserved := session.beginRun("run-1"); reserved {
					store.add(sessionWithID(fmt.Sprintf("session-%d-extra-%02d", worker, i)))
					store.evict(id)
					session.clearActiveRun("run-1")
				}
				if _, err := store.load(id); err != nil && !errors.Is(err, ErrSessionNotFound) {
					t.Errorf("load %s: %v", id, err)
				}
				store.remove(id)
			}
		}(worker)
	}
	wg.Wait()

	assertConsistent(t, store)
	// Sessions that were busy during an eviction pass are released as soon as
	// the store trims again.
	store.trim("")
	if got := store.size(); got > limit {
		t.Fatalf("in-memory sessions after trimming = %d, want at most %d", got, limit)
	}
}
