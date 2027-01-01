package studio

import (
	"image"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"
)

// The image preparation of the composer lives in studioparts, a leaf that
// imports nothing of Studio: the limits, the shrinking, the EXIF orientation
// and the sentence that explains a refusal are arithmetic and bytes only. The
// names below keep every call site and every test of this package reading the
// way it did, while the work happens in the leaf.

// The limits the composer holds to. The daemon checks the same ones for itself,
// so the window refuses nothing the daemon would take and asks for nothing it
// would refuse.
const (
	maxComposerImageBytes      = studioparts.MaxComposerImageBytes
	maxComposerAttachments     = studioparts.MaxComposerAttachments
	maxComposerAttachmentBytes = studioparts.MaxComposerAttachmentBytes
	maxComposerTotalBytes      = studioparts.MaxComposerTotalBytes
	maxComposerImageSide       = studioparts.MaxComposerImageSide
	maxComposerSourceBytes     = studioparts.MaxComposerSourceBytes
	maxComposerPixels          = studioparts.MaxComposerPixels
)

// The formats the window can write.
const (
	formatPNG  = studioparts.FormatPNG
	formatJPEG = studioparts.FormatJPEG
)

// prepareImage turns one image a person handed over into the bytes the
// composer sends, and answers the sentence that says why it can not be one.
func prepareImage(source imageSource) ([]byte, string) {
	return studioparts.PrepareImage(source)
}

// imageSize reads the width and the height of an image from its header.
func imageSize(data []byte) (int, int, bool) { return studioparts.ImageSize(data) }

// decodeOriented decodes an image and turns it the way its EXIF orientation
// says.
func decodeOriented(data []byte) (image.Image, error) { return studioparts.DecodeOriented(data) }

// jpegOrientation reads the EXIF orientation of a JPEG.
func jpegOrientation(data []byte) int { return studioparts.JPEGOrientation(data) }

// encodeImage writes a picture in one format.
func encodeImage(picture image.Image, format string) ([]byte, error) {
	return studioparts.EncodeImage(picture, format)
}

// resizeTo scales a picture by a factor that is at most one.
func resizeTo(picture image.Image, scale float64) image.Image {
	return studioparts.ResizeTo(picture, scale)
}

// longestSide answers the longer side of a picture.
func longestSide(bounds image.Rectangle) int { return studioparts.LongestSide(bounds) }
