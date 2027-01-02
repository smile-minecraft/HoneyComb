package acpserver

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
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

func TestSessionSnapshotDeepCopiesMCPServers(t *testing.T) {
	created := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	updated := created.Add(5 * time.Minute)
	initialServers := []protocol.MCPServerSpec{
		{
			Name:    "srv",
			Command: "srv-bin",
			Args:    []string{"--a", "--b"},
			Scopes:  []string{"read"},
			Env:     map[string]string{"K": "v1"},
			Headers: map[string]string{"H": "h1"},
		},
	}

	session := newSessionState(SessionSnapshot{
		SessionID:  "session-deep",
		MCPServers: initialServers,
		CreatedAt:  created,
		UpdatedAt:  created,
	})

	// Mutating caller slice/maps after newSessionState must not affect session.
	initialServers[0].Args[0] = "mutated"
	initialServers[0].Scopes[0] = "mutated"
	initialServers[0].Env["K"] = "mutated"
	initialServers[0].Headers["H"] = "mutated"

	snap1 := session.Snapshot()
	if snap1.MCPServers[0].Args[0] != "--a" || snap1.MCPServers[0].Scopes[0] != "read" ||
		snap1.MCPServers[0].Env["K"] != "v1" || snap1.MCPServers[0].Headers["H"] != "h1" {
		t.Fatalf("newSessionState did not deep copy MCPServers: %+v", snap1.MCPServers)
	}

	// Mutating Snapshot() result must not affect session.
	snap1.MCPServers[0].Args[0] = "snap-mutated"
	snap1.MCPServers[0].Env["K"] = "snap-mutated"
	snap1.MCPServers[0].Headers["H"] = "snap-mutated"

	snap2 := session.Snapshot()
	if snap2.MCPServers[0].Args[0] != "--a" || snap2.MCPServers[0].Env["K"] != "v1" || snap2.MCPServers[0].Headers["H"] != "h1" {
		t.Fatalf("Snapshot() shared mutable MCPServers references: %+v", snap2.MCPServers)
	}

	// setMCPServers deep copies input and updates UpdatedAt.
	nextServers := []protocol.MCPServerSpec{
		{
			Name:    "srv2",
			Command: "srv2-bin",
			Args:    []string{"--x"},
			Env:     map[string]string{"E": "1"},
			Headers: map[string]string{"X": "2"},
		},
	}
	returned := session.setMCPServers(nextServers, updated)
	nextServers[0].Args[0] = "caller-mutated"
	nextServers[0].Env["E"] = "caller-mutated"
	nextServers[0].Headers["X"] = "caller-mutated"
	returned.MCPServers[0].Env["E"] = "returned-mutated"

	snap3 := session.Snapshot()
	if !snap3.UpdatedAt.Equal(updated) {
		t.Fatalf("setMCPServers UpdatedAt = %v, want %v", snap3.UpdatedAt, updated)
	}
	if snap3.MCPServers[0].Args[0] != "--x" || snap3.MCPServers[0].Env["E"] != "1" || snap3.MCPServers[0].Headers["X"] != "2" {
		t.Fatalf("setMCPServers shared mutable references: %+v", snap3.MCPServers)
	}

	// buildRunSpec deep copies MCPServers from the snapshot.
	srv := &Server{}
	spec := srv.buildRunSpec(snap3, "hello", "run-1", "session-deep", nil)
	spec.MCPServers[0].Args[0] = "run-mutated"
	spec.MCPServers[0].Env["E"] = "run-mutated"
	spec.MCPServers[0].Headers["X"] = "run-mutated"
	if snap3.MCPServers[0].Args[0] != "--x" || snap3.MCPServers[0].Env["E"] != "1" || snap3.MCPServers[0].Headers["X"] != "2" {
		t.Fatalf("buildRunSpec shared mutable references with snapshot: %+v", snap3.MCPServers)
	}
}

func TestSessionStoreConcurrentSaveAndMCPUpdateRace(t *testing.T) {
	store := newBoundedStore(t, 10)
	session := sessionWithID("session-race")
	session.setMCPServers([]protocol.MCPServerSpec{
		{
			Name:    "srv",
			Command: "srv-bin",
			Args:    []string{"--init"},
			Env:     map[string]string{"KEY": "init"},
			Headers: map[string]string{"X-Key": "init"},
		},
	}, time.Now())
	store.add(session)
	if err := store.save(session); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	const iterations = 40
	var wg sync.WaitGroup
	wg.Add(3)

	// Goroutine 1: repeatedly updates MCP servers and saves (simulating session/load).
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			session.setMCPServers([]protocol.MCPServerSpec{
				{
					Name:    "srv",
					Command: "srv-bin",
					Args:    []string{fmt.Sprintf("--iter=%d", i)},
					Env:     map[string]string{"KEY": fmt.Sprintf("v-%d", i)},
					Headers: map[string]string{"X-Key": fmt.Sprintf("h-%d", i)},
				},
			}, time.Now())
			if err := store.save(session); err != nil {
				t.Errorf("save after setMCPServers: %v", err)
			}
		}
	}()

	// Goroutine 2: repeatedly appends turns and saves (simulating prompt completion).
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			session.appendTurn(Turn{
				Prompt: fmt.Sprintf("turn-%d", i),
				RunID:  fmt.Sprintf("run-%d", i),
				State:  "completed",
			}, time.Now())
			if err := store.save(session); err != nil {
				t.Errorf("save after appendTurn: %v", err)
			}
		}
	}()

	// Goroutine 3: reads snapshots and mutates its own copies to expose any shared references under -race.
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			snap := session.Snapshot()
			if len(snap.MCPServers) > 0 {
				snap.MCPServers[0].Args[0] = "reader-mutated"
				snap.MCPServers[0].Env["KEY"] = "reader-mutated"
				snap.MCPServers[0].Headers["X-Key"] = "reader-mutated"
			}
		}
	}()

	wg.Wait()

	// Evict from memory and reload from disk: disk must reflect all turns and the final MCP update.
	if !store.evict("session-race") {
		t.Fatal("evict failed")
	}
	reloaded, err := store.load("session-race")
	if err != nil {
		t.Fatalf("reload from disk: %v", err)
	}
	got := reloaded.Snapshot()
	if len(got.Turns) != iterations {
		t.Fatalf("reloaded turns = %d, want %d (older snapshot overwrote newer state)", len(got.Turns), iterations)
	}
	if len(got.MCPServers) != 1 || got.MCPServers[0].Env["KEY"] != fmt.Sprintf("v-%d", iterations-1) {
		t.Fatalf("reloaded MCPServers = %+v, want final iteration value", got.MCPServers)
	}
}
