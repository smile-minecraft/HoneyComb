package conversation

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"
)

// Attachment preview and card layout dimensions.
const (
	ComposerThumbSide   = 40
	ComposerRemoveSize  = 24
	ComposerFileWidth   = 200
	TranscriptThumbSide = 180
	TranscriptFileWidth = 280
	ImagePreviewSide    = 1600
)

// Attachment MIME type constants aligned with honeycombd.
const (
	MimeBMP  = "image/bmp"
	MimeSVG  = "image/svg+xml"
	MimePDF  = "application/pdf"
	MimeZIP  = "application/zip"
	MimeGZIP = "application/gzip"
	MimeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	MimeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	MimePPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
)

var extMIME = map[string]string{
	".go":        "text/x-go",
	".py":        "text/x-python",
	".js":        "text/javascript",
	".jsx":       "text/javascript",
	".mjs":       "text/javascript",
	".cjs":       "text/javascript",
	".ts":        "text/typescript",
	".tsx":       "text/typescript",
	".rs":        "text/x-rust",
	".java":      "text/x-java",
	".c":         "text/x-c",
	".h":         "text/x-c",
	".cc":        "text/x-c++",
	".cpp":       "text/x-c++",
	".hpp":       "text/x-c++",
	".cs":        "text/x-csharp",
	".rb":        "text/x-ruby",
	".php":       "text/x-php",
	".sh":        "text/x-shellscript",
	".bash":      "text/x-shellscript",
	".zsh":       "text/x-shellscript",
	".swift":     "text/x-swift",
	".kt":        "text/x-kotlin",
	".kts":       "text/x-kotlin",
	".lua":       "text/x-lua",
	".dart":      "text/x-dart",
	".sql":       "application/sql",
	".md":        "text/markdown",
	".markdown":  "text/markdown",
	".txt":       "text/plain",
	".log":       "text/plain",
	".json":      "application/json",
	".yaml":      "text/yaml",
	".yml":       "text/yaml",
	".toml":      "application/toml",
	".xml":       "application/xml",
	".csv":       "text/csv",
	".tsv":       "text/tab-separated-values",
	".html":      "text/html",
	".htm":       "text/html",
	".css":       "text/css",
	".scss":      "text/css",
	".vue":       "text/html",
	".svelte":    "text/html",
	".ini":       "text/plain",
	".cfg":       "text/plain",
	".conf":      "text/plain",
	".env":       "text/plain",
	".gitignore": "text/plain",
}

var hintMIME = map[string]string{
	"text/plain":                "text/plain",
	"text/markdown":             "text/markdown",
	"text/csv":                  "text/csv",
	"text/tab-separated-values": "text/tab-separated-values",
	"text/html":                 "text/html",
	"text/css":                  "text/css",
	"text/yaml":                 "text/yaml",
	"application/yaml":          "text/yaml",
	"application/json":          "application/json",
	"application/xml":           "application/xml",
	"text/xml":                  "application/xml",
	"application/toml":          "application/toml",
	"application/sql":           "application/sql",
	"text/x-go":                 "text/x-go",
	"text/x-python":             "text/x-python",
	"text/javascript":           "text/javascript",
	"text/typescript":           "text/typescript",
	"text/x-shellscript":        "text/x-shellscript",
}

var attachableImageExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// AttachmentMIMEType classifies file bytes the same way honeycombd does: magic
// bytes win over filename, text types check extension, content sniff, hint,
// and finally text/plain. An empty string indicates an unsupported binary type.
func AttachmentMIMEType(name, hint string, data []byte) string {
	if mime := studioparts.ImageMIME(data); mime != "" {
		return mime
	}
	if _, _, ok := BMPSize(data); ok {
		return MimeBMP
	}
	switch {
	case IsPDF(data):
		return MimePDF
	case IsGZIP(data):
		return MimeGZIP
	case IsZIP(data):
		return ZipMIME(data, name)
	}
	if TextBytes(data) {
		if mime, ok := MIMEForExtension(name); ok {
			return mime
		}
		if IsSVG(data) {
			return MimeSVG
		}
		if mime, ok := MIMEForTextContent(data); ok {
			return mime
		}
		if mime, ok := MIMEForHint(hint); ok {
			return mime
		}
		return "text/plain"
	}
	return ""
}

// BMPSize reads width and height from a BMP header without decoding pixels.
func BMPSize(data []byte) (int, int, bool) {
	if len(data) < 26 || data[0] != 'B' || data[1] != 'M' {
		return 0, 0, false
	}
	dib := binary.LittleEndian.Uint32(data[14:18])
	var width, height int
	switch dib {
	case 12:
		if len(data) < 22 {
			return 0, 0, false
		}
		width = int(binary.LittleEndian.Uint16(data[18:20]))
		height = int(binary.LittleEndian.Uint16(data[20:22]))
	case 16, 40, 52, 56, 64, 108, 124:
		width = int(int32(binary.LittleEndian.Uint32(data[18:22])))
		height = int(int32(binary.LittleEndian.Uint32(data[22:26])))
		if height < 0 {
			height = -height
		}
	default:
		return 0, 0, false
	}
	if width <= 0 || height <= 0 {
		return 0, 0, false
	}
	return width, height, true
}

// IsPDF reports whether data begins with a PDF header.
func IsPDF(data []byte) bool {
	return bytes.HasPrefix(data, []byte("%PDF-"))
}

// IsGZIP reports whether data begins with a GZIP header.
func IsGZIP(data []byte) bool {
	return len(data) >= 10 && data[0] == 0x1f && data[1] == 0x8b
}

// IsZIP reports whether data begins with a ZIP magic signature.
func IsZIP(data []byte) bool {
	if len(data) < 4 || data[0] != 'P' || data[1] != 'K' {
		return false
	}
	switch {
	case data[2] == 3 && data[3] == 4:
		return true
	case data[2] == 5 && data[3] == 6:
		return true
	case data[2] == 7 && data[3] == 8:
		return true
	default:
		return false
	}
}

// ZipMIME distinguishes Office Open XML packages from plain ZIP archives.
func ZipMIME(data []byte, name string) string {
	for _, entry := range ZipEntryNames(data, 64) {
		entry = strings.ToLower(strings.ReplaceAll(entry, `\`, "/"))
		switch {
		case strings.HasPrefix(entry, "word/"):
			return MimeDOCX
		case strings.HasPrefix(entry, "xl/"):
			return MimeXLSX
		case strings.HasPrefix(entry, "ppt/"):
			return MimePPTX
		}
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx":
		return MimeDOCX
	case ".xlsx":
		return MimeXLSX
	case ".pptx":
		return MimePPTX
	default:
		return MimeZIP
	}
}

// ZipEntryNames reads up to limit entry names from local ZIP headers without
// decompressing payloads.
func ZipEntryNames(data []byte, limit int) []string {
	names := make([]string, 0, 4)
	offset := 0
	for len(names) < limit && offset+30 <= len(data) {
		if binary.LittleEndian.Uint32(data[offset:offset+4]) != 0x04034b50 {
			break
		}
		flags := binary.LittleEndian.Uint16(data[offset+6 : offset+8])
		compSize := binary.LittleEndian.Uint32(data[offset+18 : offset+22])
		nameLen := int(binary.LittleEndian.Uint16(data[offset+26 : offset+28]))
		extraLen := int(binary.LittleEndian.Uint16(data[offset+28 : offset+30]))
		nameAt := offset + 30
		if nameLen < 0 || nameAt < 0 || nameAt+nameLen > len(data) {
			break
		}
		names = append(names, string(data[nameAt:nameAt+nameLen]))
		step := 30 + nameLen + extraLen
		if flags&0x8 != 0 && compSize == 0 {
			break
		}
		if compSize > uint32(len(data)) {
			break
		}
		step += int(compSize)
		if step <= 0 || offset+step < offset || offset+step > len(data) {
			break
		}
		offset += step
	}
	return names
}

// TextBytes reports whether data is non-empty valid UTF-8 without control bytes.
func TextBytes(data []byte) bool {
	if len(data) == 0 || !utf8.Valid(data) {
		return false
	}
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return false
		}
		if b == 0x7f {
			return false
		}
	}
	return true
}

// IsSVG reports whether data appears to be an SVG document.
func IsSVG(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	sample = bytes.TrimSpace(sample)
	if bytes.HasPrefix(sample, []byte{0xEF, 0xBB, 0xBF}) {
		sample = bytes.TrimSpace(sample[3:])
	}
	lower := strings.ToLower(string(sample))
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
		return false
	}
	if strings.HasPrefix(lower, "<?xml") {
		if end := strings.Index(lower, "?>"); end >= 0 {
			lower = strings.TrimSpace(lower[end+2:])
		}
	}
	return strings.HasPrefix(lower, "<svg")
}

// MIMEForExtension returns the known text MIME type for a filename extension.
func MIMEForExtension(name string) (string, bool) {
	mime, ok := extMIME[strings.ToLower(filepath.Ext(name))]
	return mime, ok
}

// MIMEForHint validates a caller-provided text MIME hint.
func MIMEForHint(hint string) (string, bool) {
	hint = strings.ToLower(strings.TrimSpace(hint))
	if cut := strings.IndexByte(hint, ';'); cut >= 0 {
		hint = strings.TrimSpace(hint[:cut])
	}
	mime, ok := hintMIME[hint]
	return mime, ok
}

// MIMEForTextContent sniffs structured text formats (JSON, HTML, XML).
func MIMEForTextContent(data []byte) (string, bool) {
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte{0xEF, 0xBB, 0xBF}) {
		trimmed = bytes.TrimSpace(trimmed[3:])
	}
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(data) {
		return "application/json", true
	}
	sample := trimmed
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	lower := bytes.ToLower(sample)
	switch {
	case bytes.HasPrefix(lower, []byte("<!doctype html")), bytes.HasPrefix(lower, []byte("<html")):
		return "text/html", true
	case bytes.HasPrefix(lower, []byte("<?xml")):
		return "application/xml", true
	default:
		return "", false
	}
}

// AttachmentKindLabel returns a human-readable type label for an attachment card.
func AttachmentKindLabel(name, mimeType string) string {
	switch mimeType {
	case "image/png":
		return "PNG image"
	case "image/jpeg":
		return "JPEG image"
	case "image/gif":
		return "GIF image"
	case "image/webp":
		return "WebP image"
	case "image/bmp":
		return "BMP image"
	case MimeSVG:
		return "SVG"
	case MimePDF:
		return "PDF"
	case MimeZIP:
		return "ZIP"
	case MimeGZIP:
		return "GZip"
	case MimeDOCX:
		return "Word"
	case MimeXLSX:
		return "Excel"
	case MimePPTX:
		return "PowerPoint"
	case "text/markdown":
		return "Markdown"
	case "text/plain":
		if strings.EqualFold(filepath.Ext(name), ".log") {
			return "Log"
		}
		return "Text"
	case "application/json":
		return "JSON"
	case "text/yaml":
		return "YAML"
	case "application/toml":
		return "TOML"
	case "application/xml":
		return "XML"
	case "text/csv":
		return "CSV"
	case "text/tab-separated-values":
		return "TSV"
	case "text/html":
		return "HTML"
	case "text/css":
		return "CSS"
	case "application/sql":
		return "SQL"
	case "text/x-go":
		return "Go"
	case "text/x-python":
		return "Python"
	case "text/javascript":
		return "JavaScript"
	case "text/typescript":
		return "TypeScript"
	case "text/x-rust":
		return "Rust"
	case "text/x-java":
		return "Java"
	case "text/x-c":
		return "C"
	case "text/x-c++":
		return "C++"
	case "text/x-csharp":
		return "C#"
	case "text/x-ruby":
		return "Ruby"
	case "text/x-php":
		return "PHP"
	case "text/x-shellscript":
		return "Shell"
	case "text/x-swift":
		return "Swift"
	case "text/x-kotlin":
		return "Kotlin"
	case "text/x-lua":
		return "Lua"
	case "text/x-dart":
		return "Dart"
	}
	if ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), "."); ext != "" {
		return strings.ToUpper(ext)
	}
	if mimeType != "" {
		return mimeType
	}
	return "File"
}

// AttachmentIcon picks the vector icon name for an attachment card.
func AttachmentIcon(name, mimeType string) string {
	switch {
	case mimeType == "text/x-shellscript":
		return "terminal"
	case mimeType == "text/html" || mimeType == "text/css" || mimeType == MimeSVG:
		return "browser"
	case strings.HasPrefix(mimeType, "text/") ||
		mimeType == "application/json" || mimeType == "application/xml" ||
		mimeType == "application/toml" || mimeType == "application/sql":
		return "editor"
	}
	return "files"
}

// NamesAnImage reports whether path has a raster image extension that the
// composer previews as a thumbnail.
func NamesAnImage(path string) bool {
	return attachableImageExtensions[strings.ToLower(filepath.Ext(path))]
}

// MessageThumbSize computes transcript thumbnail dimensions preserving aspect
// ratio inside a maxSide box.
func MessageThumbSize(width, height int, maxSide float32) (float32, float32) {
	if maxSide <= 0 {
		maxSide = TranscriptThumbSide
	}
	if width <= 0 || height <= 0 {
		return maxSide / 2, maxSide / 2
	}
	ratio := float32(width) / float32(height)
	if ratio >= 1 {
		return maxSide, maxSide / ratio
	}
	return maxSide * ratio, maxSide
}

// The extensions the attachment dialog groups its filters by. They cover every
// file type the daemon accepts, so the picker never hides one it would take.
var (
	AttachmentImageExtensions    = []string{"png", "jpg", "jpeg", "gif", "webp"}
	attachmentDocumentExtensions = []string{"pdf"}
	attachmentTextExtensions     = []string{"md", "markdown", "txt", "log"}
	attachmentDataExtensions     = []string{"json", "yaml", "yml", "toml", "xml", "csv", "tsv", "ini", "cfg", "conf", "env"}
	attachmentSourceExtensions   = []string{"go", "py", "js", "jsx", "mjs", "cjs", "ts", "tsx", "rs", "java", "c", "h", "cc", "cpp", "hpp", "cs", "rb", "php", "sh", "bash", "zsh", "swift", "kt", "kts", "lua", "dart", "sql", "html", "htm", "css", "scss", "vue", "svelte"}
	attachmentOfficeExtensions   = []string{"docx", "xlsx", "pptx"}
	attachmentArchiveExtensions  = []string{"zip", "gz"}
)

// AttachmentDialogFilters returns the native file picker filter groups for
// message attachments.
func AttachmentDialogFilters() []mygo.FileFilter {
	supported := make([]string, 0, 96)
	supported = append(supported, AttachmentImageExtensions...)
	supported = append(supported, attachmentDocumentExtensions...)
	supported = append(supported, attachmentTextExtensions...)
	supported = append(supported, attachmentDataExtensions...)
	supported = append(supported, attachmentSourceExtensions...)
	supported = append(supported, attachmentOfficeExtensions...)
	supported = append(supported, attachmentArchiveExtensions...)
	return []mygo.FileFilter{
		{Name: "All Supported Files", Extensions: supported},
		{Name: "Images", Extensions: AttachmentImageExtensions},
		{Name: "PDF", Extensions: attachmentDocumentExtensions},
		{Name: "Text and Markdown", Extensions: attachmentTextExtensions},
		{Name: "Data and Config", Extensions: attachmentDataExtensions},
		{Name: "Source Code", Extensions: attachmentSourceExtensions},
		{Name: "Office", Extensions: attachmentOfficeExtensions},
		{Name: "Archives", Extensions: attachmentArchiveExtensions},
		{Name: "All Files", Extensions: []string{"*"}},
	}
}
