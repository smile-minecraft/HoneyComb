package studio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// The sizes of the previews the window makes of an image and the cards it
// draws for the files a message carries.
const (
	// composerThumbSide is the side of a thumbnail in the composer.
	composerThumbSide = 40
	// composerRemoveSize is the side of the remove button of one of them.
	composerRemoveSize = 24
	// composerFileWidth is the width of the card of one file in the composer,
	// beside its remove button.
	composerFileWidth = 200
	// transcriptThumbSide bounds a thumbnail in the transcript, which keeps
	// the ratio of the image inside a box of that side.
	transcriptThumbSide = 180
	// transcriptFileWidth bounds the card of one file in the transcript.
	transcriptFileWidth = 280
	// imagePreviewSide bounds the image the window shows when a thumbnail is
	// opened.
	imagePreviewSide = 1600
)

// The formats of a stored attachment, named the way the daemon names them so
// the composer, the transcript and the daemon read one file the same way.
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

// composerImage is one attachment the composer holds before its message is
// sent: a picture the window shrinks and previews, or a file it carries as it
// is.
type composerImage struct {
	// ID names this entry while it is prepared in the background, so the answer
	// of the work finds the entry it belongs to and never another one.
	ID int
	// Name is what the person calls the attachment: the file it came from,
	// "Pasted image", or "Image" for one handed back by a failed send.
	Name string
	// MIMEType is the type the bytes hold once they are read. A raster image
	// type marks a thumbnail; every other type is a file card.
	MIMEType string
	// Data are the bytes the daemon receives, nil until they are prepared.
	Data []byte
	// Bitmap is the preview of an image, nil for a file and for an image whose
	// bytes nothing here draws.
	Bitmap *ui.Bitmap
	// Preparing is set while the attachment is read, shrunk and encoded off the
	// main thread. A message is not sent while one of its attachments is still
	// preparing, so a file can neither be lost nor be sent twice.
	Preparing bool
}

// imageSource is one attachment coming into the composer, from a file, a drop,
// the clipboard or a failed send. A file is named by its path and read in the
// background; a paste and a handed back attachment arrive as bytes.
type imageSource struct {
	Name     string
	Path     string
	Data     []byte
	MIMEType string
}

// attachmentPayload is one attachment of a message on its way out, or on its
// way back after a failed send: the name and type the person gave it, and the
// bytes the daemon stores.
type attachmentPayload struct {
	Name     string
	MIMEType string
	Data     []byte
}

// preparedAttachment is what one source became: the bytes the daemon receives,
// the type they hold, the preview of a picture, or the sentence that says why
// the source stayed out.
type preparedAttachment struct {
	Data     []byte
	MIMEType string
	Bitmap   *ui.Bitmap
	Problem  string
}

// imageMIME reads the format of an image from its bytes: neither a file name
// nor a type something claims is believed.
func imageMIME(data []byte) string {
	switch kind := http.DetectContentType(data); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return kind
	}
	return ""
}

// isRasterImageMIME reports whether a type names a picture the window draws as
// a thumbnail and opens in the lightbox. A vector drawing is a file card here:
// it is a document the message carries, not a picture this window paints.
func isRasterImageMIME(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// decodeImage makes a preview of an image at most maxSide on each side. An
// image nothing here can draw has no preview, and nil is what its caller shows
// as text.
func decodeImage(data []byte, maxSide int) *ui.Bitmap {
	bitmap, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		return nil
	}
	return bitmap
}

// humanSize renders a size the way a sentence about a limit says it.
func humanSize(size int) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%d KB", size>>10)
	}
	return fmt.Sprintf("%d bytes", size)
}

// attachImages takes the attachments a person picked, dropped or pasted into
// the composer of the conversation that is open, and answers the sentence that
// says why the batch was not taken: empty when it was. Nothing is sent; the
// attachments wait in the composer.
//
// Only the count of a batch is checked here. What a file weighs is known once
// it is read, shrunk and encoded, which happens off the main thread so that a
// screenshot never stops the window: every attachment shows at once, as a box
// that fills in when it is ready.
func (m *Model) attachImages(sources []imageSource) string {
	return m.attachImagesTo(m.composerSession(), sources)
}

// attachImagesTo takes the attachments into the composer of one session,
// whether or not it is the one on screen. A message that failed hands its
// attachments back to the conversation it was written for, never to another
// one.
func (m *Model) attachImagesTo(sessionID string, sources []imageSource) string {
	if len(m.composerImagesOf(sessionID))+len(sources) > maxComposerAttachments {
		return m.tf("A message carries at most %d attachments.", maxComposerAttachments)
	}
	m.holdImages(sessionID, sources)
	return ""
}

// holdImages puts attachments into the composer of one session and prepares
// them.
func (m *Model) holdImages(sessionID string, sources []imageSource) {
	if len(sources) == 0 {
		return
	}
	held := m.composerImagesOf(sessionID)
	slots := make([]composerImage, 0, len(sources))
	ids := make([]int, 0, len(sources))
	for _, source := range sources {
		id := m.nextComposerImageID()
		slots = append(slots, composerImage{ID: id, Name: source.Name, MIMEType: source.MIMEType, Preparing: true})
		ids = append(ids, id)
	}
	m.setComposerImagesOf(sessionID, append(append([]composerImage(nil), held...), slots...))
	if sessionID == m.composerSession() {
		m.composerNotice.Set("")
		m.refresh()
	}
	for index, source := range sources {
		m.prepareComposerAttachment(sessionID, ids[index], source)
	}
}

// prepareComposerAttachment reads, shrinks, encodes and previews one
// attachment off the main thread, and puts the answer back into the entry it
// belongs to.
func (m *Model) prepareComposerAttachment(sessionID string, id int, source imageSource) {
	m.async(func() func() {
		prepared := prepareAttachment(source)
		return func() { m.applyComposerAttachment(sessionID, id, prepared) }
	})
}

// applyComposerAttachment fills in one prepared attachment, or says why it
// stayed out. An entry the person removed while it was being prepared is gone,
// and the answer of the work is dropped with it: a removed file never comes
// back and never counts twice.
func (m *Model) applyComposerAttachment(sessionID string, id int, prepared preparedAttachment) {
	// The conversation it was chosen in may have got its session meanwhile,
	// and its attachments went along.
	for composer, held := range m.composerImages {
		if slices.ContainsFunc(held, func(entry composerImage) bool { return entry.ID == id }) {
			sessionID = composer
		}
	}
	held := m.composerImagesOf(sessionID)
	index := -1
	for i, entry := range held {
		if entry.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	problem := prepared.Problem
	if problem == "" && len(prepared.Data) > maxComposerAttachmentBytes {
		name := held[index].Name
		if strings.TrimSpace(name) == "" {
			name = m.t("File")
		}
		problem = fmt.Sprintf("%s is %s, and one attachment can be at most %s.",
			name, humanSize(len(prepared.Data)), humanSize(maxComposerAttachmentBytes))
	}
	if problem == "" {
		if total := composerBytesExcept(held, index) + len(prepared.Data); total > maxComposerTotalBytes {
			problem = m.tf("The attachments of one message can take at most %s together.", humanSize(maxComposerTotalBytes))
		}
	}
	var next []composerImage
	if problem != "" {
		next = make([]composerImage, 0, len(held)-1)
		next = append(next, held[:index]...)
		next = append(next, held[index+1:]...)
	} else {
		next = append([]composerImage(nil), held...)
		next[index].Data, next[index].MIMEType = prepared.Data, prepared.MIMEType
		next[index].Bitmap, next[index].Preparing = prepared.Bitmap, false
	}
	m.setComposerImagesOf(sessionID, next)
	if sessionID != m.composerSession() {
		return
	}
	if problem != "" {
		m.composerNotice.Set(problem)
	}
	m.refresh()
}

// composerBytesExcept sums the bytes of the attachments of one list, leaving
// one out.
func composerBytesExcept(images []composerImage, skip int) int {
	total := 0
	for index, image := range images {
		if index == skip {
			continue
		}
		total += len(image.Data)
	}
	return total
}

// prepareAttachment turns one source into what the daemon receives: a picture
// the composer shrinks and previews, or a file it carries as it is with the
// type its bytes and name hold.
func prepareAttachment(source imageSource) preparedAttachment {
	name := strings.TrimSpace(source.Name)
	if name == "" && source.Path != "" {
		name = filepath.Base(source.Path)
	}
	// A file whose name says it is a picture is prepared as one: the picture
	// pipeline shrinks it when it is too big and says why it cannot be used
	// when the bytes are not a picture at all.
	if source.Path != "" && namesAnImage(source.Path) {
		return preparePictureAttachment(source)
	}
	if source.MIMEType != "" && isRasterImageMIME(source.MIMEType) {
		return preparePictureAttachment(source)
	}
	var raw []byte
	if source.Path != "" {
		data, problem := readAttachmentFile(source.Path)
		if problem != "" {
			return preparedAttachment{Problem: problem}
		}
		raw = data
	} else {
		raw = source.Data
	}
	if len(raw) == 0 {
		return preparedAttachment{Problem: fmt.Sprintf("%s is empty.", name)}
	}
	if kind := imageMIME(raw); kind != "" {
		return preparePictureAttachment(imageSource{Name: name, Data: raw, MIMEType: kind})
	}
	if len(raw) > maxComposerAttachmentBytes {
		return preparedAttachment{Problem: fmt.Sprintf("%s is %s, and one attachment can be at most %s.",
			name, humanSize(len(raw)), humanSize(maxComposerAttachmentBytes))}
	}
	mimeType := attachmentMIMEType(name, source.MIMEType, raw)
	if mimeType == "" {
		return preparedAttachment{Problem: fmt.Sprintf("%s is not a supported file type.", name)}
	}
	return preparedAttachment{Data: raw, MIMEType: mimeType}
}

// preparePictureAttachment prepares one image source through the picture
// pipeline and keeps the thumbnail the composer shows.
func preparePictureAttachment(source imageSource) preparedAttachment {
	data, problem := prepareImage(source)
	if problem != "" {
		return preparedAttachment{Problem: problem}
	}
	return preparedAttachment{
		Data:     data,
		MIMEType: imageMIME(data),
		Bitmap:   decodeImage(data, composerThumbSide),
	}
}

// readAttachmentFile reads one file that is not a picture, bounded by the size
// one attachment may have.
func readAttachmentFile(path string) ([]byte, string) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Sprintf("%s can not be read.", name)
	}
	if info.IsDir() {
		return nil, fmt.Sprintf("%s is a folder, not a file.", name)
	}
	if info.Size() > maxComposerAttachmentBytes {
		return nil, fmt.Sprintf("%s is %s, and one attachment can be at most %s.",
			name, humanSize(int(info.Size())), humanSize(maxComposerAttachmentBytes))
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Sprintf("%s can not be read.", name)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxComposerAttachmentBytes+1))
	if err != nil {
		return nil, fmt.Sprintf("%s can not be read.", name)
	}
	if len(data) > maxComposerAttachmentBytes {
		return nil, fmt.Sprintf("%s is larger than %s, the most one attachment can be.", name, humanSize(maxComposerAttachmentBytes))
	}
	return data, ""
}

// extMIME maps a file extension to the text type it names. Magic formats are
// not here: a PNG named notes.txt is still a PNG, because the bytes are read
// before this table. It mirrors the table the daemon holds to, so the composer
// refuses nothing the daemon would take.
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
// the extension do not. An image hint never overrides the bytes.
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

// attachmentMIMEType classifies the bytes of one file the way the daemon does:
// a magic number wins over the name, text types use the extension, then a
// strong content sniff, then the hint, then text/plain. An empty answer is a
// file type the daemon refuses, so the composer says so before sending.
func attachmentMIMEType(name, hint string, data []byte) string {
	if mime := imageMIME(data); mime != "" {
		return mime
	}
	if _, _, ok := bmpSize(data); ok {
		return mimeBMP
	}
	switch {
	case isPDF(data):
		return mimePDF
	case isGZIP(data):
		return mimeGZIP
	case isZIP(data):
		return zipMIME(data, name)
	}
	if textBytes(data) {
		if mime, ok := mimeForExtension(name); ok {
			return mime
		}
		if isSVG(data) {
			return mimeSVG
		}
		if mime, ok := mimeForTextContent(data); ok {
			return mime
		}
		if mime, ok := mimeForHint(hint); ok {
			return mime
		}
		return "text/plain"
	}
	return ""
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
// entry names in the local headers, and falls back to the extension only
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

// zipEntryNames reads file names out of local zip headers without
// decompressing anything.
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

// attachmentKindLabel names the type of one attachment the way a person reads
// it on its card.
func attachmentKindLabel(name, mimeType string) string {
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
	case mimeSVG:
		return "SVG"
	case mimePDF:
		return "PDF"
	case mimeZIP:
		return "ZIP"
	case mimeGZIP:
		return "GZip"
	case mimeDOCX:
		return "Word"
	case mimeXLSX:
		return "Excel"
	case mimePPTX:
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

// attachmentIcon picks the vector icon of one attachment from the icons the
// window already ships: code and text files read as writing, pages as a
// browser and scripts as a terminal, everything else as a document.
func attachmentIcon(name, mimeType string) string {
	switch {
	case mimeType == "text/x-shellscript":
		return "terminal"
	case mimeType == "text/html" || mimeType == "text/css" || mimeType == mimeSVG:
		return "browser"
	case strings.HasPrefix(mimeType, "text/") ||
		mimeType == "application/json" || mimeType == "application/xml" ||
		mimeType == "application/toml" || mimeType == "application/sql":
		return "editor"
	}
	return "files"
}

// attachableImageExtensions are the extensions the composer attaches as
// pictures it shrinks and previews.
var attachableImageExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// namesAnImage reports whether a path names a file the composer attaches as a
// picture. The name is only what the person handed over: the file is still
// read for what it holds, and one that turns out not to be an image says so
// instead of being taken for half a picture.
func namesAnImage(path string) bool {
	return attachableImageExtensions[strings.ToLower(filepath.Ext(path))]
}

// attachFiles takes the files a drop and the file dialog hand over: every
// supported file goes in as an attachment of its own, a picture as a thumbnail
// and any other file as a card with its name, type and size. A folder or a
// file that can not be read says so in one sentence and never takes the other
// files of the batch with it.
func (m *Model) attachFiles(paths []string) {
	sources := make([]imageSource, 0, len(paths))
	problems := make([]string, 0)
	for _, path := range paths {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			problems = append(problems, m.tf("%s can not be read.", filepath.Base(path)))
			continue
		}
		if info.IsDir() {
			problems = append(problems, m.tf("%s is a folder. Folders can not be attached.", filepath.Base(path)))
			continue
		}
		sources = append(sources, imageSource{Name: filepath.Base(path), Path: path})
	}
	if len(sources) > 0 {
		if problem := m.attachImages(sources); problem != "" {
			problems = append(problems, problem)
		}
	}
	switch {
	case len(problems) > 0:
		m.composerNotice.Set(strings.Join(problems, " "))
	case len(sources) == 0 && m.composerNotice.Peek() != "":
		// Nothing was handed over, so the sentence of a file that stayed out
		// before no longer speaks for what is there now.
		m.composerNotice.Set("")
	}
	m.refresh()
}

// attachPastedImage takes the image the clipboard holds, when it holds one,
// and reports whether it took the paste: a paste of text stays exactly as it
// was.
func (m *Model) attachPastedImage(text string) bool {
	if text != "" || m.ctx == nil {
		return false
	}
	data := m.ctx.Clipboard().Data(transfer.PNG)
	raw, err := data.Read(transfer.PNG)
	if err != nil || len(raw) == 0 {
		return false
	}
	if problem := m.attachImages([]imageSource{{Name: "Pasted image", Data: raw}}); problem != "" {
		m.composerNotice.Set(problem)
		m.refresh()
	}
	return true
}

// pickAttachments asks for the files to attach through the file dialog the
// window was opened with, or the system's.
func (m *Model) pickAttachments() {
	pick := m.pickAttachmentFiles
	if pick == nil {
		pick = nativeAttachmentDialog
	}
	m.async(func() func() {
		paths, err := pick()
		return func() {
			switch {
			case err != nil:
				m.composerNotice.Set(m.tf("The attachments could not be picked: %s", reason(err)))
				m.refresh()
			case len(paths) > 0:
				m.attachFiles(paths)
			}
		}
	})
}

// The extensions the attachment dialog groups its filters by. They cover every
// file type the daemon accepts, so the picker never hides one it would take.
var (
	attachmentImageExtensions    = []string{"png", "jpg", "jpeg", "gif", "webp"}
	attachmentDocumentExtensions = []string{"pdf"}
	attachmentTextExtensions     = []string{"md", "markdown", "txt", "log"}
	attachmentDataExtensions     = []string{"json", "yaml", "yml", "toml", "xml", "csv", "tsv", "ini", "cfg", "conf", "env"}
	attachmentSourceExtensions   = []string{"go", "py", "js", "jsx", "mjs", "cjs", "ts", "tsx", "rs", "java", "c", "h", "cc", "cpp", "hpp", "cs", "rb", "php", "sh", "bash", "zsh", "swift", "kt", "kts", "lua", "dart", "sql", "html", "htm", "css", "scss", "vue", "svelte"}
	attachmentOfficeExtensions   = []string{"docx", "xlsx", "pptx"}
	attachmentArchiveExtensions  = []string{"zip", "gz"}
)

// attachmentDialogFilters are the filters the attachment dialog offers: one
// entry with everything the daemon takes, the groups a person looks for, and
// the whole disk when the file is none of them.
func attachmentDialogFilters() []mygo.FileFilter {
	supported := make([]string, 0, 96)
	supported = append(supported, attachmentImageExtensions...)
	supported = append(supported, attachmentDocumentExtensions...)
	supported = append(supported, attachmentTextExtensions...)
	supported = append(supported, attachmentDataExtensions...)
	supported = append(supported, attachmentSourceExtensions...)
	supported = append(supported, attachmentOfficeExtensions...)
	supported = append(supported, attachmentArchiveExtensions...)
	return []mygo.FileFilter{
		{Name: "All Supported Files", Extensions: supported},
		{Name: "Images", Extensions: attachmentImageExtensions},
		{Name: "PDF", Extensions: attachmentDocumentExtensions},
		{Name: "Text and Markdown", Extensions: attachmentTextExtensions},
		{Name: "Data and Config", Extensions: attachmentDataExtensions},
		{Name: "Source Code", Extensions: attachmentSourceExtensions},
		{Name: "Office", Extensions: attachmentOfficeExtensions},
		{Name: "Archives", Extensions: attachmentArchiveExtensions},
		{Name: "All Files", Extensions: []string{"*"}},
	}
}

// nativeAttachmentDialog opens the file dialog of the system the window is
// drawn in, offering every supported type. A window with no application behind
// it, as a headless render, has no such dialog: it says so instead of taking
// the process down.
func nativeAttachmentDialog() (paths []string, err error) {
	defer func() {
		if recover() != nil {
			paths, err = nil, errors.New("this window has no file dialog")
		}
	}()
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "Attach files", ButtonLabel: "Attach",
		Message:  "Choose the files the message carries.",
		Filters:  attachmentDialogFilters(),
		Multiple: true,
	})
}

// nativeImageDialog opens the file dialog of the system the window is drawn
// in for the pictures of the avatar settings.
func nativeImageDialog() (paths []string, err error) {
	defer func() {
		if recover() != nil {
			paths, err = nil, errors.New("this window has no file dialog")
		}
	}()
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "Attach images", ButtonLabel: "Attach",
		Message: "Choose the images the message carries.",
		Filters: []mygo.FileFilter{{
			Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"},
		}},
		Multiple: true,
	})
}

// removeComposerImage takes one attachment out of the composer of the
// conversation on screen. A file that is still being prepared goes with its
// answer: the work finds no entry of its name and drops what it prepared, so
// one that was taken out never comes back.
func (m *Model) removeComposerImage(index int) {
	sessionID := m.composerSession()
	held := m.composerImagesOf(sessionID)
	if index < 0 || index >= len(held) {
		return
	}
	kept := append([]composerImage(nil), held[:index]...)
	kept = append(kept, held[index+1:]...)
	m.setComposerImagesOf(sessionID, kept)
	m.composerNotice.Set("")
	m.refresh()
}

// composerSession names the conversation the composer writes to.
func (m *Model) composerSession() string {
	if id := m.shell.Sidebar().SelectedID(); id != "" {
		return id
	}
	return m.newConversationHere().composer()
}

// moveComposerImages hands the attachments waiting in one composer to another
// one, when the conversation they were chosen in gets its session.
func (m *Model) moveComposerImages(from, to string) {
	images := m.composerImagesOf(from)
	if from == to || len(images) == 0 {
		return
	}
	m.setComposerImagesOf(from, nil)
	m.setComposerImagesOf(to, append(slices.Clone(m.composerImagesOf(to)), images...))
}

// composerImagesOf answers the attachments the composer holds for one
// conversation. They belong to the session they were chosen in: another
// conversation never shows them and never sends them.
func (m *Model) composerImagesOf(sessionID string) []composerImage {
	return m.composerImages[sessionID]
}

// setComposerImagesOf replaces the attachments of one conversation's composer
// and tells the views that show them to build again.
func (m *Model) setComposerImagesOf(sessionID string, images []composerImage) {
	if m.composerImages == nil {
		m.composerImages = map[string][]composerImage{}
	}
	if len(images) == 0 {
		delete(m.composerImages, sessionID)
	} else {
		m.composerImages[sessionID] = images
	}
	m.bumpComposerImages()
}

// setComposerImages replaces the attachments of the open conversation's
// composer.
func (m *Model) setComposerImages(images []composerImage) {
	m.setComposerImagesOf(m.composerSession(), images)
}

// bumpComposerImages tells every view that shows the attachments of the
// composer to build them again.
func (m *Model) bumpComposerImages() {
	if m.composerImagesRev != nil {
		m.composerImagesRev.Set(m.composerImagesRev.Peek() + 1)
	}
}

// nextComposerImageID names the next entry the composer adds, so the answer of
// the work that prepares it finds the entry it belongs to.
func (m *Model) nextComposerImageID() int {
	m.composerNextImageID++
	return m.composerNextImageID
}

// composerHasImages reports whether the composer of the open conversation
// holds an attachment, ready or still being prepared.
func (m *Model) composerHasImages() bool {
	return len(m.composerImagesOf(m.composerSession())) > 0
}

// composerPreparing reports whether an attachment of the open conversation is
// still being read, shrunk or encoded.
func (m *Model) composerPreparing() bool {
	for _, image := range m.composerImagesOf(m.composerSession()) {
		if image.Preparing {
			return true
		}
	}
	return false
}

// composerImageBytes answers the bytes of the attachments the composer holds.
func (m *Model) composerImageBytes() [][]byte {
	held := m.composerImagesOf(m.composerSession())
	if len(held) == 0 {
		return nil
	}
	data := make([][]byte, 0, len(held))
	for _, image := range held {
		data = append(data, image.Data)
	}
	return data
}

// composerAttachmentPayloads answers what a message of the open conversation
// sends: every attachment with the name and type it was given.
func (m *Model) composerAttachmentPayloads() []attachmentPayload {
	held := m.composerImagesOf(m.composerSession())
	if len(held) == 0 {
		return nil
	}
	out := make([]attachmentPayload, 0, len(held))
	for _, entry := range held {
		mimeType := entry.MIMEType
		if mimeType == "" {
			mimeType = imageMIME(entry.Data)
		}
		out = append(out, attachmentPayload{Name: entry.Name, MIMEType: mimeType, Data: entry.Data})
	}
	return out
}

// payloadIsImage reports whether an attachment travels as a picture.
func payloadIsImage(attachment attachmentPayload) bool {
	if attachment.MIMEType != "" {
		return isRasterImageMIME(attachment.MIMEType)
	}
	return imageMIME(attachment.Data) != ""
}

// restoreImages puts images a failed send handed back into the composer of the
// conversation on screen, so a message that could not go out is not lost
// either.
func (m *Model) restoreImages(images [][]byte) {
	m.restoreImagesTo(m.composerSession(), images)
}

// restoreImagesTo hands the images of a message that failed back to the
// conversation it was written for.
func (m *Model) restoreImagesTo(sessionID string, images [][]byte) {
	if len(images) == 0 {
		return
	}
	attachments := make([]attachmentPayload, 0, len(images))
	for _, data := range images {
		attachments = append(attachments, attachmentPayload{Data: data})
	}
	m.restoreAttachmentsTo(sessionID, attachments)
}

// restoreAttachments puts the attachments a failed send handed back into the
// composer of the conversation on screen.
func (m *Model) restoreAttachments(attachments []attachmentPayload) {
	m.restoreAttachmentsTo(m.composerSession(), attachments)
}

// restoreAttachmentsTo hands the attachments of a message that failed back to
// the conversation it was written for, keeping their names and types. A person
// who moved to another conversation meanwhile finds them again where the
// message was, and never in the composer of somebody else's conversation.
func (m *Model) restoreAttachmentsTo(sessionID string, attachments []attachmentPayload) {
	if len(attachments) == 0 {
		return
	}
	sources := make([]imageSource, 0, len(attachments))
	for _, attachment := range attachments {
		name := strings.TrimSpace(attachment.Name)
		if name == "" {
			if payloadIsImage(attachment) {
				name = "Image"
			} else {
				name = "File"
			}
		}
		sources = append(sources, imageSource{Name: name, Data: attachment.Data, MIMEType: attachment.MIMEType})
	}
	// Attachments handed back are never turned away for being too many beside
	// the ones chosen meanwhile: the person decides which of them stay.
	m.holdImages(sessionID, sources)
}

// sessionTitleOf names a session after the message that started it. A message
// that carries images alone says so, so no session is left without a name.
func sessionTitleOf(text string, images [][]byte) string {
	if title := sessionTitle(text); title != "" {
		return title
	}
	if len(images) > 0 {
		return "Images"
	}
	return ""
}

// sessionTitleOfAttachments names a session after the message that started it:
// its words when it has them, the name of its first file when it carries one,
// and "Images" when it is pictures alone.
func sessionTitleOfAttachments(text string, attachments []attachmentPayload) string {
	if title := sessionTitle(text); title != "" {
		return title
	}
	if len(attachments) == 0 {
		return ""
	}
	hasFile := false
	for _, attachment := range attachments {
		if !payloadIsImage(attachment) {
			hasFile = true
			break
		}
	}
	if !hasFile {
		return "Images"
	}
	for _, attachment := range attachments {
		if payloadIsImage(attachment) {
			continue
		}
		if name := sessionTitle(attachment.Name); name != "" {
			return name
		}
	}
	return "Files"
}

// keepLocalImage keeps the bytes of an image the demo workspace shows, and
// answers the reference a transcript message carries for it.
func (m *Model) keepLocalImage(id string, data []byte) stage.MessageImage {
	bitmap := decodeImage(data, transcriptThumbSide)
	width, height := 0, 0
	if bitmap != nil {
		w, h := ui.ImageSize(bitmap)
		width, height = int(w), int(h)
	}
	m.images.finish(id, data, bitmap, "")
	return stage.MessageImage{
		ID: id, MIMEType: imageMIME(data), Bytes: len(data), Width: width, Height: height,
	}
}

// imageState is what the window knows about one image of the transcript.
type imageState struct {
	// Bitmap is the thumbnail of the image, nil until it is read, or when
	// nothing here can draw it.
	Bitmap *ui.Bitmap
	// Big is the image at the size it is opened in, nil until it is opened.
	Big *ui.Bitmap
	// Data are the bytes of the image, nil until they are read.
	Data []byte
	// Problem says why the image can not be shown: it is the text that stands
	// in its place.
	Problem string
	// Loading is set while the window reads the image.
	Loading bool
}

// stamp is a short value that changes whenever what the window knows about an
// image does, so a view that shows it builds again: an entry's digest carries
// it.
func (st imageState) stamp() string {
	switch {
	case st.Problem != "":
		return "failed"
	case st.Bitmap != nil || len(st.Data) > 0:
		return "ready"
	case st.Loading:
		return "loading"
	}
	return "none"
}

// transcriptImages keeps the images of the transcript the window read, by the
// name the daemon gives them: an image is named by its content, so the same
// picture is read once however many messages carry it.
type transcriptImages struct {
	mu       sync.Mutex
	states   map[string]imageState
	lightbox *lightboxImage
}

func (c *transcriptImages) setLightbox(img lightboxImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := img
	c.lightbox = &copied
}

func (c *transcriptImages) getLightbox() *lightboxImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lightbox == nil {
		return nil
	}
	copied := *c.lightbox
	return &copied
}

func (c *transcriptImages) setLightboxZoom(zoom lightboxZoom) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lightbox != nil {
		c.lightbox.Zoom = zoom
	}
}

func (c *transcriptImages) clearLightbox() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lightbox = nil
}

// get answers what is known about one image.
func (c *transcriptImages) get(id string) imageState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.states[id]
}

// begin marks an image as being read, and reports whether this call is the one
// that starts it: only the first is.
func (c *transcriptImages) begin(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states == nil {
		c.states = map[string]imageState{}
	}
	state := c.states[id]
	if state.stamp() != "none" {
		return false
	}
	state.Loading = true
	c.states[id] = state
	return true
}

// finish records an image, or why it can not be read.
func (c *transcriptImages) finish(id string, data []byte, bitmap *ui.Bitmap, problem string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states == nil {
		c.states = map[string]imageState{}
	}
	state := c.states[id]
	state.Loading = false
	state.Problem = problem
	if problem == "" {
		state.Data = data
		state.Bitmap = bitmap
		if state.Bitmap == nil {
			// The bytes are an image the daemon took and this window can not
			// draw: say so where the thumbnail would be.
			state.Problem = "This image can not be shown here."
		}
	}
	c.states[id] = state
}

// setBig keeps an image at the size it was opened in.
func (c *transcriptImages) setBig(id string, big *ui.Bitmap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.states[id]
	state.Big = big
	c.states[id] = state
}

// forget drops the images of a session the window no longer shows, so a long
// conversation does not keep every picture of the day in memory.
func (c *transcriptImages) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.states = map[string]imageState{}
	c.lightbox = nil
}

// imageStateOf answers what the window knows about one image of a message, and
// starts reading it when nothing is known yet.
func (m *Model) imageStateOf(sessionID, id string) imageState {
	if state := m.images.get(id); state.stamp() != "none" {
		return state
	}
	if !m.images.begin(id) {
		return m.images.get(id)
	}
	link := m.live.link
	if link == nil {
		m.images.finish(id, nil, nil, "This image is not stored without a daemon.")
		return m.images.get(id)
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		data, _, err := link.Attachment(ctx, sessionID, id)
		if err != nil {
			return func() {
				m.images.finish(id, nil, nil, "This image can not be loaded.")
				m.refresh()
			}
		}
		return func() {
			m.images.finish(id, data, decodeImage(data, transcriptThumbSide), "")
			m.refresh()
		}
	})
	return m.images.get(id)
}

// openMessageImage shows one image of a message at the size it is looked at.
func (m *Model) openMessageImage(sessionID, imageID string) {
	state := m.imageStateOf(sessionID, imageID)
	if state.Problem != "" || len(state.Data) == 0 {
		return
	}
	big := state.Big
	if big == nil {
		big = decodeImage(state.Data, imagePreviewSide)
		m.images.setBig(imageID, big)
	}
	w, h, _ := imageSize(state.Data)
	if (w <= 0 || h <= 0) && big != nil {
		w, h = big.Size()
	}
	m.openImageLightbox(lightboxImage{
		ID:        imageID,
		Name:      imageKind(imageMIME(state.Data)),
		Width:     w,
		Height:    h,
		Bytes:     len(state.Data),
		Bitmap:    big,
		FocusBack: true,
	})
}

// closeOpenedImage puts the opened image away.
func (m *Model) closeOpenedImage() {
	m.closeImageLightbox()
}

// openedImageState answers the image the window shows at full size, or nil
// while none is open.
func (m *Model) openedImageState() *imageState {
	id := m.openedImage.Get()
	if id == "" {
		return nil
	}
	state := m.images.get(id)
	if state.stamp() != "ready" {
		return nil
	}
	return &state
}

// messageThumbSize answers the size a thumbnail takes in the transcript, which
// keeps the ratio of the image inside a box of the same side.
func messageThumbSize(width, height int) (float32, float32) {
	if width <= 0 || height <= 0 {
		return transcriptThumbSide / 2, transcriptThumbSide / 2
	}
	ratio := float32(width) / float32(height)
	if ratio >= 1 {
		return transcriptThumbSide, float32(transcriptThumbSide) / ratio
	}
	return float32(transcriptThumbSide) * ratio, transcriptThumbSide
}

// imageKind names the kind of an image the way a person reads it.
func imageKind(mimeType string) string {
	switch mimeType {
	case "image/png":
		return "PNG image"
	case "image/jpeg":
		return "JPEG image"
	case "image/gif":
		return "GIF image"
	case "image/webp":
		return "WebP image"
	}
	return "Image"
}

// isComposerImageEntry reports whether one attachment the composer holds draws
// as a thumbnail: a prepared raster image, or one still preparing whose name
// says it is a picture.
func isComposerImageEntry(entry composerImage) bool {
	if entry.MIMEType != "" {
		return isRasterImageMIME(entry.MIMEType)
	}
	return entry.Name == "Pasted image" || entry.Name == "Image" || namesAnImage(entry.Name)
}

// composerImagesView draws the attachments the composer holds, each with the
// button that takes it out again.
func (m *Model) composerImagesView() {
	ui.Dynamic(func() {
		// The revision is what the row follows: an attachment coming in or
		// going out builds the row again, while the field beside it keeps its
		// text.
		m.composerImagesRev.Get()
		m.composerImagesRow()
	})
}

// composerImagesRow draws the attachments of the composer: pictures as
// thumbnails, other files as cards with their vector icon, name, type and
// size. An attachment that is still being prepared keeps its box, says so, and
// can be taken out like any other.
func (m *Model) composerImagesRow() {
	held := m.composerImagesOf(m.composerSession())
	ui.Row().Label(m.t("Attached files")).Style(
		s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Padding(4, 0),
	).Children(func() {
		for index, entry := range held {
			index := index
			entry := entry
			if isComposerImageEntry(entry) {
				m.composerImageCard(index, entry, len(held))
				continue
			}
			m.composerFileCard(index, entry, len(held))
		}
	})
}

// composerImageCard draws one picture of the composer as a thumbnail.
func (m *Model) composerImageCard(index int, image composerImage, total int) {
	position := fmt.Sprintf("attachment %d of %d", index+1, total)
	ui.Row().Style(
		s.Width(composerThumbSide+composerRemoveSize), s.Height(composerThumbSide),
		s.NoShrink(true), s.Radius(cornerControl), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
	).Children(func() {
		thumb := ui.Row().Label("Attached "+image.Name).Style(
			s.Width(composerThumbSide), s.Height(composerThumbSide), s.Overflow(s.Clip),
			s.Align(s.Center), s.Justify(s.Center),
		)
		if !image.Preparing && len(image.Data) > 0 {
			thumb = asButton(thumb).Tooltip(func() string { return m.tf("Preview %s", image.Name) }).Style(s.Cursor(s.CursorPointer)).
				OnClick(func() { m.openComposerImage(image) })
		}
		thumb.Children(func() {
			if image.Preparing {
				ui.Text(m.tDyn("Preparing")).Style(m.uiText(10, s.TextColor(m.tok("textMuted"))))
				return
			}
			if image.Bitmap == nil {
				ui.Text(m.tDyn("Image")).Style(m.uiText(10, s.TextColor(m.tok("textMuted"))))
				return
			}
			ui.Image(image.Bitmap).Style(s.Width(composerThumbSide), s.Height(composerThumbSide))
		})
		m.composerRemoveButton(index, image.Name, position)
	})
}

// composerFileCard draws one file of the composer as a card with its vector
// icon, name, type and size.
func (m *Model) composerFileCard(index int, file composerImage, total int) {
	position := fmt.Sprintf("attachment %d of %d", index+1, total)
	name := strings.TrimSpace(file.Name)
	if name == "" {
		name = m.t("File")
	}
	meta := m.t("Preparing")
	if !file.Preparing {
		meta = attachmentKindLabel(name, file.MIMEType) + " · " + humanSize(len(file.Data))
	}
	ui.Row().Style(
		s.Width(composerFileWidth+composerRemoveSize), s.Height(composerThumbSide),
		s.NoShrink(true), s.Radius(cornerControl), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		s.Align(s.Center),
	).Children(func() {
		ui.Row().Label("Attached "+name).Tooltip(name).Style(
			s.Grow(1), s.MinWidth(0), s.Height(composerThumbSide), s.Gap(6), s.Padding(0, 6), s.Align(s.Center),
		).Children(func() {
			m.iconView(attachmentIcon(name, file.MIMEType), 16, "textSecondary")
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(name).Style(m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))).TooltipTruncated()
				ui.Text(meta).Style(m.uiText(9, s.SingleLine(true), s.TextColor(m.tok("textMuted"))))
			})
		})
		m.composerRemoveButton(index, name, position)
	})
}

// composerRemoveButton draws the button that takes one attachment out again.
func (m *Model) composerRemoveButton(index int, name, position string) {
	asButton(ui.Row()).Label("Remove "+position).Tooltip(func() string { return m.tf("Remove %s", name) }).Style(
		s.Width(composerRemoveSize), s.Height(composerThumbSide), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() { m.removeComposerImage(index) }).Children(func() {
		if svg := iconSVG("close"); svg != nil {
			ui.Image(svg).Style(s.Width(13), s.Height(13), s.NoShrink(true))
		}
	})
}

// composerNoticeView says why a file was not attached, and gives way while
// the composer holds none.
func (m *Model) composerNoticeView() {
	notice := m.composerNotice.Get()
	if notice == "" {
		return
	}
	ui.Text(notice).Style(m.uiText(12, s.Width(s.Fill), s.SingleLine(false),
		s.TextColor(m.tok("signalRed"))))
}

// composerDropHintView covers the composer while files are dragged over it,
// so it is clear where they will land.
func (m *Model) composerDropHintView() {
	ui.Row().Label(m.t("Drop files here")).Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(cornerControl),
		s.Background(func() s.Color { return m.pal.Get().Token("bgElevated").Alpha(0.92) }),
		s.BorderWidth(1), s.BorderColor(func() s.Color { return m.pal.Get().Honey }),
	).Children(func() {
		ui.Text(m.tDyn("Drop files to attach them")).Style(
			m.uiText(13, s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary"))))
	})
}

// messageAttachmentIsImage reports whether one attachment of a message draws as
// a thumbnail. A message stored before files existed carries only images, and
// an image always names its size.
func messageAttachmentIsImage(attachment stage.MessageImage) bool {
	if attachment.MIMEType != "" {
		return isRasterImageMIME(attachment.MIMEType)
	}
	return attachment.Width > 0 || attachment.Height > 0
}

// messageAttachmentsView draws the images and files of one message: images as
// thumbnails that keep their ratio and open at full size, files as cards with
// their vector icon, name, type and size.
func (m *Model) messageAttachmentsView(message stage.BotMessage) {
	images, files := 0, 0
	for _, attachment := range message.Attachments {
		if messageAttachmentIsImage(attachment) {
			images++
		} else {
			files++
		}
	}
	ui.Row().Label(m.t("Attachments of the message")).Style(
		s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Padding(4, 0, 2, 0),
	).Children(func() {
		imageIndex, fileIndex := 0, 0
		for _, attachment := range message.Attachments {
			attachment := attachment
			if messageAttachmentIsImage(attachment) {
				imageIndex++
				m.messageImageView(message, attachment, imageIndex, images)
				continue
			}
			fileIndex++
			m.messageFileAttachmentView(attachment, fileIndex, files)
		}
	})
}

// messageImageView draws one image of a message as a thumbnail that keeps its
// ratio and opens at full size. An image that can not be read keeps a box of
// its own with the sentence that says why.
func (m *Model) messageImageView(message stage.BotMessage, image stage.MessageImage, index, total int) {
	state := m.imageStateOf(message.SessionID, image.ID)
	label := fmt.Sprintf("Image %d of %d", index, total)
	kind := imageKind(image.MIMEType)
	switch {
	case state.Problem != "":
		// The image can not be shown, and the box says why: the reason
		// stands where the picture would be.
		ui.Row().Label(kind+". "+state.Problem).Style(
			s.Width(transcriptThumbSide/2), s.Height(transcriptThumbSide/2), s.NoShrink(true),
			s.Padding(8), s.Radius(cornerControl), s.Overflow(s.Clip),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Text(state.Problem).Style(m.uiText(11, s.TextColor(m.tok("textSecondary"))))
		})
	case state.Bitmap == nil:
		// Still being read: the box keeps its place and says so rather
		// than drawing an image it does not have.
		ui.Row().Label(label+". Loading").Style(
			s.Width(transcriptThumbSide/2), s.Height(transcriptThumbSide/2), s.NoShrink(true),
			s.Padding(8), s.Radius(cornerControl), s.Overflow(s.Clip),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Text(m.tDyn("Loading the image")).Style(m.uiText(11, s.TextColor(m.tok("textMuted"))))
		})
	default:
		width, height := messageThumbSize(image.Width, image.Height)
		asButton(ui.Row()).Label(label).Tooltip(func() string { return m.tf("Open %s", strings.ToLower(kind)) }).Style(
			s.Width(s.Length(width)), s.Height(s.Length(height)), s.NoShrink(true),
			s.Radius(cornerControl), s.Overflow(s.Clip), s.Cursor(s.CursorPointer),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).OnClick(func() { m.openMessageImage(message.SessionID, image.ID) }).Children(func() {
			ui.Image(state.Bitmap).Style(s.Width(s.Length(width)), s.Height(s.Length(height)))
		})
	}
}

// messageFileAttachmentView draws one file of a message as a card with its
// vector icon, name, type and size.
func (m *Model) messageFileAttachmentView(attachment stage.MessageImage, index, total int) {
	name := strings.TrimSpace(attachment.Name)
	if name == "" {
		name = m.t("File")
	}
	kind := attachmentKindLabel(name, attachment.MIMEType)
	meta := kind
	if attachment.Bytes > 0 {
		meta = kind + " · " + humanSize(attachment.Bytes)
	}
	ui.Row().Label(fmt.Sprintf("File attachment %d of %d", index, total)).Tooltip(name).Style(
		s.MaxWidth(transcriptFileWidth), s.MinWidth(140), s.NoShrink(true), s.Gap(8),
		s.Padding(8, 10), s.Radius(cornerControl), s.Align(s.Center),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
	).Children(func() {
		m.iconView(attachmentIcon(name, attachment.MIMEType), 18, "textSecondary")
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(name).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))).TooltipTruncated()
			ui.Text(meta).Style(m.uiText(10, s.SingleLine(true), s.TextColor(m.tok("textMuted"))))
		})
	})
}
