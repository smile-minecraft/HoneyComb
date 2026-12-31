package work

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// LeaseRef names a work item whose lease has expired and can be taken over.
type LeaseRef struct {
	WorkID         string    `json:"work_id"`
	Owner          string    `json:"owner"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// ExcludedWork names a ready candidate that was withheld from the result and
// explains why, so a dispatcher can report the blocker instead of silently
// starving the item.
type ExcludedWork struct {
	WorkID            string   `json:"work_id"`
	Reason            string   `json:"reason"`
	ConflictingWorkID string   `json:"conflicting_work_id,omitempty"`
	ConflictingOwner  string   `json:"conflicting_owner,omitempty"`
	ScopePattern      string   `json:"scope_pattern,omitempty"`
	ConflictPattern   string   `json:"conflict_pattern,omitempty"`
	Cycle             []string `json:"cycle,omitempty"`
}

// Exclusion reasons reported by ExcludedWork.Reason.
const (
	// ReasonScopeConflict marks a candidate whose scope_paths overlap an
	// in-progress work item.
	ReasonScopeConflict = "scope-conflict"
	// ReasonDependencyCycle marks a candidate that participates in a dependency
	// cycle and therefore cannot become ready.
	ReasonDependencyCycle = "dependency-cycle"
)

// ReadyInput filters ReadyWork.
type ReadyInput struct {
	ProjectID          string
	ParentID           string
	Limit              int
	ExcludeConflicting bool
	DisjointBatch      bool
}

// ReadyResult is the answer to a dispatch poll.
type ReadyResult struct {
	// Ready lists the claimable tasks whose dependencies are all done, ordered
	// by priority then age. Plans are never listed, and conflicting candidates
	// are removed when ExcludeConflicting is set.
	Ready []Work `json:"ready"`
	// Batch is the greedy, mutually disjoint selection that may run in
	// parallel. It is empty unless DisjointBatch was requested.
	Batch []Work `json:"batch"`
	// Excluded explains every withheld candidate.
	Excluded []ExcludedWork `json:"excluded"`
	// ExpiredLeases lists in-progress work items whose lease has lapsed, which
	// a dispatcher may take over.
	ExpiredLeases []LeaseRef `json:"expired_leases"`
	// Cycles lists dependency cycles found in the graph.
	Cycles [][]string `json:"cycles"`
}

// graphNode is the minimal work state ReadyWork needs.
type graphNode struct {
	workID         string
	status         Status
	owner          string
	leaseExpiresAt *time.Time
}

// ReadyWork returns the open tasks whose dependencies are all done, optionally
// excluding candidates that would collide with in-progress work and selecting a
// greedy batch whose scopes are pairwise disjoint. A plan groups tasks and is
// never offered for claiming, so only kind=task items are candidates.
//
// When DisjointBatch is set, conflicting candidates are excluded as well: a
// batch is a set of work items a dispatcher intends to run in parallel, so it
// must not overlap the work already in flight either.
func (s *Service) ReadyWork(ctx context.Context, in ReadyInput) (ReadyResult, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	now := s.now()

	works, err := s.ListWork(ctx, ListInput{ProjectID: in.ProjectID, ParentID: in.ParentID, Limit: listAllLimit})
	if err != nil {
		return ReadyResult{}, err
	}

	nodes, err := s.loadGraphNodes(ctx, in.ProjectID)
	if err != nil {
		return ReadyResult{}, err
	}
	edges, err := s.loadGraphEdges(ctx, in.ProjectID)
	if err != nil {
		return ReadyResult{}, err
	}

	cycles := detectDependencyCycles(edges)
	cycleMembers := map[string][]string{}
	for _, cycle := range cycles {
		for _, workID := range cycle {
			if _, seen := cycleMembers[workID]; !seen {
				cycleMembers[workID] = cycle
			}
		}
	}

	result := ReadyResult{
		Ready:         []Work{},
		Batch:         []Work{},
		Excluded:      []ExcludedWork{},
		ExpiredLeases: []LeaseRef{},
		Cycles:        cycles,
	}

	// Expired leases are reported for every in-progress work in scope, since
	// they are the items a dispatcher may take over.
	inProgress := make([]Work, 0, len(works))
	for _, work := range works {
		if work.Status != StatusInProgress {
			continue
		}
		inProgress = append(inProgress, work)
		node := nodes[work.WorkID]
		if node != nil && (node.leaseExpiresAt == nil || !node.leaseExpiresAt.After(now)) {
			ref := LeaseRef{WorkID: work.WorkID, Owner: work.Owner}
			if node.leaseExpiresAt != nil {
				ref.LeaseExpiresAt = *node.leaseExpiresAt
			}
			result.ExpiredLeases = append(result.ExpiredLeases, ref)
		}
	}
	sort.Slice(result.ExpiredLeases, func(i, j int) bool {
		return result.ExpiredLeases[i].WorkID < result.ExpiredLeases[j].WorkID
	})

	candidates := make([]Work, 0, len(works))
	for _, work := range works {
		if work.Status != StatusOpen {
			continue
		}
		// A plan groups tasks; it is never handed to a worker.
		if work.Kind == KindPlan {
			continue
		}
		if !dependenciesSatisfied(work, nodes) {
			continue
		}
		if cycle, inCycle := cycleMembers[work.WorkID]; inCycle {
			result.Excluded = append(result.Excluded, ExcludedWork{
				WorkID: work.WorkID,
				Reason: ReasonDependencyCycle,
				Cycle:  cycle,
			})
			continue
		}
		candidates = append(candidates, work)
	}
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if rank := priorityRank(left.Priority); rank != priorityRank(right.Priority) {
			return rank > priorityRank(right.Priority)
		}
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return left.WorkID < right.WorkID
	})

	excludeConflicts := in.ExcludeConflicting || in.DisjointBatch
	eligible := make([]Work, 0, len(candidates))
	for _, candidate := range candidates {
		if excludeConflicts {
			if conflict, conflictPattern, candidatePattern, blocked := findScopeConflict(candidate, inProgress); blocked {
				result.Excluded = append(result.Excluded, ExcludedWork{
					WorkID:            candidate.WorkID,
					Reason:            ReasonScopeConflict,
					ConflictingWorkID: conflict.WorkID,
					ConflictingOwner:  conflict.Owner,
					ScopePattern:      candidatePattern,
					ConflictPattern:   conflictPattern,
				})
				continue
			}
		}
		eligible = append(eligible, candidate)
	}

	result.Ready = eligible
	if len(result.Ready) > limit {
		result.Ready = result.Ready[:limit]
	}
	if in.DisjointBatch {
		result.Batch = selectDisjointBatch(eligible, limit)
	}
	return result, nil
}

// listAllLimit is the page size used when ReadyWork needs the whole graph.
const listAllLimit = 10000

// dependenciesSatisfied reports whether every dependency of work is done. A
// dependency that is missing from the graph is treated as unsatisfied, because
// its state cannot be verified.
func dependenciesSatisfied(work Work, nodes map[string]*graphNode) bool {
	for _, dependency := range work.DependsOn {
		if dependency == work.WorkID {
			return false
		}
		node, ok := nodes[dependency]
		if !ok || node.status != StatusDone {
			return false
		}
	}
	return true
}

// findScopeConflict reports the first in-progress work item whose scope_paths
// overlap the candidate's, together with the two overlapping patterns.
func findScopeConflict(candidate Work, inProgress []Work) (Work, string, string, bool) {
	for _, other := range inProgress {
		if other.WorkID == candidate.WorkID {
			continue
		}
		if overlap, candidatePattern, otherPattern := ScopeOverlap(candidate.ScopePaths, other.ScopePaths); overlap {
			return other, otherPattern, candidatePattern, true
		}
	}
	return Work{}, "", "", false
}

// selectDisjointBatch greedily picks candidates whose scope_paths are pairwise
// disjoint. Candidates are already ordered by priority and age, so the highest
// value work wins when two items compete for the same scope. A candidate with
// no declared scope overlaps nothing and is always selected.
func selectDisjointBatch(candidates []Work, limit int) []Work {
	selected := []Work{}
	for _, candidate := range candidates {
		if len(selected) >= limit {
			break
		}
		disjoint := true
		for _, picked := range selected {
			if overlap, _, _ := ScopeOverlap(candidate.ScopePaths, picked.ScopePaths); overlap {
				disjoint = false
				break
			}
		}
		if disjoint {
			selected = append(selected, candidate)
		}
	}
	return selected
}

// priorityRank orders candidates during selection.
func priorityRank(priority string) int {
	switch priority {
	case PriorityHigh:
		return 2
	case PriorityNormal:
		return 1
	case PriorityLow:
		return 0
	default:
		return 1
	}
}

// loadGraphNodes reads the state of every work item in scope.
func (s *Service) loadGraphNodes(ctx context.Context, projectID string) (map[string]*graphNode, error) {
	query := "SELECT work_id, status, owner, lease_expires_at FROM work_items"
	var args []any
	if strings.TrimSpace(projectID) != "" {
		query += " WHERE project_id = ?"
		args = append(args, projectID)
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("work: load work graph: %w", err)
	}
	defer func() { _ = rows.Close() }()

	nodes := map[string]*graphNode{}
	for rows.Next() {
		node := &graphNode{}
		var owner, lease sql.NullString
		if err := rows.Scan(&node.workID, &node.status, &owner, &lease); err != nil {
			return nil, fmt.Errorf("work: scan work graph node: %w", err)
		}
		node.owner = owner.String
		if lease.Valid && lease.String != "" {
			parsed, err := parseStamp(lease.String)
			if err != nil {
				return nil, err
			}
			node.leaseExpiresAt = &parsed
		}
		nodes[node.workID] = node
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read work graph: %w", err)
	}
	return nodes, nil
}

// loadGraphEdges reads every dependency edge in scope.
func (s *Service) loadGraphEdges(ctx context.Context, projectID string) (map[string][]string, error) {
	query := "SELECT d.work_id, d.depends_on_work_id FROM work_dependencies d"
	var args []any
	if strings.TrimSpace(projectID) != "" {
		query += " JOIN work_items w ON w.work_id = d.work_id WHERE w.project_id = ?"
		args = append(args, projectID)
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("work: load dependency graph: %w", err)
	}
	defer func() { _ = rows.Close() }()

	edges := map[string][]string{}
	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return nil, fmt.Errorf("work: scan dependency edge: %w", err)
		}
		edges[from] = append(edges[from], to)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read dependency graph: %w", err)
	}
	for from := range edges {
		sort.Strings(edges[from])
	}
	return edges, nil
}

// detectDependencyCycles returns every cycle in the dependency graph. Each
// cycle is listed once, starting from its lexicographically smallest member, so
// the result is stable across runs.
func detectDependencyCycles(edges map[string][]string) [][]string {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	starts := make([]string, 0, len(edges))
	for from := range edges {
		starts = append(starts, from)
	}
	sort.Strings(starts)

	color := map[string]int{}
	stack := []string{}
	seen := map[string]bool{}
	cycles := [][]string{}

	var walk func(node string)
	walk = func(node string) {
		color[node] = gray
		stack = append(stack, node)
		for _, next := range edges[node] {
			switch color[next] {
			case white:
				walk(next)
			case gray:
				cycle := []string{}
				for i := len(stack) - 1; i >= 0; i-- {
					cycle = append(cycle, stack[i])
					if stack[i] == next {
						break
					}
				}
				cycle = canonicalCycle(cycle)
				key := strings.Join(cycle, "->")
				if !seen[key] {
					seen[key] = true
					cycles = append(cycles, cycle)
				}
			case black:
				// already explored without finding this node on the stack
			}
		}
		stack = stack[:len(stack)-1]
		color[node] = black
	}

	for _, start := range starts {
		if color[start] == white {
			walk(start)
		}
	}
	// A dependency edge may point at a work item that has no outgoing edges of
	// its own, so those targets are visited too.
	targets := make([]string, 0)
	for _, list := range edges {
		for _, target := range list {
			if _, ok := color[target]; !ok {
				targets = append(targets, target)
			}
		}
	}
	sort.Strings(targets)
	for _, target := range targets {
		if color[target] == white {
			walk(target)
		}
	}
	sort.Slice(cycles, func(i, j int) bool {
		return strings.Join(cycles[i], "->") < strings.Join(cycles[j], "->")
	})
	return cycles
}

// canonicalCycle rotates a cycle so it starts at its smallest member and is
// rendered in dependency order.
func canonicalCycle(cycle []string) []string {
	if len(cycle) == 0 {
		return cycle
	}
	// The walk collected the members from the top of the stack downwards, so the
	// slice is reversed relative to dependency order.
	ordered := make([]string, len(cycle))
	for i := range cycle {
		ordered[i] = cycle[len(cycle)-1-i]
	}
	smallest := 0
	for i, node := range ordered {
		if node < ordered[smallest] {
			smallest = i
		}
	}
	rotated := append([]string{}, ordered[smallest:]...)
	rotated = append(rotated, ordered[:smallest]...)
	return rotated
}
