package studioparts

import (
	"fmt"
	"net/http"
)

// ImageSource is one attachment coming into the composer, from a file, a drop,
// the clipboard or a failed send. A file is named by its path and read in the
// background; a paste and a handed back attachment arrive as bytes.
type ImageSource struct {
	Name     string
	Path     string
	Data     []byte
	MIMEType string
}

// ImageMIME reads the format of an image from its bytes: neither a file name
// nor a type something claims is believed.
func ImageMIME(data []byte) string {
	switch kind := http.DetectContentType(data); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return kind
	}
	return ""
}

// IsRasterImageMIME reports whether a type names a picture the window draws as
// a thumbnail and opens in the lightbox. A vector drawing is a file card here:
// it is a document the message carries, not a picture this window paints.
func IsRasterImageMIME(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// HumanSize renders a size the way a sentence about a limit says it.
func HumanSize(size int) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%d KB", size>>10)
	}
	return fmt.Sprintf("%d bytes", size)
}

// ImageKind names the kind of an image the way a person reads it.
func ImageKind(mimeType string) string {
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
