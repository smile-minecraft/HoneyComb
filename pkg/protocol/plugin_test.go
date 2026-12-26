package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func validPluginChannel() PluginChannelContribution {
	return PluginChannelContribution{
		ID:      "ch_swarm",
		Section: "workspace",
		Title:   "Swarm",
		Icon:    "hex",
	}
}

func validPluginSurface() PluginSurfaceContribution {
	return PluginSurfaceContribution{
		ID:             "srf_hexmap",
		Title:          "Plan Hex Map",
		Shortcut:       "cmd+shift+h",
		Icon:           "hex",
		WebviewPreview: "webview/hexmap.html",
	}
}

func validPluginUsageAction() PluginUsageActionContribution {
	return PluginUsageActionContribution{
		ID:      "act_refresh",
		Section: "quotas",
		Title:   "Refresh quotas",
		Icon:    "refresh",
		Command: "honeycomb.quotas.refresh",
	}
}

func validPluginCommand() PluginCommandContribution {
	return PluginCommandContribution{
		ID:         "honeycomb.quotas.refresh",
		Title:      "HoneyComb: Refresh Quotas",
		Keybinding: "cmd+shift+r",
		Category:   "HoneyComb",
	}
}

func validPluginEventHook() PluginEventHookContribution {
	return PluginEventHookContribution{
		ID:      "hook_work",
		Events:  []string{"work.updated", "work.completed"},
		Handler: "onWorkEvent",
	}
}

func validPluginTheme() PluginThemeContribution {
	return PluginThemeContribution{
		ID:   "thm_honey",
		Name: "HoneyComb Dark Honey",
		Path: "themes/dark-honey.json",
		Kind: ThemeKindDark,
	}
}

func validPluginProvider() PluginProviderContribution {
	return PluginProviderContribution{
		ID:    "prv_hivework",
		Kind:  PluginProviderMCP,
		Name:  "hivework",
		Entry: "providers/hivework.json",
	}
}

func validPluginLocale() PluginLocaleContribution {
	return PluginLocaleContribution{
		ID:          "honeycomb.lang.zh-tw",
		Locale:      "zh-TW",
		NativeLabel: "繁體中文",
		EnglishName: "Traditional Chinese",
		Aliases:     []string{"zh-hant", "zh-hk"},
		Fallback:    "en",
		Path:        "locales/zh-TW.json",
	}
}

func validPluginContributes() PluginContributes {
	return PluginContributes{
		Channels:     []PluginChannelContribution{validPluginChannel()},
		Surfaces:     []PluginSurfaceContribution{validPluginSurface()},
		UsageActions: []PluginUsageActionContribution{validPluginUsageAction()},
		Commands:     []PluginCommandContribution{validPluginCommand()},
		EventHooks:   []PluginEventHookContribution{validPluginEventHook()},
		Themes:       []PluginThemeContribution{validPluginTheme()},
		Providers:    []PluginProviderContribution{validPluginProvider()},
		Locales:      []PluginLocaleContribution{validPluginLocale()},
	}
}

func validPluginManifest() PluginManifest {
	return PluginManifest{
		ID:          "honeycomb.swarm-tools",
		Name:        "Swarm Tools",
		Version:     "0.1.0",
		Description: "Swarm tooling for HoneyComb",
		Runtime:     PluginRuntimeSobek,
		Entry:       "main.js",
		Permissions: PluginPermissions{
			UI:        []string{"surface.register"},
			HiveWork:  []string{"work.read"},
			Workspace: []string{"worktree.read"},
			Network:   []string{"https://api.example.test"},
		},
		Contributes: validPluginContributes(),
	}
}

func validDeclarativeUINode() DeclarativeUINode {
	return DeclarativeUINode{
		ID:    "node_root",
		Type:  UINodeStack,
		Props: json.RawMessage(`{"gap":8}`),
		Children: []DeclarativeUINode{
			{
				ID:       "node_title",
				Type:     UINodeBadge,
				Text:     "Swarm",
				ActionID: "",
			},
			{
				ID:       "node_refresh",
				Type:     UINodeButton,
				Text:     "Refresh",
				ActionID: "act_refresh",
			},
		},
	}
}

// nestedUINode builds a declarative UI tree with the given number of levels.
func nestedUINode(depth int) DeclarativeUINode {
	node := DeclarativeUINode{ID: fmt.Sprintf("n%d", depth), Type: UINodeStack}
	for d := depth - 1; d >= 1; d-- {
		node = DeclarativeUINode{
			ID:       fmt.Sprintf("n%d", d),
			Type:     UINodeStack,
			Children: []DeclarativeUINode{node},
		}
	}
	return node
}

func TestPluginManifestValidate(t *testing.T) {
	t.Run("valid manifest round trips", func(t *testing.T) {
		manifest := validPluginManifest()
		requireValid(t, manifest.Validate())
		out := assertJSONRoundTrip(t, manifest)
		requireValid(t, out.Validate())
		if out.ID != manifest.ID || len(out.Contributes.Channels) != 1 {
			t.Fatalf("round trip = %+v, want %+v", out, manifest)
		}
	})

	t.Run("json keys cover all eight extension points", func(t *testing.T) {
		raw, err := json.Marshal(validPluginManifest())
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var decoded struct {
			Contributes map[string]json.RawMessage `json:"contributes"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		keys := []string{
			"channels", "surfaces", "usageActions", "commands",
			"eventHooks", "themes", "providers", "locales",
		}
		for _, key := range keys {
			if _, ok := decoded.Contributes[key]; !ok {
				t.Fatalf("marshalled manifest is missing contributes.%s", key)
			}
		}
	})

	t.Run("empty contributes is valid", func(t *testing.T) {
		manifest := validPluginManifest()
		manifest.Contributes = PluginContributes{}
		manifest.Permissions = PluginPermissions{}
		manifest.Description = ""
		requireValid(t, manifest.Validate())
	})

	t.Run("version shapes", func(t *testing.T) {
		cases := []struct {
			name    string
			version string
			bad     bool
		}{
			{name: "release", version: "0.1.0", bad: false},
			{name: "prerelease", version: "1.0.0-alpha.1", bad: false},
			{name: "build metadata", version: "1.2.3+build.5", bad: false},
			{name: "empty", version: "", bad: true},
			{name: "short", version: "0.1", bad: true},
			{name: "leading zero", version: "01.0.0", bad: true},
			{name: "prefixed", version: "v0.1.0", bad: true},
			{name: "garbage", version: "latest", bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				manifest := validPluginManifest()
				manifest.Version = tc.version
				err := manifest.Validate()
				if !tc.bad {
					requireValid(t, err)
					return
				}
				requireFieldViolation(t, err, "version")
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*PluginManifest)
		field  string
	}{
		{name: "missing id", mutate: func(m *PluginManifest) { m.ID = "" }, field: "id"},
		{name: "missing name", mutate: func(m *PluginManifest) { m.Name = "" }, field: "name"},
		{name: "invalid runtime", mutate: func(m *PluginManifest) { m.Runtime = "lua" }, field: "runtime"},
		{name: "missing entry", mutate: func(m *PluginManifest) { m.Entry = "" }, field: "entry"},
		{name: "empty ui permission", mutate: func(m *PluginManifest) { m.Permissions.UI = []string{""} }, field: "permissions.ui[0]"},
		{name: "padded hivework permission", mutate: func(m *PluginManifest) {
			m.Permissions.HiveWork = []string{"work read"}
		}, field: "permissions.hiveWork[0]"},
		{name: "whitespace in workspace permission", mutate: func(m *PluginManifest) {
			m.Permissions.Workspace = []string{"worktree read"}
		}, field: "permissions.workspace[0]"},
		{name: "empty network permission", mutate: func(m *PluginManifest) {
			m.Permissions.Network = []string{""}
		}, field: "permissions.network[0]"},
		{name: "invalid channel", mutate: func(m *PluginManifest) { m.Contributes.Channels[0].Title = "" }, field: "contributes.channels[0].title"},
		{name: "invalid provider", mutate: func(m *PluginManifest) { m.Contributes.Providers[0].Kind = "rule" }, field: "contributes.providers[0].kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := validPluginManifest()
			tc.mutate(&manifest)
			requireFieldViolation(t, manifest.Validate(), tc.field)
		})
	}
}

func TestPluginContributesValidate(t *testing.T) {
	t.Run("valid contributes round trips", func(t *testing.T) {
		contributes := validPluginContributes()
		requireValid(t, contributes.Validate())
		out := assertJSONRoundTrip(t, contributes)
		requireValid(t, out.Validate())
		if out.Commands[0].ID != contributes.Commands[0].ID {
			t.Fatalf("round trip = %+v, want %+v", out, contributes)
		}
	})

	t.Run("duplicate contribution ids are rejected per extension point", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*PluginContributes)
			field  string
		}{
			{name: "channels", mutate: func(c *PluginContributes) {
				c.Channels = append(c.Channels, validPluginChannel())
			}, field: "channels[1].id"},
			{name: "surfaces", mutate: func(c *PluginContributes) {
				c.Surfaces = append(c.Surfaces, validPluginSurface())
			}, field: "surfaces[1].id"},
			{name: "usage actions", mutate: func(c *PluginContributes) {
				c.UsageActions = append(c.UsageActions, validPluginUsageAction())
			}, field: "usageActions[1].id"},
			{name: "commands", mutate: func(c *PluginContributes) {
				c.Commands = append(c.Commands, validPluginCommand())
			}, field: "commands[1].id"},
			{name: "event hooks", mutate: func(c *PluginContributes) {
				c.EventHooks = append(c.EventHooks, validPluginEventHook())
			}, field: "eventHooks[1].id"},
			{name: "themes", mutate: func(c *PluginContributes) {
				c.Themes = append(c.Themes, validPluginTheme())
			}, field: "themes[1].id"},
			{name: "providers", mutate: func(c *PluginContributes) {
				c.Providers = append(c.Providers, validPluginProvider())
			}, field: "providers[1].id"},
			{name: "locales", mutate: func(c *PluginContributes) {
				c.Locales = append(c.Locales, validPluginLocale())
			}, field: "locales[1].id"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				contributes := validPluginContributes()
				tc.mutate(&contributes)
				requireFieldViolation(t, contributes.Validate(), tc.field)
			})
		}
	})

	t.Run("same id across extension points is allowed", func(t *testing.T) {
		contributes := validPluginContributes()
		contributes.Commands[0].ID = contributes.UsageActions[0].ID
		requireValid(t, contributes.Validate())
	})
}

func TestPluginContributionValidate(t *testing.T) {
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "channel", check: func(t *testing.T) {
			contribution := validPluginChannel()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			missingID := contribution
			missingID.ID = ""
			requireFieldViolation(t, missingID.Validate(), "id")

			missingSection := contribution
			missingSection.Section = ""
			requireFieldViolation(t, missingSection.Validate(), "section")

			missingTitle := contribution
			missingTitle.Title = ""
			requireFieldViolation(t, missingTitle.Validate(), "title")
		}},
		{name: "surface", check: func(t *testing.T) {
			contribution := validPluginSurface()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			missingID := contribution
			missingID.ID = ""
			requireFieldViolation(t, missingID.Validate(), "id")

			missingTitle := contribution
			missingTitle.Title = ""
			requireFieldViolation(t, missingTitle.Validate(), "title")
		}},
		{name: "usage action", check: func(t *testing.T) {
			contribution := validPluginUsageAction()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			for _, field := range []string{"id", "section", "title", "command"} {
				broken := contribution
				switch field {
				case "id":
					broken.ID = ""
				case "section":
					broken.Section = ""
				case "title":
					broken.Title = ""
				case "command":
					broken.Command = ""
				}
				requireFieldViolation(t, broken.Validate(), field)
			}
		}},
		{name: "command", check: func(t *testing.T) {
			contribution := validPluginCommand()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			missingID := contribution
			missingID.ID = ""
			requireFieldViolation(t, missingID.Validate(), "id")

			missingTitle := contribution
			missingTitle.Title = ""
			requireFieldViolation(t, missingTitle.Validate(), "title")
		}},
		{name: "event hook", check: func(t *testing.T) {
			contribution := validPluginEventHook()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			missingID := contribution
			missingID.ID = ""
			requireFieldViolation(t, missingID.Validate(), "id")

			noEvents := contribution
			noEvents.Events = nil
			requireFieldViolation(t, noEvents.Validate(), "events")

			emptyEvent := contribution
			emptyEvent.Events = []string{"work.updated", " "}
			requireFieldViolation(t, emptyEvent.Validate(), "events")

			missingHandler := contribution
			missingHandler.Handler = ""
			requireFieldViolation(t, missingHandler.Validate(), "handler")
		}},
		{name: "theme", check: func(t *testing.T) {
			contribution := validPluginTheme()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			missingID := contribution
			missingID.ID = ""
			requireFieldViolation(t, missingID.Validate(), "id")

			missingName := contribution
			missingName.Name = ""
			requireFieldViolation(t, missingName.Validate(), "name")

			missingPath := contribution
			missingPath.Path = ""
			requireFieldViolation(t, missingPath.Validate(), "path")

			invalidKind := contribution
			invalidKind.Kind = "solarized"
			requireFieldViolation(t, invalidKind.Validate(), "kind")
		}},
		{name: "provider", check: func(t *testing.T) {
			contribution := validPluginProvider()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			for _, field := range []string{"id", "kind", "name", "entry"} {
				broken := contribution
				switch field {
				case "id":
					broken.ID = ""
				case "kind":
					broken.Kind = "rule"
				case "name":
					broken.Name = ""
				case "entry":
					broken.Entry = ""
				}
				requireFieldViolation(t, broken.Validate(), field)
			}
		}},
		{name: "locale", check: func(t *testing.T) {
			contribution := validPluginLocale()
			requireValid(t, contribution.Validate())
			assertJSONRoundTrip(t, contribution)

			for _, field := range []string{"id", "locale", "nativeLabel", "englishName", "path"} {
				broken := contribution
				switch field {
				case "id":
					broken.ID = ""
				case "locale":
					broken.Locale = ""
				case "nativeLabel":
					broken.NativeLabel = ""
				case "englishName":
					broken.EnglishName = ""
				case "path":
					broken.Path = ""
				}
				requireFieldViolation(t, broken.Validate(), field)
			}

			paddedLocale := contribution
			paddedLocale.Locale = "zh TW"
			requireFieldViolation(t, paddedLocale.Validate(), "locale")

			emptyAlias := contribution
			emptyAlias.Aliases = []string{"zh-hant", " "}
			requireFieldViolation(t, emptyAlias.Validate(), "aliases[1]")

			paddedAlias := contribution
			paddedAlias.Aliases = []string{"zh hant"}
			requireFieldViolation(t, paddedAlias.Validate(), "aliases[0]")

			paddedFallback := contribution
			paddedFallback.Fallback = "e n"
			requireFieldViolation(t, paddedFallback.Validate(), "fallback")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}
}

func TestDeclarativeUINodeValidate(t *testing.T) {
	t.Run("valid tree round trips", func(t *testing.T) {
		node := validDeclarativeUINode()
		requireValid(t, node.Validate())
		out := assertJSONRoundTrip(t, node)
		requireValid(t, out.Validate())
		if len(out.Children) != 2 || out.Children[1].ActionID != "act_refresh" {
			t.Fatalf("round trip = %+v, want %+v", out, node)
		}
	})

	t.Run("depth boundary", func(t *testing.T) {
		cases := []struct {
			name  string
			depth int
			bad   bool
		}{
			{name: "single node", depth: 1, bad: false},
			{name: "at limit", depth: MaxDeclarativeUIDepth, bad: false},
			{name: "over limit", depth: MaxDeclarativeUIDepth + 1, bad: true},
			{name: "far over limit", depth: MaxDeclarativeUIDepth * 4, bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				node := nestedUINode(tc.depth)
				err := node.Validate()
				if !tc.bad {
					requireValid(t, err)
					return
				}
				ve := requireFieldViolation(t, err, "node")
				if !strings.Contains(ve.Error(), "nesting depth") {
					t.Fatalf("error should mention the nesting depth, got: %v", ve.Error())
				}
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*DeclarativeUINode)
		field  string
	}{
		{name: "missing id", mutate: func(n *DeclarativeUINode) { n.ID = "" }, field: "node.id"},
		{name: "invalid type", mutate: func(n *DeclarativeUINode) { n.Type = "carousel" }, field: "node.type"},
		{name: "empty type", mutate: func(n *DeclarativeUINode) { n.Type = "" }, field: "node.type"},
		{name: "broken props", mutate: func(n *DeclarativeUINode) { n.Props = json.RawMessage("{") }, field: "node.props"},
		{name: "button without action", mutate: func(n *DeclarativeUINode) { n.Children[1].ActionID = "" }, field: "node.children[1].actionId"},
		{name: "child without id", mutate: func(n *DeclarativeUINode) { n.Children[0].ID = "" }, field: "node.children[0].id"},
		{name: "child with invalid type", mutate: func(n *DeclarativeUINode) { n.Children[0].Type = "marquee" }, field: "node.children[0].type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := validDeclarativeUINode()
			tc.mutate(&node)
			requireFieldViolation(t, node.Validate(), tc.field)
		})
	}

	t.Run("badge nodes need no action id", func(t *testing.T) {
		node := DeclarativeUINode{ID: "node_badge", Type: UINodeBadge, Text: "3"}
		requireValid(t, node.Validate())
	})
}

func TestPluginEnums(t *testing.T) {
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "PluginRuntime", check: func(t *testing.T) {
			assertEnumAccessors(t, pluginRuntimes, PluginRuntimeValues, PluginRuntime.IsValid, PluginRuntime.Validate)
		}},
		{name: "PluginProviderKind", check: func(t *testing.T) {
			assertEnumAccessors(t, pluginProviderKinds, PluginProviderKindValues,
				PluginProviderKind.IsValid, PluginProviderKind.Validate)
		}},
		{name: "UINodeType", check: func(t *testing.T) {
			assertEnumAccessors(t, uiNodeTypes, UINodeTypeValues, UINodeType.IsValid, UINodeType.Validate)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}

	t.Run("every declarative node type validates", func(t *testing.T) {
		for _, nodeType := range UINodeTypeValues() {
			t.Run(string(nodeType), func(t *testing.T) {
				node := DeclarativeUINode{ID: "node", Type: nodeType}
				if nodeType == UINodeButton {
					node.ActionID = "act_refresh"
				}
				requireValid(t, node.Validate())
				assertJSONRoundTrip(t, node)
			})
		}
	})
}
