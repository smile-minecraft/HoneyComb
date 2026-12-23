package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// PreviewKind says how a preview document renders.
type PreviewKind string

const (
	// PreviewMarkdown renders as Markdown.
	PreviewMarkdown PreviewKind = "markdown"
	// PreviewHTML is an HTML page converted to Markdown for native rendering.
	PreviewHTML PreviewKind = "html"
	// PreviewImage is a raster or SVG image rendered natively.
	PreviewImage PreviewKind = "image"
	// PreviewText is plain text shown in a code block.
	PreviewText PreviewKind = "text"
)

// Preview is one document the deck preview renders natively. Markdown holds
// what the native Markdown view shows; for an HTML page it is the page's
// structure (headings, paragraphs, lists, links, code and tables) without
// scripts or styles.
type Preview struct {
	Source string
	// Path is the slash path of the project file the document is, or "" for one
	// from anywhere else. The pictures of the document are found from there.
	Path     string
	Kind     PreviewKind
	Title    string
	Markdown string
	Status   int
	Bytes    int
	Fetched  time.Time
}

// ErrPreviewBlocked reports an address the preview refuses to load: the
// preview only loads loopback pages and files inside the project root.
var ErrPreviewBlocked = errors.New("workspace: preview only loads loopback addresses and project files")

// maxPreviewBytes bounds one preview document.
const maxPreviewBytes = 2 << 20

// PreviewKindFor picks the preview kind from a file name or content type.
func PreviewKindFor(name, contentType string) PreviewKind {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil {
		switch {
		case mediaType == "text/html" || mediaType == "application/xhtml+xml":
			return PreviewHTML
		case mediaType == "text/markdown":
			return PreviewMarkdown
		case strings.HasPrefix(mediaType, "image/"):
			return PreviewImage
		}
	}
	if IsImagePath(name) {
		return PreviewImage
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm", ".xhtml":
		return PreviewHTML
	case ".md", ".markdown", ".mdown":
		return PreviewMarkdown
	}
	return PreviewText
}

// RenderPreview turns a source document into the preview the deck shows.
func RenderPreview(source, name string, kind PreviewKind) Preview {
	preview := Preview{Source: name, Kind: kind, Bytes: len(source)}
	switch kind {
	case PreviewHTML:
		preview.Title, preview.Markdown = HTMLToMarkdown(source)
	case PreviewMarkdown:
		preview.Markdown = source
		preview.Title = firstHeading(source)
	default:
		preview.Markdown = "```\n" + strings.ReplaceAll(source, "```", "` ` `") + "\n```\n"
	}
	if preview.Title == "" {
		preview.Title = filepath.Base(name)
	}
	return preview
}

// firstHeading reports the text of the first Markdown heading.
func firstHeading(source string) string {
	for _, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			return strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		}
	}
	return ""
}

// PreviewFile renders one project file.
func PreviewFile(root, rel string) (Preview, error) {
	text, err := ReadText(root, rel)
	if err != nil {
		return Preview{}, err
	}
	preview := RenderPreview(text, rel, PreviewKindFor(rel, ""))
	preview.Path = rel
	preview.Fetched = time.Now()
	return preview, nil
}

// LoopbackOnly reports whether host is a loopback name or address.
func LoopbackOnly(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Fetch loads a preview address: an http or https page on a loopback host,
// or a file:// path inside root. Anything else is refused.
func Fetch(ctx context.Context, client *http.Client, root, address string) (Preview, error) {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return Preview{}, fmt.Errorf("workspace: preview address: %w", err)
	}
	switch parsed.Scheme {
	case "file":
		if root == "" {
			return Preview{}, ErrPreviewBlocked
		}
		rootAbs, absErr := filepath.Abs(root)
		if absErr != nil {
			return Preview{}, ErrPreviewBlocked
		}
		local, ok := fileURLPath(parsed)
		if !ok {
			return Preview{}, ErrPreviewBlocked
		}
		rel, relErr := filepath.Rel(rootAbs, local)
		if relErr != nil || filepath.IsAbs(rel) || rel == ".." ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return Preview{}, ErrPreviewBlocked
		}
		preview, err := PreviewFile(root, filepath.ToSlash(rel))
		if errors.Is(err, ErrOutsideRoot) {
			return Preview{}, ErrPreviewBlocked
		}
		if err == nil {
			preview.Source = address
		}
		return preview, err
	case "http", "https":
		if !LoopbackOnly(parsed.Hostname()) {
			return Preview{}, ErrPreviewBlocked
		}
	default:
		return Preview{}, ErrPreviewBlocked
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	client = stayOnLoopback(client)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return Preview{}, err
	}
	request.Header.Set("Accept", "text/html, text/markdown, text/plain;q=0.8")
	response, err := client.Do(request)
	if err != nil {
		return Preview{}, fmt.Errorf("workspace: load %s: %w", address, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPreviewBytes))
	if err != nil {
		return Preview{}, fmt.Errorf("workspace: read %s: %w", address, err)
	}
	if !IsText(body) {
		return Preview{}, ErrBinaryFile
	}
	preview := RenderPreview(string(body), parsed.Path, PreviewKindFor(parsed.Path, response.Header.Get("Content-Type")))
	preview.Source = address
	preview.Status = response.StatusCode
	preview.Fetched = time.Now()
	return preview, nil
}

// stayOnLoopback returns a copy of client that follows no redirect away from
// this computer.
func stayOnLoopback(client *http.Client) *http.Client {
	guarded := *client
	follow := client.CheckRedirect
	guarded.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if (request.URL.Scheme != "http" && request.URL.Scheme != "https") || !LoopbackOnly(request.URL.Hostname()) {
			return ErrPreviewBlocked
		}
		if follow != nil {
			return follow(request, via)
		}
		if len(via) >= 10 {
			return errors.New("workspace: the page redirects too often")
		}
		return nil
	}
	return &guarded
}

func isASCIIDriveLetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// fileURLPath turns a file: URL into a host path. A file URL carries a
// slash-separated path, optionally rooted ("file:///C:/...") or naming a UNC
// host ("file://server/share"), and none of those are local Windows paths as
// they stand.
func fileURLPath(parsed *url.URL) (string, bool) {
	if parsed.Opaque != "" {
		return "", false
	}
	p := parsed.Path
	if host := parsed.Host; host != "" && !strings.EqualFold(host, "localhost") {
		if runtime.GOOS == "windows" && len(host) == 2 && host[1] == ':' && isASCIIDriveLetter(host[0]) {
			// "file://C:/dir/file" leaves the drive in the host.
			p = "/" + host + p
		} else {
			p = "//" + host + p
		}
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && isASCIIDriveLetter(p[1]) &&
		p[2] == ':' && (len(p) == 3 || p[3] == '/') {
		p = p[1:]
	}
	local := filepath.FromSlash(p)
	if runtime.GOOS == "windows" && !filepath.IsAbs(local) {
		return "", false
	}
	return local, true
}

// HTMLToMarkdown converts an HTML document into Markdown the native view
// renders: its title, headings, paragraphs, emphasis, links, lists, block
// quotes, code and tables. Scripts, styles and forms are dropped, so a page
// never runs code inside the Studio.
func HTMLToMarkdown(source string) (string, string) {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return "", "```\n" + source + "\n```\n"
	}
	w := &mdWriter{}
	w.walk(doc)
	return strings.TrimSpace(w.title), strings.TrimSpace(collapseBlankLines(w.out.String())) + "\n"
}

// mdWriter accumulates Markdown while walking an HTML tree.
type mdWriter struct {
	out     strings.Builder
	title   string
	lists   []listState
	inPre   bool
	quote   int
	pending bool
}

// listState tracks one open list.
type listState struct {
	ordered bool
	index   int
}

// block starts a new block, separated by a blank line.
func (w *mdWriter) block() {
	w.out.WriteString("\n\n")
	if w.quote > 0 {
		w.out.WriteString(strings.Repeat("> ", w.quote))
	}
}

// text writes inline text, collapsing whitespace outside preformatted text.
func (w *mdWriter) text(s string) {
	if w.inPre {
		w.out.WriteString(s)
		return
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		if s != "" {
			w.pending = true
		}
		return
	}
	if w.pending || (s != "" && (s[0] == ' ' || s[0] == '\n' || s[0] == '\t')) {
		current := w.out.String()
		if current != "" && !strings.HasSuffix(current, " ") && !strings.HasSuffix(current, "\n") && !strings.HasSuffix(current, "> ") {
			w.out.WriteByte(' ')
		}
	}
	w.out.WriteString(escapeMarkdown(strings.Join(fields, " ")))
	last := s[len(s)-1]
	w.pending = last == ' ' || last == '\n' || last == '\t'
}

// raw writes inline Markdown syntax, keeping a pending space before it.
func (w *mdWriter) raw(s string) {
	if w.pending {
		current := w.out.String()
		if current != "" && !strings.HasSuffix(current, " ") && !strings.HasSuffix(current, "\n") {
			w.out.WriteByte(' ')
		}
	}
	w.pending = false
	w.out.WriteString(s)
}

// escapeMarkdown escapes the characters that would start Markdown syntax.
func escapeMarkdown(s string) string {
	replacer := strings.NewReplacer("*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]", "<", "&lt;")
	return replacer.Replace(s)
}

// children walks every child of n.
func (w *mdWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
}

// textOf reports the flattened text of a subtree.
func textOf(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// attr reports one attribute of n.
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// walk converts one node.
func (w *mdWriter) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.DocumentNode:
		w.children(n)
		return
	case html.ElementNode:
	default:
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Iframe, atom.Object, atom.Svg, atom.Form, atom.Button, atom.Input, atom.Select, atom.Textarea:
		return
	case atom.Title:
		w.title = textOf(n)
		return
	case atom.Head:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.DataAtom == atom.Title {
				w.title = textOf(c)
			}
		}
		return
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level := int(n.Data[1] - '0')
		w.block()
		w.out.WriteString(strings.Repeat("#", level) + " " + escapeMarkdown(textOf(n)))
		w.block()
		return
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside, atom.Figure:
		w.block()
		w.children(n)
		w.block()
		return
	case atom.Br:
		w.out.WriteString("  \n")
		return
	case atom.Hr:
		w.block()
		w.out.WriteString("---")
		w.block()
		return
	case atom.Strong, atom.B:
		w.inline("**", n)
		return
	case atom.Em, atom.I:
		w.inline("*", n)
		return
	case atom.Del, atom.S:
		w.inline("~~", n)
		return
	case atom.Code:
		if w.inPre {
			w.children(n)
			return
		}
		w.raw("`" + strings.ReplaceAll(textOf(n), "`", "'") + "`")
		return
	case atom.Pre:
		w.block()
		w.out.WriteString("```\n")
		w.inPre = true
		w.children(n)
		w.inPre = false
		w.out.WriteString("\n```")
		w.block()
		return
	case atom.A:
		label := textOf(n)
		href := attr(n, "href")
		if label == "" {
			label = href
		}
		if href == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "javascript:") {
			w.text(label)
			return
		}
		w.raw("[" + escapeMarkdown(label) + "](" + strings.ReplaceAll(href, " ", "%20") + ")")
		return
	case atom.Img:
		if alt := strings.TrimSpace(attr(n, "alt")); alt != "" {
			w.raw("[image: " + escapeMarkdown(alt) + "]")
		}
		return
	case atom.Ul, atom.Ol:
		w.lists = append(w.lists, listState{ordered: n.DataAtom == atom.Ol})
		w.block()
		w.children(n)
		w.lists = w.lists[:len(w.lists)-1]
		w.block()
		return
	case atom.Li:
		depth := len(w.lists)
		marker := "- "
		if depth > 0 {
			state := &w.lists[depth-1]
			state.index++
			if state.ordered {
				marker = fmt.Sprintf("%d. ", state.index)
			}
		}
		w.out.WriteString("\n" + strings.Repeat("  ", maxInt(0, depth-1)) + marker)
		w.pending = false
		w.children(n)
		return
	case atom.Blockquote:
		w.quote++
		w.block()
		w.children(n)
		w.quote--
		w.block()
		return
	case atom.Table:
		w.table(n)
		return
	}
	w.children(n)
}

// inline wraps the children of n in a Markdown marker.
func (w *mdWriter) inline(marker string, n *html.Node) {
	text := textOf(n)
	if text == "" {
		return
	}
	w.raw(marker + escapeMarkdown(text) + marker)
}

// table converts a table into a GitHub Markdown table.
func (w *mdWriter) table(n *html.Node) {
	var rows [][]string
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode && node.DataAtom == atom.Tr {
			var cells []string
			for c := node.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.DataAtom == atom.Td || c.DataAtom == atom.Th) {
					cells = append(cells, strings.ReplaceAll(escapeMarkdown(textOf(c)), "|", "\\|"))
				}
			}
			if len(cells) > 0 {
				rows = append(rows, cells)
			}
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	if len(rows) == 0 {
		return
	}
	width := 0
	for _, row := range rows {
		width = maxInt(width, len(row))
	}
	w.block()
	for i, row := range rows {
		for len(row) < width {
			row = append(row, "")
		}
		w.out.WriteString("| " + strings.Join(row, " | ") + " |\n")
		if i == 0 {
			w.out.WriteString("|" + strings.Repeat(" --- |", width) + "\n")
		}
	}
	w.block()
}

// collapseBlankLines keeps at most one blank line between blocks.
func collapseBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, " ")
		if strings.TrimSpace(trimmed) == "" || strings.TrimSpace(trimmed) == ">" {
			blank++
			if blank > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		if strings.HasSuffix(line, "  ") {
			out = append(out, line)
		} else {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, "\n")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
