package modelscan

import (
	"bytes"
	"io"
	"os"
	"strings"
)

// LooksLikeGGUF reports whether path is a regular file that starts with the
// GGUF magic. A directory, a missing file or any other content gives false.
func LooksLikeGGUF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return bytes.Equal(magic[:], []byte("GGUF"))
}

// CheckDownloaded is the post-download hook. It scans path when it is a GGUF
// file and reports anything notable through warn (an xlog.Warn-style
// function). It never blocks: the installer keeps the file whatever the
// verdict. Files that are not GGUF are ignored.
func CheckDownloaded(path string, warn func(msg string, args ...any)) *Report {
	if !LooksLikeGGUF(path) {
		return nil
	}
	rep := ScanFile(path)
	switch rep.Verdict {
	case VerdictClean:
	case VerdictError:
		warn("GGUF scan could not analyze the downloaded model file", "path", rep.Path, "error", rep.Error)
	default:
		var msgs []string
		for _, f := range rep.Findings {
			if f.Severity != SeverityInfo {
				msgs = append(msgs, f.ID+": "+f.Message)
			}
		}
		warn("GGUF scan flagged the downloaded model file; it was kept (scan is warn-only). Inspect it with `local-ai models scan`",
			"path", rep.Path, "verdict", string(rep.Verdict), "findings", strings.Join(msgs, "; "))
	}
	return rep
}
