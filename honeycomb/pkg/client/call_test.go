package client

import (
	"context"
	"errors"
	"testing"
)

// TestCallReturnsTheRawResultAndReportsMethodErrors pins the two answers of the
// one untyped call the SDK exposes: the payload of a served method, and the
// JSON-RPC error of a method the daemon does not serve.
func TestCallReturnsTheRawResultAndReportsMethodErrors(t *testing.T) {
	ts := newTestServer(t)
	client := newLoopbackClient(t, ts.server.Handler())
	ctx := context.Background()

	raw, err := client.Call(ctx, MethodPing, nil)
	if err != nil {
		t.Fatalf("Call(gateway.ping) error = %v", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		t.Fatalf("Call(gateway.ping) = %q, want the result payload", raw)
	}
	if _, err := client.Call(ctx, "gateway.unknown", nil); err == nil {
		t.Fatal("Call(gateway.unknown) = nil, want a method error")
	} else {
		requireRPCError(t, err, CodeMethodNotFound)
	}
	if _, err := client.Call(ctx, "", nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Call() without a method = %v, want ErrInvalidConfig", err)
	}
}

// TestProjectionsRefuseAnEmptyTargetAndReportAMissingOne covers the guards of
// the projection helpers: an empty id never reaches the daemon, and a projection
// the read model store does not hold is a not found error.
func TestProjectionsRefuseAnEmptyTargetAndReportAMissingOne(t *testing.T) {
	ts := newTestServer(t)
	client := newLoopbackClient(t, ts.server.Handler())
	ctx := context.Background()

	if _, err := client.UsageSnapshot(ctx, ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("UsageSnapshot() without a session = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.UsageSnapshot(ctx, "sess-1"); err == nil {
		t.Fatal("UsageSnapshot() on an empty store = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
	if _, err := client.PlanHexMap(ctx, ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("PlanHexMap() without a plan = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.PlanHexMap(ctx, "plan-1"); err == nil {
		t.Fatal("PlanHexMap() on an empty store = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
}

// TestWorkListDecodesTheDaemonShape proves the wire type of this package decodes
// what honeycombd serves and that the filter reaches the daemon.
func TestWorkListDecodesTheDaemonShape(t *testing.T) {
	ts := newTestServer(t)
	client := newLoopbackClient(t, ts.server.Handler())

	works, err := client.WorkList(context.Background(), WorkFilter{})
	if err != nil {
		t.Fatalf("WorkList() error = %v", err)
	}
	if len(works) != 2 {
		t.Fatalf("WorkList() = %d items, want 2", len(works))
	}
	if works[0].WorkID != "work-1" || works[0].ProjectID != "proj-a" || works[0].Status != "in_progress" {
		t.Fatalf("works[0] = %+v, want the shipped gateway item", works[0])
	}
	filtered, err := client.WorkList(context.Background(), WorkFilter{ProjectID: "proj-b", Limit: 5})
	if err != nil {
		t.Fatalf("WorkList(proj-b) error = %v", err)
	}
	if len(filtered) != 1 || filtered[0].WorkID != "work-2" || filtered[0].Title != "Water the garden" {
		t.Fatalf("WorkList(proj-b) = %+v, want the garden item", filtered)
	}
}
