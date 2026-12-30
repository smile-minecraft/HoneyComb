package gateway

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The companion web bundle is the static build of the mobile companion: the
// index.html a phone opens, the wasm_exec.js that loads the module and the
// module itself. Serving it from the gateway keeps it on the origin the API and
// the event stream already are, so the page needs no CORS, no second host and
// no token in a URL.
const (
	// webIndex is the file a request for a directory answers with. A directory
	// without one is not found rather than listed: a bundle that was not built
	// is a missing page, not an index of the directory it was read from.
	webIndex = "index.html"
	// webWasmType is the content type a browser needs before it streams a Web
	// Assembly module. Safari refuses to instantiate one that arrives as
	// application/octet-stream, so the type is set here instead of trusting the
	// mime table of the running system.
	webWasmType = "application/wasm"
	// webReferrerPolicy keeps the address of the daemon out of the Referer of
	// every request the page sends on. The bundle is served by the daemon
	// itself, so the address names a host and a port a phone reached over its
	// private network, and nothing it loads needs to know them.
	webReferrerPolicy = "no-referrer"
	// webContentSecurityPolicy holds the bundle to the origin it was served
	// from. The page is one HTML file, one loader script and one WebAssembly
	// module, so it needs nothing from another host and no inline script:
	// 'wasm-unsafe-eval' is what a browser asks before it may compile the
	// module, and it stays narrower than the 'unsafe-eval' this policy refuses.
	// Inline styles stay allowed because the interface of the companion writes
	// them while it renders. No frame may hold this origin, no base and no
	// plugin may take it over.
	webContentSecurityPolicy = "default-src 'self'; " +
		"script-src 'self' 'wasm-unsafe-eval'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; " +
		"font-src 'self' data:; " +
		"connect-src 'self'; " +
		"worker-src 'self'; " +
		"object-src 'none'; " +
		"base-uri 'none'; " +
		"form-action 'self'; " +
		"frame-ancestors 'none'"
)

// webBundle serves one companion web bundle directory. It never lists a
// directory and never serves a file outside the bundle: the request path is
// resolved against the bundle root, so a name that tries to climb out of it
// resolves to a path inside the bundle that does not exist.
type webBundle struct {
	fsys fs.FS
}

// newWebBundle opens the bundle directory. A directory without an index.html is
// refused, because it holds no page a phone could open.
func newWebBundle(dir string) (*webBundle, error) {
	root := strings.TrimSpace(dir)
	if root == "" {
		return nil, errors.New("gateway: a web directory is required")
	}
	info, err := os.Stat(filepath.Join(root, webIndex))
	if err != nil {
		return nil, fmt.Errorf("gateway: web directory %q holds no %s: %w", root, webIndex, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("gateway: %q in web directory %q is a directory", webIndex, root)
	}
	return &webBundle{fsys: os.DirFS(root)}, nil
}

// ServeHTTP answers one request for a file of the bundle.
func (b *webBundle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	name := webPath(r.URL.Path)
	if name == "" {
		http.NotFound(w, r)
		return
	}
	file, info, served, ok := b.open(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = file.Close() }()
	if strings.EqualFold(path.Ext(served), ".wasm") {
		w.Header().Set("Content-Type", webWasmType)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", webReferrerPolicy)
	w.Header().Set("Content-Security-Policy", webContentSecurityPolicy)
	w.Header().Set("X-Frame-Options", "DENY")
	if path.Base(served) == webIndex {
		// The page names the module of this build by the hash in its file name,
		// so a cached copy would keep loading the build before this one. It is
		// read again on every load; the hashed assets beside it stay cacheable.
		w.Header().Set("Cache-Control", "no-store")
	}
	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		raw, err := io.ReadAll(file)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		seeker = bytes.NewReader(raw)
	}
	http.ServeContent(w, r, name, info.ModTime(), seeker)
}

// webPath turns one request path into a name inside the bundle. The path is
// resolved against the bundle root, so ".." segments cannot climb out of it,
// and a request for the root names the index. It reports an empty name for a
// path that names nothing in the bundle at all.
func webPath(raw string) string {
	cleaned := path.Clean("/" + strings.ReplaceAll(raw, "\\", "/"))
	name := strings.TrimPrefix(cleaned, "/")
	if name == "" || name == "." {
		return webIndex
	}
	if !fs.ValidPath(name) {
		return ""
	}
	return name
}

// open resolves one name to a file of the bundle and reports the name it
// resolved to. A directory answers with its index, and one without an index
// answers nothing: the bundle is never listed.
func (b *webBundle) open(name string) (fs.File, fs.FileInfo, string, bool) {
	file, info, ok := b.openFile(name)
	if !ok {
		return nil, nil, "", false
	}
	if info.IsDir() {
		_ = file.Close()
		index := path.Join(name, webIndex)
		file, info, ok = b.openFile(index)
		if !ok {
			return nil, nil, "", false
		}
		return file, info, index, true
	}
	return file, info, name, true
}

// openFile opens one name of the bundle, directory or file.
func (b *webBundle) openFile(name string) (fs.File, fs.FileInfo, bool) {
	if !fs.ValidPath(name) {
		return nil, nil, false
	}
	file, err := b.fsys.Open(name)
	if err != nil {
		return nil, nil, false
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, false
	}
	return file, info, true
}
