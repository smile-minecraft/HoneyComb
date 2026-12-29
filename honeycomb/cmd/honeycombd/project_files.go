package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The limits of a project listing and of one file read. A paired device asks
// for a part of a project and never for the disk it sits on: every limit has a
// default and a ceiling no call can raise.
const (
	// projectFilesDefaultEntries is how many entries a listing answers with
	// when the call names no limit.
	projectFilesDefaultEntries = 1000
	// projectFilesMaxEntries caps what a listing may ask for.
	projectFilesMaxEntries = 4000
	// projectFilesDefaultDepth is how deep a listing walks when the call names
	// no depth.
	projectFilesDefaultDepth = 8
	// projectFilesMaxDepth caps how deep a listing may walk.
	projectFilesMaxDepth = 10
	// projectFileDefaultBytes is how much of a file a read returns when the
	// call names no limit.
	projectFileDefaultBytes = 256 << 10
	// projectFileMaxBytes caps how much of a file a read returns at all.
	projectFileMaxBytes = 512 << 10
)

// projectFilesSkipped names the folders and files a listing never enters: the
// tool state and the build output of a project, which are nobody's business on
// a phone and can be enormous.
var projectFilesSkipped = map[string]bool{
	".git":         true,
	"node_modules": true,
	".honeycomb":   true,
	".smilework":   true,
	".workbee":     true,
	".ultrawork":   true,
	".project-doc": true,
	"dist":         true,
	"build":        true,
	".idea":        true,
	".vscode":      true,
	".DS_Store":    true,
	"__pycache__":  true,
	"target":       true,
}

// projectFileReadBlocked names the folders a single read never enters, even
// when a path reaches one of them without a listing: the repository metadata
// and the state of the tools of this computer.
var projectFileReadBlocked = map[string]bool{
	".git":         true,
	".honeycomb":   true,
	".smilework":   true,
	".workbee":     true,
	".ultrawork":   true,
	".project-doc": true,
}

// projectReadRoot is the folder a listing or a read answers from, resolved by
// this daemon and never by the caller.
type projectReadRoot struct {
	// dir is the folder of this computer the call reads. It never travels back
	// to the caller of the gateway.
	dir string
	// real is dir with the links of its own path resolved, which is what a read
	// is checked against.
	real string
	// projectID names the registered project the read belongs to. A session of a
	// project answers with the project of that session.
	projectID string
	// sessionID names the session the read belongs to, empty when the call named
	// a project.
	sessionID string
}

// handleProjectFiles answers project.files: the files and folders of a
// registered project, or of one session of it. Every path of the answer is
// relative to the folder the daemon resolved, so a paired device reads the
// shape of a project without ever learning where it sits on this computer.
func (d *Daemon) handleProjectFiles(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.ProjectFilesParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	root, err := d.projectReadRoot(ctx, p.ProjectID, p.SessionID)
	if err != nil {
		return nil, err
	}
	tree := &projectTree{
		maxEntries: boundedLimit(p.MaxEntries, projectFilesDefaultEntries, projectFilesMaxEntries),
		maxDepth:   boundedLimit(p.MaxDepth, projectFilesDefaultDepth, projectFilesMaxDepth),
	}
	tree.walk(root.real, "", 1)
	entries := tree.entries
	if entries == nil {
		entries = []client.ProjectFileEntry{}
	}
	return client.ProjectFilesResult{
		ProjectID: root.projectID,
		SessionID: root.sessionID,
		Entries:   entries,
		Truncated: tree.truncated,
	}, nil
}

// handleProjectFileRead answers project.file.read: the text of one file of a
// registered project or of one session of it. A file that is not text comes
// back with Binary set and no content at all, and a file larger than the limit
// comes back cut at a character boundary.
func (d *Daemon) handleProjectFileRead(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.ProjectFileReadParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	root, err := d.projectReadRoot(ctx, p.ProjectID, p.SessionID)
	if err != nil {
		return nil, err
	}
	rel, err := projectFileRelPath(p.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(filepath.Join(root.real, filepath.FromSlash(rel)))
	if err != nil {
		return nil, notFound("%q is not a file of this project", rel)
	}
	if info.IsDir() {
		return nil, invalidParams("%q is a folder", rel)
	}
	// A link inside the folder can point out of it, and so can a link above the
	// file: the read follows both and then checks where it landed.
	real, err := filepath.EvalSymlinks(filepath.Join(root.real, filepath.FromSlash(rel)))
	if err != nil {
		return nil, notFound("%q is not a file of this project", rel)
	}
	inside, err := filepath.Rel(root.real, real)
	if err != nil || inside == "." || inside == ".." ||
		strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return nil, invalidParams("%q leaves the folder of this project", rel)
	}
	if err := projectFileBlockedSegment(filepath.ToSlash(inside)); err != nil {
		return nil, err
	}
	stat, err := os.Stat(real)
	if err != nil {
		return nil, notFound("%q is not a file of this project", rel)
	}
	if !stat.Mode().IsRegular() {
		return nil, invalidParams("%q is not a regular file", rel)
	}
	out := client.ProjectFileContent{
		ProjectID: root.projectID,
		SessionID: root.sessionID,
		Path:      rel,
		Size:      stat.Size(),
	}
	limit := boundedLimit(p.MaxBytes, projectFileDefaultBytes, projectFileMaxBytes)
	handle, err := os.Open(real)
	if err != nil {
		return nil, refused(fmt.Errorf("%q can not be read", rel))
	}
	defer handle.Close()
	raw, err := io.ReadAll(io.LimitReader(handle, int64(limit)+1))
	if err != nil {
		return nil, refused(fmt.Errorf("%q can not be read", rel))
	}
	if len(raw) > limit {
		out.Truncated = true
		raw = raw[:limit]
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		out.Binary = true
		return out, nil
	}
	if out.Truncated {
		// A limit that lands inside a character must not turn a text file into
		// a binary one.
		raw = trimPartialRune(raw)
	}
	if !utf8.Valid(raw) {
		out.Binary = true
		return out, nil
	}
	out.Content = string(raw)
	return out, nil
}

// projectReadRoot resolves the project or the session a read names to the
// folder it answers from. Exactly one of them is named, it belongs to this
// computer, and no path of the caller takes part in the decision.
func (d *Daemon) projectReadRoot(ctx context.Context, projectID, sessionID string) (projectReadRoot, error) {
	projectID = strings.TrimSpace(projectID)
	sessionID = strings.TrimSpace(sessionID)
	switch {
	case projectID == "" && sessionID == "":
		return projectReadRoot{}, invalidParams("projectId or sessionId is required")
	case projectID != "" && sessionID != "":
		return projectReadRoot{}, invalidParams("projectId and sessionId cannot both say what to read")
	}
	root := projectReadRoot{projectID: projectID, sessionID: sessionID}
	if sessionID != "" {
		// The folder of a session is the working copy it owns or shares, or the
		// project folder of a session without one.
		dir, err := d.sessionTerminalDir(sessionID)
		if err != nil {
			return projectReadRoot{}, err
		}
		root.dir = dir
		root.projectID = d.sessionProject(sessionID)
	} else {
		dir, err := d.registeredProjectDir(ctx, projectID)
		if err != nil {
			return projectReadRoot{}, err
		}
		root.dir = dir
	}
	what := fmt.Sprintf("project %q", root.projectID)
	if root.sessionID != "" {
		what = fmt.Sprintf("session %q", root.sessionID)
	}
	real, err := filepath.EvalSymlinks(root.dir)
	if err != nil {
		return projectReadRoot{}, refused(fmt.Errorf("the folder of %s is gone", what))
	}
	stat, err := os.Stat(real)
	if err != nil || !stat.IsDir() {
		return projectReadRoot{}, refused(fmt.Errorf("the folder of %s is gone", what))
	}
	root.real = real
	return root, nil
}

// registeredProjectDir reports the folder of one registered project. A project
// this daemon has not registered has no folder a caller may read, so the answer
// is not-found and never a path the caller guessed.
func (d *Daemon) registeredProjectDir(ctx context.Context, projectID string) (string, error) {
	hive, err := d.engine()
	if err != nil {
		return "", err
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return "", internalError(err)
	}
	for _, project := range projects {
		if project.ID != projectID {
			continue
		}
		dir := strings.TrimSpace(project.RootPath)
		if dir == "" {
			return "", refused(fmt.Errorf("project %q has no folder on this computer", projectID))
		}
		return dir, nil
	}
	return "", notFound("project %q is registered on no computer of this daemon", projectID)
}

// projectTree is one walk of the folder of a project.
type projectTree struct {
	maxEntries int
	maxDepth   int
	entries    []client.ProjectFileEntry
	truncated  bool
}

// walk lists one folder of the tree and then the folders inside it, so the
// answer names folders before the files of the same level and every level in
// name order. A link is never followed and never listed: it can point anywhere.
func (t *projectTree) walk(dir, prefix string, depth int) {
	if t.truncated || depth > t.maxDepth {
		return
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var folders, files []os.DirEntry
	for _, item := range items {
		if projectFilesSkipped[item.Name()] {
			continue
		}
		typ := item.Type()
		switch {
		case typ&os.ModeSymlink != 0:
		case typ.IsDir():
			folders = append(folders, item)
		case typ.IsRegular():
			files = append(files, item)
		}
	}
	for _, item := range folders {
		if !t.add(item, prefix, true) {
			return
		}
		t.walk(filepath.Join(dir, item.Name()), path.Join(prefix, item.Name()), depth+1)
	}
	for _, item := range files {
		if !t.add(item, prefix, false) {
			return
		}
	}
}

// add records one entry of the tree, or stops the walk at the entry cap.
func (t *projectTree) add(item os.DirEntry, prefix string, dir bool) bool {
	if len(t.entries) >= t.maxEntries {
		t.truncated = true
		return false
	}
	entry := client.ProjectFileEntry{Path: path.Join(prefix, item.Name()), Dir: dir}
	if !dir {
		if info, err := item.Info(); err == nil {
			entry.Size = info.Size()
		}
	}
	t.entries = append(t.entries, entry)
	return true
}

// projectFileRelPath checks the path of a read and returns it in the shape the
// daemon joins onto the folder of a project. A path names a file below that
// folder and nothing else: no absolute path, no drive prefix, no "..", no NUL
// byte and no folder a read never enters.
func projectFileRelPath(raw string) (string, error) {
	if raw == "" {
		return "", invalidParams("path is required")
	}
	if strings.ContainsRune(raw, 0) {
		return "", invalidParams("path carries a NUL byte")
	}
	if strings.HasPrefix(raw, "/") {
		return "", invalidParams("path must be relative to the project")
	}
	if strings.Contains(raw, `\`) {
		return "", invalidParams("path must name a file with forward slashes")
	}
	if hasDrivePrefix(raw) {
		return "", invalidParams("path must be relative to the project")
	}
	var segments []string
	for _, segment := range strings.Split(raw, "/") {
		switch segment {
		case "", ".":
			continue
		case "..":
			return "", invalidParams("path must not leave the project")
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return "", invalidParams("path is required")
	}
	rel := strings.Join(segments, "/")
	if err := projectFileBlockedSegment(rel); err != nil {
		return "", err
	}
	return rel, nil
}

// projectFileBlockedSegment refuses a path that names one of the folders a read
// never enters.
func projectFileBlockedSegment(rel string) error {
	for _, segment := range strings.Split(rel, "/") {
		if projectFileReadBlocked[segment] {
			return invalidParams("%q is not a file a device may read", rel)
		}
	}
	return nil
}

// hasDrivePrefix reports a path that names a drive of a Windows computer.
func hasDrivePrefix(name string) bool {
	if len(name) < 2 || name[1] != ':' {
		return false
	}
	first := name[0]
	return (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
}

// boundedLimit applies the default and the ceiling of one limit of a read.
func boundedLimit(value, fallback, ceiling int) int {
	if value <= 0 {
		return fallback
	}
	if value > ceiling {
		return ceiling
	}
	return value
}

// trimPartialRune drops the character a byte limit cut in half, so a limit that
// lands inside a long character never turns text into a binary file.
func trimPartialRune(raw []byte) []byte {
	for i := len(raw) - 1; i >= 0 && i >= len(raw)-utf8.UTFMax; i-- {
		if !utf8.RuneStart(raw[i]) {
			continue
		}
		if _, size := utf8.DecodeRune(raw[i:]); size == 1 && raw[i] >= utf8.RuneSelf {
			return raw[:i]
		}
		break
	}
	return raw
}
