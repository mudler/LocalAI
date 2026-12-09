package modelscan

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
)

// Hard limits applied to every count and length read from the file. A hostile
// header can declare anything; nothing is allocated from a declared size
// without being checked against these and against the bytes actually left.
const (
	// MaxHeaderBytes bounds how much of the file start is parsed and scanned.
	MaxHeaderBytes = 64 << 20
	// MaxTemplateBytes bounds one chat template (gguf-radar uses 1 MiB too).
	MaxTemplateBytes = 1 << 20
	// MaxNamedTemplates bounds tokenizer.chat_template.<name> entries.
	MaxNamedTemplates = 16

	maxKVCount     = 1 << 20
	maxTensorCount = 1 << 20
	maxKeyLen      = 1 << 16
	maxTensorName  = 1 << 16
	maxDims        = 8
	maxArrayDepth  = 4
	defaultAlign   = 32
)

var errTruncated = errors.New("header extends past the end of the readable region")

// ggufTensor is the part of a tensor-info record the checks need.
type ggufTensor struct {
	Name     string
	Type     uint32
	Offset   uint64 // relative to the start of the tensor data
	NBytes   uint64 // 0 when the type is unknown
	KnownLen bool
}

type ggufTemplate struct {
	Key       string
	Text      string
	Truncated bool
}

// ggufHeader is what the bounded reader extracts.
type ggufHeader struct {
	Version     uint32
	TensorCount uint64
	KVCount     uint64
	Alignment   uint64
	HeaderEnd   int64 // offset just after the last tensor-info record
	DataStart   int64 // HeaderEnd rounded up to Alignment
	Tensors     []ggufTensor
	Templates   []ggufTemplate
	// Problems are structural oddities that are findings rather than errors.
	Problems []string
}

// typeInfo is the (block size in elements, bytes per block) of a ggml type.
type typeInfo struct{ block, bytes uint64 }

// ggmlTypes covers the tensor types defined by ggml. A type missing here is
// reported, and the trailing-data size check is skipped for the file.
var ggmlTypes = map[uint32]typeInfo{
	0: {1, 4}, 1: {1, 2}, 2: {32, 18}, 3: {32, 20}, 6: {32, 22}, 7: {32, 24},
	8: {32, 34}, 9: {32, 36}, 10: {256, 84}, 11: {256, 110}, 12: {256, 144},
	13: {256, 176}, 14: {256, 210}, 15: {256, 292}, 16: {256, 66}, 17: {256, 74},
	18: {256, 98}, 19: {256, 50}, 20: {32, 18}, 21: {256, 110}, 22: {256, 82},
	23: {256, 136}, 24: {1, 1}, 25: {1, 2}, 26: {1, 4}, 27: {1, 8}, 28: {1, 8},
	29: {256, 56}, 30: {1, 2}, 34: {256, 54}, 35: {256, 66}, 39: {32, 17},
}

// scalarSize is the byte size of the fixed-width GGUF metadata value types.
var scalarSize = map[uint32]uint64{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}

const (
	typeString = 8
	typeArray  = 9
)

type hdrReader struct {
	br    *bufio.Reader
	pos   int64
	limit int64
}

func newHdrReader(r io.ReaderAt, limit int64) *hdrReader {
	return &hdrReader{br: bufio.NewReaderSize(io.NewSectionReader(r, 0, limit), 1<<16), limit: limit}
}

func (h *hdrReader) remaining() uint64 { return uint64(h.limit - h.pos) }

func (h *hdrReader) full(buf []byte) error {
	n, err := io.ReadFull(h.br, buf)
	h.pos += int64(n)
	if err != nil {
		return errTruncated
	}
	return nil
}

func (h *hdrReader) skip(n uint64) error {
	if n > h.remaining() {
		return errTruncated
	}
	d, err := h.br.Discard(int(n)) // n <= limit <= MaxHeaderBytes fits int
	h.pos += int64(d)
	if err != nil {
		return errTruncated
	}
	return nil
}

func (h *hdrReader) u32() (uint32, error) {
	var b [4]byte
	if err := h.full(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func (h *hdrReader) u64() (uint64, error) {
	var b [8]byte
	if err := h.full(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

// str reads a length-prefixed string of at most max bytes. A longer string is
// skipped and reported as truncated, keeping the first max bytes.
func (h *hdrReader) str(max uint64, keep bool) (s string, truncated bool, err error) {
	n, err := h.u64()
	if err != nil {
		return "", false, err
	}
	if n > h.remaining() {
		return "", false, errTruncated
	}
	take := n
	if take > max {
		take = max
		truncated = true
	}
	if !keep {
		return "", truncated, h.skip(n)
	}
	buf := make([]byte, take)
	if err := h.full(buf); err != nil {
		return "", false, err
	}
	if err := h.skip(n - take); err != nil {
		return "", false, err
	}
	return string(buf), truncated, nil
}

func isTemplateKey(k string) bool {
	return k == "tokenizer.chat_template" || (len(k) > len("tokenizer.chat_template.") && k[:len("tokenizer.chat_template.")] == "tokenizer.chat_template.")
}

func (h *hdrReader) skipValue(t uint32, depth int) error {
	if sz, ok := scalarSize[t]; ok {
		return h.skip(sz)
	}
	switch t {
	case typeString:
		_, _, err := h.str(0, false)
		return err
	case typeArray:
		if depth >= maxArrayDepth {
			return errors.New("metadata arrays nested too deeply")
		}
		et, err := h.u32()
		if err != nil {
			return err
		}
		n, err := h.u64()
		if err != nil {
			return err
		}
		if sz, ok := scalarSize[et]; ok {
			hi, lo := bits.Mul64(n, sz)
			if hi != 0 || lo > h.remaining() {
				return errTruncated
			}
			return h.skip(lo)
		}
		// Every non-scalar element takes at least 8 bytes, so a count beyond
		// remaining/8 cannot be honest. This bounds the loop below.
		if n > h.remaining()/8 {
			return errTruncated
		}
		for i := uint64(0); i < n; i++ {
			if err := h.skipValue(et, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown metadata value type %d", t)
}

// parseGGUF reads the header of a GGUF file of the given size. The returned
// error means the header could not be understood; the caller turns that into
// an ERROR or SUSPICIOUS result, never CLEAN.
func parseGGUF(r io.ReaderAt, size int64) (*ggufHeader, error) {
	limit := size
	if limit > MaxHeaderBytes {
		limit = MaxHeaderBytes
	}
	h := newHdrReader(r, limit)
	var magic [4]byte
	if err := h.full(magic[:]); err != nil || string(magic[:]) != "GGUF" {
		return nil, errors.New("not a GGUF file (bad magic)")
	}
	hdr := &ggufHeader{Alignment: defaultAlign}
	var err error
	if hdr.Version, err = h.u32(); err != nil {
		return nil, err
	}
	if hdr.Version < 1 || hdr.Version > 3 {
		return nil, fmt.Errorf("unsupported GGUF version %d (big-endian files are not supported)", hdr.Version)
	}
	if hdr.Version == 1 {
		return nil, errors.New("GGUF version 1 is not supported")
	}
	if hdr.TensorCount, err = h.u64(); err != nil {
		return nil, err
	}
	if hdr.KVCount, err = h.u64(); err != nil {
		return nil, err
	}
	if hdr.TensorCount > maxTensorCount || hdr.KVCount > maxKVCount {
		return nil, fmt.Errorf("implausible counts: %d tensors, %d metadata entries", hdr.TensorCount, hdr.KVCount)
	}

	for i := uint64(0); i < hdr.KVCount; i++ {
		key, trunc, err := h.str(maxKeyLen, true)
		if err != nil {
			return nil, fmt.Errorf("metadata key %d: %w", i, err)
		}
		if trunc {
			return nil, fmt.Errorf("metadata key %d is longer than %d bytes", i, maxKeyLen)
		}
		vt, err := h.u32()
		if err != nil {
			return nil, err
		}
		switch {
		case vt == typeString && isTemplateKey(key):
			text, trunc, err := h.str(MaxTemplateBytes, true)
			if err != nil {
				return nil, fmt.Errorf("metadata %q: %w", SafeText(key), err)
			}
			hdr.Templates = append(hdr.Templates, ggufTemplate{Key: key, Text: text, Truncated: trunc})
		case key == "general.alignment" && vt == 4:
			a, err := h.u32()
			if err != nil {
				return nil, err
			}
			if a == 0 || a&(a-1) != 0 || a > 1<<20 {
				hdr.Problems = append(hdr.Problems, fmt.Sprintf("general.alignment is %d, expected a power of two up to 1 MiB; using %d", a, defaultAlign))
			} else {
				hdr.Alignment = uint64(a)
			}
		default:
			if err := h.skipValue(vt, 0); err != nil {
				return nil, fmt.Errorf("metadata %q: %w", SafeText(key), err)
			}
		}
	}

	hdr.Tensors = make([]ggufTensor, 0, min(hdr.TensorCount, 1<<14))
	for i := uint64(0); i < hdr.TensorCount; i++ {
		name, _, err := h.str(maxTensorName, true)
		if err != nil {
			return nil, fmt.Errorf("tensor %d name: %w", i, err)
		}
		nd, err := h.u32()
		if err != nil {
			return nil, err
		}
		if nd > maxDims {
			return nil, fmt.Errorf("tensor %q declares %d dimensions", SafeText(name), nd)
		}
		elems := uint64(1)
		overflow := false
		for d := uint32(0); d < nd; d++ {
			v, err := h.u64()
			if err != nil {
				return nil, err
			}
			hi, lo := bits.Mul64(elems, v)
			if hi != 0 {
				overflow = true
			}
			elems = lo
		}
		tt, err := h.u32()
		if err != nil {
			return nil, err
		}
		off, err := h.u64()
		if err != nil {
			return nil, err
		}
		t := ggufTensor{Name: name, Type: tt, Offset: off}
		if ti, ok := ggmlTypes[tt]; ok && !overflow && elems%ti.block == 0 {
			hi, lo := bits.Mul64(elems/ti.block, ti.bytes)
			if hi == 0 {
				t.NBytes, t.KnownLen = lo, true
			}
		} else if ok && !overflow {
			hdr.Problems = append(hdr.Problems, fmt.Sprintf("tensor %q has %d elements, not a multiple of its block size %d", SafeText(name), elems, ti.block))
		} else if overflow {
			hdr.Problems = append(hdr.Problems, fmt.Sprintf("tensor %q has an overflowing size", SafeText(name)))
		}
		hdr.Tensors = append(hdr.Tensors, t)
	}

	hdr.HeaderEnd = h.pos
	a := int64(hdr.Alignment)
	hdr.DataStart = (hdr.HeaderEnd + a - 1) / a * a
	if hdr.DataStart < hdr.HeaderEnd || hdr.DataStart > math.MaxInt64/2 {
		return nil, errors.New("tensor data offset overflows")
	}
	return hdr, nil
}
