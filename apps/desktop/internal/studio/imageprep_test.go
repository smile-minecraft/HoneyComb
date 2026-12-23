package studio

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"math/rand"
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

// TestAScreenshotOverTheSideIsShrunkNotRefused proves a picture wider than the
// side the composer sends is made smaller instead of refused, that its ratio
// holds and that nothing is enlarged.
func TestAScreenshotOverTheSideIsShrunkNotRefused(t *testing.T) {
	wide := testImage(t, maxComposerImageSide+400, 900)
	data, problem := prepareImage(imageSource{Name: "shot.png", Data: wide})
	if problem != "" {
		t.Fatalf("a screenshot over the side was refused: %s", problem)
	}
	width, height, ok := imageSize(data)
	if !ok {
		t.Fatal("the shrunk screenshot can not be read")
	}
	if width > maxComposerImageSide || height > maxComposerImageSide {
		t.Errorf("the shrunk screenshot is %dx%d, want no side over %d", width, height, maxComposerImageSide)
	}
	if width == maxComposerImageSide+400 {
		t.Error("the screenshot was not shrunk at all")
	}
	wantRatio := float64(maxComposerImageSide+400) / 900
	if got := float64(width) / float64(height); got < wantRatio-0.05 || got > wantRatio+0.05 {
		t.Errorf("the ratio of the shrunk screenshot = %.3f, want about %.3f", got, wantRatio)
	}
	if len(data) > maxComposerImageBytes {
		t.Errorf("the shrunk screenshot is %s, over the single-image limit", humanSize(len(data)))
	}
}

// TestAPhotoOverTheBytesLimitIsShrunkToFit proves an image that is too large in
// bytes, but not in pixels, is re-encoded and shrunk until it fits.
func TestAPhotoOverTheBytesLimitIsShrunkToFit(t *testing.T) {
	random := rand.New(rand.NewSource(7))
	picture := image.NewRGBA(image.Rect(0, 0, 2000, 1500))
	_, _ = random.Read(picture.Pix)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	if encoded.Len() <= maxComposerImageBytes {
		t.Fatalf("the sample is %s, not over the limit it should test", humanSize(encoded.Len()))
	}
	data, problem := prepareImage(imageSource{Name: "photo.jpg", Data: encoded.Bytes()})
	if problem != "" {
		t.Fatalf("a photo over the byte limit was refused: %s", problem)
	}
	if len(data) > maxComposerImageBytes {
		t.Errorf("the shrunk photo is %s, over the single-image limit", humanSize(len(data)))
	}
	if width, height, ok := imageSize(data); !ok || width > 2000 || height > 1500 {
		t.Errorf("the shrunk photo is %dx%d, want it no larger than it came", width, height)
	}
}

// TestAJpegIsTurnedTheWayItsExifSays proves the orientation a phone records is
// applied when the picture is re-encoded, because the EXIF block that carried
// it is gone after that.
func TestAJpegIsTurnedTheWayItsExifSays(t *testing.T) {
	turned := withExifOrientation(t, jpegBytes(t, 4, 2), 6)
	if got := jpegOrientation(turned); got != 6 {
		t.Fatalf("the orientation read = %d, want 6", got)
	}
	picture, err := decodeOriented(turned)
	if err != nil {
		t.Fatalf("decode the turned JPEG: %v", err)
	}
	if bounds := picture.Bounds(); bounds.Dx() != 2 || bounds.Dy() != 4 {
		t.Errorf("the turned picture is %dx%d, want 2x4", bounds.Dx(), bounds.Dy())
	}
	// A JPEG with no EXIF block is left as it is.
	if got := jpegOrientation(jpegBytes(t, 2, 2)); got != 1 {
		t.Errorf("a JPEG without EXIF reads as orientation %d, want 1", got)
	}
}

// TestATransparentPngBecomesWhiteWhenItMustBeAJpeg proves the alpha of a PNG
// that has to become a JPEG is drawn on white, not on the black a missing alpha
// would mean.
func TestATransparentPngBecomesWhiteWhenItMustBeAJpeg(t *testing.T) {
	clear := image.NewRGBA(image.Rect(0, 0, 8, 8))
	data, err := encodeImage(clear, formatJPEG)
	if err != nil {
		t.Fatalf("encodeImage(jpeg): %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	red, green, blue, _ := decoded.At(4, 4).RGBA()
	if red < 0xf000 || green < 0xf000 || blue < 0xf000 {
		t.Errorf("a transparent pixel became rgb(%d, %d, %d), want white", red>>8, green>>8, blue>>8)
	}
}

// TestAnImageNoOneCanShrinkSaysSo proves a GIF over a limit is refused in one
// sentence, naming its kind and its size, instead of being taken and drawn
// broken.
func TestAnImageNoOneCanShrinkSaysSo(t *testing.T) {
	wide := gifBytes(t, maxComposerImageSide+64, 2)
	_, problem := prepareImage(imageSource{Name: "loop.gif", Data: wide})
	if problem == "" {
		t.Fatal("a GIF over the side limit was taken, want a sentence")
	}
	for _, want := range []string{"loop.gif", "GIF", "can not shrink"} {
		if !bytes.Contains([]byte(problem), []byte(want)) {
			t.Errorf("the sentence %q does not name %q", problem, want)
		}
	}
}

// TestAnImageOverThePixelsIsRefused proves a header that claims an enormous
// picture is refused before anything is decoded into memory.
func TestAnImageOverThePixelsIsRefused(t *testing.T) {
	big := testImage(t, 8, 8)
	// Claim a picture of far more pixels than the window will decode by
	// rewriting the PNG header's width and height: the two fields after the
	// signature and the IHDR length and type.
	binary.BigEndian.PutUint32(big[16:20], 20000)
	binary.BigEndian.PutUint32(big[20:24], 20000)
	// The header carries its own checksum, which has to follow the new size or
	// the picture can not be read at all.
	binary.BigEndian.PutUint32(big[29:33], crc32.ChecksumIEEE(big[12:29]))
	_, problem := prepareImage(imageSource{Name: "bomb.png", Data: big})
	if problem == "" || !bytes.Contains([]byte(problem), []byte("megapixels")) {
		t.Errorf("an image of 400 megapixels says %q, want a refusal in megapixels", problem)
	}
}
