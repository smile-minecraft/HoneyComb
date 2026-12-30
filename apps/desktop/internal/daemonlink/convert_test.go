package daemonlink

import (
	"encoding/json"
	"testing"
)

func TestBoardPreservesWorkerSession(t *testing.T) {
	var work Work
	if err := json.Unmarshal([]byte(`{"workId":"task","projectId":"project","owner":"bee","workerSessionId":"child"}`), &work); err != nil {
		t.Fatal(err)
	}
	items := WorkItems([]Work{work}, "project")
	if len(items) != 1 || items[0].WorkerSessionID != "child" || items[0].Owner != "bee" {
		t.Fatalf("worker identity lost: %+v", items)
	}
}

func TestProjectAccentsAreAcceptedByRail(t *testing.T) {
	projects := []Project{{ID: "one"}, {ID: "two"}, {ID: "three"}, {ID: "four"}, {ID: "five"}}
	for _, slot := range ProjectSlots(projects) {
		if err := slot.Validate(); err != nil {
			t.Error(err)
		}
	}
}
