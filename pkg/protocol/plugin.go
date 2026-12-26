package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// PluginRuntime identifies the sandbox a plugin executes in.
type PluginRuntime string

const (
	// PluginRuntimeSobek runs the plugin as JavaScript on the embedded Sobek VM.
	PluginRuntimeSobek PluginRuntime = "sobek"
	// PluginRuntimeWasm runs the plugin as a WebAssembly module.
	PluginRuntimeWasm PluginRuntime = "wasm"
	// PluginRuntimeProcess runs the plugin as an out-of-process executable.
	PluginRuntimeProcess PluginRuntime = "process"
)

var pluginRuntimes = newEnumSet("runtime",
	PluginRuntimeSobek, PluginRuntimeWasm, PluginRuntimeProcess)

// PluginRuntimeValues returns every defined plugin runtime.
func PluginRuntimeValues() []PluginRuntime { return pluginRuntimes.Values() }

// IsValid reports whether r is a defined plugin runtime.
func (r PluginRuntime) IsValid() bool { return pluginRuntimes.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined plugin runtime.
func (r PluginRuntime) Validate() error { return pluginRuntimes.Validate(r) }

// PluginPermissions lists the capability classes a plugin may use. Each entry is
// a permission identifier such as "surface.register" or "work.read".
type PluginPermissions struct {
	UI        []string `json:"ui,omitempty"`
	HiveWork  []string `json:"hiveWork,omitempty"`
	Workspace []string `json:"workspace,omitempty"`
	Network   []string `json:"network,omitempty"`
}

// Validate returns a *ValidationError describing every invalid permission entry.
func (p PluginPermissions) Validate() error {
	var v ValidationError
	p.collect(&v, "permissions")
	return v.err()
}

// collect records a violation for every empty or whitespace-bearing permission.
func (p PluginPermissions) collect(v *ValidationError, prefix string) {
	groups := []struct {
		name  string
		items []string
	}{
		{"ui", p.UI},
		{"hiveWork", p.HiveWork},
		{"workspace", p.Workspace},
		{"network", p.Network},
	}
	for _, group := range groups {
		field := prefix + "." + group.name
		for i, item := range group.items {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				v.add(fmt.Sprintf("%s[%d]", field, i), "must not be empty")
				continue
			}
			if strings.ContainsAny(trimmed, " \t\n\r") {
				v.add(fmt.Sprintf("%s[%d]", field, i), fmt.Sprintf("must not contain whitespace (got %q)", item))
			}
		}
	}
}

// PluginChannelContribution registers a rail channel provided by a plugin.
type PluginChannelContribution struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Title   string `json:"title"`
	Icon    string `json:"icon,omitempty"`
}

// Validate returns a *ValidationError describing every invalid channel field.
func (c PluginChannelContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "section", c.Section)
	requireField(&v, "title", c.Title)
	return v.err()
}

// PluginSurfaceContribution registers a main surface provided by a plugin.
type PluginSurfaceContribution struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Shortcut       string `json:"shortcut,omitempty"`
	Icon           string `json:"icon,omitempty"`
	WebviewPreview string `json:"webviewPreview,omitempty"`
}

// Validate returns a *ValidationError describing every invalid surface field.
func (c PluginSurfaceContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "title", c.Title)
	return v.err()
}

// PluginUsageActionContribution registers an action in the usage panel.
type PluginUsageActionContribution struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Title   string `json:"title"`
	Icon    string `json:"icon,omitempty"`
	Command string `json:"command"`
}

// Validate returns a *ValidationError describing every invalid usage action field.
func (c PluginUsageActionContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "section", c.Section)
	requireField(&v, "title", c.Title)
	requireField(&v, "command", c.Command)
	return v.err()
}

// PluginCommandContribution registers a command invocable from the palette.
type PluginCommandContribution struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Keybinding string `json:"keybinding,omitempty"`
	Category   string `json:"category,omitempty"`
}

// Validate returns a *ValidationError describing every invalid command field.
func (c PluginCommandContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "title", c.Title)
	return v.err()
}

// PluginEventHookContribution subscribes a plugin handler to event kinds.
type PluginEventHookContribution struct {
	ID      string   `json:"id"`
	Events  []string `json:"events"`
	Handler string   `json:"handler"`
}

// Validate returns a *ValidationError describing every invalid event hook field.
func (c PluginEventHookContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireEntries(&v, "events", c.Events, true)
	requireField(&v, "handler", c.Handler)
	return v.err()
}

// PluginThemeContribution points at a VS Code theme shipped with a plugin.
type PluginThemeContribution struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Path string    `json:"path"`
	Kind ThemeKind `json:"kind"`
}

// Validate returns a *ValidationError describing every invalid theme contribution field.
func (c PluginThemeContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "name", c.Name)
	requireField(&v, "path", c.Path)
	themeKinds.collect(&v, "kind", c.Kind)
	return v.err()
}

// PluginProviderKind classifies a provider contributed by a plugin.
type PluginProviderKind string

const (
	// PluginProviderMCP contributes an MCP server specification.
	PluginProviderMCP PluginProviderKind = "mcp"
	// PluginProviderSkill contributes a skill manifest.
	PluginProviderSkill PluginProviderKind = "skill"
	// PluginProviderBot contributes a bot profile.
	PluginProviderBot PluginProviderKind = "bot"
)

var pluginProviderKinds = newEnumSet("kind",
	PluginProviderMCP, PluginProviderSkill, PluginProviderBot)

// PluginProviderKindValues returns every defined provider kind.
func PluginProviderKindValues() []PluginProviderKind { return pluginProviderKinds.Values() }

// IsValid reports whether k is a defined provider kind.
func (k PluginProviderKind) IsValid() bool { return pluginProviderKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined provider kind.
func (k PluginProviderKind) Validate() error { return pluginProviderKinds.Validate(k) }

// PluginProviderContribution registers an MCP server, skill, or bot profile.
type PluginProviderContribution struct {
	ID    string             `json:"id"`
	Kind  PluginProviderKind `json:"kind"`
	Name  string             `json:"name"`
	Entry string             `json:"entry"`
}

// Validate returns a *ValidationError describing every invalid provider field.
func (c PluginProviderContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	pluginProviderKinds.collect(&v, "kind", c.Kind)
	requireField(&v, "name", c.Name)
	requireField(&v, "entry", c.Entry)
	return v.err()
}

// PluginLocaleContribution points at a declarative language pack shipped with
// a plugin. The pack is a manifest plus a flat JSON object of UI string
// translations addressed by the English source key.
type PluginLocaleContribution struct {
	ID          string   `json:"id"`
	Locale      string   `json:"locale"`
	NativeLabel string   `json:"nativeLabel"`
	EnglishName string   `json:"englishName"`
	Aliases     []string `json:"aliases,omitempty"`
	Fallback    string   `json:"fallback,omitempty"`
	Path        string   `json:"path"`
}

// Validate returns a *ValidationError describing every invalid locale
// contribution field.
func (c PluginLocaleContribution) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "locale", c.Locale)
	if trimmed := strings.TrimSpace(c.Locale); trimmed != "" && strings.ContainsAny(trimmed, " \t\n\r") {
		v.add("locale", fmt.Sprintf("must not contain whitespace (got %q)", c.Locale))
	}
	requireField(&v, "nativeLabel", c.NativeLabel)
	requireField(&v, "englishName", c.EnglishName)
	requireField(&v, "path", c.Path)
	for i, alias := range c.Aliases {
		trimmed := strings.TrimSpace(alias)
		if trimmed == "" {
			v.add(fmt.Sprintf("aliases[%d]", i), "must not be empty")
			continue
		}
		if strings.ContainsAny(trimmed, " \t\n\r") {
			v.add(fmt.Sprintf("aliases[%d]", i), fmt.Sprintf("must not contain whitespace (got %q)", alias))
		}
	}
	if fallback := strings.TrimSpace(c.Fallback); fallback != "" && strings.ContainsAny(fallback, " \t\n\r") {
		v.add("fallback", fmt.Sprintf("must not contain whitespace (got %q)", c.Fallback))
	}
	return v.err()
}

// PluginContributes collects the eight extension points a plugin may contribute.
type PluginContributes struct {
	Channels     []PluginChannelContribution     `json:"channels,omitempty"`
	Surfaces     []PluginSurfaceContribution     `json:"surfaces,omitempty"`
	UsageActions []PluginUsageActionContribution `json:"usageActions,omitempty"`
	Commands     []PluginCommandContribution     `json:"commands,omitempty"`
	EventHooks   []PluginEventHookContribution   `json:"eventHooks,omitempty"`
	Themes       []PluginThemeContribution       `json:"themes,omitempty"`
	Providers    []PluginProviderContribution    `json:"providers,omitempty"`
	Locales      []PluginLocaleContribution      `json:"locales,omitempty"`
}

// Validate returns a *ValidationError describing every invalid contribution.
// Contribution ids must be unique inside each extension point list.
func (c PluginContributes) Validate() error {
	var v ValidationError
	channelIDs := make([]string, 0, len(c.Channels))
	for i, contribution := range c.Channels {
		v.absorb(fmt.Sprintf("channels[%d]", i), contribution.Validate())
		channelIDs = append(channelIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "channels", channelIDs)

	surfaceIDs := make([]string, 0, len(c.Surfaces))
	for i, contribution := range c.Surfaces {
		v.absorb(fmt.Sprintf("surfaces[%d]", i), contribution.Validate())
		surfaceIDs = append(surfaceIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "surfaces", surfaceIDs)

	actionIDs := make([]string, 0, len(c.UsageActions))
	for i, contribution := range c.UsageActions {
		v.absorb(fmt.Sprintf("usageActions[%d]", i), contribution.Validate())
		actionIDs = append(actionIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "usageActions", actionIDs)

	commandIDs := make([]string, 0, len(c.Commands))
	for i, contribution := range c.Commands {
		v.absorb(fmt.Sprintf("commands[%d]", i), contribution.Validate())
		commandIDs = append(commandIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "commands", commandIDs)

	hookIDs := make([]string, 0, len(c.EventHooks))
	for i, contribution := range c.EventHooks {
		v.absorb(fmt.Sprintf("eventHooks[%d]", i), contribution.Validate())
		hookIDs = append(hookIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "eventHooks", hookIDs)

	themeIDs := make([]string, 0, len(c.Themes))
	for i, contribution := range c.Themes {
		v.absorb(fmt.Sprintf("themes[%d]", i), contribution.Validate())
		themeIDs = append(themeIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "themes", themeIDs)

	providerIDs := make([]string, 0, len(c.Providers))
	for i, contribution := range c.Providers {
		v.absorb(fmt.Sprintf("providers[%d]", i), contribution.Validate())
		providerIDs = append(providerIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "providers", providerIDs)

	localeIDs := make([]string, 0, len(c.Locales))
	for i, contribution := range c.Locales {
		v.absorb(fmt.Sprintf("locales[%d]", i), contribution.Validate())
		localeIDs = append(localeIDs, contribution.ID)
	}
	collectDuplicateIDs(&v, "locales", localeIDs)

	return v.err()
}

// collectDuplicateIDs records a violation for every repeated non-empty id.
func collectDuplicateIDs(v *ValidationError, field string, ids []string) {
	seen := make(map[string]int, len(ids))
	for i, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if first, ok := seen[id]; ok {
			v.add(fmt.Sprintf("%s[%d].id", field, i),
				fmt.Sprintf("duplicates the id of %s[%d] (got %q)", field, first, id))
			continue
		}
		seen[id] = i
	}
}

// pluginVersionPattern matches a semantic version with an optional pre-release
// and build metadata suffix.
var pluginVersionPattern = regexp.MustCompile(
	`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

// PluginManifest is the declarative description of a HoneyComb plugin.
type PluginManifest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description,omitempty"`
	Runtime     PluginRuntime     `json:"runtime"`
	Entry       string            `json:"entry"`
	Permissions PluginPermissions `json:"permissions"`
	Contributes PluginContributes `json:"contributes"`
}

// Validate returns a *ValidationError describing every invalid manifest field.
func (m PluginManifest) Validate() error {
	var v ValidationError
	requireField(&v, "id", m.ID)
	requireField(&v, "name", m.Name)
	if strings.TrimSpace(m.Version) == "" {
		v.add("version", "is required")
	} else if !pluginVersionPattern.MatchString(m.Version) {
		v.add("version", fmt.Sprintf("must be a semantic version (got %q)", m.Version))
	}
	pluginRuntimes.collect(&v, "runtime", m.Runtime)
	requireField(&v, "entry", m.Entry)
	m.Permissions.collect(&v, "permissions")
	v.absorb("contributes", m.Contributes.Validate())
	return v.err()
}

// UINodeType identifies a declarative UI node kind rendered by the clients.
type UINodeType string

const (
	// UINodeStack lays its children out along one axis.
	UINodeStack UINodeType = "stack"
	// UINodeSplit divides its children into resizable panes.
	UINodeSplit UINodeType = "split"
	// UINodeList renders a vertical list of children.
	UINodeList UINodeType = "list"
	// UINodeTable renders tabular rows.
	UINodeTable UINodeType = "table"
	// UINodeCodeView renders monospaced code.
	UINodeCodeView UINodeType = "codeView"
	// UINodeBadge renders a compact counter or label.
	UINodeBadge UINodeType = "badge"
	// UINodeButton renders an action button bound to an action id.
	UINodeButton UINodeType = "button"
	// UINodeForm renders an input form.
	UINodeForm UINodeType = "form"
	// UINodeHexCanvas renders the plan hex map.
	UINodeHexCanvas UINodeType = "hexCanvas"
	// UINodeMarkdown renders markdown prose. Its fenced code blocks stay
	// literal, every other part is screened by the strict text rules.
	UINodeMarkdown UINodeType = "markdown"
	// UINodeCallout renders a toned notice with an optional title.
	UINodeCallout UINodeType = "callout"
	// UINodeMetric renders one labelled metric with an optional delta, trend
	// and tone.
	UINodeMetric UINodeType = "metric"
	// UINodeProgress renders a labelled percentage bar with optional markers.
	UINodeProgress UINodeType = "progress"
	// UINodeDiffView renders a literal diff between two revisions of a file.
	UINodeDiffView UINodeType = "diffView"
	// UINodeApproval renders a human approval request with its risk and status.
	UINodeApproval UINodeType = "approval"
	// UINodeTabs renders one panel per label and shows the active one.
	UINodeTabs UINodeType = "tabs"
)

var uiNodeTypes = newEnumSet("type",
	UINodeStack, UINodeSplit, UINodeList, UINodeTable, UINodeCodeView,
	UINodeBadge, UINodeButton, UINodeForm, UINodeHexCanvas,
	UINodeMarkdown, UINodeCallout, UINodeMetric, UINodeProgress,
	UINodeDiffView, UINodeApproval, UINodeTabs)

// UINodeTypeValues returns every defined UI node type.
func UINodeTypeValues() []UINodeType { return uiNodeTypes.Values() }

// IsValid reports whether t is a defined UI node type.
func (t UINodeType) IsValid() bool { return uiNodeTypes.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined UI node type.
func (t UINodeType) Validate() error { return uiNodeTypes.Validate(t) }

// MaxDeclarativeUIDepth is the deepest declarative UI tree accepted by
// DeclarativeUINode.Validate. The root node counts as depth 1.
const MaxDeclarativeUIDepth = 32

// DeclarativeUINode is one node of a plugin-provided declarative UI tree.
// Props carries arbitrary node specific JSON, and button nodes must name the
// action id they dispatch.
type DeclarativeUINode struct {
	ID       string              `json:"id"`
	Type     UINodeType          `json:"type"`
	Props    json.RawMessage     `json:"props,omitempty"`
	Text     string              `json:"text,omitempty"`
	ActionID string              `json:"actionId,omitempty"`
	Children []DeclarativeUINode `json:"children,omitempty"`
}

// Validate returns a *ValidationError describing every invalid node in the tree.
// Trees deeper than MaxDeclarativeUIDepth are rejected without recursing further.
func (n DeclarativeUINode) Validate() error {
	var v ValidationError
	n.collect(&v, "node", 1)
	return v.err()
}

// collect validates the node at the given depth and recurses into its children
// while the depth budget lasts.
func (n DeclarativeUINode) collect(v *ValidationError, path string, depth int) {
	if depth > MaxDeclarativeUIDepth {
		v.add(path, fmt.Sprintf("exceeds the maximum nesting depth of %d", MaxDeclarativeUIDepth))
		return
	}
	requireField(v, path+".id", n.ID)
	uiNodeTypes.collect(v, path+".type", n.Type)
	requireJSON(v, path+".props", n.Props)
	if n.Type == UINodeButton && strings.TrimSpace(n.ActionID) == "" {
		v.add(path+".actionId", "is required for button nodes")
	}
	for i, child := range n.Children {
		child.collect(v, fmt.Sprintf("%s.children[%d]", path, i), depth+1)
	}
}
