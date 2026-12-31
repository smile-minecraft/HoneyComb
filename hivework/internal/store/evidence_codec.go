package store

import (
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Codecs a stored blob may be written with. The codec is stored beside the
// blob, so a value written by an older build can always be read back.
const (
	// CodecNone marks a value that is stored exactly as it was written.
	CodecNone = ""

	// CodecZstd marks a Zstandard frame produced by the pooled encoder of
	// this package.
	CodecZstd = "zstd"
)

const (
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

// blobEncoder is one reusable Zstandard encoder together with the buffer it
// compresses into. The encoder runs with concurrency one, so encoding one
// value never starts a second goroutine or a second compression window.
type blobEncoder struct {
	buf []byte
	w   *zstd.Encoder
}

// encode compresses raw into a fresh slice and keeps the buffer for the next
// value.
func (e *blobEncoder) encode(raw []byte) ([]byte, error) {
	if e.w == nil {
		w, err := zstd.NewWriter(nil,
			zstd.WithEncoderConcurrency(blobEncoderConcurrency),
			zstd.WithEncoderLevel(zstd.SpeedDefault),
		)
		if err != nil {
			return nil, err
		}
		e.w = w
	}
	out := e.w.EncodeAll(raw, e.buf[:0])
	e.buf = out[:0]
	fresh := make([]byte, len(out))
	copy(fresh, out)
	return fresh, nil
}

// blobDecoder is one reusable Zstandard decoder. Decoding stays in memory and
// is bounded by maxBlobBytes, so a hostile frame cannot expand without limit.
type blobDecoder struct {
	d *zstd.Decoder
}

// decode expands blob into a fresh slice.
func (d *blobDecoder) decode(blob []byte) ([]byte, error) {
	if d.d == nil {
		dec, err := zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(maxBlobBytes),
		)
		if err != nil {
			return nil, err
		}
		d.d = dec
	}
	out, err := d.d.DecodeAll(blob, nil)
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
	return CodecZstd, out, nil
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
	case CodecZstd:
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
