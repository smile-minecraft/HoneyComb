package studio

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"
)

// tinyWebP is a 1x1 lossy WebP, the smallest picture the format makes.
const tinyWebP = "UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA="

// gifBytes makes the bytes of a GIF of the given size.
func gifBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.Black, color.White})
	for x := 0; x < width; x++ {
		picture.SetColorIndex(x, 0, 1)
	}
	var out bytes.Buffer
	if err := gif.Encode(&out, picture, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	return out.Bytes()
}

// jpegBytes makes the bytes of a JPEG of the given size.
func jpegBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			picture.Set(x, y, color.RGBA{R: uint8(x * 40), G: uint8(y * 40), B: 30, A: 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return out.Bytes()
}

// withExifOrientation puts an EXIF block carrying one orientation tag right
// after the start of a JPEG, the way a camera writes it.
func withExifOrientation(t *testing.T, data []byte, orientation uint16) []byte {
	t.Helper()
	tiff := new(bytes.Buffer)
	tiff.WriteString("MM")                                        // big endian
	_ = binary.Write(tiff, binary.BigEndian, uint16(42))          // the TIFF magic
	_ = binary.Write(tiff, binary.BigEndian, uint32(8))           // where the first IFD starts
	_ = binary.Write(tiff, binary.BigEndian, uint16(1))           // one entry
	_ = binary.Write(tiff, binary.BigEndian, uint16(0x0112))      // the orientation tag
	_ = binary.Write(tiff, binary.BigEndian, uint16(3))           // a SHORT
	_ = binary.Write(tiff, binary.BigEndian, uint32(1))           // one of them
	_ = binary.Write(tiff, binary.BigEndian, uint16(orientation)) // its value, padded to four bytes
	_ = binary.Write(tiff, binary.BigEndian, uint16(0))
	_ = binary.Write(tiff, binary.BigEndian, uint32(0)) // no next IFD
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segment := new(bytes.Buffer)
	segment.Write([]byte{0xff, 0xe1})
	_ = binary.Write(segment, binary.BigEndian, uint16(len(payload)+2))
	segment.Write(payload)
	out := append([]byte{0xff, 0xd8}, segment.Bytes()...)
	return append(out, data[2:]...)
}

// TestTheWindowDrawsAWebP proves the window decodes the WebP the daemon stores,
// so an attached screenshot in that format is shown instead of looking broken.
func TestTheWindowDrawsAWebP(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(tinyWebP)
	if err != nil {
		t.Fatalf("decode the WebP sample: %v", err)
	}
	if got := imageMIME(raw); got != "image/webp" {
		t.Fatalf("the format of the sample = %q, want image/webp", got)
	}
	if bitmap := decodeImage(raw, transcriptThumbSide); bitmap == nil {
		t.Fatal("the window can not draw a WebP, so an attached one would look broken")
	}
}
