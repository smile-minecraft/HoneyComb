package mergetrain

import (
	"sort"
	"strings"
)

// verdict is what the train thinks of a commit's checks.
type verdict int

const (
	// verdictPending is a commit whose checks have not all reported yet. The
	// pull request keeps its place in the queue.
	verdictPending verdict = iota
	// verdictGreen is a commit whose required checks all passed.
	verdictGreen
	// verdictFailed is a commit whose required checks went red.
	verdictFailed
)

// checkVerdict decides whether a commit may land.
//
// When required names the checks that must pass, only those are looked at and a
// required check the forge has not reported yet counts as pending. When required
// is empty every check the forge reported is looked at, and a commit with no
// checks at all is never green: the train lands on evidence, not on silence.
func checkVerdict(checks []Check, required []string) verdict {
	reported := make(map[string]Check, len(checks))
	for _, check := range checks {
		reported[strings.ToLower(strings.TrimSpace(check.Name))] = check
	}
	names := required
	if len(names) == 0 {
		if len(reported) == 0 {
			return verdictPending
		}
		names = make([]string, 0, len(reported))
		for name := range reported {
			names = append(names, name)
		}
		sort.Strings(names)
	}

	outcome := verdictGreen
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		check, ok := reported[name]
		if !ok {
			// Not reported yet: still running, or the forge has not seen it.
			outcome = verdictPending
			continue
		}
		switch strings.ToLower(strings.TrimSpace(check.Conclusion)) {
		case CheckSuccess, CheckNeutral, CheckSkipped:
		case "failure", "timed_out", "cancelled", "action_required", "startup_failure", "stale", "error":
			return verdictFailed
		default:
			if outcome == verdictGreen {
				outcome = verdictPending
			}
		}
	}
	return outcome
}

// describeFailedChecks names the checks that kept a pull request out.
func describeFailedChecks(checks []Check, required []string) string {
	reported := make(map[string]Check, len(checks))
	for _, check := range checks {
		reported[strings.ToLower(strings.TrimSpace(check.Name))] = check
	}
	names := required
	if len(names) == 0 {
		names = make([]string, 0, len(reported))
		for name := range reported {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	var failed []string
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		check, ok := reported[name]
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(check.Conclusion)) {
		case CheckSuccess, CheckNeutral, CheckSkipped:
		default:
			conclusion := check.Conclusion
			if conclusion == "" {
				conclusion = check.Status
			}
			failed = append(failed, check.Name+"="+conclusion)
		}
	}
	if len(failed) == 0 {
		return "a required check did not pass"
	}
	sort.Strings(failed)
	return "failed checks: " + strings.Join(failed, ", ")
}
