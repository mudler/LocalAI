package modelscan

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// maxOverlaySample bounds how many bytes after the last tensor are read.
const maxOverlaySample = 64 << 20

// ScanFile scans the GGUF file at path. It never returns a nil report; read
// problems are recorded in Report.Error with verdict ERROR.
func ScanFile(path string) *Report {
	rep := &Report{Path: SafeText(path), Findings: []Finding{}}
	f, err := os.Open(path)
	if err != nil {
		return failed(rep, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return failed(rep, err)
	}
	if !fi.Mode().IsRegular() {
		return failed(rep, errors.New("not a regular file"))
	}
	return scanReaderAt(rep, f, fi.Size())
}

// ScanReaderAt scans a GGUF file of the given size read through r.
func ScanReaderAt(name string, r io.ReaderAt, size int64) *Report {
	return scanReaderAt(&Report{Path: SafeText(name), Findings: []Finding{}}, r, size)
}

func failed(rep *Report, err error) *Report {
	rep.Error = SafeText(err.Error())
	rep.finalize()
	return rep
}

func readRegion(r io.ReaderAt, off int64, n int64) ([]byte, error) {
	buf := make([]byte, n)
	m, err := r.ReadAt(buf, off)
	if m == len(buf) {
		return buf, nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return buf[:m], err
}

func scanReaderAt(rep *Report, r io.ReaderAt, size int64) *Report {
	rep.Size = size
	defer rep.finalize()

	hdr, err := parseGGUF(r, size)
	if err != nil {
		rep.Error = SafeText(err.Error())
		// Still run the byte rules over the readable start of the file, so a
		// file crafted to break the parser does not hide known-bad strings.
		if buf, rerr := readRegion(r, 0, min(size, MaxHeaderBytes)); rerr == nil || len(buf) > 0 {
			runRules(rep, ScopeHeader, buf)
		}
		return rep
	}
	rep.GGUFVersion = hdr.Version
	rep.TensorCount = hdr.TensorCount
	rep.TemplateCount = len(hdr.Templates)
	for _, p := range hdr.Problems {
		rep.add("header_anomaly", SeveritySuspicious, p)
	}

	// Header region: bytes the loader reads, plus alignment padding.
	headerLen := min(hdr.DataStart, size)
	if headerLen > MaxHeaderBytes+1<<20 {
		headerLen = MaxHeaderBytes + 1<<20
	}
	headerBuf, err := readRegion(r, 0, headerLen)
	if err != nil {
		rep.Error = SafeText(err.Error())
		return rep
	}
	runRules(rep, ScopeHeader, headerBuf)
	if hdr.HeaderEnd < int64(len(headerBuf)) && !allZero(headerBuf[hdr.HeaderEnd:]) {
		rep.add("padding_nonzero", SeveritySuspicious, fmt.Sprintf("non-zero bytes in the alignment padding between the tensor table (offset %d) and the tensor data (offset %d)", hdr.HeaderEnd, hdr.DataStart))
	}

	if len(hdr.Templates) > MaxNamedTemplates+1 {
		rep.add("too_many_chat_templates", SeveritySuspicious, fmt.Sprintf("%d chat templates, more than the %d analyzed", len(hdr.Templates), MaxNamedTemplates+1))
	}
	for i, t := range hdr.Templates {
		if i > MaxNamedTemplates {
			break
		}
		analyzeTemplate(rep, t.Key, t)
	}

	// Tensor bounds and the expected end of file.
	expectedEnd := hdr.DataStart
	sizeKnown := true
	for _, t := range hdr.Tensors {
		start, ok := addU64(uint64(hdr.DataStart), t.Offset)
		if !ok || start > math.MaxInt64 {
			rep.add("tensor_out_of_bounds", SeveritySuspicious, fmt.Sprintf("tensor %q has an offset that overflows", SafeText(t.Name)))
			continue
		}
		if !t.KnownLen {
			sizeKnown = false
			if int64(start) >= size {
				rep.add("tensor_out_of_bounds", SeveritySuspicious, fmt.Sprintf("tensor %q (type %d) starts at offset %d, at or past the end of the file (%d bytes)", SafeText(t.Name), t.Type, start, size))
			}
			continue
		}
		end, ok := addU64(start, t.NBytes)
		if !ok || end > math.MaxInt64 {
			rep.add("tensor_out_of_bounds", SeveritySuspicious, fmt.Sprintf("tensor %q has a size that overflows", SafeText(t.Name)))
			continue
		}
		if int64(end) > size {
			rep.add("tensor_out_of_bounds", SeveritySuspicious, fmt.Sprintf("tensor %q ends at offset %d, past the end of the file (%d bytes)", SafeText(t.Name), end, size))
			continue
		}
		if int64(end) > expectedEnd {
			expectedEnd = int64(end)
		}
	}

	// Data after the last tensor.
	if !sizeKnown {
		rep.add("overlay_check_skipped", SeverityInfo, "the file has tensors of an unknown type; the trailing-data size check was skipped")
	} else if size > expectedEnd {
		total := size - expectedEnd
		sample, err := readRegion(r, expectedEnd, min(total, maxOverlaySample))
		if err != nil {
			rep.Error = SafeText(err.Error())
			return rep
		}
		analyzeOverlay(rep, sample, total, expectedEnd)
		runRules(rep, ScopeOverlay, sample)
	}
	return rep
}

func addU64(a, b uint64) (uint64, bool) {
	s := a + b
	return s, s >= a
}
