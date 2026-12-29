package main

// Materialisation of the builtin skills.
//
// The capability broker compiles a few skills into its binary. An agent that
// works through the MCP bridge reads them from that catalog, but an agent of an
// isolated account also looks for skills in its own skills folder, which is a
// plain folder of markdown files. A builtin therefore reaches such an account
// only once it is a file on disk that a placement can link or copy.
//
// This file writes that file. The builtin skills are materialised below
// <DataDir>/state/builtin-skills and nowhere else: the canonical store under
// <DataDir>/skills holds the skills of the person at this computer, a builtin
// must never appear to be one of them, and nothing here ever reads or writes a
// folder of the home directory of a person.
//
// A builtin is the last resort of the catalog: a skill of the same name on disk
// replaces it. The materialisation keeps that rule on disk as well, by never
// leaving a document behind for a name a disk skill already answers.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
)

const (
	// builtinSkillsDirName is the folder below <DataDir>/state that holds the
	// materialised builtin skills.
	builtinSkillsDirName = "builtin-skills"
	// builtinSkillFileName is the document every skill package holds.
	builtinSkillFileName = "SKILL.md"
	// builtinSkillFileMode leaves a materialised builtin readable and not
	// writable: an agent of an account reads it and never edits the copy this
	// daemon hands out.
	builtinSkillFileMode = 0o444
	// builtinSkillDirMode is the mode of the folders of the builtin skills. A
	// folder stays writable, or the daemon could not replace the document of a
	// builtin that changed.
	builtinSkillDirMode = 0o755
	// builtinSkillWritableMode is the mode an existing document is opened up to
	// before it is replaced, and the one a sweep restores on its way out.
	builtinSkillWritableMode = 0o644
	// builtinSkillTempPattern names the staging document of an atomic write. It
	// is written beside its target so the rename stays inside one filesystem,
	// and its suffix keeps it out of every skill scan.
	builtinSkillTempPattern = builtinSkillFileName + ".tmp-*"
)

// builtinSkillsDir is the folder a data directory keeps its materialised builtin
// skills in. It sits below state/, beside the placement receipts, and never
// inside the canonical store.
func builtinSkillsDir(dataDir string) string {
	return filepath.Join(dataDir, "state", builtinSkillsDirName)
}

// builtinSkillsRoot resolves the folder a data directory materialises builtin
// skills into. It refuses an empty data directory, so a misconfigured daemon can
// never write relative to the working directory of the process.
func builtinSkillsRoot(dataDir string) (string, error) {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return "", errors.New("honeycombd: a data directory is required to materialise builtin skills")
	}
	return builtinSkillsDir(trimmed), nil
}

// builtinSkillSpec is one builtin skill rendered to the document an agent reads.
type builtinSkillSpec struct {
	Name    string
	Content []byte
}

// materializeBuiltinSkills writes the builtin skills into the data directory and
// reports the names an isolated account may be projected from.
//
// Every name in diskNames is a skill the person already has on disk, in the
// canonical store or in another source. Disk wins over a builtin: such a name is
// skipped, and a document an earlier run materialised for it is swept, so an
// agent never finds two skills of one name. A builtin that is no longer part of
// the list is swept as well.
//
// The call is repeatable and cheap to repeat: a document whose content did not
// change is left exactly as it is, timestamp included, so only a new or a
// changed builtin costs a write. The returned names are sorted and hold every
// builtin this call left on disk.
func materializeBuiltinSkills(dataDir string, builtins []capbroker.BuiltinSkill, diskNames map[string]bool) ([]string, error) {
	root, err := builtinSkillsRoot(dataDir)
	if err != nil {
		return nil, err
	}
	specs, err := builtinSkillSpecs(builtins)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, builtinSkillDirMode); err != nil {
		return nil, fmt.Errorf("honeycombd: create the builtin skill folder: %w", err)
	}

	available := make([]string, 0, len(specs))
	kept := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if diskNames[spec.Name] {
			// The person has a skill of this name; the builtin must not answer
			// beside it. Whatever an earlier run wrote is swept below.
			continue
		}
		if err := materializeBuiltinSkill(root, spec); err != nil {
			return nil, err
		}
		available = append(available, spec.Name)
		kept[spec.Name] = true
	}
	if err := pruneBuiltinSkills(root, kept); err != nil {
		return nil, err
	}
	sort.Strings(available)
	return available, nil
}

// builtinSkillSource opens the materialised builtin skills as a read-only
// placement source, which is what an isolated account may be projected from. A
// read-only source is never modified and never protected by the placement
// engine, and it is the folder below state/ and not a folder of the home
// directory of a person.
func builtinSkillSource(dataDir string) (*skillplacement.Store, error) {
	root, err := builtinSkillsRoot(dataDir)
	if err != nil {
		return nil, err
	}
	source, err := skillplacement.NewReadOnlySource(root)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: open the builtin skill source: %w", err)
	}
	return source, nil
}

// builtinSkillSpecs validates the builtin skills and renders each of them to the
// document an agent reads. A name that is not a plain identifier is refused
// before anything is written: a name becomes a folder name, and a name like
// ../escape would leave the folder this daemon owns.
func builtinSkillSpecs(builtins []capbroker.BuiltinSkill) ([]builtinSkillSpec, error) {
	seen := make(map[string]bool, len(builtins))
	specs := make([]builtinSkillSpec, 0, len(builtins))
	for _, builtin := range builtins {
		name := strings.TrimSpace(builtin.Name)
		if err := skillplacement.ValidateSkillName(name); err != nil {
			return nil, fmt.Errorf("honeycombd: builtin skill %q can not be materialised: %w", name, err)
		}
		if strings.TrimSpace(builtin.Content) == "" {
			return nil, fmt.Errorf("honeycombd: builtin skill %q has no content", name)
		}
		if seen[name] {
			// The first specification of a name wins, the way the compiler keeps
			// one skill per name.
			continue
		}
		seen[name] = true
		specs = append(specs, builtinSkillSpec{Name: name, Content: []byte(renderBuiltinSkill(builtin))})
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, nil
}

// renderBuiltinSkill turns a builtin skill into the markdown document an agent
// reads: the frontmatter the skill format declares, and the body of the skill.
// The layer of a builtin is left out, because a source folder decides the layer
// of the skills it holds and no skill document declares its own.
func renderBuiltinSkill(builtin capbroker.BuiltinSkill) string {
	var out strings.Builder
	out.WriteString("---\n")
	out.WriteString("name: " + strings.TrimSpace(builtin.Name) + "\n")
	if description := strings.TrimSpace(builtin.Description); description != "" {
		out.WriteString("description: " + yamlScalar(description) + "\n")
	}
	writeYAMLList(&out, "triggers", builtin.Triggers)
	writeYAMLList(&out, "stack_tags", builtin.StackTags)
	writeYAMLList(&out, "roles", builtin.Roles)
	out.WriteString("---\n\n")
	out.WriteString(strings.TrimSpace(builtin.Content))
	out.WriteString("\n")
	return out.String()
}

// writeYAMLList writes one list of the frontmatter. A list the builtin does not
// declare is left out entirely rather than written empty.
func writeYAMLList(out *strings.Builder, key string, values []string) {
	items := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			items = append(items, yamlScalar(trimmed))
		}
	}
	if len(items) == 0 {
		return
	}
	out.WriteString(key + ":\n")
	for _, item := range items {
		out.WriteString("  - " + item + "\n")
	}
}

// yamlScalar quotes a value so a reader of the frontmatter sees exactly the text
// of the builtin. Every value is quoted: a description of a builtin carries
// colons and commas, which a plain scalar of a YAML document must not.
func yamlScalar(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			out.WriteString("\\\"")
		case '\\':
			out.WriteString("\\\\")
		case '\n':
			out.WriteString("\\n")
		case '\r':
			out.WriteString("\\r")
		case '\t':
			out.WriteString("\\t")
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// materializeBuiltinSkill writes the document of one builtin skill unless the
// document on disk already holds exactly that content.
func materializeBuiltinSkill(root string, spec builtinSkillSpec) error {
	dir := filepath.Join(root, spec.Name)
	if err := os.MkdirAll(dir, builtinSkillDirMode); err != nil {
		return fmt.Errorf("honeycombd: create the folder of builtin skill %q: %w", spec.Name, err)
	}
	path := filepath.Join(dir, builtinSkillFileName)
	current, err := os.ReadFile(path)
	switch {
	case err == nil:
		// One digest of the document on disk against the digest of the builtin
		// is the whole cost of a repeat: an unchanged builtin is never rewritten,
		// so its timestamp stays and a watcher of the folder sees nothing.
		if builtinSkillDigest(current) == builtinSkillDigest(spec.Content) {
			return nil
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return fmt.Errorf("honeycombd: read the document of builtin skill %q: %w", spec.Name, err)
	}
	if err := writeBuiltinSkillFile(dir, path, spec.Content); err != nil {
		return fmt.Errorf("honeycombd: write builtin skill %q: %w", spec.Name, err)
	}
	return nil
}

// writeBuiltinSkillFile replaces the document of one builtin skill atomically:
// the content is staged in the same folder and renamed over the target, so a
// reader sees either the old document or the new one and never a half written
// file. The document is left read-only.
func writeBuiltinSkillFile(dir, path string, content []byte) error {
	// The document of an earlier run is read-only, which is what it is for. It is
	// opened up before the replacement, so the rename finds a target it may
	// replace on every platform.
	if err := os.Chmod(path, builtinSkillWritableMode); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	staged, err := os.CreateTemp(dir, builtinSkillTempPattern)
	if err != nil {
		return err
	}
	stagedPath := staged.Name()
	discard := func() {
		_ = staged.Close()
		_ = os.Remove(stagedPath)
	}
	if _, err := staged.Write(content); err != nil {
		discard()
		return err
	}
	if err := staged.Sync(); err != nil {
		discard()
		return err
	}
	if err := staged.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	if err := os.Chmod(stagedPath, builtinSkillFileMode); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	if err := os.Rename(stagedPath, path); err != nil {
		// A platform that refuses to rename onto an existing document needs the
		// old one gone first. The staged document is complete by now, so the
		// window in which a reader finds neither is as short as it gets.
		if removeErr := os.Remove(path); removeErr == nil || errors.Is(removeErr, fs.ErrNotExist) {
			err = os.Rename(stagedPath, path)
		}
		if err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
	}
	return nil
}

// builtinSkillDigest is the content summary a repeat of the materialisation
// compares against.
func builtinSkillDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// pruneBuiltinSkills sweeps every entry of the builtin folder that no longer
// answers a builtin skill: a builtin that left the binary, a builtin that a
// skill of the same name on disk replaced, and anything an earlier run left. A
// link is removed without being followed, so a sweep can never reach a folder
// outside this data directory.
func pruneBuiltinSkills(root string, kept map[string]bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("honeycombd: read the builtin skill folder: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if kept[name] {
			continue
		}
		if err := removeBuiltinSkillEntry(filepath.Join(root, name), entry); err != nil {
			return err
		}
	}
	return nil
}

// removeBuiltinSkillEntry removes one entry this daemon owns. A read-only
// document blocks its own removal on a platform that protects it, so the tree is
// opened up first.
func removeBuiltinSkillEntry(path string, entry fs.DirEntry) error {
	if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("honeycombd: remove %s: %w", filepath.Base(path), err)
		}
		return nil
	}
	err := filepath.WalkDir(path, func(current string, walked fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if walked.IsDir() || walked.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if chmodErr := os.Chmod(current, builtinSkillWritableMode); chmodErr != nil {
			if errors.Is(chmodErr, fs.ErrNotExist) {
				return nil
			}
			return chmodErr
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("honeycombd: open the builtin skill %s for removal: %w", filepath.Base(path), err)
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("honeycombd: remove the builtin skill %s: %w", filepath.Base(path), err)
	}
	return nil
}
