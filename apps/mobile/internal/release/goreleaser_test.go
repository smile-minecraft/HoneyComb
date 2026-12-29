package release_test

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// goreleaserConfigPath is the repository root GoReleaser configuration,
// resolved relative to this package directory.
var goreleaserConfigPath = filepath.Join("..", "..", "..", "..", ".goreleaser.yaml")

// cgoDisabled is the build environment entry every artifact must carry.
const cgoDisabled = "CGO_ENABLED=0"

// platform is one released operating system and architecture pair.
type platform struct {
	goos   string
	goarch string
}

// buildTarget is the parsed subset of one GoReleaser build entry.
type buildTarget struct {
	id      string
	dir     string
	main    string
	binary  string
	env     []string
	goos    []string
	goarch  []string
	ignores []platform
}

// platforms expands the build matrix after its ignore rules.
func (b buildTarget) platforms() []string {
	var out []string
	for _, goos := range b.goos {
		for _, goarch := range b.goarch {
			if slices.Contains(b.ignores, platform{goos: goos, goarch: goarch}) {
				continue
			}
			out = append(out, goos+"/"+goarch)
		}
	}
	sort.Strings(out)
	return out
}

// readConfig returns the lines of the repository GoReleaser configuration.
func readConfig(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(goreleaserConfigPath)
	if err != nil {
		t.Fatalf("read .goreleaser.yaml: %v", err)
	}
	return strings.Split(string(raw), "\n")
}

// sectionEntries returns the trimmed lines of every list entry in one top level
// section, for example "builds" or "archives".
func sectionEntries(t *testing.T, lines []string, section string) [][]string {
	t.Helper()
	start := -1
	for i, line := range lines {
		if line == section+":" {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf(".goreleaser.yaml has no %s section", section)
	}
	var entries [][]string
	var current []string
	for _, line := range lines[start+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			break
		}
		if strings.HasPrefix(line, "  - ") {
			if current != nil {
				entries = append(entries, current)
			}
			current = []string{strings.TrimSpace(strings.TrimPrefix(line, "  - "))}
			continue
		}
		if current != nil {
			current = append(current, trimmed)
		}
	}
	if current != nil {
		entries = append(entries, current)
	}
	return entries
}

// parseBuild parses one build entry.
func parseBuild(t *testing.T, lines []string) buildTarget {
	t.Helper()
	var build buildTarget
	section := ""
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line, "- "); ok {
			value = strings.TrimSpace(value)
			switch section {
			case "env":
				build.env = append(build.env, value)
			case "goos":
				build.goos = append(build.goos, value)
			case "goarch":
				build.goarch = append(build.goarch, value)
			case "ignore":
				ignore := platform{}
				if rest, ok := strings.CutPrefix(value, "goos:"); ok {
					ignore.goos = strings.TrimSpace(rest)
				}
				build.ignores = append(build.ignores, ignore)
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("unexpected build line %q", line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if section == "ignore" && key == "goarch" && len(build.ignores) > 0 {
			build.ignores[len(build.ignores)-1].goarch = value
			continue
		}
		switch key {
		case "id":
			build.id = value
			section = ""
		case "dir":
			build.dir = value
			section = ""
		case "main":
			build.main = value
			section = ""
		case "binary":
			build.binary = value
			section = ""
		case "env", "goos", "goarch", "ignore":
			section = key
		default:
			if section == "ignore" && key == "goarch" && len(build.ignores) > 0 {
				build.ignores[len(build.ignores)-1].goarch = value
				continue
			}
			section = ""
		}
	}
	return build
}

// TestGoReleaserShipsEightIndependentBinaries asserts that every workspace
// module still builds its own static artifact from its own module directory.
func TestGoReleaserShipsEightIndependentBinaries(t *testing.T) {
	want := map[string]struct {
		dir    string
		main   string
		binary string
	}{
		"hivework":            {dir: "hivework", main: "./cmd/hivework", binary: "hivework"},
		"workbee":             {dir: "workbee", main: "./cmd/workbee", binary: "workbee"},
		"honeycombd":          {dir: "honeycomb", main: "./cmd/honeycombd", binary: "honeycombd"},
		"hc":                  {dir: "honeycomb", main: "./cmd/hc", binary: "hc"},
		"honeycomb-desktop":   {dir: "apps/desktop", main: "./cmd/honeycomb-desktop", binary: "honeycomb-desktop"},
		"honeycomb-studio":    {dir: "apps/desktop", main: "./cmd/honeycomb-studio", binary: "honeycomb-studio"},
		"honeycomb-mobile":    {dir: "apps/mobile", main: "./cmd/honeycomb-mobile", binary: "honeycomb-mobile"},
		"honeycomb-companion": {dir: "apps/mobile", main: "./cmd/honeycomb-companion", binary: "honeycomb-companion"},
	}

	entries := sectionEntries(t, readConfig(t), "builds")
	if len(entries) != len(want) {
		t.Fatalf("builds = %d entries, want %d", len(entries), len(want))
	}
	seen := make(map[string]bool, len(want))
	for i, entry := range entries {
		build := parseBuild(t, entry)
		target, ok := want[build.id]
		if !ok {
			t.Errorf("builds[%d] has unexpected id %q", i, build.id)
			continue
		}
		if seen[build.id] {
			t.Errorf("build %q is listed twice", build.id)
		}
		seen[build.id] = true
		if build.dir != target.dir {
			t.Errorf("build %q dir = %q, want %q", build.id, build.dir, target.dir)
		}
		if build.main != target.main {
			t.Errorf("build %q main = %q, want %q", build.id, build.main, target.main)
		}
		if build.binary != target.binary {
			t.Errorf("build %q binary = %q, want %q", build.id, build.binary, target.binary)
		}
	}
	for id := range want {
		if !seen[id] {
			t.Errorf("build target %q is missing", id)
		}
	}
}

// TestGoReleaserBuildsAreStaticAndCrossPlatform asserts that every artifact is
// built without cgo for exactly the three supported release platforms.
func TestGoReleaserBuildsAreStaticAndCrossPlatform(t *testing.T) {
	wantPlatforms := []string{"darwin/arm64", "linux/amd64", "windows/amd64"}
	entries := sectionEntries(t, readConfig(t), "builds")
	if len(entries) == 0 {
		t.Fatal(".goreleaser.yaml has no build entries")
	}
	for _, entry := range entries {
		build := parseBuild(t, entry)
		if !slices.Contains(build.env, cgoDisabled) {
			t.Errorf("build %q does not set %s: env = %v", build.id, cgoDisabled, build.env)
		}
		for _, value := range build.env {
			if strings.HasPrefix(value, "CGO_ENABLED=") && value != cgoDisabled {
				t.Errorf("build %q enables cgo: %q", build.id, value)
			}
		}
		got := build.platforms()
		if !slices.Equal(got, wantPlatforms) {
			t.Errorf("build %q platforms = %v, want %v", build.id, got, wantPlatforms)
		}
	}
}

// archiveIDs returns the build ids covered by one archive entry.
func archiveIDs(entry []string) []string {
	var ids []string
	for _, line := range entry {
		value, ok := strings.CutPrefix(line, "- ")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if rest, ok := strings.CutPrefix(value, "id:"); ok {
			value = strings.TrimSpace(rest)
		} else if strings.ContainsAny(value, ":{}") {
			continue
		}
		ids = append(ids, value)
	}
	return ids
}

// TestGoReleaserArchivesAndChecksums asserts that every build is archived under
// its own id and that the release publishes a sha256 checksum manifest.
func TestGoReleaserArchivesAndChecksums(t *testing.T) {
	lines := readConfig(t)
	builds := make(map[string]bool)
	for _, entry := range sectionEntries(t, lines, "builds") {
		builds[parseBuild(t, entry).id] = true
	}
	archives := sectionEntries(t, lines, "archives")
	if len(archives) != len(builds) {
		t.Fatalf("archives = %d entries, want %d", len(archives), len(builds))
	}
	archived := make(map[string]bool, len(archives))
	for _, entry := range archives {
		joined := strings.Join(entry, "\n")
		if !strings.Contains(joined, "name_template:") {
			t.Errorf("archive %q has no name template", entry[0])
		}
		if !strings.Contains(joined, "wrap_in_directory: true") {
			t.Errorf("archive %q does not set wrap_in_directory: true", entry[0])
		}
		for _, id := range archiveIDs(entry) {
			archived[id] = true
		}
	}
	for id := range builds {
		if !archived[id] {
			t.Errorf("build %q has no archive entry", id)
		}
	}

	if !slices.Contains(lines, "checksum:") {
		t.Fatal(".goreleaser.yaml has no top-level checksum section")
	}
	if slices.Contains(lines, "checksums:") {
		t.Error(".goreleaser.yaml uses invalid plural checksums section")
	}
	body := strings.Join(lines, "\n")
	if !strings.Contains(body, "algorithm: sha256") {
		t.Error("checksum does not use sha256")
	}
	if !slices.Contains(lines, "version: 2") {
		t.Error(".goreleaser.yaml is not pinned to GoReleaser config version 2")
	}
	if !slices.Contains(lines, "snapshot:") {
		t.Error(".goreleaser.yaml has no snapshot section")
	}
	if !slices.Contains(lines, "release:") {
		t.Error(".goreleaser.yaml has no release section")
	}
}
