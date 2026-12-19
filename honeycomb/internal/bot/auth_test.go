package bot

import (
	"errors"
	"testing"
	"time"
)

func TestAuthorizerFailClosed(t *testing.T) {
	auth := NewAuthorizer()
	if auth.Allowed(AdapterDiscord, "user-1") {
		t.Fatal("Allowed() = true for an empty allowlist, want false")
	}
	if auth.Allowed("", "") {
		t.Fatal("Allowed() = true for an empty actor, want false")
	}
	if err := auth.Allow(AdapterDiscord, "user-1", "user-2"); err != nil {
		t.Fatalf("Allow() error = %v", err)
	}
	if !auth.Allowed(AdapterDiscord, "user-1") {
		t.Fatal("Allowed(user-1) = false on its own adapter")
	}
	if auth.Allowed(AdapterTelegram, "user-1") {
		t.Fatal("Allowed(user-1) = true on another adapter, want false")
	}
	if auth.Allowed(AdapterDiscord, "") {
		t.Fatal("Allowed() = true for an empty actor, want false")
	}
	if err := auth.Allow(AdapterDiscord, " "); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Allow() with a blank actor = %v, want ErrUnauthorized", err)
	}
	if err := auth.Allow("", "user-1"); !errors.Is(err, ErrNoAuthorizer) {
		t.Fatalf("Allow() without an adapter = %v, want ErrNoAuthorizer", err)
	}
}

func TestAuthorizerActors(t *testing.T) {
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterTelegram, "43", "41", "42"); err != nil {
		t.Fatalf("Allow() error = %v", err)
	}
	actors := auth.Actors(AdapterTelegram)
	want := []string{"41", "42", "43"}
	if len(actors) != len(want) {
		t.Fatalf("Actors() = %v, want %v", actors, want)
	}
	for i := range want {
		if actors[i] != want[i] {
			t.Fatalf("Actors()[%d] = %q, want %q", i, actors[i], want[i])
		}
	}
	if got := auth.Actors(AdapterDiscord); got != nil {
		t.Fatalf("Actors() of an unknown adapter = %v, want nil", got)
	}
	var nilAuth *Authorizer
	if nilAuth.Allowed(AdapterDiscord, "user-1") {
		t.Fatal("Allowed() on a nil authorizer = true, want false")
	}
	if err := nilAuth.Allow(AdapterDiscord, "user-1"); !errors.Is(err, ErrNoAuthorizer) {
		t.Fatalf("Allow() on a nil authorizer = %v, want ErrNoAuthorizer", err)
	}
}

func TestAuditLogKeepsNewestEntries(t *testing.T) {
	log := NewAuditLog(2)
	base := fixedTime
	for i := 0; i < 4; i++ {
		log.Record(AuditEvent{
			At:      base.Add(time.Duration(i) * time.Minute),
			Adapter: AdapterDiscord,
			ActorID: "user-1",
			Action:  ActionApprove,
		})
	}
	if log.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", log.Len())
	}
	events := log.Events()
	if len(events) != 2 {
		t.Fatalf("Events() = %d entries, want 2", len(events))
	}
	if !events[0].At.Equal(base.Add(2 * time.Minute)) {
		t.Fatalf("oldest kept event = %v, want the third", events[0].At)
	}
	if !events[1].At.Equal(base.Add(3 * time.Minute)) {
		t.Fatalf("newest kept event = %v, want the fourth", events[1].At)
	}
	if NewAuditLog(0) == nil {
		t.Fatal("NewAuditLog(0) = nil, want the default limit")
	}
	var nilLog *AuditLog
	nilLog.Record(AuditEvent{})
	if nilLog.Len() != 0 || nilLog.Events() != nil {
		t.Fatal("a nil audit log must stay quiet")
	}
}
