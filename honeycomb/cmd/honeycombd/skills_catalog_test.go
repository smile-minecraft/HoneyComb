package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// skillCatalogDaemon is a daemon that owns a capability store and nothing else:
// the skill catalog reads the store and the folders, so a test of it needs no
// socket and no firewall.
func skillCatalogDaemon(t *testing.T) (*Daemon, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := loadCapabilities(filepath.Join(dir, capabilitiesFileName))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	d := &Daemon{
		cfg:          Config{DataDir: dir},
		capabilities: store,
		logger:       slog.New(slog.DiscardHandler),
	}
	return d, dir
}

// writeCatalogSkill writes one skill package into the folder the daemon owns,
// the way a person who dropped a file there would.
func writeCatalogSkill(t *testing.T, dataDir, name, description, body string) {
	t.Helper()
	dir := filepath.Join(dataDir, skillDirName, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", dir, err)
	}
	document := "---" + "\n" + "name: " + name + "\n" + "description: " + description + "\n" + "---" + "\n" + body
	if err := os.WriteFile(filepath.Join(dir, skillFileName), []byte(document), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
}

// findSkillSummary looks one skill up in the list a client reads.
func findSkillSummary(skills []client.SkillSummary, name string) (client.SkillSummary, bool) {
	for _, summary := range skills {
		if summary.Name == name {
			return summary, true
		}
	}
	return client.SkillSummary{}, false
}

// catalogByName indexes the entries of a scan by skill name and reports any name
// the scan listed more than once.
func catalogByName(t *testing.T, entries []skillEntry) map[string]skillEntry {
	t.Helper()
	byName := make(map[string]skillEntry, len(entries))
	for _, entry := range entries {
		if _, dup := byName[entry.summary.Name]; dup {
			t.Errorf("the catalog lists the skill %q more than once", entry.summary.Name)
		}
		byName[entry.summary.Name] = entry
	}
	return byName
}

// TestCapabilitiesSkillSourcesIndexTheCanonicalStoreOnce pins the folder hc skill
// add writes into: the compiler indexes the canonical store of the daemon without
// a restart, the folder is listed first, and a person who configured the same
// folder by hand gets it indexed once.
func TestCapabilitiesSkillSourcesIndexTheCanonicalStoreOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, capabilitiesFileName)
	canonical := filepath.Join(dir, skillDirName)
	raw, err := json.Marshal(CapabilitiesConfig{
		Version: capabilitiesVersion,
		// The canonical store is configured by hand, with the blank space a
		// person leaves around a path, beside a folder of their own.
		Skills: ManagedSkillsConfig{Paths: []string{"  " + canonical + "  ", "/srv/honeycomb/skills"}},
	})
	if err != nil {
		t.Fatalf("encode the capability settings: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	store, err := loadCapabilities(path)
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	sources := store.skillSources()
	if len(sources) != 2 {
		t.Fatalf("skillSources() = %+v, want the canonical store and the folder of the file", sources)
	}
	if sources[0].Root != canonical {
		t.Fatalf("skillSources()[0] = %q, want the canonical store %q", sources[0].Root, canonical)
	}
	if sources[1].Root != "/srv/honeycomb/skills" {
		t.Fatalf("skillSources()[1] = %q, want the folder the document names", sources[1].Root)
	}
	for _, source := range sources {
		if source.Layer != protocol.KnowledgeLayerGlobal {
			t.Errorf("the layer of %q is %q, want the global layer", source.Root, source.Layer)
		}
	}
}

// TestTheSkillCatalogListsEveryBuiltinSkillOnce is the listing half of the
// catalog: the four skills the broker ships beside the GenUI guide are what a
// person reads in hc skill list and in the Skills view of Studio, each of them
// once, in the builtin layer that marks them read-only.
func TestTheSkillCatalogListsEveryBuiltinSkillOnce(t *testing.T) {
	d, _ := skillCatalogDaemon(t)
	entries, err := d.scanSkills()
	if err != nil {
		t.Fatalf("scanSkills() error = %v", err)
	}
	builtins := capbroker.DefaultBuiltinSkills()
	if len(entries) != len(builtins) {
		t.Fatalf("scanSkills() = %d entries, want the %d builtin skills of a store with no file", len(entries), len(builtins))
	}
	byName := catalogByName(t, entries)
	for _, builtin := range builtins {
		entry, ok := byName[builtin.Name]
		if !ok {
			t.Errorf("the catalog is missing the builtin skill %q", builtin.Name)
			continue
		}
		if entry.summary.Layer != skillLayerBuiltin {
			t.Errorf("the layer of %q is %q, want %q", builtin.Name, entry.summary.Layer, skillLayerBuiltin)
		}
		if entry.summary.Description != strings.TrimSpace(builtin.Description) {
			t.Errorf("the description of %q is %q, want the description of the builtin", builtin.Name, entry.summary.Description)
		}
		if !slices.Equal(entry.summary.Roles, builtin.Roles) || !slices.Equal(entry.summary.Triggers, builtin.Triggers) {
			t.Errorf("the roles and triggers of %q = %v / %v, want the ones of the builtin", builtin.Name, entry.summary.Roles, entry.summary.Triggers)
		}
		if entry.summary.BodyTokens <= 0 || !entry.summary.LazyLoad {
			t.Errorf("the builtin %q = %+v, want a lazy loaded body with a size", builtin.Name, entry.summary)
		}
		if strings.TrimSpace(entry.content) == "" || strings.HasPrefix(entry.content, "---") {
			t.Errorf("the body of %q = %q, want the body of the builtin without frontmatter", builtin.Name, entry.content)
		}
	}
	if !slices.ContainsFunc(entries, func(entry skillEntry) bool {
		return entry.summary.Layer == skillLayerBuiltin && strings.Contains(entry.content, "# ")
	}) {
		t.Error("no builtin skill carries a markdown body")
	}
}

// TestACanonicalSkillOfABuiltinNameReplacesTheBuiltin pins the precedence: a file
// in the store wins over the builtin of the same name, and the catalog lists the
// name once.
func TestACanonicalSkillOfABuiltinNameReplacesTheBuiltin(t *testing.T) {
	d, dir := skillCatalogDaemon(t)
	builtin := capbroker.DefaultBuiltinSkills()[0]
	writeCatalogSkill(t, dir, builtin.Name, "The house copy of the builtin", "# House copy"+"\n")

	entries, err := d.scanSkills()
	if err != nil {
		t.Fatalf("scanSkills() error = %v", err)
	}
	byName := catalogByName(t, entries)
	entry, ok := byName[builtin.Name]
	if !ok {
		t.Fatalf("the catalog is missing %q", builtin.Name)
	}
	if entry.summary.Layer != skillLayerCanonical {
		t.Fatalf("the layer of %q is %q, want %q", builtin.Name, entry.summary.Layer, skillLayerCanonical)
	}
	if entry.summary.Description != "The house copy of the builtin" {
		t.Fatalf("the description of %q is %q, want the one of the file", builtin.Name, entry.summary.Description)
	}
	if len(entries) != len(capbroker.DefaultBuiltinSkills()) {
		t.Fatalf("scanSkills() = %d entries, want every builtin name once", len(entries))
	}
}

// TestRemovingABuiltinSkillIsRefused pins the read-only side of the builtin
// layer: a builtin has no file in the store, so a removal is refused with a
// clear sentence, the skill stays in the catalog and nothing is deleted.
func TestRemovingABuiltinSkillIsRefused(t *testing.T) {
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)
	builtin := capbroker.DefaultBuiltinSkills()[0]

	_, err := started.client.Call(testContext(t), client.MethodSkillRemove, map[string]string{"name": builtin.Name})
	if err == nil {
		t.Fatalf("skill.remove(%q) succeeded, want a refusal of a builtin skill", builtin.Name)
	}
	if !errors.Is(err, client.ErrRPC) {
		t.Fatalf("skill.remove(%q) error = %v, want an RPC refusal", builtin.Name, err)
	}
	if !strings.Contains(err.Error(), "builtin") || !strings.Contains(err.Error(), builtin.Name) {
		t.Fatalf("skill.remove(%q) error = %v, want a sentence that names the builtin skill", builtin.Name, err)
	}
	var skills []client.SkillSummary
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{}, &skills)
	if !slices.ContainsFunc(skills, func(summary client.SkillSummary) bool {
		return summary.Name == builtin.Name && summary.Layer == skillLayerBuiltin
	}) {
		t.Fatalf("skill.list = %+v, want the builtin skill still listed", skills)
	}
	if _, err := os.Lstat(filepath.Join(started.dir, skillDirName, builtin.Name)); !os.IsNotExist(err) {
		t.Fatalf("stat the skill folder = %v, want nothing written for a builtin", err)
	}
}

// TestACanonicalSkillOfABuiltinNameCanBeRemoved pins the other half: a skill the
// person wrote under a builtin name is a file of the store, so it is removable
// and the builtin shows up again afterwards.
func TestACanonicalSkillOfABuiltinNameCanBeRemoved(t *testing.T) {
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)
	builtin := capbroker.DefaultBuiltinSkills()[0]
	upsert := client.SkillUpsert{
		Name:        builtin.Name,
		Description: "The house copy of the builtin",
		Content:     "# House copy" + "\n" + "\n" + "The copy the person wrote.",
	}
	var detail client.SkillDetail
	capabilityInto(t, started.client, client.MethodSkillUpsert, upsert, &detail)
	if detail.Layer != skillLayerCanonical {
		t.Fatalf("skill.upsert layer = %q, want %q", detail.Layer, skillLayerCanonical)
	}
	capabilityInto(t, started.client, client.MethodSkillRemove, map[string]string{"name": builtin.Name}, nil)

	var skills []client.SkillSummary
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{}, &skills)
	if !slices.ContainsFunc(skills, func(summary client.SkillSummary) bool {
		return summary.Name == builtin.Name && summary.Layer == skillLayerBuiltin
	}) {
		t.Fatalf("skill.list = %+v, want the builtin skill back after the copy was removed", skills)
	}
}

// TestASkillWrittenThroughTheSurfaceIsLoadableWithoutARestart is the point of
// the canonical source and the reload together: a skill hc skill add writes is
// served by honeycomb_skill_load of the running daemon and leaves the index when
// it is removed, with no restart in between.
func TestASkillWrittenThroughTheSurfaceIsLoadableWithoutARestart(t *testing.T) {
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)
	compiler := started.daemon.skillCompiler
	if compiler == nil {
		t.Fatal("the daemon built no skill compiler")
	}
	worker := capbroker.SessionContext{Role: protocol.RunRoleWorker}
	upsert := client.SkillUpsert{
		Name:        "late-skill",
		Description: "A skill written while the daemon runs",
		Content:     "# Late skill" + "\n" + "\n" + "Written while the daemon runs.",
	}

	capabilityInto(t, started.client, client.MethodSkillUpsert, upsert, nil)
	body, err := compiler.LoadSkill(upsert.Name, "")
	if err != nil {
		t.Fatalf("LoadSkill(%q) error = %v, want the skill the surface just wrote", upsert.Name, err)
	}
	if !strings.Contains(body, "Written while the daemon runs.") {
		t.Fatalf("LoadSkill(%q) = %q, want the body of the file", upsert.Name, body)
	}
	if names := indexNames(compiler.CompiledIndex(worker).Manifests); !slices.Contains(names, upsert.Name) {
		t.Fatalf("the skill index = %v, want the skill the surface just wrote", names)
	}

	capabilityInto(t, started.client, client.MethodSkillRemove, map[string]string{"name": upsert.Name}, nil)
	if _, err := compiler.LoadSkill(upsert.Name, ""); !errors.Is(err, capbroker.ErrSkillNotFound) {
		t.Fatalf("LoadSkill(%q) error = %v, want the removed skill gone", upsert.Name, err)
	}
	if names := indexNames(compiler.CompiledIndex(worker).Manifests); slices.Contains(names, upsert.Name) {
		t.Fatalf("the skill index = %v, want the removed skill left out", names)
	}
}

// indexNames lists the skill names of a compiled index.
func indexNames(manifests []protocol.SkillManifest) []string {
	names := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		names = append(names, manifest.Name)
	}
	return names
}

// TestTheDaemonWiresTheCheckpointToolOnItsFirewall proves the checkpoint tool of
// the broker is installed on the firewall of a running daemon and answers with
// the line the daemon stored and published for its dispatch.
func TestTheDaemonWiresTheCheckpointToolOnItsFirewall(t *testing.T) {
	started := startTestDaemon(t, nil)
	d := started.daemon
	sess := capbroker.SessionContext{Actor: "worker-1", Role: protocol.RunRoleWorker, WorkID: "work-1"}

	tools, err := d.firewall.ListTools(testContext(t), sess)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	if !slices.ContainsFunc(tools, func(tool capbroker.ExposedTool) bool {
		return tool.Name == capbroker.HiveWorkToolCheckpoint
	}) {
		t.Fatalf("the tools of the session = %+v, want %q", tools, capbroker.HiveWorkToolCheckpoint)
	}

	result, err := d.firewall.CallTool(testContext(t), sess, capbroker.HiveWorkToolCheckpoint, map[string]any{
		"dispatch_id": "dispatch-1",
		"phase":       "verifying",
		"percent":     40.0,
		"activity":    "running the checks",
	})
	if err != nil {
		t.Fatalf("CallTool(%q) error = %v", capbroker.HiveWorkToolCheckpoint, err)
	}
	if result.IsError || len(result.Content) != 1 {
		t.Fatalf("CallTool(%q) result = %+v, want the stored checkpoint", capbroker.HiveWorkToolCheckpoint, result)
	}
	if !strings.Contains(result.Content[0].Text, "running the checks") {
		t.Fatalf("the answer = %q, want the checkpoint the daemon stamped", result.Content[0].Text)
	}

	stored := d.dispatch.reports.Checkpoints("dispatch-1")
	if len(stored) != 1 {
		t.Fatalf("the dispatch holds %d checkpoints, want the one the tool posted", len(stored))
	}
	if stored[0].WorkID != "work-1" || stored[0].Sequence != 1 {
		t.Fatalf("the stored checkpoint = %+v, want it stamped under the session binding", stored[0])
	}
	if stored[0].Phase != protocol.OrchestrationPhaseVerifying || stored[0].Percent != 40 || stored[0].Activity != "running the checks" {
		t.Fatalf("the stored checkpoint = %+v, want the progress of the call", stored[0])
	}
	if types := capabilityEvents(t, started.client); !slices.Contains(types, client.EventDispatchCheckpoint) {
		t.Fatalf("the events = %v, want %s", types, client.EventDispatchCheckpoint)
	}
}
