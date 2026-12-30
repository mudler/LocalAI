package promptcache

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// The start of a cache file (format version 2, little endian), as the
// llama.cpp backend writes it: this header, then the tokens as
//
//	i32 -1, u32 1, u32 count, i32 tokens[count], u32 media_count, media...
//
// then the state and the checkpoints.
type fileHeader struct {
	Magic, Version                                                          uint32
	NTokens, NCheckpoints, SizeTokens, SizeMain, SizeDraft, SizeCheckpoints uint64
}

const (
	fileMagic         = 0x48434143
	fileVersion       = 2
	fileHeaderSize    = 56
	tokenStateVersion = 1
	// maxHeaderTokens is far above any context size. It bounds what a
	// damaged file can make a reader allocate.
	maxHeaderTokens = 1 << 24
)

// ErrBadFile means a file is not a cache file of a known version, or is
// damaged.
var ErrBadFile = errors.New("promptcache: not a readable cache file")

// Header is what the start of a cache file says about its prompt.
type Header struct {
	NTokens int64
	Tokens  []int32
	// HasMedia is true when the prompt holds images or audio. Its tokens
	// alone then do not identify it.
	HasMedia bool
}

// ReadHeader reads the prompt of a cache file of size bytes. It reads no
// further than the tokens, so the state itself is not checked.
func ReadHeader(r io.Reader, size int64) (Header, error) {
	bad := func(format string, args ...any) (Header, error) {
		return Header{}, fmt.Errorf("%w: "+format, append([]any{ErrBadFile}, args...)...)
	}
	if size < fileHeaderSize {
		return bad("%d bytes", size)
	}
	var h fileHeader
	if err := binary.Read(r, binary.LittleEndian, &h); err != nil {
		return bad("header: %w", err)
	}
	if h.Magic != fileMagic || h.Version != fileVersion {
		return bad("magic %#x, version %d", h.Magic, h.Version)
	}
	// Subtract instead of adding up: a sum of damaged sizes can overflow.
	left := uint64(size) - fileHeaderSize
	for _, part := range []uint64{h.SizeTokens, h.SizeMain, h.SizeDraft} {
		if part > left {
			return bad("a part is larger than the file")
		}
		left -= part
	}
	if h.SizeCheckpoints != left {
		return bad("the parts do not add up to the size of the file")
	}

	var list struct {
		Marker         int32
		Version, Count uint32
	}
	const listFixed = 16 // the three fields and the media count
	if h.SizeTokens < listFixed {
		return bad("no token list")
	}
	if err := binary.Read(r, binary.LittleEndian, &list); err != nil {
		return bad("token list: %w", err)
	}
	if list.Marker != -1 || list.Version != tokenStateVersion {
		return bad("unknown token list")
	}
	n := uint64(list.Count)
	if n != h.NTokens || n > maxHeaderTokens || n*4 > h.SizeTokens-listFixed {
		return bad("%d tokens do not fit", n)
	}
	// The buffer grows with what arrives, so a short reader costs little.
	var raw bytes.Buffer
	if _, err := io.CopyN(&raw, r, int64(n*4)+4); err != nil {
		return bad("tokens: %w", err)
	}
	out := Header{NTokens: int64(n), Tokens: make([]int32, n)}
	b := raw.Bytes()
	for i := range out.Tokens {
		out.Tokens[i] = int32(binary.LittleEndian.Uint32(b[i*4:]))
	}
	out.HasMedia = binary.LittleEndian.Uint32(b[n*4:]) != 0
	return out, nil
}

// Extends reports whether the prompt starts with the whole prompt of the entry
// k of n tokens, which makes that entry useless. The name of an entry is the
// hash of its prompt, so its file is not needed. The hash of a prompt with
// media covers more than tokens, so it never matches.
func (h Header) Extends(k Key, n int64) bool {
	name, _, ok := ParseEntry(k)
	return ok && !h.HasMedia && n > 0 && n < h.NTokens && n <= int64(len(h.Tokens)) && PrefixHash32(h.Tokens[:n]) == name.Hash32
}

// PrefixHash32 is the <hash32> of the file name of a text-only prompt. The
// backend names a file by it, so the tokens of a longer prompt tell whether
// a file holds a prefix of it without reading that file.
func PrefixHash32(tokens []int32) string {
	h := sha256.New()
	buf := binary.LittleEndian.AppendUint64(make([]byte, 0, 4096), uint64(len(tokens)))
	for _, t := range tokens {
		if len(buf)+4 > cap(buf) {
			h.Write(buf)
			buf = buf[:0]
		}
		buf = binary.LittleEndian.AppendUint32(buf, uint32(t))
	}
	h.Write(buf)
	return hex.EncodeToString(h.Sum(nil)[:16])
}
