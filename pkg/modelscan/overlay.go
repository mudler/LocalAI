package modelscan

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// Prefixes of well-known container and executable formats. Any of them at the
// start of the data after the last tensor means something was appended.
var fileSignatures = []struct {
	name  string
	magic []byte
}{
	{"MZ/PE executable", []byte("MZ")},
	{"ELF executable", []byte{0x7f, 'E', 'L', 'F'}},
	{"Mach-O executable", []byte{0xfe, 0xed, 0xfa, 0xce}},
	{"Mach-O executable", []byte{0xfe, 0xed, 0xfa, 0xcf}},
	{"Mach-O executable", []byte{0xce, 0xfa, 0xed, 0xfe}},
	{"Mach-O executable", []byte{0xcf, 0xfa, 0xed, 0xfe}},
	{"Mach-O fat binary / Java class", []byte{0xca, 0xfe, 0xba, 0xbe}},
	{"ZIP archive", []byte("PK\x03\x04")},
	{"gzip stream", []byte{0x1f, 0x8b, 0x08}},
	{"7-Zip archive", []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}},
	{"RAR archive", []byte("Rar!\x1a\x07")},
	{"xz stream", []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}},
	{"bzip2 stream", []byte("BZh")},
	{"zstd stream", []byte{0x28, 0xb5, 0x2f, 0xfd}},
	{"shell script", []byte("#!")},
}

// Short instruction sequences used by position-independent shellcode to make a
// raw system call, each followed by a return. They are heuristics: a match in
// the bytes after the weights is never legitimate, so it is reported as
// malicious, but a match is not proof of a working payload.
var syscallStubs = []struct {
	name string
	pat  []byte
}{
	{"x86-64 syscall; ret", []byte{0x0f, 0x05, 0xc3}},
	{"x86 int 0x80; ret", []byte{0xcd, 0x80, 0xc3}},
	{"AArch64 svc #0; ret (Linux)", []byte{0x01, 0x00, 0x00, 0xd4, 0xc0, 0x03, 0x5f, 0xd6}},
	{"AArch64 svc #0x80; ret (macOS)", []byte{0x01, 0x10, 0x00, 0xd4, 0xc0, 0x03, 0x5f, 0xd6}},
}

func entropy(b []byte) float64 {
	if len(b) == 0 {
		return 0
	}
	var counts [256]int
	for _, c := range b {
		counts[c]++
	}
	n := float64(len(b))
	var e float64
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			e -= p * math.Log2(p)
		}
	}
	return e
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// hasEmbeddedPE finds an "MZ" header whose e_lfanew points at "PE\0\0".
func hasEmbeddedPE(b []byte) (int, bool) {
	from := 0
	for {
		i := bytes.Index(b[from:], []byte("MZ"))
		if i < 0 {
			return 0, false
		}
		i += from
		if i+0x40 <= len(b) {
			lfanew := int64(binary.LittleEndian.Uint32(b[i+0x3c:]))
			if lfanew >= 0x40 && lfanew < 1<<20 {
				p := int64(i) + lfanew
				if p+4 <= int64(len(b)) && bytes.Equal(b[p:p+4], []byte("PE\x00\x00")) {
					return i, true
				}
			}
		}
		from = i + 2
	}
}

// analyzeOverlay inspects the bytes after the last tensor. sample is the
// (possibly truncated) start of the region and total its real length.
func analyzeOverlay(rep *Report, sample []byte, total int64, offset int64) {
	if allZero(sample) && int64(len(sample)) == total {
		rep.add("overlay_zero_padding", SeverityInfo, fmt.Sprintf("%d zero bytes after the last tensor (offset %d)", total, offset))
		return
	}
	flagged := false
	for _, s := range fileSignatures {
		if bytes.HasPrefix(sample, s.magic) {
			rep.add("overlay_signature", SeverityMalicious, fmt.Sprintf("%s signature at offset %d, right after the last tensor", s.name, offset))
			flagged = true
			break
		}
	}
	if !flagged {
		if i, ok := hasEmbeddedPE(sample); ok {
			rep.add("overlay_signature", SeverityMalicious, fmt.Sprintf("embedded PE executable at offset %d", offset+int64(i)))
			flagged = true
		}
	}
	for _, s := range syscallStubs {
		if i := bytes.Index(sample, s.pat); i >= 0 {
			rep.add("overlay_syscall_stub", SeverityMalicious, fmt.Sprintf("%s instruction sequence at offset %d", s.name, offset+int64(i)))
			flagged = true
		}
	}
	if !flagged {
		rep.add("overlay_trailing_data", SeveritySuspicious,
			fmt.Sprintf("%d unexplained bytes after the last tensor (offset %d, entropy %.2f bits/byte over the first %d bytes)", total, offset, entropy(sample), len(sample)))
	}
}
