package capimport

import (
	"fmt"
	"sort"
	"strings"
)

// ConflictKind classifies why two imported entries cannot both be applied
// unchanged.
type ConflictKind string

// Conflict kinds.
const (
	// ConflictDuplicate marks a name declared by several sources with an
	// equivalent definition. One entry may be applied; the duplicates are
	// informational.
	ConflictDuplicate ConflictKind = "duplicate"
	// ConflictDivergent marks a name declared with different definitions.
	// Applying both is impossible, so a human has to choose.
	ConflictDivergent ConflictKind = "divergent"
	// ConflictDuplicateSource marks a skill file reached through more than one
	// scan root, for example overlapping roots or a repeated root.
	ConflictDuplicateSource ConflictKind = "duplicate-source"
	// ConflictNameCollision marks two different skill files that declare the
	// same name.
	ConflictNameCollision ConflictKind = "name-collision"
)

// Conflict is one disagreement between imported sources.
type Conflict struct {
	// Kind classifies the conflict.
	Kind ConflictKind `json:"kind"`
	// Subject is the server or skill name the conflict is about.
	Subject string `json:"subject"`
	// Detail explains the conflict in one sentence.
	Detail string `json:"detail"`
	// Sources are the entries that disagree, ordered by path.
	Sources []SourceRef `json:"sources"`
}

// mcpConflicts groups the usable candidates by server name and reports every
// name declared more than once. Two declarations are a duplicate when they
// normalize to the same definition, and divergent when anything that changes
// how the server runs differs: the command, the arguments, the URL, the enabled
// state, or a credential value.
func mcpConflicts(candidates []ImportedMCPServer) []Conflict {
	byName := make(map[string][]ImportedMCPServer)
	order := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Preview.Status == StatusInvalid {
			continue
		}
		name := candidate.Preview.Name
		if _, seen := byName[name]; !seen {
			order = append(order, name)
		}
		byName[name] = append(byName[name], candidate)
	}

	var conflicts []Conflict
	for _, name := range order {
		group := byName[name]
		if len(group) < 2 {
			continue
		}
		sources := make([]SourceRef, 0, len(group))
		for _, candidate := range group {
			sources = append(sources, candidate.Preview.Source)
		}
		sort.SliceStable(sources, func(i, j int) bool {
			if sources[i].Path != sources[j].Path {
				return sources[i].Path < sources[j].Path
			}
			return sources[i].Pointer < sources[j].Pointer
		})

		identical := true
		signature := mcpSignature(group[0])
		for _, candidate := range group[1:] {
			if mcpSignature(candidate) != signature {
				identical = false
				break
			}
		}
		if identical {
			conflicts = append(conflicts, Conflict{
				Kind:    ConflictDuplicate,
				Subject: name,
				Detail:  fmt.Sprintf("declared %d times with the same definition", len(group)),
				Sources: sources,
			})
			continue
		}
		conflicts = append(conflicts, Conflict{
			Kind:    ConflictDivergent,
			Subject: name,
			Detail:  "declared with different definitions: " + describeMCPGroup(group),
			Sources: sources,
		})
	}
	return conflicts
}

// mcpSignature is a canonical description of everything that changes how a
// server would run. It compares the raw credential values, not the masked ones,
// so two sources that store different tokens for the same server are reported
// as divergent. The signature never leaves this package.
func mcpSignature(candidate ImportedMCPServer) string {
	preview := candidate.Preview
	var b strings.Builder
	b.WriteString(preview.Command)
	b.WriteString("\x00")
	b.WriteString(strings.Join(preview.Args, "\x01"))
	b.WriteString("\x00")
	b.WriteString(preview.URL)
	b.WriteString("\x00")
	b.WriteString(string(preview.Status))
	b.WriteString("\x00")
	writeSortedMap(&b, preview.Env)
	b.WriteString("\x00")
	writeSortedMap(&b, preview.Headers)
	b.WriteString("\x00")
	writeSortedMap(&b, candidate.Secrets.Env)
	b.WriteString("\x00")
	writeSortedMap(&b, candidate.Secrets.Headers)
	b.WriteString("\x00")
	writeSortedMap(&b, candidate.Secrets.Args)
	b.WriteString("\x00")
	b.WriteString(candidate.Secrets.URL)
	return b.String()
}

// writeSortedMap writes a key/value map in a stable order so equal maps produce
// equal signatures.
func writeSortedMap(b *strings.Builder, values map[string]string) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(values[key])
		b.WriteString("\x01")
	}
}

// describeMCPGroup renders the endpoint of every member of a divergent group.
func describeMCPGroup(group []ImportedMCPServer) string {
	parts := make([]string, 0, len(group))
	for _, candidate := range group {
		parts = append(parts, describeMCPEndpoint(candidate.Preview))
	}
	return strings.Join(parts, "; ")
}

// describeMCPEndpoint renders the endpoint of one preview. It prints the masked
// preview, never a raw credential: a server whose args or URL hold a token is
// described with the placeholder in its place.
func describeMCPEndpoint(preview MCPServerPreview) string {
	switch {
	case preview.Command != "" && preview.URL != "":
		return fmt.Sprintf("command %q and url %q", preview.Command, preview.URL)
	case preview.URL != "":
		return fmt.Sprintf("url %q", preview.URL)
	case preview.Command != "":
		args := ""
		if len(preview.Args) > 0 {
			args = " " + strings.Join(preview.Args, " ")
		}
		return fmt.Sprintf("command %q%s", preview.Command, args)
	default:
		return "no endpoint"
	}
}
