package protocol

// Version identifies the shared HoneyComb workspace wire/domain protocol version.
const Version = "0.1.0-alpha"

// AgentTier models the three-tier agent hierarchy in HoneyComb.
type AgentTier string

const (
	// TierBot represents persistent domain-level assistant bots (work, life, study).
	TierBot AgentTier = "bot"
	// TierLead represents project-scoped lead orchestrator agents.
	TierLead AgentTier = "lead"
	// TierSubagent represents ephemeral task-scoped workers and independent reviewers.
	TierSubagent AgentTier = "subagent"
)

// SubagentRole distinguishes read-write workers from read-only independent reviewers.
type SubagentRole string

const (
	RoleWorker   SubagentRole = "worker"
	RoleReviewer SubagentRole = "reviewer"
)
