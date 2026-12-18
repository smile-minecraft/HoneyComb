package migrate

import (
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// storeEvent builds a migration event record. The payload is rendered as JSON so
// the event log stays parseable.
func storeEvent(kind, domainID, projectID string, fields map[string]any) store.EventRecord {
	payload, err := json.Marshal(fields)
	if err != nil {
		payload = []byte("{}")
	}
	return store.EventRecord{
		Kind:      kind,
		DomainID:  domainID,
		ProjectID: projectID,
		Payload:   string(payload),
	}
}

// normalizeKind maps a legacy work kind onto the two kinds the work table
// accepts.
func normalizeKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "plan", "epic", "goal", "initiative":
		return "plan"
	case "", "task", "work", "item", "ticket", "issue", "bug", "bugfix", "feature":
		return "task"
	default:
		return "task"
	}
}

// normalizeWorkType maps a legacy work type onto a defined one. The second
// return explains a substitution, and is empty when the value was accepted.
func normalizeWorkType(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "feature", "refactor", "docs", "chore":
		return value, ""
	case "bugfix", "bug", "fix", "hotfix":
		return "bugfix", ""
	case "doc", "documentation":
		return "docs", ""
	case "task", "maintenance", "cleanup", "build", "ci":
		return "chore", ""
	case "":
		return "feature", ""
	default:
		return "feature", "work type " + raw + " is unknown; imported as feature"
	}
}

// normalizeStatus maps a legacy work status onto a defined one.
func normalizeStatus(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "open", "todo", "queued", "new", "backlog", "pending", "planned":
		return "open", ""
	case "in_progress", "in-progress", "inprogress", "doing", "active", "started", "wip", "claimed":
		return "in_progress", ""
	case "blocked", "waiting", "on_hold", "on-hold", "paused":
		return "blocked", ""
	case "review", "in_review", "in-review", "awaiting_review", "pending_review", "submitted":
		return "review", ""
	case "done", "completed", "complete", "closed", "resolved", "merged", "finished":
		return "done", ""
	case "cancelled", "canceled", "abandoned", "dropped", "wontfix", "won't fix":
		return "cancelled", ""
	case "":
		return "open", ""
	default:
		return "open", "status " + raw + " is unknown; imported as open"
	}
}

// normalizePriority maps a legacy priority onto a defined one.
func normalizePriority(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "low", "minor", "p3", "p4":
		return "low", ""
	case "normal", "medium", "default", "p2":
		return "normal", ""
	case "high", "major", "p1":
		return "high", ""
	case "urgent", "critical", "blocker", "p0":
		return "urgent", ""
	case "":
		return "normal", ""
	default:
		return "normal", "priority " + raw + " is unknown; imported as normal"
	}
}

// normalizeRisk maps a legacy risk level onto a defined one. An empty risk stays
// empty, because no risk level recorded is a valid state.
func normalizeRisk(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", "none", "unknown":
		return "", ""
	case "low", "minor":
		return "low", ""
	case "medium", "moderate", "normal":
		return "medium", ""
	case "high", "major":
		return "high", ""
	case "critical", "severe", "blocker":
		return "critical", ""
	default:
		return "", "risk " + raw + " is unknown; imported without a risk level"
	}
}

// normalizeVerdict maps a legacy review verdict onto a defined one.
func normalizeVerdict(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", "approved", "approve", "pass", "passed", "lgtm", "accepted":
		if value == "" {
			return "", ""
		}
		return "approve", ""
	case "concerns", "concern", "needs_work", "needs-work", "changes_requested", "requested_changes":
		return "concerns", ""
	case "reject", "rejected", "fail", "failed", "blocked":
		return "reject", ""
	default:
		return "", "review verdict " + raw + " is unknown; imported without a verdict"
	}
}

// normalizeLayer maps a legacy knowledge layer onto a defined one, inferring it
// from the scope identifiers when the legacy row carries none.
func normalizeLayer(raw, domainID, projectID string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "global", "domain", "project":
		return value, ""
	case "":
		switch {
		case projectID != "":
			return "project", ""
		case domainID != "":
			return "domain", ""
		default:
			return "global", ""
		}
	default:
		return "", "layer " + raw + " is unknown"
	}
}

// normalizeKnowledgeKind maps a legacy knowledge kind onto a defined one.
func normalizeKnowledgeKind(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "memory", "skill", "document":
		return value, ""
	case "note", "memo", "knowledge", "":
		return "memory", ""
	case "doc", "docs", "guide":
		return "document", ""
	case "procedure", "playbook", "recipe":
		return "skill", ""
	default:
		return "memory", "knowledge kind " + raw + " is unknown; imported as memory"
	}
}

// normalizeKnowledgeType maps a legacy knowledge type onto a defined one.
func normalizeKnowledgeType(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "decision", "reference", "lesson", "pitfall", "preference", "document":
		return value, ""
	case "rule", "convention", "standard":
		return "preference", ""
	case "gotcha", "trap", "warning":
		return "pitfall", ""
	case "doc", "docs", "note", "":
		return "reference", ""
	default:
		return "reference", "knowledge type " + raw + " is unknown; imported as reference"
	}
}

// normalizeKnowledgeStatus maps a legacy knowledge status onto a defined one.
func normalizeKnowledgeStatus(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "active", "retired":
		return value, ""
	case "", "published", "live", "current":
		return "active", ""
	case "archived", "deprecated", "deleted", "obsolete", "superseded":
		return "retired", ""
	default:
		return "active", "knowledge status " + raw + " is unknown; imported as active"
	}
}

// normalizeScope maps a legacy signal or scope value onto a defined one.
func normalizeScope(raw, domainID, projectID string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "global", "domain", "project":
		return value, ""
	case "":
		switch {
		case projectID != "":
			return "project", ""
		case domainID != "":
			return "domain", ""
		default:
			return "global", ""
		}
	default:
		return "", "scope " + raw + " is unknown"
	}
}

// normalizeSignalKind maps a legacy signal kind onto a defined one.
func normalizeSignalKind(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "correction", "failure", "fix", "review-reject", "lesson", "other":
		return value, ""
	case "review_reject", "reviewreject", "rejection":
		return "review-reject", ""
	case "bug", "error", "failed":
		return "failure", ""
	case "advice", "learning", "note", "":
		return "other", ""
	default:
		return "other", "signal kind " + raw + " is unknown; imported as other"
	}
}

// normalizeSignalSeverity maps a legacy severity onto a defined one.
func normalizeSignalSeverity(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "info", "warning", "error":
		return value, ""
	case "", "normal", "debug", "notice", "low":
		return "info", ""
	case "warn", "medium", "moderate":
		return "warning", ""
	case "critical", "fatal", "high", "severe":
		return "error", ""
	default:
		return "info", "signal severity " + raw + " is unknown; imported as info"
	}
}

// normalizeSignalStatus maps a legacy triage status onto a defined one.
func normalizeSignalStatus(raw string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "open", "triaged", "accepted", "dismissed":
		return value, ""
	case "", "new", "pending", "unread":
		return "open", ""
	case "triage", "reviewed", "in_review":
		return "triaged", ""
	case "acknowledged", "resolved", "closed", "adopted":
		return "accepted", ""
	case "ignored", "rejected", "wontfix", "wont_fix":
		return "dismissed", ""
	default:
		return "open", "signal status " + raw + " is unknown; imported as open"
	}
}
