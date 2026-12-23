package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

// DefaultMaxImageBytes bounds the size of one workspace image read when no
// smaller limit is requested.
const DefaultMaxImageBytes int64 = 10 << 20

// ErrImageRefused reports a file a preview does not read as a picture: one that
// is no plain file, or one that is too large.
var ErrImageRefused = errors.New("workspace: not a picture the preview shows")

// ImageMeta describes a workspace image file without decoding its full pixels.
type ImageMeta struct {
	Path   string
	Bytes  int
	Width  int
	Height int
	Format string
	SVG    bool
}

// IsSVGPath reports whether name has an SVG file extension.
func IsSVGPath(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".svg")
}

// IsImagePath reports whether name has a supported image file extension.
func IsImagePath(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	}
	return false
}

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

// ReadImageInfo reads one workspace image within root up to limit bytes (or
// DefaultMaxImageBytes when limit <= 0) and extracts its basic metadata.
func ReadImageInfo(root, rel string, limit int64) ([]byte, ImageMeta, error) {
	if limit <= 0 {
		limit = DefaultMaxImageBytes
	}
	data, err := ReadImage(root, rel, limit)
	if err != nil {
		return nil, ImageMeta{}, err
	}
	meta := ImageMeta{
		Path:  rel,
		Bytes: len(data),
		SVG:   IsSVGPath(rel),
	}
	if meta.SVG {
		meta.Format = "svg"
		return data, meta, nil
	}
	if cfg, format, cfgErr := image.DecodeConfig(bytes.NewReader(data)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 {
		meta.Width = cfg.Width
		meta.Height = cfg.Height
		meta.Format = format
	}
	return data, meta, nil
}
