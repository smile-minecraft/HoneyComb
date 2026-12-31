package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capimport"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The strategies of capability.import.apply.
const (
	importOnConflictSkip      = "skip"
	importOnConflictRename    = "rename"
	importOnConflictOverwrite = "overwrite"
)

// handleCapabilityImportPreview answers capability.import.preview. It scans the
// requested sources in read-only mode and answers with the masked preview the
// importer builds: a credential value is replaced by a placeholder and its key
// is named, so a preview can be shown to a person and never carries a secret.
func (d *Daemon) handleCapabilityImportPreview(_ context.Context, params json.RawMessage) (any, error) {
	var p client.CapabilityImportPreviewParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	roots, err := importRoots(p.Sources)
	if err != nil {
		return nil, err
	}
	return importPreviewResult(capimport.Inspect(roots)), nil
}

// handleCapabilityImportApply answers capability.import.apply. It stores the
// selected candidates: an MCP server goes into the capability document with its
// credentials in the secret store, and a skill goes into the canonical store. The
// sources it read are never written, renamed or deleted.
func (d *Daemon) handleCapabilityImportApply(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.CapabilityImportApplyParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	strategy, err := importStrategy(p.OnConflict)
	if err != nil {
		return nil, err
	}
	roots, err := importRoots(p.Sources)
	if err != nil {
		return nil, err
	}
	report := capimport.Inspect(roots)

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	selections := p.Selections
	if len(selections) == 0 {
		selections = importReadySelections(report)
	}
	result := client.CapabilityImportApplyResult{Renamed: map[string]string{}}

	servers := d.capabilities.Servers()
	mcpChanged, err := d.applyImportMCPServers(&result, report, selections, strategy, &servers)
	if err != nil {
		return nil, internalError(err)
	}
	if mcpChanged {
		if err := validateManagedServers(servers); err != nil {
			return nil, invalidParams("%v", err)
		}
		if err := d.capabilities.SetServers(servers); err != nil {
			return nil, internalError(err)
		}
		if err := d.reconcileCapabilities(); err != nil {
			return nil, internalError(err)
		}
	}
	skillChanged, err := d.applyImportSkills(&result, report, selections, strategy)
	if err != nil {
		return nil, internalError(err)
	}
	if len(result.Renamed) == 0 {
		result.Renamed = nil
	}
	snapshot, err := d.capabilitySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	result.Snapshot = &snapshot
	if mcpChanged {
		d.publish(client.EventMCPChanged, capabilityChangeEvent{Action: "import"})
	}
	if skillChanged {
		d.publish(client.EventSkillChanged, capabilityChangeEvent{Action: "import"})
	}
	return result, nil
}

// applyImportMCPServers stores the selected MCP candidates in servers and reports
// what happened to each one.
func (d *Daemon) applyImportMCPServers(result *client.CapabilityImportApplyResult, report capimport.Report, selections []client.CapabilityImportSelection, strategy string, servers *[]ManagedMCPServer) (bool, error) {
	changed := false
	for _, selection := range selections {
		if importSelectionKind(selection) != client.CapabilityImportKindMCP {
			continue
		}
		name := strings.TrimSpace(selection.Name)
		candidate, ok := findImportMCPServer(report.MCP.Servers, name, strings.TrimSpace(selection.Source))
		if !ok {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("no MCP server named %q in the scanned sources", name)})
			continue
		}
		if !importableMCPStatus(candidate.Preview.Status) {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: importCandidateProblem(candidate.Preview.Status, candidate.Preview.Problem)})
			continue
		}
		if !validManagedServerID(name) {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("mcp server %q: use letters, digits, dashes, dots and underscores", name)})
			continue
		}
		stored := slices.IndexFunc(*servers, func(server ManagedMCPServer) bool { return server.ID == name })
		finalName := name
		switch {
		case stored < 0:
			result.Imported = append(result.Imported, selection)
		case strategy == importOnConflictSkip:
			result.Skipped = append(result.Skipped, selection)
			continue
		case strategy == importOnConflictRename:
			finalName = freeImportName(name, func(candidate string) bool {
				return slices.ContainsFunc(*servers, func(server ManagedMCPServer) bool { return server.ID == candidate })
			})
			if finalName == "" {
				result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("no free name left for %q", name)})
				continue
			}
			result.Renamed[name] = finalName
			result.Imported = append(result.Imported, selection)
		default:
			result.Overwritten = append(result.Overwritten, selection)
		}
		server := importManagedServer(candidate, finalName)
		if err := server.spec().Validate(); err != nil {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("mcp server %q: %v", finalName, err)})
			if finalName != name {
				delete(result.Renamed, name)
			}
			if strategy == importOnConflictOverwrite && stored >= 0 {
				result.Overwritten = result.Overwritten[:len(result.Overwritten)-1]
			} else {
				result.Imported = result.Imported[:len(result.Imported)-1]
			}
			continue
		}
		switch {
		case stored >= 0 && finalName == name:
			// An overwrite keeps the place the server already had in the list.
			(*servers)[stored] = server
		default:
			*servers = append(*servers, server)
		}
		changed = true
	}
	return changed, nil
}

// applyImportSkills stores the selected skill candidates in the canonical store
// and reports what happened to each one.
func (d *Daemon) applyImportSkills(result *client.CapabilityImportApplyResult, report capimport.Report, selections []client.CapabilityImportSelection, strategy string) (bool, error) {
	changed := false
	for _, selection := range selections {
		if importSelectionKind(selection) != client.CapabilityImportKindSkill {
			continue
		}
		name := strings.TrimSpace(selection.Name)
		candidate, ok := findImportSkill(report.Skills.Skills, name, strings.TrimSpace(selection.Source))
		if !ok {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("no skill named %q in the scanned sources", name)})
			continue
		}
		if candidate.Status != capimport.StatusReady {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: importCandidateProblem(candidate.Status, candidate.Problem)})
			continue
		}
		if err := skillplacement.ValidateSkillName(name); err != nil {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("skill name %v", err)})
			continue
		}
		finalName := name
		stored := d.canonicalSkillExists(name)
		switch {
		case !stored:
			result.Imported = append(result.Imported, selection)
		case strategy == importOnConflictSkip:
			result.Skipped = append(result.Skipped, selection)
			continue
		case strategy == importOnConflictRename:
			finalName = freeImportName(name, d.canonicalSkillExists)
			if finalName == "" {
				result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: fmt.Sprintf("no free name left for %q", name)})
				continue
			}
			result.Renamed[name] = finalName
			result.Imported = append(result.Imported, selection)
		default:
			result.Overwritten = append(result.Overwritten, selection)
		}
		document, err := readImportSkillDocument(candidate.Path)
		if err != nil {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: err.Error()})
			continue
		}
		// A renamed skill is written under the name it declares, so a later read
		// of the store still finds one skill per folder.
		if finalName != name {
			document = renameSkillDocument(document, finalName)
		}
		if err := d.writeCanonicalSkill(finalName, document); err != nil {
			result.Failed = append(result.Failed, client.CapabilityImportFailure{Selection: selection, Error: err.Error()})
			continue
		}
		changed = true
	}
	return changed, nil
}

// canonicalSkillExists reports whether the canonical store already holds a skill
// of that name.
func (d *Daemon) canonicalSkillExists(name string) bool {
	_, err := os.Stat(filepath.Join(d.canonicalSkillRoot(), name))
	return err == nil
}

// renameSkillDocument rewrites the name a skill document declares, so the copy a
// rename stored under a free folder is still the skill of that name.
func renameSkillDocument(document, name string) string {
	front, body, err := parseSkillDocument(document)
	if err != nil {
		return document
	}
	upsert := client.SkillUpsert{
		Name:        name,
		Description: front.Description,
		Triggers:    front.Triggers,
		StackTags:   front.StackTags,
		Roles:       front.Roles,
	}
	return renderSkillDocument(upsert, body)
}

// readImportSkillDocument reads the SKILL.md of one candidate. The file is only
// read: an import never writes a source.
func readImportSkillDocument(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > skillplacement.MaxFileBytes {
		return "", fmt.Errorf("%s is larger than a skill document may be", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return string(raw), nil
}

// importableMCPStatus reports whether a candidate may be stored. A source that
// declared a server disabled is imported as a disabled server: the state the
// source named is the state the store holds.
func importableMCPStatus(status capimport.Status) bool {
	return status == capimport.StatusReady || status == capimport.StatusDisabled
}

// importManagedServer turns one candidate into the server the store holds. The
// raw credentials the scan captured go into the environment and the headers, and
// the capability store moves them into the encrypted store when it writes, so no
// value ever reaches the document. An argument the preview masked and the URL of
// a masked endpoint are restored from the captured raw values, because a masked
// argument is not a value any server can run with.
func importManagedServer(candidate capimport.ImportedMCPServer, id string) ManagedMCPServer {
	preview := candidate.Preview
	env := cloneStringMap(preview.Env)
	for key, value := range candidate.Secrets.Env {
		if env == nil {
			env = map[string]string{}
		}
		env[key] = value
	}
	// A placeholder is not a credential: a key the scan masked and did not
	// capture is left out rather than stored as the mask itself.
	for key, value := range env {
		if value == capimport.MaskedValue {
			delete(env, key)
		}
	}
	headers := cloneStringMap(preview.Headers)
	for key, value := range candidate.Secrets.Headers {
		if headers == nil {
			headers = map[string]string{}
		}
		headers[key] = value
	}
	for key, value := range headers {
		if value == capimport.MaskedValue {
			delete(headers, key)
		}
	}
	return ManagedMCPServer{
		ID:       id,
		Enabled:  preview.Status != capimport.StatusDisabled,
		Command:  preview.Command,
		Args:     importArgs(preview.Args, candidate.Secrets.Args),
		URL:      importURL(preview.URL, candidate.Secrets.URL),
		Env:      env,
		Headers:  headers,
		Scopes:   slices.Clone(preview.Scopes),
		ReadOnly: preview.ReadOnly,
	}
}

// importArgs restores the raw arguments a scan masked. An argument no scan key
// names stays exactly as the preview holds it.
func importArgs(preview []string, secrets map[string]string) []string {
	out := slices.Clone(preview)
	for key, raw := range secrets {
		index, err := strconv.Atoi(key)
		if err != nil || index < 0 || index >= len(out) {
			continue
		}
		out[index] = raw
	}
	return out
}

// importURL restores the raw URL of a masked endpoint, so the store holds the
// endpoint the source named and not a placeholder.
func importURL(preview, raw string) string {
	if strings.TrimSpace(raw) != "" {
		return raw
	}
	return preview
}

// importReadySelections is what an apply without selections stores: every
// candidate that parsed and that no conflict leaves unsettled.
func importReadySelections(report capimport.Report) []client.CapabilityImportSelection {
	blocked := importBlockedNames(report)
	selections := make([]client.CapabilityImportSelection, 0, len(report.MCP.Servers)+len(report.Skills.Skills))
	seenMCP := map[string]bool{}
	for _, server := range report.MCP.Servers {
		name := server.Preview.Name
		if !importableMCPStatus(server.Preview.Status) || blocked[name] || seenMCP[name] {
			continue
		}
		seenMCP[name] = true
		selections = append(selections, client.CapabilityImportSelection{
			Kind:   client.CapabilityImportKindMCP,
			Name:   name,
			Source: server.Preview.Source.Path,
		})
	}
	seenSkill := map[string]bool{}
	for _, skill := range report.Skills.Skills {
		if skill.Status != capimport.StatusReady || blocked[skill.Name] || seenSkill[skill.Name] {
			continue
		}
		seenSkill[skill.Name] = true
		selections = append(selections, client.CapabilityImportSelection{
			Kind:   client.CapabilityImportKindSkill,
			Name:   skill.Name,
			Source: skill.Path,
		})
	}
	return selections
}

// importBlockedNames are the names no apply may settle on its own: two sources
// that declare one server differently, or two skill files that claim one name. A
// duplicate is not one of them, because either copy can be applied as it stands.
func importBlockedNames(report capimport.Report) map[string]bool {
	blocked := map[string]bool{}
	for _, conflict := range report.MCP.Conflicts {
		if conflict.Kind == capimport.ConflictDivergent {
			blocked[conflict.Subject] = true
		}
	}
	for _, conflict := range report.Skills.Conflicts {
		if conflict.Kind == capimport.ConflictNameCollision {
			blocked[conflict.Subject] = true
		}
	}
	return blocked
}

// importSelectionKind words the kind of one selection.
func importSelectionKind(selection client.CapabilityImportSelection) string {
	return strings.ToLower(strings.TrimSpace(selection.Kind))
}

// importStrategy reads the conflict strategy of an apply. An empty one skips.
func importStrategy(onConflict string) (string, error) {
	switch strategy := strings.ToLower(strings.TrimSpace(onConflict)); strategy {
	case "":
		return importOnConflictSkip, nil
	case importOnConflictSkip, importOnConflictRename, importOnConflictOverwrite:
		return strategy, nil
	default:
		return "", invalidParams("onConflict %q: use skip, rename or overwrite", onConflict)
	}
}

// importRoots turns the sources of a request into the roots the importer reads.
// Every path is taken as the caller gave it: the importer never resolves a home
// directory of its own and never reads outside the roots it was handed.
func importRoots(sources []client.CapabilityImportSource) ([]capimport.SourceRoot, error) {
	if len(sources) == 0 {
		return nil, invalidParams("sources is required")
	}
	roots := make([]capimport.SourceRoot, 0, len(sources))
	for i, source := range sources {
		path := strings.TrimSpace(source.Path)
		if path == "" {
			return nil, invalidParams("source %d needs a path", i)
		}
		roots = append(roots, capimport.SourceRoot{
			Path:   path,
			Format: capimport.SourceFormat(strings.TrimSpace(source.Format)),
			Label:  strings.TrimSpace(source.Label),
		})
	}
	return roots, nil
}

// findImportMCPServer looks one MCP candidate up by name and, when the caller
// named a source, by the file it was read from.
func findImportMCPServer(candidates []capimport.ImportedMCPServer, name, source string) (capimport.ImportedMCPServer, bool) {
	for _, candidate := range candidates {
		if candidate.Preview.Name != name {
			continue
		}
		if source != "" && candidate.Preview.Source.Path != source {
			continue
		}
		return candidate, true
	}
	return capimport.ImportedMCPServer{}, false
}

// findImportSkill looks one skill candidate up by name and source.
func findImportSkill(candidates []capimport.SkillCandidate, name, source string) (capimport.SkillCandidate, bool) {
	for _, candidate := range candidates {
		if candidate.Name != name {
			continue
		}
		if source != "" && candidate.Path != source {
			continue
		}
		return candidate, true
	}
	return capimport.SkillCandidate{}, false
}

// importCandidateProblem explains why a candidate cannot be applied.
func importCandidateProblem(status capimport.Status, problem string) string {
	if problem = strings.TrimSpace(problem); problem != "" {
		return problem
	}
	return fmt.Sprintf("the candidate is %s", status)
}

// freeImportName finds the first name beside base that is not taken.
func freeImportName(base string, taken func(string) bool) string {
	for i := 2; i <= 100; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !taken(candidate) {
			return candidate
		}
	}
	return ""
}

// importPreviewResult converts one scan into the answer of
// capability.import.preview. The credentials a scan captured stay in the daemon:
// only the masked preview leaves it.
func importPreviewResult(report capimport.Report) client.CapabilityImportPreviewResult {
	servers := make([]client.CapabilityImportMCPServerCandidate, 0, len(report.MCP.Servers))
	for _, server := range report.MCP.Servers {
		servers = append(servers, client.CapabilityImportMCPServerCandidate{Preview: importMCPServerPreview(server.Preview)})
	}
	skills := make([]client.CapabilityImportSkillCandidate, 0, len(report.Skills.Skills))
	for _, skill := range report.Skills.Skills {
		skills = append(skills, client.CapabilityImportSkillCandidate{
			Name:        skill.Name,
			Description: skill.Description,
			Path:        skill.Path,
			Root:        skill.Root,
			Source:      importSourceRef(skill.Source),
			Status:      string(skill.Status),
			Problem:     skill.Problem,
		})
	}
	return client.CapabilityImportPreviewResult{
		MCP: client.CapabilityImportMCPResult{
			Servers:        servers,
			Conflicts:      importConflicts(report.MCP.Conflicts),
			SourcesScanned: report.MCP.SourcesScanned,
		},
		Skills: client.CapabilityImportSkillResult{
			Skills:         skills,
			Conflicts:      importConflicts(report.Skills.Conflicts),
			Skipped:        report.Skills.Skipped,
			RootsScanned:   report.Skills.RootsScanned,
			EntriesVisited: report.Skills.EntriesVisited,
			Truncated:      report.Skills.Truncated,
		},
	}
}

// importMCPServerPreview converts one masked candidate for the wire.
func importMCPServerPreview(preview capimport.MCPServerPreview) client.CapabilityImportMCPServer {
	return client.CapabilityImportMCPServer{
		Name:              preview.Name,
		Command:           preview.Command,
		Args:              slices.Clone(preview.Args),
		URL:               preview.URL,
		Env:               cloneStringMap(preview.Env),
		Headers:           cloneStringMap(preview.Headers),
		Scopes:            slices.Clone(preview.Scopes),
		ReadOnly:          preview.ReadOnly,
		SecretEnvKeys:     slices.Clone(preview.SecretEnvKeys),
		SecretHeaderKeys:  slices.Clone(preview.SecretHeaderKeys),
		SecretArgIndexes:  slices.Clone(preview.SecretArgIndexes),
		SecretURL:         preview.SecretURL,
		BearerTokenEnvVar: preview.BearerTokenEnvVar,
		Source:            importSourceRef(preview.Source),
		Status:            string(preview.Status),
		Problem:           preview.Problem,
	}
}

// importSourceRef converts where one candidate came from.
func importSourceRef(ref capimport.SourceRef) client.CapabilityImportSourceRef {
	return client.CapabilityImportSourceRef{
		Format:  string(ref.Format),
		Path:    ref.Path,
		Label:   ref.Label,
		Pointer: ref.Pointer,
	}
}

// importConflicts converts the disagreements of one scan for the wire.
func importConflicts(conflicts []capimport.Conflict) []client.CapabilityImportConflict {
	if len(conflicts) == 0 {
		return nil
	}
	out := make([]client.CapabilityImportConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		sources := make([]client.CapabilityImportSourceRef, 0, len(conflict.Sources))
		for _, source := range conflict.Sources {
			sources = append(sources, importSourceRef(source))
		}
		out = append(out, client.CapabilityImportConflict{
			Kind:    string(conflict.Kind),
			Subject: conflict.Subject,
			Detail:  conflict.Detail,
			Sources: sources,
		})
	}
	return out
}

// cloneStringMap copies one string map, or returns nil for an empty one.
func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
