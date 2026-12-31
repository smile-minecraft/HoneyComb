package store

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"sync"
)

// Codecs a stored blob may be written with. The codec is stored beside the
// blob, so a value written by an older build can always be read back.
const (
	// CodecNone marks a value that is stored exactly as it was written.
	CodecNone = ""

	// CodecDeflate marks a raw DEFLATE stream produced by the pooled encoder
	// of this package.
	CodecDeflate = "deflate"
)

const (
	// blobCompressionLevel is the level every pooled encoder runs at. A fixed
	// level is what lets the encoders be pooled at all: a pooled writer keeps
	// the state of the level it was built with.
	blobCompressionLevel = flate.DefaultCompression

	// blobEncoderConcurrency is how many encoders may compress at the same
	// time. One keeps a large value on the goroutine that asked for it, with
	// one compression window allocated, instead of letting every core of a
	// many-core machine start a compression of its own at once. Compressing a
	// batch of big evidence outputs would otherwise fan out over every core
	// and multiply the memory a single maintenance pass needs by the core
	// count.
	blobEncoderConcurrency = 1

	// maxBlobBytes bounds what one encoded value may decode to, so a corrupt
	// or hostile length cannot make the reader allocate without limit.
	maxBlobBytes = 64 << 20
)

// blobEncoders and blobDecoders pool the compressor and the decompressor. A
// maintenance pass walks thousands of rows, and allocating a fresh compression
// window for every one of them costs more than the compression itself.
var (
	blobEncoders = sync.Pool{New: func() any { return &blobEncoder{} }}
	blobDecoders = sync.Pool{New: func() any { return &blobDecoder{} }}
)

// blobGate hands out the single encoder slot.
var blobGate = make(chan struct{}, blobEncoderConcurrency)

// blobEncoder is one reusable DEFLATE writer together with the buffer it
// compresses into.
type blobEncoder struct {
	buf bytes.Buffer
	w   *flate.Writer
}

// encode compresses raw into a fresh slice and keeps the buffer for the next
// value.
func (e *blobEncoder) encode(raw []byte) ([]byte, error) {
	e.buf.Reset()
	if e.w == nil {
		w, err := flate.NewWriter(&e.buf, blobCompressionLevel)
		if err != nil {
			return nil, err
		}
		e.w = w
	} else {
		e.w.Reset(&e.buf)
	}
	if _, err := e.w.Write(raw); err != nil {
		return nil, err
	}
	if err := e.w.Close(); err != nil {
		return nil, err
	}
	out := make([]byte, e.buf.Len())
	copy(out, e.buf.Bytes())
	return out, nil
}

// blobDecoder is one reusable DEFLATE reader over a byte slice.
type blobDecoder struct {
	src bytes.Reader
	rc  io.ReadCloser
}

// decode expands blob into a fresh slice.
func (d *blobDecoder) decode(blob []byte) ([]byte, error) {
	d.src.Reset(blob)
	if d.rc == nil {
		d.rc = flate.NewReader(&d.src)
	} else if resetter, ok := d.rc.(flate.Resetter); ok {
		if err := resetter.Reset(&d.src, nil); err != nil {
			return nil, err
		}
	}
	defer func() { _ = d.rc.Close() }()

	out, err := io.ReadAll(io.LimitReader(d.rc, maxBlobBytes+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxBlobBytes {
		return nil, fmt.Errorf("store: blob expands past %d bytes", maxBlobBytes)
	}
	return out, nil
}

// EncodeBlob compresses raw and reports the codec the result must be stored
// with. Compression runs one value at a time through a pooled encoder, and a
// value that compression does not shrink is reported as CodecNone with raw
// itself, so a stored blob is never larger than what was handed in.
func EncodeBlob(raw []byte) (codec string, blob []byte, err error) {
	if len(raw) == 0 {
		return CodecNone, nil, nil
	}

	blobGate <- struct{}{}
	defer func() { <-blobGate }()

	encoder := blobEncoders.Get().(*blobEncoder)
	out, err := encoder.encode(raw)
	blobEncoders.Put(encoder)
	if err != nil {
		return "", nil, fmt.Errorf("store: compress blob: %w", err)
	}
	if len(out) >= len(raw) {
		return CodecNone, raw, nil
	}
	return CodecDeflate, out, nil
}

// DecodeBlob reverses EncodeBlob for the codec a value was stored with. An
// unknown codec is an error rather than a guess, so a value written by a newer
// build is reported instead of silently misread.
func DecodeBlob(codec string, blob []byte) ([]byte, error) {
	switch codec {
	case CodecNone:
		out := make([]byte, len(blob))
		copy(out, blob)
		return out, nil
	case CodecDeflate:
		decoder := blobDecoders.Get().(*blobDecoder)
		defer blobDecoders.Put(decoder)

		out, err := decoder.decode(blob)
		if err != nil {
			return nil, fmt.Errorf("store: decompress blob: %w", err)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("store: unknown blob codec %q", codec)
	}
}
