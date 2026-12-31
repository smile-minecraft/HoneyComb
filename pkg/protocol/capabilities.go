package protocol

import (
	"fmt"
	"strings"
	"time"
)

// Tool exposure modes of an MCP server. They decide when the broker lists a
// server's tools to a session or defers them behind a tool search.
const (
	// MCPExposureAuto defers a server's tools once a session can see more tools
	// than the broker's deferred threshold.
	MCPExposureAuto = "auto"
	// MCPExposureEager always lists a server's tools.
	MCPExposureEager = "eager"
	// MCPExposureDeferred always withholds a server's tools until a session
	// finds them with a tool search.
	MCPExposureDeferred = "deferred"
)

// MCPExposureValues lists the accepted tool exposure modes in a stable order.
func MCPExposureValues() []string {
	return []string{MCPExposureAuto, MCPExposureEager, MCPExposureDeferred}
}

// ValidateMCPExposure reports whether value is an accepted tool exposure mode.
// The empty string is accepted and means MCPExposureAuto, so an unset field
// keeps the behaviour of a broker without deferred exposure.
func ValidateMCPExposure(value string) error {
	switch value {
	case "", MCPExposureAuto, MCPExposureEager, MCPExposureDeferred:
		return nil
	default:
		return fmt.Errorf("must be one of [%s] (got %q)",
			strings.Join(MCPExposureValues(), ", "), value)
	}
}

// MCPServerSpec describes an MCP server that HoneyComb can expose to agents.
// Either Command (stdio transport) or URL (streamable HTTP transport) must be set.
type MCPServerSpec struct {
	Name     string            `json:"name"`
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	URL      string            `json:"url,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Scopes   []string          `json:"scopes,omitempty"`
	ReadOnly bool              `json:"readOnly"`
	Headers  map[string]string `json:"headers,omitempty"`
	// Exposure selects how the broker exposes this server's tools to a session.
	// An empty value means MCPExposureAuto.
	Exposure string `json:"exposure,omitempty"`
}

// Validate returns a *ValidationError describing every invalid MCP server field.
func (s MCPServerSpec) Validate() error {
	var v ValidationError
	requireField(&v, "name", s.Name)
	if strings.TrimSpace(s.Command) == "" && strings.TrimSpace(s.URL) == "" {
		v.add("command", "either command or url is required")
	}
	requireEntries(&v, "args", s.Args, false)
	requireEntries(&v, "scopes", s.Scopes, false)
	requireStringMap(&v, "env", s.Env)
	requireStringMap(&v, "headers", s.Headers)
	if err := ValidateMCPExposure(s.Exposure); err != nil {
		v.add("exposure", err.Error())
	}
	return v.err()
}

// SkillManifest describes a loadable agent skill discovered on disk.
type SkillManifest struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Triggers    []string       `json:"triggers,omitempty"`
	StackTags   []string       `json:"stackTags,omitempty"`
	Roles       []string       `json:"roles,omitempty"`
	Path        string         `json:"path"`
	Layer       KnowledgeLayer `json:"layer"`
	BodyTokens  int64          `json:"bodyTokens"`
	LazyLoad    bool           `json:"lazyLoad"`
}

// Validate returns a *ValidationError describing every invalid skill field.
// Every listed role must be an accepted run role.
func (s SkillManifest) Validate() error {
	var v ValidationError
	requireField(&v, "name", s.Name)
	requireField(&v, "path", s.Path)
	knowledgeLayers.collect(&v, "layer", s.Layer)
	requireEntries(&v, "triggers", s.Triggers, false)
	requireEntries(&v, "stackTags", s.StackTags, false)
	requireEntries(&v, "roles", s.Roles, false)
	for i, role := range s.Roles {
		if runRoles.IsValid(role) {
			continue
		}
		v.add(fmt.Sprintf("roles[%d]", i), fmt.Sprintf("must be one of [%s] (got %q)",
			strings.Join(runRoles.Values(), ", "), role))
	}
	requireNonNegative(&v, "bodyTokens", s.BodyTokens)
	return v.err()
}

// NotificationBadgeState is the unread counter snapshot rendered on the rail.
type NotificationBadgeState struct {
	TotalUnread int64            `json:"totalUnread"`
	BotDMUnread int64            `json:"botDmUnread"`
	ByDomain    map[string]int64 `json:"byDomain,omitempty"`
	ByProject   map[string]int64 `json:"byProject,omitempty"`
	ByChannel   map[string]int64 `json:"byChannel,omitempty"`
	HasAlert    bool             `json:"hasAlert"`
	UpdatedAt   time.Time        `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid badge field.
func (n NotificationBadgeState) Validate() error {
	var v ValidationError
	requireNonNegative(&v, "totalUnread", n.TotalUnread)
	requireNonNegative(&v, "botDmUnread", n.BotDMUnread)
	requireCountMap(&v, "byDomain", n.ByDomain)
	requireCountMap(&v, "byProject", n.ByProject)
	requireCountMap(&v, "byChannel", n.ByChannel)
	requireTime(&v, "updatedAt", n.UpdatedAt)
	return v.err()
}

// Context threshold defaults. A zero threshold on ContextThreshold means that the
// broker applies the default for that field.
const (
	// DefaultPruneThresholdPercent is the context usage at which old tool output is pruned.
	DefaultPruneThresholdPercent = 65.0
	// DefaultCompactThresholdPercent is the context usage at which the transcript is compacted.
	DefaultCompactThresholdPercent = 80.0
)

// ContextThreshold reports how much of the model context window a session used
// and where the prune and compact thresholds sit.
type ContextThreshold struct {
	UsedTokens              int64   `json:"usedTokens"`
	MaxTokens               int64   `json:"maxTokens"`
	Percent                 float64 `json:"percent"`
	PruneThresholdPercent   float64 `json:"pruneThresholdPercent"`
	CompactThresholdPercent float64 `json:"compactThresholdPercent"`
	PromptPrefixHash        string  `json:"promptPrefixHash,omitempty"`
	PrefixDriftCount        int64   `json:"prefixDriftCount"`
	CompactionCount         int64   `json:"compactionCount"`
}

// Normalize returns a copy of c with unset thresholds filled from the defaults.
func (c ContextThreshold) Normalize() ContextThreshold {
	if c.PruneThresholdPercent == 0 {
		c.PruneThresholdPercent = DefaultPruneThresholdPercent
	}
	if c.CompactThresholdPercent == 0 {
		c.CompactThresholdPercent = DefaultCompactThresholdPercent
	}
	return c
}

// Validate returns a *ValidationError describing every invalid context threshold field.
// A zero prune or compact threshold is accepted and resolved through Normalize.
func (c ContextThreshold) Validate() error {
	var v ValidationError
	requireNonNegative(&v, "usedTokens", c.UsedTokens)
	requirePositive(&v, "maxTokens", c.MaxTokens)
	requireNonNegative(&v, "percent", c.Percent)
	requireNonNegative(&v, "prefixDriftCount", c.PrefixDriftCount)
	requireNonNegative(&v, "compactionCount", c.CompactionCount)

	n := c.Normalize()
	pruneOK := n.PruneThresholdPercent > 0 && n.PruneThresholdPercent <= 100
	if !pruneOK {
		v.add("pruneThresholdPercent", fmt.Sprintf("must be greater than 0 and at most 100 (got %g)", c.PruneThresholdPercent))
	}
	compactOK := n.CompactThresholdPercent > 0 && n.CompactThresholdPercent <= 100
	if !compactOK {
		v.add("compactThresholdPercent", fmt.Sprintf("must be greater than 0 and at most 100 (got %g)", c.CompactThresholdPercent))
	}
	if pruneOK && compactOK && n.PruneThresholdPercent > n.CompactThresholdPercent {
		v.add("pruneThresholdPercent", fmt.Sprintf("must not exceed compactThresholdPercent (%g > %g)",
			n.PruneThresholdPercent, n.CompactThresholdPercent))
	}
	return v.err()
}

// QuotaWindow is the accounting window of a provider quota bucket.
type QuotaWindow string

const (
	// QuotaWindowFiveHour is the rolling five hour provider window.
	QuotaWindowFiveHour QuotaWindow = "5h"
	// QuotaWindowDaily is the rolling daily provider window.
	QuotaWindowDaily QuotaWindow = "daily"
	// QuotaWindowWeekly is the rolling weekly provider window.
	QuotaWindowWeekly QuotaWindow = "weekly"
	// QuotaWindowMonthly is the monthly subscription provider window.
	QuotaWindowMonthly QuotaWindow = "monthly"
	// QuotaWindowTask is a per-task budget window.
	QuotaWindowTask QuotaWindow = "task"
)

var quotaWindows = newEnumSet("window",
	QuotaWindowFiveHour, QuotaWindowDaily, QuotaWindowWeekly, QuotaWindowMonthly, QuotaWindowTask)

// QuotaWindowValues returns every defined quota window.
func QuotaWindowValues() []QuotaWindow { return quotaWindows.Values() }

// IsValid reports whether w is a defined quota window.
func (w QuotaWindow) IsValid() bool { return quotaWindows.IsValid(w) }

// Validate returns a *ValidationError when w is not a defined quota window.
func (w QuotaWindow) Validate() error { return quotaWindows.Validate(w) }

// QuotaBucket is one provider usage meter rendered in the usage panel.
type QuotaBucket struct {
	// ID is the stable identifier of the meter. A reader caches usage against
	// it, so it must not change when a label is renamed or translated. An empty
	// ID is filled from the provider, the window and the scope by Normalize.
	ID              string      `json:"id,omitempty"`
	Provider        string      `json:"provider"`
	ProviderDisplay string      `json:"providerDisplay,omitempty"`
	Label           string      `json:"label"`
	Window          QuotaWindow `json:"window"`
	// Scope narrows a meter to one subject of a provider, for example a model
	// family that has its own window. It is part of the stable identifier and
	// empty for a provider wide meter.
	Scope             string     `json:"scope,omitempty"`
	BillingCycle      string     `json:"billingCycle,omitempty"`
	InfoTooltip       string     `json:"infoTooltip,omitempty"`
	Used              float64    `json:"used"`
	Limit             float64    `json:"limit"`
	Percent           float64    `json:"percent"`
	ResetAt           *time.Time `json:"resetAt,omitempty"`
	PaceMarkerPercent float64    `json:"paceMarkerPercent"`
	// Availability reports whether the meter carries a measurement. An empty
	// value means available, so a bucket built before the field existed keeps
	// its meaning.
	Availability QuotaAvailability `json:"availability,omitempty"`
	// UnavailableReason explains a bucket that carries no measurement.
	UnavailableReason QuotaUnavailableReason `json:"unavailableReason,omitempty"`
	// UnavailableDetail is the human readable line a probe or a provider
	// returned, for example the timeout that failed.
	UnavailableDetail string `json:"unavailableDetail,omitempty"`
}

// Validate returns a *ValidationError describing every invalid quota bucket field.
func (q QuotaBucket) Validate() error {
	var v ValidationError
	requireField(&v, "provider", q.Provider)
	requireField(&v, "label", q.Label)
	quotaWindows.collect(&v, "window", q.Window)
	requireNonNegative(&v, "used", q.Used)
	requireNonNegative(&v, "limit", q.Limit)
	requireNonNegative(&v, "percent", q.Percent)
	requireRange(&v, "paceMarkerPercent", q.PaceMarkerPercent, 0, 100)
	validateQuotaBucketFields(&v, q)
	return v.err()
}

// Kind returns the normalized class of the bucket window.
func (q QuotaBucket) Kind() QuotaWindowKind { return q.Window.Kind() }

// GitStatusSummary is the git state of a session or agent worktree.
type GitStatusSummary struct {
	Branch string `json:"branch"`
	// WorktreePath is the local folder of the worktree. It is empty in what a
	// paired device reads, because the folder is only of use on this machine.
	WorktreePath     string `json:"worktreePath,omitempty"`
	Ahead            int64  `json:"ahead"`
	Behind           int64  `json:"behind"`
	UncommittedFiles int64  `json:"uncommittedFiles"`
	Additions        int64  `json:"additions"`
	Deletions        int64  `json:"deletions"`
	Published        bool   `json:"published"`
}

// Validate returns a *ValidationError describing every invalid git summary field.
func (g GitStatusSummary) Validate() error {
	var v ValidationError
	requireField(&v, "branch", g.Branch)
	requireNonNegative(&v, "ahead", g.Ahead)
	requireNonNegative(&v, "behind", g.Behind)
	requireNonNegative(&v, "uncommittedFiles", g.UncommittedFiles)
	requireNonNegative(&v, "additions", g.Additions)
	requireNonNegative(&v, "deletions", g.Deletions)
	return v.err()
}

// UsageAndContextSnapshot bundles the usage panel projection for one session.
type UsageAndContextSnapshot struct {
	SessionID string            `json:"sessionId"`
	ProjectID string            `json:"projectId"`
	Context   ContextThreshold  `json:"context"`
	Quotas    []QuotaBucket     `json:"quotas,omitempty"`
	Git       *GitStatusSummary `json:"git,omitempty"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

// Normalize returns a copy of the snapshot with the stable identifier of every
// quota bucket filled, so a reader keyed by identifier sees the keys the daemon
// derived instead of recomputing them.
func (s UsageAndContextSnapshot) Normalize() UsageAndContextSnapshot {
	s.Quotas = normalizeQuotaBuckets(s.Quotas)
	return s
}

// Validate returns a *ValidationError describing every invalid snapshot field.
func (s UsageAndContextSnapshot) Validate() error {
	var v ValidationError
	requireField(&v, "sessionId", s.SessionID)
	requireField(&v, "projectId", s.ProjectID)
	v.absorb("context", s.Context.Validate())
	for i, quota := range s.Quotas {
		v.absorb(fmt.Sprintf("quotas[%d]", i), quota.Validate())
	}
	if id := duplicateQuotaID(s.Quotas); id != "" {
		v.add("quotas", fmt.Sprintf("duplicate stable identifier %q", id))
	}
	if s.Git != nil {
		v.absorb("git", s.Git.Validate())
	}
	requireTime(&v, "updatedAt", s.UpdatedAt)
	return v.err()
}

// AxialCoord is a point in axial hex coordinates, used by the plan hex map.
type AxialCoord struct {
	Q int `json:"q"`
	R int `json:"r"`
}

// BeeVisualVariant selects the visual variant of a WorkBee instance marker.
type BeeVisualVariant string

const (
	// BeeVisualWorkerAmber marks a working worker bee.
	BeeVisualWorkerAmber BeeVisualVariant = "worker_amber"
	// BeeVisualReviewerBlue marks an independent reviewer bee.
	BeeVisualReviewerBlue BeeVisualVariant = "reviewer_blue"
	// BeeVisualHaltedGray marks a bee that stopped and needs attention.
	BeeVisualHaltedGray BeeVisualVariant = "halted_gray"
)

var beeVisualVariants = newEnumSet("variant",
	BeeVisualWorkerAmber, BeeVisualReviewerBlue, BeeVisualHaltedGray)

// BeeVisualVariantValues returns every defined bee visual variant.
func BeeVisualVariantValues() []BeeVisualVariant { return beeVisualVariants.Values() }

// IsValid reports whether v is a defined bee visual variant.
func (v BeeVisualVariant) IsValid() bool { return beeVisualVariants.IsValid(v) }

// Validate returns a *ValidationError when v is not a defined bee visual variant.
func (v BeeVisualVariant) Validate() error { return beeVisualVariants.Validate(v) }

// WorkBeeStatus is the runtime state of a WorkBee instance shown on the hex map.
type WorkBeeStatus string

const (
	// WorkBeeStatusRunning marks a bee that is executing its task.
	WorkBeeStatusRunning WorkBeeStatus = "running"
	// WorkBeeStatusReviewing marks a bee that is reviewing a change.
	WorkBeeStatusReviewing WorkBeeStatus = "reviewing"
	// WorkBeeStatusPaused marks a bee that is waiting for input.
	WorkBeeStatusPaused WorkBeeStatus = "paused"
	// WorkBeeStatusBlocked marks a bee that cannot continue.
	WorkBeeStatusBlocked WorkBeeStatus = "blocked"
	// WorkBeeStatusIdle marks a bee that has no task yet.
	WorkBeeStatusIdle WorkBeeStatus = "idle"
)

var workBeeStatuses = newEnumSet("status",
	WorkBeeStatusRunning, WorkBeeStatusReviewing, WorkBeeStatusPaused,
	WorkBeeStatusBlocked, WorkBeeStatusIdle)

// WorkBeeStatusValues returns every defined WorkBee status.
func WorkBeeStatusValues() []WorkBeeStatus { return workBeeStatuses.Values() }

// IsValid reports whether s is a defined WorkBee status.
func (s WorkBeeStatus) IsValid() bool { return workBeeStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined WorkBee status.
func (s WorkBeeStatus) Validate() error { return workBeeStatuses.Validate(s) }

// WorkBeeInstance is one running subagent marker projected onto the hex map.
type WorkBeeInstance struct {
	RunID          string           `json:"runId"`
	Name           string           `json:"name"`
	Role           string           `json:"role"`
	Variant        BeeVisualVariant `json:"variant"`
	Model          string           `json:"model,omitempty"`
	TaskID         string           `json:"taskId,omitempty"`
	CurrentStep    string           `json:"currentStep,omitempty"`
	Status         WorkBeeStatus    `json:"status"`
	ElapsedMs      int64            `json:"elapsedMs"`
	BranchName     string           `json:"branchName,omitempty"`
	PRURL          string           `json:"prUrl,omitempty"`
	ContextPercent float64          `json:"contextPercent,omitempty"`
	Steps          int64            `json:"steps,omitempty"`
	MaxSteps       int64            `json:"maxSteps,omitempty"`
	Action         string           `json:"action,omitempty"`
	IsLead         bool             `json:"isLead,omitempty"`
}

// Validate returns a *ValidationError describing every invalid WorkBee field.
func (b WorkBeeInstance) Validate() error {
	var v ValidationError
	requireField(&v, "runId", b.RunID)
	requireField(&v, "name", b.Name)
	runRoles.collect(&v, "role", b.Role)
	beeVisualVariants.collect(&v, "variant", b.Variant)
	workBeeStatuses.collect(&v, "status", b.Status)
	requireNonNegative(&v, "elapsedMs", b.ElapsedMs)
	return v.err()
}

// HexTileState is the work state rendered on a plan hex tile.
type HexTileState string

const (
	// HexTileOpen marks a tile whose work is not started.
	HexTileOpen HexTileState = "open"
	// HexTileInProgress marks a tile whose work is running.
	HexTileInProgress HexTileState = "in_progress"
	// HexTileReview marks a tile whose work waits for review.
	HexTileReview HexTileState = "review"
	// HexTileBlocked marks a tile whose work is blocked.
	HexTileBlocked HexTileState = "blocked"
	// HexTileDone marks a tile whose work is closed as completed.
	HexTileDone HexTileState = "done"
)

var hexTileStates = newEnumSet("state",
	HexTileOpen, HexTileInProgress, HexTileReview, HexTileBlocked, HexTileDone)

// HexTileStateValues returns every defined hex tile state.
func HexTileStateValues() []HexTileState { return hexTileStates.Values() }

// IsValid reports whether s is a defined hex tile state.
func (s HexTileState) IsValid() bool { return hexTileStates.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined hex tile state.
func (s HexTileState) Validate() error { return hexTileStates.Validate(s) }

// HexTile is one task hexagon on the plan map.
type HexTile struct {
	Coord      AxialCoord       `json:"coord"`
	WorkID     string           `json:"workId"`
	ShortTitle string           `json:"shortTitle"`
	State      HexTileState     `json:"state"`
	Bee        *WorkBeeInstance `json:"bee,omitempty"`
}

// Validate returns a *ValidationError describing every invalid hex tile field.
func (t HexTile) Validate() error {
	var v ValidationError
	requireField(&v, "workId", t.WorkID)
	requireField(&v, "shortTitle", t.ShortTitle)
	hexTileStates.collect(&v, "state", t.State)
	if t.Bee != nil {
		v.absorb("bee", t.Bee.Validate())
	}
	return v.err()
}

// PlanHexMapSnapshot is the hex map projection of a plan and its active bees.
// Tile coordinates and tile work ids must be unique inside one snapshot.
type PlanHexMapSnapshot struct {
	ProjectID  string            `json:"projectId"`
	PlanID     string            `json:"planId"`
	PlanTitle  string            `json:"planTitle"`
	Tiles      []HexTile         `json:"tiles,omitempty"`
	ActiveBees []WorkBeeInstance `json:"activeBees,omitempty"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid hex map field.
func (p PlanHexMapSnapshot) Validate() error {
	var v ValidationError
	requireField(&v, "projectId", p.ProjectID)
	requireField(&v, "planId", p.PlanID)
	requireField(&v, "planTitle", p.PlanTitle)
	requireTime(&v, "updatedAt", p.UpdatedAt)

	seenCoords := make(map[AxialCoord]int, len(p.Tiles))
	seenWork := make(map[string]int, len(p.Tiles))
	for i, tile := range p.Tiles {
		field := fmt.Sprintf("tiles[%d]", i)
		v.absorb(field, tile.Validate())
		if first, ok := seenCoords[tile.Coord]; ok {
			v.add(field+".coord", fmt.Sprintf("duplicates the coordinate of tiles[%d]", first))
		} else {
			seenCoords[tile.Coord] = i
		}
		if tile.WorkID != "" {
			if first, ok := seenWork[tile.WorkID]; ok {
				v.add(field+".workId", fmt.Sprintf("duplicates the work id of tiles[%d]", first))
			} else {
				seenWork[tile.WorkID] = i
			}
		}
	}
	for i, bee := range p.ActiveBees {
		v.absorb(fmt.Sprintf("activeBees[%d]", i), bee.Validate())
	}
	return v.err()
}

// requireStringMap records a violation when any key or value of m is empty.
func requireStringMap(v *ValidationError, field string, m map[string]string) {
	for key, value := range m {
		if strings.TrimSpace(key) == "" {
			v.add(field, "must not contain an empty key")
		}
		if strings.TrimSpace(value) == "" {
			v.add(fmt.Sprintf("%s[%q]", field, key), "must not be empty")
		}
	}
}

// requireCountMap records a violation when any counter of m is negative.
func requireCountMap(v *ValidationError, field string, m map[string]int64) {
	for key, count := range m {
		if strings.TrimSpace(key) == "" {
			v.add(field, "must not contain an empty key")
		}
		if count < 0 {
			v.add(fmt.Sprintf("%s[%q]", field, key), fmt.Sprintf("must be greater than or equal to 0 (got %d)", count))
		}
	}
}
