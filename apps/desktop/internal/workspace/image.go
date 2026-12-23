package workspace

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrImageRefused reports a file a preview does not read as a picture: one that
// is no plain file, or one that is too large.
var ErrImageRefused = errors.New("workspace: not a picture the preview shows")

// ImagePath resolves the address a document of the project gives a picture to
// the slash path of a project file, the way GitHub does: from the folder of the
// document, or from the project root when it starts with a slash. It reports
// false for an address of the network, for one that carries its own data, and
// for one that leaves the project. Nothing is read.
func ImagePath(document, address string) (string, bool) {
	address = strings.TrimSpace(address)
	if document == "" || address == "" || strings.HasPrefix(address, "//") || strings.ContainsAny(address, "\\\x00") {
		return "", false
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Path == "" {
		return "", false
	}
	target := parsed.Path
	if strings.HasPrefix(target, "/") {
		target = strings.TrimLeft(target, "/")
	} else {
		target = path.Join(path.Dir(document), target)
	}
	target = path.Clean(target)
	if target == "." || target == ".." || strings.HasPrefix(target, "../") {
		return "", false
	}
	return target, true
}

// ReadImage reads one picture of the project, of at most limit bytes. A path
// that leaves the project, by its name or through a symbolic link on the way,
// is refused.
func ReadImage(root, rel string, limit int64) ([]byte, error) {
	if _, err := Resolve(root, rel); err != nil {
		return nil, err
	}
	// The folder is opened as a root of its own, so a link that is put in the
	// way after the check above leads nowhere either.
	folder, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	name := filepath.FromSlash(rel)
	info, err := folder.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a file", ErrImageRefused, rel)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrImageRefused, rel, limit)
	}
	file, err := folder.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrImageRefused, rel, limit)
	}
	return data, nil
}
