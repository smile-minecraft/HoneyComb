package studioparts

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// The limits the composer holds to. The daemon checks the same ones for
// itself, so the window refuses nothing the daemon would take and asks for
// nothing it would refuse.
const (
	// MaxComposerImageBytes bounds one image the composer sends. Base64 of it
	// is about 5 MB, which is the size a model API takes for one image, and it
	// is the size the daemon keeps.
	MaxComposerImageBytes = 3840 << 10
	// MaxComposerAttachments bounds how many files one message carries. The
	// daemon holds to the same number.
	MaxComposerAttachments = 8
	// MaxComposerAttachmentBytes bounds one file the composer sends that is
	// not an image it shrinks. The daemon holds to the same number.
	MaxComposerAttachmentBytes = 10 << 20
	// MaxComposerTotalBytes bounds the attachments of one message together.
	// The daemon holds to the same number.
	MaxComposerTotalBytes = 20 << 20
	// MaxComposerImageSide is the longest side an image is sent with as it is.
	// A screenshot of a retina display is wider than this, and a model gains
	// nothing from the extra pixels, so a larger one is shrunk instead of
	// refused.
	MaxComposerImageSide = 2576
	// MaxComposerSourceBytes bounds the file the composer reads. A picture far
	// over every limit is refused from its size alone, without reading it.
	MaxComposerSourceBytes = 40 << 20
	// MaxComposerPixels bounds width times height before an image is decoded,
	// so a small file that claims to be enormous costs nothing to refuse.
	MaxComposerPixels = 32 << 20
	// JPEGReencodeQuality is the quality of a JPEG the window writes, when a
	// PNG of the same picture does not fit.
	JPEGReencodeQuality = 85
	// maxShrinkSteps and shrinkStep say how an image that is still too large
	// after the first attempt is made smaller: the ratio is kept and nothing is
	// ever enlarged.
	maxShrinkSteps = 8
	shrinkStep     = 0.75
)

// The formats the window can write. PNG keeps a screenshot exact and JPEG is
// what a photograph shrinks into.
const (
	FormatPNG  = "image/png"
	FormatJPEG = "image/jpeg"
)

// PrepareImage turns one image a person handed over into the bytes the
// composer sends, and answers the sentence that says why it can not be one.
//
// A PNG or a JPEG that is over a limit is shrunk and re-encoded here, so a
// screenshot is attached rather than refused; a GIF or a WebP over a limit says
// so, because nothing here can shrink one.
func PrepareImage(source ImageSource) ([]byte, string) {
	data := source.Data
	if source.Path != "" {
		read, err := ReadImageFile(source.Path)
		if err != nil {
			return nil, err.Error()
		}
		data = read
	}
	kind := ImageMIME(data)
	if kind == "" {
		return nil, "Only PNG, JPEG, GIF and WebP images can be attached."
	}
	width, height, ok := ImageSize(data)
	if !ok {
		return nil, fmt.Sprintf("%s can not be read as an image.", source.Name)
	}
	if width*height > MaxComposerPixels {
		return nil, fmt.Sprintf("%s is %dx%d pixels, and one image can be at most %d megapixels.",
			source.Name, width, height, MaxComposerPixels>>20)
	}
	if len(data) <= MaxComposerImageBytes && max(width, height) <= MaxComposerImageSide {
		return data, ""
	}
	if kind != FormatPNG && kind != FormatJPEG {
		return nil, fmt.Sprintf(
			"%s is a %s of %s at %dx%d; one image can be at most %s and %d pixels a side, and this window can not shrink a %s. Save it as PNG or JPEG first.",
			source.Name, ImageKind(kind), HumanSize(len(data)), width, height,
			HumanSize(MaxComposerImageBytes), MaxComposerImageSide, ImageKind(kind))
	}
	shrunk, err := ShrinkImage(data, kind)
	if err != nil {
		return nil, fmt.Sprintf("%s can not be shrunk to %s: %v.", source.Name, HumanSize(MaxComposerImageBytes), err)
	}
	return shrunk, ""
}

// ImageSize reads the width and the height of an image from its header.
func ImageSize(data []byte) (width, height int, ok bool) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

// ShrinkImage re-encodes a PNG or a JPEG so that it fits one image. The ratio
// is kept, nothing is enlarged, and a JPEG is tried before a PNG when the
// picture came as a JPEG, so a photograph does not grow into a bitmap.
func ShrinkImage(data []byte, kind string) ([]byte, error) {
	picture, err := DecodeOriented(data)
	if err != nil {
		return nil, errors.New("it can not be decoded")
	}
	scale := 1.0
	if longest := LongestSide(picture.Bounds()); longest > MaxComposerImageSide {
		scale = float64(MaxComposerImageSide) / float64(longest)
	}
	for step := 0; step < maxShrinkSteps; step++ {
		scaled := ResizeTo(picture, scale)
		for _, format := range EncodeOrder(kind) {
			encoded, err := EncodeImage(scaled, format)
			if err != nil {
				continue
			}
			if len(encoded) <= MaxComposerImageBytes {
				return encoded, nil
			}
		}
		scale *= shrinkStep
	}
	return nil, errors.New("it is still over the limit when it is smaller than a quarter of itself")
}

// EncodeOrder says which formats an image of the given kind is tried in.
func EncodeOrder(kind string) []string {
	if kind == FormatJPEG {
		return []string{FormatJPEG, FormatPNG}
	}
	return []string{FormatPNG, FormatJPEG}
}

// ResizeTo scales a picture by a factor that is at most one, keeping its ratio
// and never enlarging it.
func ResizeTo(picture image.Image, scale float64) image.Image {
	bounds := picture.Bounds()
	if scale >= 1 {
		return picture
	}
	width := max(1, int(float64(bounds.Dx())*scale+0.5))
	height := max(1, int(float64(bounds.Dy())*scale+0.5))
	scaled := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), picture, bounds, draw.Src, nil)
	return scaled
}

// EncodeImage writes a picture in one format. A JPEG has no alpha, so the
// transparent parts of a PNG become the white page they were drawn on instead
// of the black a PNG's omitted alpha would mean.
func EncodeImage(picture image.Image, format string) ([]byte, error) {
	var buffer bytes.Buffer
	switch format {
	case FormatPNG:
		if err := png.Encode(&buffer, picture); err != nil {
			return nil, err
		}
	case FormatJPEG:
		opaque := image.NewRGBA(picture.Bounds())
		draw.Draw(opaque, opaque.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), picture, picture.Bounds().Min, draw.Over)
		if err := jpeg.Encode(&buffer, opaque, &jpeg.Options{Quality: JPEGReencodeQuality}); err != nil {
			return nil, err
		}
	}
	return buffer.Bytes(), nil
}

// LongestSide answers the longer side of a picture.
func LongestSide(bounds image.Rectangle) int {
	return max(bounds.Dx(), bounds.Dy())
}

// DecodeOriented decodes an image and turns it the way its EXIF orientation
// says, because re-encoding it drops the EXIF block that carried that
// information. A picture that was not re-encoded keeps its own bytes, and its
// EXIF with them.
func DecodeOriented(data []byte) (image.Image, error) {
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if orientation := JPEGOrientation(data); orientation > 1 {
		picture = ApplyOrientation(picture, orientation)
	}
	return picture, nil
}

// JPEGOrientation reads the EXIF orientation of a JPEG, and answers 1, the
// normal orientation, for anything else.
func JPEGOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for rest := data[2:]; len(rest) >= 4; {
		if rest[0] != 0xff {
			return 1
		}
		marker := rest[1]
		switch {
		case marker == 0xff:
			// A pad byte before the marker itself.
			rest = rest[1:]
			continue
		case marker == 0x01, marker >= 0xd0 && marker <= 0xd9:
			// Markers that carry no length.
			rest = rest[2:]
			continue
		case marker == 0xda:
			// The scan itself starts here, so no EXIF block follows.
			return 1
		}
		length := int(binary.BigEndian.Uint16(rest[2:4]))
		if length < 2 || length > len(rest) {
			return 1
		}
		if marker == 0xe1 {
			if orientation := exifOrientation(rest[4:length]); orientation != 0 {
				return orientation
			}
		}
		rest = rest[length:]
	}
	return 1
}

// exifOrientation reads the orientation tag of one APP1 Exif segment.
func exifOrientation(segment []byte) int {
	if len(segment) < 8 || !bytes.HasPrefix(segment, []byte{'E', 'x', 'i', 'f', 0, 0}) {
		return 0
	}
	tiff := segment[6:]
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	first := int(order.Uint32(tiff[4:8]))
	if first < 8 || first+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[first : first+2]))
	for index := 0; index < count; index++ {
		entry := first + 2 + index*12
		if entry+12 > len(tiff) {
			return 0
		}
		if order.Uint16(tiff[entry:entry+2]) != 0x0112 {
			continue
		}
		value := int(order.Uint16(tiff[entry+8 : entry+10]))
		if value >= 1 && value <= 8 {
			return value
		}
		return 0
	}
	return 0
}

// ApplyOrientation turns a decoded picture the way its EXIF orientation says.
// The values are the eight the EXIF specification defines: a flip, a rotation
// of a quarter or a half, and the mirrored quarters, which are also how a phone
// records the way it was held.
func ApplyOrientation(picture image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return picture
	}
	bounds := picture.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	outWidth, outHeight := width, height
	if orientation >= 5 {
		outWidth, outHeight = height, width
	}
	out := image.NewRGBA(image.Rect(0, 0, outWidth, outHeight))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var outX, outY int
			switch orientation {
			case 2:
				outX, outY = width-1-x, y
			case 3:
				outX, outY = width-1-x, height-1-y
			case 4:
				outX, outY = x, height-1-y
			case 5:
				outX, outY = y, x
			case 6:
				outX, outY = height-1-y, x
			case 7:
				outX, outY = height-1-y, width-1-x
			case 8:
				outX, outY = y, width-1-x
			}
			out.Set(outX, outY, picture.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return out
}

// ReadImageFile reads one image file a person handed over. The read is bounded
// by the size of one source image, so a file that is not an image at all is
// never swallowed whole.
func ReadImageFile(path string) ([]byte, error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder, not an image.", name)
	}
	if info.Size() > MaxComposerSourceBytes {
		return nil, fmt.Errorf("%s is %s, and one image file can be at most %s.",
			name, HumanSize(int(info.Size())), HumanSize(MaxComposerSourceBytes))
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxComposerSourceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	if len(data) > MaxComposerSourceBytes {
		return nil, fmt.Errorf("%s is larger than %s, the most one image file can be.", name, HumanSize(MaxComposerSourceBytes))
	}
	return data, nil
}
