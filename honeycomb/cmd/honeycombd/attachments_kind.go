package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// kindOfStoredMIME maps a detected MIME type to the kind the prompt builder
// uses. An unknown type is text only when the daemon already accepted it as
// text; binary document types stay binary so they are not pasted as text.
func kindOfStoredMIME(mime string) string {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return kindImage
	case mime == mimePDF, mime == mimeZIP, mime == mimeGZIP,
		strings.HasPrefix(mime, "application/vnd.openxmlformats-officedocument."):
		return kindBinary
	default:
		return kindText
	}
}

// File kinds a stored attachment can be. The prompt builder uses the same
// names when it chooses an ACP block.
const (
	kindImage  = "image"
	kindText   = "text"
	kindBinary = "binary"
)

const (
	mimeBMP  = "image/bmp"
	mimeSVG  = "image/svg+xml"
	mimePDF  = "application/pdf"
	mimeZIP  = "application/zip"
	mimeGZIP = "application/gzip"
	mimeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
)

// errFileType refuses bytes that match none of the formats a message may carry.
var errFileType = errors.New("this file type is not accepted")

// errAttachmentName refuses a label that is a path, or that is not a file name.
var errAttachmentName = errors.New("an attachment name may not contain a path")

// sniffedFile is what the bytes of one attachment are, independent of the name
// or the MIME hint the caller sent.
type sniffedFile struct {
	mime          string
	kind          string
	width, height int
}

// extMIME maps a file extension to the text type it names. Magic formats are
// not here: a PNG named notes.txt is still a PNG, because the bytes are read
// before this table.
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

// hintMIME is the hint values that may choose a text type when the bytes and
// the extension do not. Anything else, including an image type, is ignored:
// a hint never overrides a format the bytes already settled.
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

// cleanAttachmentName keeps a file name and refuses a path. The daemon never
// opens this string; it is only a label stored beside the bytes. An empty
// name is allowed, because an older client sends an image as bytes alone.
func cleanAttachmentName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if strings.ContainsRune(name, 0) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errAttachmentName
	}
	if len(name) > 255 {
		return "", errors.New("an attachment name is too long")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", errAttachmentName
		}
	}
	return name, nil
}

// sniffAttachment classifies raw bytes. A format with a magic number wins over
// the file name and the MIME hint, so a caller cannot relabel a PNG as text or
// a PDF as an image. Text types use the extension, then a strong content sniff,
// then the hint, then text/plain.
func sniffAttachment(data []byte, name, hint string) (sniffedFile, error) {
	if mime, width, height, err := sniffImage(data); err == nil {
		return sniffedFile{mime: mime, kind: kindImage, width: width, height: height}, nil
	} else if !errors.Is(err, errNotRaster) {
		return sniffedFile{}, err
	}
	if width, height, ok := bmpSize(data); ok {
		return sniffedFile{mime: mimeBMP, kind: kindImage, width: width, height: height}, nil
	}
	switch {
	case isPDF(data):
		return sniffedFile{mime: mimePDF, kind: kindBinary}, nil
	case isGZIP(data):
		return sniffedFile{mime: mimeGZIP, kind: kindBinary}, nil
	case isZIP(data):
		return sniffedFile{mime: zipMIME(data, name), kind: kindBinary}, nil
	}
	if textBytes(data) {
		if mime, ok := mimeForExtension(name); ok {
			return sniffedFile{mime: mime, kind: kindText}, nil
		}
		if isSVG(data) {
			return sniffedFile{mime: mimeSVG, kind: kindImage}, nil
		}
		if mime, ok := mimeForTextContent(data); ok {
			return sniffedFile{mime: mime, kind: kindText}, nil
		}
		if mime, ok := mimeForHint(hint); ok {
			return sniffedFile{mime: mime, kind: kindText}, nil
		}
		return sniffedFile{mime: "text/plain", kind: kindText}, nil
	}
	return sniffedFile{}, errFileType
}

// bmpSize reads a BMP header without decoding the pixels. Only known DIB
// header sizes count, so a text file that happens to start with "BM" is not
// treated as a bitmap.
func bmpSize(data []byte) (int, int, bool) {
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

func isPDF(data []byte) bool {
	return bytes.HasPrefix(data, []byte("%PDF-"))
}

func isGZIP(data []byte) bool {
	return len(data) >= 10 && data[0] == 0x1f && data[1] == 0x8b
}

func isZIP(data []byte) bool {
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

// zipMIME tells a Word, Excel or PowerPoint package from a plain zip by the
// entry names in the local headers. It does not decompress anything, so a
// hostile archive cannot expand inside the daemon. When the scanned window
// has no office prefix, the extension may still name the package, and only
// because the bytes are already a zip.
func zipMIME(data []byte, name string) string {
	for _, entry := range zipEntryNames(data, 64) {
		entry = strings.ToLower(strings.ReplaceAll(entry, `\`, "/"))
		switch {
		case strings.HasPrefix(entry, "word/"):
			return mimeDOCX
		case strings.HasPrefix(entry, "xl/"):
			return mimeXLSX
		case strings.HasPrefix(entry, "ppt/"):
			return mimePPTX
		}
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx":
		return mimeDOCX
	case ".xlsx":
		return mimeXLSX
	case ".pptx":
		return mimePPTX
	default:
		return mimeZIP
	}
}

// zipEntryNames reads file names out of local zip headers and stops once the
// compressed size is unknown or the window runs out. Names are labels for
// type detection only; they are never opened.
func zipEntryNames(data []byte, limit int) []string {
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

func textBytes(data []byte) bool {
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

func isSVG(data []byte) bool {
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

func mimeForExtension(name string) (string, bool) {
	mime, ok := extMIME[strings.ToLower(filepath.Ext(name))]
	return mime, ok
}

func mimeForHint(hint string) (string, bool) {
	hint = strings.ToLower(strings.TrimSpace(hint))
	if cut := strings.IndexByte(hint, ';'); cut >= 0 {
		hint = strings.TrimSpace(hint[:cut])
	}
	mime, ok := hintMIME[hint]
	return mime, ok
}

func mimeForTextContent(data []byte) (string, bool) {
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
