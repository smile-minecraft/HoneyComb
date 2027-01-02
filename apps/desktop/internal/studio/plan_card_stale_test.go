package studio

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// livePlanModel mounts a live window for the plan card tests to read, and
// returns the project its conversation stream reads plans from.
func livePlanModel(t *testing.T) (*Model, string) {
	t.Helper()
	model := planCardLiveModel(t, newPlanCardFakeHost(t))
	project := model.shell.Rail().ActiveProjectID()
	if project == "" {
		project = "proj-1"
	}
	return model, project
}

// setLiveWork hands the window the works one test reads plan cards from.
func setLiveWork(model *Model, works []daemonlink.Work) {
	model.live.mu.Lock()
	model.live.snapshot = daemonlink.Snapshot{Work: works}
	model.live.mu.Unlock()
}

// livePlanWork is one plan of the project the conversation stream reads.
func livePlanWork(project, id, status string, at time.Time) daemonlink.Work {
	return daemonlink.Work{WorkID: id, ProjectID: project, Kind: string(protocol.WorkKindPlan),
		Title: "Plan " + id, Status: status, CreatedAt: at, UpdatedAt: at}
}

// liveTaskWork is one task of the project, under a plan when parent names one.
func liveTaskWork(project, id, status, parent string, at time.Time) daemonlink.Work {
	return daemonlink.Work{WorkID: id, ProjectID: project, Kind: string(protocol.WorkKindTask),
		Title: "Task " + id, Status: status, ParentID: parent, Owner: "workbee",
		CreatedAt: at, UpdatedAt: at}
}

// TestLiveConversationPlansKeepsTheHistoryOfClosedPlansOutOfTheStream proves a
// transcript carries the plan that is still moving and never the plans of the
// turns behind it: a done plan, a cancelled one and a plan whose every task is
// done all stay out, so no conversation is flooded with closed work.
func TestLiveConversationPlansKeepsTheHistoryOfClosedPlansOutOfTheStream(t *testing.T) {
	model, project := livePlanModel(t)
	now := fixedNow()
	setLiveWork(model, []daemonlink.Work{
		livePlanWork(project, "plan-shipped", string(protocol.WorkStatusDone), now.Add(-72*time.Hour)),
		liveTaskWork(project, "task-shipped", string(protocol.WorkStatusDone), "plan-shipped", now.Add(-72*time.Hour)),
		livePlanWork(project, "plan-cancelled", string(protocol.WorkStatusCancelled), now.Add(-48*time.Hour)),
		liveTaskWork(project, "task-cancelled", string(protocol.WorkStatusInProgress), "plan-cancelled", now.Add(-48*time.Hour)),
		livePlanWork(project, "plan-settled", string(protocol.WorkStatusInProgress), now.Add(-24*time.Hour)),
		liveTaskWork(project, "task-settled", string(protocol.WorkStatusDone), "plan-settled", now.Add(-24*time.Hour)),
		livePlanWork(project, "plan-moving", string(protocol.WorkStatusInProgress), now.Add(-time.Hour)),
		liveTaskWork(project, "task-moving", string(protocol.WorkStatusInProgress), "plan-moving", now.Add(-time.Hour)),
		liveTaskWork(project, "task-open", string(protocol.WorkStatusOpen), "plan-moving", now.Add(-time.Hour)),
	})

	plans := model.liveConversationPlans()
	if len(plans) != 1 {
		t.Fatalf("plan cards = %d, want only the plan that is still moving: %+v", len(plans), plans)
	}
	if plans[0].ID != "plan-moving" {
		t.Fatalf("plan card = %q, want the plan that is still moving", plans[0].ID)
	}
	if len(plans[0].Subtasks) != 2 {
		t.Fatalf("plan card shows %d tasks, want the two of the moving plan", len(plans[0].Subtasks))
	}
}

// TestLiveConversationPlansShowsNoCardForWorkThatIsOver proves a project whose
// work is all closed shows no plan card at all, neither the plan it finished
// nor the one active plan a project without plans used to fall back to.
func TestLiveConversationPlansShowsNoCardForWorkThatIsOver(t *testing.T) {
	model, project := livePlanModel(t)
	now := fixedNow()
	setLiveWork(model, []daemonlink.Work{
		livePlanWork(project, "plan-shipped", string(protocol.WorkStatusDone), now.Add(-72*time.Hour)),
		liveTaskWork(project, "task-shipped", string(protocol.WorkStatusDone), "plan-shipped", now.Add(-72*time.Hour)),
		liveTaskWork(project, "task-loose", string(protocol.WorkStatusDone), "", now.Add(-48*time.Hour)),
	})
	if plans := model.liveConversationPlans(); len(plans) != 0 {
		t.Fatalf("plan cards = %+v, want none for work that is over", plans)
	}
}

// TestLiveConversationPlansKeepsTheOpenWorkOfAProjectWithoutPlans proves the
// one active plan a project without plans shows still carries its open tasks,
// and leaves the finished ones behind.
func TestLiveConversationPlansKeepsTheOpenWorkOfAProjectWithoutPlans(t *testing.T) {
	model, project := livePlanModel(t)
	now := fixedNow()
	setLiveWork(model, []daemonlink.Work{
		liveTaskWork(project, "task-loose-done", string(protocol.WorkStatusDone), "", now.Add(-48*time.Hour)),
		liveTaskWork(project, "task-loose-open", string(protocol.WorkStatusOpen), "", now.Add(-time.Hour)),
	})
	plans := model.liveConversationPlans()
	if len(plans) != 1 {
		t.Fatalf("plan cards = %d, want the one active plan of the project", len(plans))
	}
	if len(plans[0].Subtasks) != 1 || plans[0].Subtasks[0].ID != "task-loose-open" {
		t.Fatalf("the active plan shows %+v, want only the task that is still open", plans[0].Subtasks)
	}
}
