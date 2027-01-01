package modeladmin

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// LoRAStatus says whether a file of the models directory is a LoRA adapter
// (or a LoHa or LoKr adapter, which backends apply the same way). It comes
// from the tensor names and metadata in the file header, never from the file
// name.
type LoRAStatus string

const (
	LoRAYes LoRAStatus = "yes"
	LoRANo  LoRAStatus = "no"
	// LoRAUnknown is the answer for a format that is not read (a pickle), a
	// header that does not parse, and tensor names that do not settle it.
	LoRAUnknown LoRAStatus = "unknown"
)

// The files are untrusted and the listing reads many of them, so each header
// has a size budget. Tensor data is never read.
const (
	maxSafetensorsHeader = 16 << 20
	// A GGUF header also holds the tokenizer, which is some megabytes.
	maxGGUFHeader     = 64 << 20
	maxGGUFName       = 1 << 16
	maxGGUFArrayDepth = 4
)

var (
	// loraFactor matches the tensors that hold the factors of an adapter:
	// PEFT (lora_A, lora_B), kohya (lora_down, lora_up, lora_mid), older
	// diffusers and XLabs (to_q_lora.down, proj_lora1.up), llama.cpp GGUF
	// (weight.lora_a), LoHa (hada_*) and LoKr (lokr_*).
	loraFactor = regexp.MustCompile(`\.lora_[AB](\.[^.]+)?(\.weight)?$` +
		`|\.lora_[ab]$` +
		`|\.lora_embedding_[AB]$` +
		`|(\.lora_|[._]lora[0-9]*\.)(down|up|mid)(\.weight)?$` +
		`|\.(hada_(w[12]_[ab]|t[12])|lokr_(w[12](_[ab])?|t2))$`)
	// adapterExtra matches tensors that travel with the factors and that a
	// full model can have too, so alone they prove nothing.
	adapterExtra = regexp.MustCompile(`\.(alpha|scale|dora_scale|diff|diff_b|reshape_weight)$`)
	// otherAdapter matches names of adapter kinds that are not recognised
	// above (OFT, GLoRA, IA3, difference patches) and unfamiliar LoRA names.
	otherAdapter = regexp.MustCompile(`(?i)lora|lycoris|\.(oft_[a-z]+|on_input|diff|diff_b|[ab][12]\.weight)$`)
)

// classifyTensorNames answers yes only when every tensor belongs to an
// adapter, and no only when none looks like it could.
func classifyTensorNames(names []string) LoRAStatus {
	factors, extras, others, suspects := 0, 0, 0, 0
	for _, n := range names {
		switch {
		case loraFactor.MatchString(n):
			factors++
		case adapterExtra.MatchString(n):
			extras++
			if otherAdapter.MatchString(n) && !strings.HasSuffix(n, ".alpha") && !strings.HasSuffix(n, ".scale") {
				suspects++
			}
		default:
			others++
			if otherAdapter.MatchString(n) {
				suspects++
			}
		}
	}
	switch {
	case len(names) == 0:
		return LoRAUnknown
	case factors > 0 && others == 0:
		return LoRAYes
	case factors > 0 || suspects > 0:
		return LoRAUnknown
	case extras > 0 && others == 0:
		return LoRAUnknown
	}
	return LoRANo
}

// loraStatus reads the header of the regular file at path, whose name in the
// models directory is name.
func loraStatus(path, name string) LoRAStatus {
	var read func(*os.File) LoRAStatus
	switch strings.ToLower(filepath.Ext(name)) {
	case ".safetensors":
		read = safetensorsStatus
	case ".gguf":
		read = ggufStatus
	case ".bin", ".pt", ".pth", ".ckpt", ".ggml", ".onnx":
		// These can be pickles or formats without tensor names.
		return LoRAUnknown
	default:
		return LoRANo
	}
	f, err := os.Open(path)
	if err != nil {
		return LoRAUnknown
	}
	defer func() { _ = f.Close() }()
	return read(f)
}

// safetensorsStatus reads the 8 byte header length and the JSON header.
func safetensorsStatus(f *os.File) LoRAStatus {
	var n uint64
	if err := binary.Read(f, binary.LittleEndian, &n); err != nil || n > maxSafetensorsHeader {
		return LoRAUnknown
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(f, raw); err != nil {
		return LoRAUnknown
	}
	var header map[string]json.RawMessage
	if err := json.Unmarshal(raw, &header); err != nil {
		return LoRAUnknown
	}
	delete(header, "__metadata__")
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	return classifyTensorNames(names)
}

var errBadGGUF = errors.New("invalid GGUF header")

// ggufReader reads a GGUF header. The first error sticks. Every count and
// length in the file is bounded by the bytes that are left of the budget,
// because each item costs at least one byte.
type ggufReader struct {
	r    *bufio.Reader
	left uint64
	err  error
}

func (g *ggufReader) take(n uint64) bool {
	if g.err == nil && n > g.left {
		g.err = errBadGGUF
	}
	if g.err != nil {
		return false
	}
	g.left -= n
	return true
}

func (g *ggufReader) skip(n uint64) {
	if g.take(n) {
		_, g.err = g.r.Discard(int(n))
	}
}

func (g *ggufReader) uint(size uint64) uint64 {
	var b [8]byte
	if !g.take(size) {
		return 0
	}
	if _, g.err = io.ReadFull(g.r, b[:size]); g.err != nil {
		return 0
	}
	return binary.LittleEndian.Uint64(b[:])
}

func (g *ggufReader) string() string {
	n := g.uint(8)
	if n > maxGGUFName {
		// Only a value can be this long (a chat template); names cannot.
		g.skip(n)
		return ""
	}
	if !g.take(n) {
		return ""
	}
	b := make([]byte, n)
	_, g.err = io.ReadFull(g.r, b)
	return string(b)
}

// GGUF metadata value types.
const (
	ggufString = 8
	ggufArray  = 9
)

// ggufScalarSize is the size in bytes of each fixed-size value type.
var ggufScalarSize = map[uint64]uint64{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}

func (g *ggufReader) skipValue(typ uint64, depth int) {
	switch typ {
	case ggufString:
		g.skip(g.uint(8))
	case ggufArray:
		elem, count := g.uint(4), g.uint(8)
		if size, ok := ggufScalarSize[elem]; ok {
			if count > g.left {
				g.err = errBadGGUF
				return
			}
			g.skip(count * size)
			return
		}
		if depth >= maxGGUFArrayDepth {
			g.err = errBadGGUF
			return
		}
		for i := uint64(0); i < count && g.err == nil; i++ {
			g.skipValue(elem, depth+1)
		}
	default:
		size, ok := ggufScalarSize[typ]
		if !ok {
			g.err = errBadGGUF
			return
		}
		g.skip(size)
	}
}

// ggufStatus reads the metadata and, when general.type does not settle it,
// the tensor names.
func ggufStatus(f *os.File) LoRAStatus {
	g := &ggufReader{r: bufio.NewReader(f), left: maxGGUFHeader}
	var magic [4]byte
	if _, err := io.ReadFull(g.r, magic[:]); err != nil || string(magic[:]) != "GGUF" {
		return LoRAUnknown
	}
	// Version 1 has other integer sizes; a big-endian file reads as a huge
	// version.
	if v := g.uint(4); v != 2 && v != 3 {
		return LoRAUnknown
	}
	tensors, kvs := g.uint(8), g.uint(8)
	var generalType, adapterType string
	for i := uint64(0); i < kvs && g.err == nil; i++ {
		key, typ := g.string(), g.uint(4)
		switch {
		case typ == ggufString && key == "general.type":
			generalType = g.string()
		case typ == ggufString && key == "adapter.type":
			adapterType = g.string()
		default:
			g.skipValue(typ, 0)
		}
		// Stop before the tokenizer when the file already said what it is.
		switch {
		case generalType == "adapter" && adapterType == "lora":
			return LoRAYes
		case generalType == "adapter" && adapterType != "":
			return LoRANo
		case generalType == "model" || generalType == "mmproj" || generalType == "imatrix":
			return LoRANo
		}
	}
	var names []string
	for i := uint64(0); i < tensors && g.err == nil; i++ {
		names = append(names, g.string())
		dims := g.uint(4)
		if dims > 8 {
			return LoRAUnknown
		}
		g.skip(dims*8 + 4 + 8) // dimensions, type, offset
	}
	if g.err != nil {
		return LoRAUnknown
	}
	return classifyTensorNames(names)
}
