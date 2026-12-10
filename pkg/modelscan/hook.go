package modelscan

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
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

type warningSinkKey struct{}

// WithWarningSink returns a context whose downloads report every scan finding
// to sink, as one short line per file, next to the log warning. The gallery
// operation uses it to show the finding in the web UI.
func WithWarningSink(ctx context.Context, sink func(line string)) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, warningSinkKey{}, sink)
}

// CheckDownloadedContext is CheckDownloaded plus the warning sink of ctx.
func CheckDownloadedContext(ctx context.Context, path string, warn func(msg string, args ...any)) *Report {
	rep := CheckDownloaded(path, warn)
	if sink, ok := ctx.Value(warningSinkKey{}).(func(string)); ok && rep != nil {
		if line := rep.WarningLine(); line != "" {
			sink(line)
		}
	}
	return rep
}

// WarningLine is the one-line, user-facing summary of a report that is not
// clean, or "" for a clean one. It names the file and the verdict, never the
// full path.
func (r *Report) WarningLine() string {
	switch r.Verdict {
	case VerdictClean:
		return ""
	case VerdictError:
		return "GGUF scan could not analyze " + filepath.Base(r.Path) + ": " + r.Error
	}
	var msgs []string
	for _, f := range r.Findings {
		if f.Severity != SeverityInfo {
			msgs = append(msgs, f.ID+": "+f.Message)
		}
	}
	return "GGUF scan: " + filepath.Base(r.Path) + " is " + string(r.Verdict) + " (" + strings.Join(msgs, "; ") + "). The file was kept; inspect it with `local-ai models scan`."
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
