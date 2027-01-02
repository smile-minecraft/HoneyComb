package daemonlink_test

import (
	"fmt"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// TestRealDaemonPaginatesWorkAcrossProjects verifies end-to-end against a real
// honeycombd process and SQLite store that 255 work items across 3 projects can
// be read page by page through work.list and loaded completely by daemonlink,
// including the 250th and newest items.
func TestRealDaemonPaginatesWorkAcrossProjects(t *testing.T) {
	daemon := daemontest.Start(t)
	link := dial(t, daemon.Socket)
	ctx := daemontest.Context(t)

	projectNames := []string{"Alpha", "Beta", "Gamma"}
	projects := make([]daemonlink.Project, 0, len(projectNames))
	for _, name := range projectNames {
		var proj daemonlink.Project
		if err := link.Call(ctx, daemonlink.MethodProjectRegister, map[string]string{
			"name":     name,
			"rootPath": t.TempDir(),
		}, &proj); err != nil {
			t.Fatalf("project.register %s: %v", name, err)
		}
		projects = append(projects, proj)
	}

	const totalItems = 255
	createdIDs := make([]string, 0, totalItems)
	expectedPerProject := make(map[string]int, len(projects))
	for i := 1; i <= totalItems; i++ {
		proj := projects[(i-1)%len(projects)]
		var item daemonlink.Work
		if err := link.Call(ctx, daemonlink.MethodWorkCreate, map[string]any{
			"projectId": proj.ID,
			"title":     fmt.Sprintf("Task %03d", i),
		}, &item); err != nil {
			t.Fatalf("work.create #%d: %v", i, err)
		}
		createdIDs = append(createdIDs, item.WorkID)
		expectedPerProject[proj.ID]++
	}
	id250 := createdIDs[249]
	idNewest := createdIDs[totalItems-1]

	// Query honeycombd directly in pages of 100 and verify every page.
	const pageLimit = 100
	var paged []daemonlink.Work
	seen := make(map[string]bool, totalItems)
	wantPageSizes := []int{100, 100, 55, 0}
	for pageIdx, wantSize := range wantPageSizes {
		var page []daemonlink.Work
		if err := link.Call(ctx, daemonlink.MethodWorkList, map[string]int{
			"limit":  pageLimit,
			"offset": pageIdx * pageLimit,
		}, &page); err != nil {
			t.Fatalf("work.list page %d: %v", pageIdx, err)
		}
		if len(page) != wantSize {
			t.Fatalf("work.list page %d len = %d, want %d", pageIdx, len(page), wantSize)
		}
		for _, item := range page {
			if seen[item.WorkID] {
				t.Fatalf("duplicate work item %q across pages", item.WorkID)
			}
			seen[item.WorkID] = true
			paged = append(paged, item)
		}
	}
	if len(paged) != totalItems {
		t.Fatalf("paged total = %d, want %d", len(paged), totalItems)
	}
	if !seen[id250] || !seen[idNewest] {
		t.Fatalf("paged work missing 250th (%s: %v) or newest (%s: %v)", id250, seen[id250], idNewest, seen[idNewest])
	}

	// Verify daemonlink.Load returns every item across all projects and valid rail slots.
	snap, err := link.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(snap.Work) != totalItems {
		t.Fatalf("snap.Work len = %d, want %d", len(snap.Work), totalItems)
	}
	loaded := make(map[string]bool, len(snap.Work))
	for _, item := range snap.Work {
		loaded[item.WorkID] = true
	}
	if !loaded[id250] || !loaded[idNewest] {
		t.Fatalf("snap.Work missing 250th (%s: %v) or newest (%s: %v)", id250, loaded[id250], idNewest, loaded[idNewest])
	}
	for _, proj := range projects {
		board := daemonlink.WorkItems(snap.Work, proj.ID)
		if len(board) != expectedPerProject[proj.ID] {
			t.Errorf("project %s board len = %d, want %d", proj.Name, len(board), expectedPerProject[proj.ID])
		}
	}
	for _, slot := range snap.Workspace().Projects {
		if err := slot.Validate(); err != nil {
			t.Errorf("rail slot %q invalid: %v", slot.ID, err)
		}
	}
}
