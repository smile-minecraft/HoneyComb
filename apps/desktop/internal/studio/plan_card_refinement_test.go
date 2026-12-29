package studio

import (
	"math"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// conversationWindow opens the Studio window on the conversation stream, where
// the inline plan cards live.
func planRefinementWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := sizedWindow(t, 1280, 800)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation) = %v", err)
	}
	tt.Frame()
	return model, tt
}

// activePlan returns the plan card the conversation stream shows first.
func activePlan(t *testing.T, model *Model) conversationPlan {
	t.Helper()
	plans := model.activeConversationPlans()
	if len(plans) == 0 {
		t.Fatal("the conversation stream shows no plan card")
	}
	return plans[0]
}

// TestPlanCardProgressTrackKeepsItsLengthWhenSubtasksAreDispatched proves the
// completion bar of a plan that is 4 of 12 done keeps its length when the open
// subtasks are dispatched: progress is counted in completed subtasks only.
func TestPlanCardProgressTrackKeepsItsLengthWhenSubtasksAreDispatched(t *testing.T) {
	model, tt := planRefinementWindow(t)
	plan := activePlan(t, model)
	if plan.DoneCount != 4 || len(plan.Subtasks) != 12 {
		t.Fatalf("demo plan = %d of %d done, want 4 of 12", plan.DoneCount, len(plan.Subtasks))
	}
	ratioBefore := planProgressRatio(plan.DoneCount, len(plan.Subtasks))
	if plan.OpenCount == 0 {
		t.Fatalf("demo plan has nothing to dispatch: %+v", plan.OpenCount)
	}
	track := box(t, tt, "Plan progress "+plan.ID)
	before := planProgressWidth(track.W, plan.DoneCount, len(plan.Subtasks))
	if want := track.W * 4 / 12; math.Abs(float64(before-want)) > 0.01 {
		t.Fatalf("filled width = %v, want %v of a %v track", before, want, track.W)
	}

	press(t, tt, "Toggle subtasks "+plan.ID)
	press(t, tt, "Run plan "+plan.ID)

	dispatched := activePlan(t, model)
	if dispatched.DoneCount != 4 || dispatched.OpenCount != 0 {
		t.Fatalf("after dispatch = %d done and %d dispatchable, want 4 done and none left",
			dispatched.DoneCount, dispatched.OpenCount)
	}
	trackAfter := box(t, tt, "Plan progress "+dispatched.ID)
	after := planProgressWidth(trackAfter.W, dispatched.DoneCount, len(dispatched.Subtasks))
	if trackAfter.W != track.W {
		t.Errorf("track width = %v after dispatch, want %v", trackAfter.W, track.W)
	}
	if after != before {
		t.Errorf("filled width = %v after dispatch, want %v", after, before)
	}
	ratioAfter := planProgressRatio(dispatched.DoneCount, len(dispatched.Subtasks))
	if ratioAfter != ratioBefore {
		t.Errorf("completion share = %v after dispatch, want %v", ratioAfter, ratioBefore)
	}
	if dispatched.RunningCount == 0 || dispatched.OpenCount != 0 {
		t.Errorf("counts after dispatch = %+v, want running work and nothing left to dispatch", dispatched)
	}
	// The dispatch flow and the plan card labels stay as they were.
	if _, ok := tt.Find("Plan card " + dispatched.ID); !ok {
		t.Errorf("the plan card %q left the conversation stream", dispatched.ID)
	}
	if !tt.HasText("Lead orchestrating") {
		t.Errorf("the plan card does not read the lead orchestrating after dispatch")
	}
}

// TestPlanCardProgressNeverDividesByZero covers a plan with no subtasks and the
// edges of the completion share.
func TestPlanCardProgressNeverDividesByZero(t *testing.T) {
	for _, tc := range []struct {
		done, total int
		want        float32
	}{
		{done: 0, total: 0, want: 0},
		{done: 3, total: 0, want: 0},
		{done: 0, total: 12, want: 0},
		{done: 4, total: 12, want: float32(4) / float32(12)},
		{done: 12, total: 12, want: 1},
		{done: 13, total: 12, want: 1},
	} {
		got := planProgressRatio(tc.done, tc.total)
		if math.IsNaN(float64(got)) || math.IsInf(float64(got), 0) {
			t.Fatalf("planProgressRatio(%d, %d) = %v, want a finite share", tc.done, tc.total, got)
		}
		if got != tc.want {
			t.Errorf("planProgressRatio(%d, %d) = %v, want %v", tc.done, tc.total, got, tc.want)
		}
	}
	for _, tc := range []struct {
		width, want float32
		done, total int
	}{
		{width: 240, done: 0, total: 0, want: 0},
		{width: 0, done: 4, total: 12, want: 0},
		{width: 240, done: 4, total: 12, want: 80},
		{width: 240, done: 12, total: 12, want: 240},
	} {
		got := planProgressWidth(tc.width, tc.done, tc.total)
		if math.Abs(float64(got-tc.want)) > 0.01 {
			t.Errorf("planProgressWidth(%v, %d, %d) = %v, want %v", tc.width, tc.done, tc.total, got, tc.want)
		}
		if got < 0 || got > tc.width {
			t.Errorf("planProgressWidth(%v, %d, %d) = %v, want inside the track", tc.width, tc.done, tc.total, got)
		}
	}

}

// TestPlanCardListsItsCountsApartFromTheStatus proves running, in review,
// blocked and dispatchable subtasks each have a count of their own.
func TestPlanCardListsItsCountsApartFromTheStatus(t *testing.T) {
	model, tt := planRefinementWindow(t)
	plan := activePlan(t, model)
	want := []string{"2 running", "In review 2", "Blocked 1", "3 ready"}
	if got := model.planCountLabels(plan); !slices.Equal(got, want) {
		t.Fatalf("counts = %q, want %q", got, want)
	}
	if tt.HasText("2 running") {
		t.Fatal("collapsed plan repeats counts")
	}
	press(t, tt, "Toggle subtasks "+plan.ID)
	texts := tt.Texts()
	for _, label := range want {
		if !slices.Contains(texts, label) {
			t.Errorf("the plan card does not show the count %q: %q", label, texts)
		}
	}
	box(t, tt, "Plan counts "+plan.ID)

	press(t, tt, "Run plan "+plan.ID)

	dispatched := activePlan(t, model)
	want = []string{"5 running", "In review 2", "Blocked 1", "0 ready"}
	if got := model.planCountLabels(dispatched); !slices.Equal(got, want) {
		t.Errorf("counts after dispatch = %q, want %q", got, want)
	}
	texts = tt.Texts()
	for _, label := range want {
		if !slices.Contains(texts, label) {
			t.Errorf("the plan card does not show the count %q after dispatch: %q", label, texts)
		}
	}
}

// TestPlanCardCountsReadInBothLanguages proves the count row is translated.
func TestPlanCardCountsReadInBothLanguages(t *testing.T) {
	model, tt := planRefinementWindow(t)
	press(t, tt, "Toggle subtasks "+activePlan(t, model).ID)
	english := model.planCountLabels(activePlan(t, model))

	model.setLocale(i18n.LocaleZhTW)
	tt.Frame()

	chinese := model.planCountLabels(activePlan(t, model))
	if slices.Equal(english, chinese) {
		t.Fatalf("the counts read the same in English and Chinese: %q", chinese)
	}
	texts := tt.Texts()
	for _, want := range []string{"審查中 2", "已阻塞 1", "可派工 3"} {
		if !slices.Contains(chinese, want) {
			t.Errorf("the counts in Chinese = %q, want %q", chinese, want)
		}
		if !slices.Contains(texts, want) {
			t.Errorf("the plan card does not show %q in Chinese: %q", want, texts)
		}
	}
}

// TestPlanSubtaskRowReadsStatusApartFromOwner proves a subtask that someone
// holds still reads where it stands.
func TestPlanSubtaskRowReadsStatusApartFromOwner(t *testing.T) {
	_, tt := planRefinementWindow(t)
	texts := tt.Texts()
	// "Hot switch VS Code themes" is in review and held by reviewer-bee.
	for _, want := range []string{"In review", "reviewer-bee"} {
		if !slices.Contains(texts, want) {
			t.Errorf("the subtask row does not read %q: %q", want, texts)
		}
	}
	// "Link the honeycombd socket" is blocked and held by halted-bee.
	for _, want := range []string{"Blocked", "halted-bee"} {
		if !slices.Contains(texts, want) {
			t.Errorf("the subtask row does not read %q: %q", want, texts)
		}
	}
	// A subtask nobody holds reads its status alone.
	if !slices.Contains(texts, "Open") {
		t.Errorf("a subtask without an owner does not read its status: %q", texts)
	}
}

// TestPlanCardExpandToggleTurnsItsChevronAndKeepsItsLabel proves the expand
// arrow turns with the list while the button keeps its label and its click.
func TestPlanCardExpandToggleTurnsItsChevronAndKeepsItsLabel(t *testing.T) {
	model, tt := planRefinementWindow(t)
	plan := activePlan(t, model)
	if got := planChevron(false); got != "chevron-right" {
		t.Errorf("closed chevron = %q, want chevron-right", got)
	}
	if got := planChevron(true); got != "chevron-down" {
		t.Errorf("open chevron = %q, want chevron-down", got)
	}
	toggle := "Toggle subtasks " + plan.ID
	if _, ok := tt.Find(toggle); !ok {
		t.Fatalf("the expand toggle %q is not on screen", toggle)
	}
	if !slices.Contains(tt.Texts(), "Show more tasks (6)") {
		t.Fatalf("the closed list does not count the hidden subtasks: %q", tt.Texts())
	}
	if tt.HasText("Zero-emoji icon atlas") {
		t.Error("the last subtask shows before the list is expanded")
	}

	press(t, tt, toggle)

	if !slices.Contains(tt.Texts(), "Show fewer tasks") {
		t.Errorf("the expanded list does not offer to close: %q", tt.Texts())
	}
	if !tt.HasText("Zero-emoji icon atlas") {
		t.Error("the expanded list does not show the last subtask")
	}

	press(t, tt, toggle)

	if !slices.Contains(tt.Texts(), "Show more tasks (6)") {
		t.Errorf("the closed list does not count the hidden subtasks again: %q", tt.Texts())
	}
}

// TestPlanSubtaskRowListsAcceptanceCriteriaSeparately proves every acceptance
// criterion of an open subtask is a list row of its own.
func TestPlanSubtaskRowListsAcceptanceCriteriaSeparately(t *testing.T) {
	_, tt := planRefinementWindow(t)
	press(t, tt, "Subtask Open the native Studio window")
	if _, ok := tt.Find("Acceptance criteria of native-window"); !ok {
		t.Fatalf("the open subtask lists no acceptance criteria: %q", tt.Texts())
	}
	texts := tt.Texts()
	for _, want := range []string{"go run opens a native window", "Closing the window exits the app"} {
		if !slices.Contains(texts, want) {
			t.Errorf("the acceptance criteria do not list %q: %q", want, texts)
		}
	}
}

// TestPlanAndSubtaskLocateStayDistinct proves the plan action returns to the
// hex map while the subtask action also selects that subtask's tile.
func TestPlanAndSubtaskLocateStayDistinct(t *testing.T) {
	model, tt := planRefinementWindow(t)
	plan := activePlan(t, model)
	if !slices.Contains(tt.Texts(), "View in Hex Map") {
		t.Errorf("the plan card offers no hex map action: %q", tt.Texts())
	}

	press(t, tt, "View plan in Hex Map "+plan.ID)

	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the plan action left the stage on %q, want the hex map", got)
	}
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation) = %v", err)
	}
	tt.Frame()

	press(t, tt, "Subtask Open the native Studio window")
	press(t, tt, "Locate subtask native-window")

	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the subtask action left the stage on %q, want the hex map", got)
	}
	selection := model.Shell().Stage().HexMap().Selection()
	if selection.WorkID != "native-window" {
		t.Errorf("the subtask action selected %+v, want the tile of native-window", selection)
	}
	// The status token of every subtask status is a palette token.
	for _, status := range []protocol.WorkStatus{
		protocol.WorkStatusDone, protocol.WorkStatusInProgress, protocol.WorkStatusReview,
		protocol.WorkStatusBlocked, protocol.WorkStatusOpen,
	} {
		if token := planStatusToken(status); token == "" {
			t.Errorf("status %q has no palette token", status)
		}
	}
}
