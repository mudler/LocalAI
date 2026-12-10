// Package modelscan is a small, pure-Go static scanner for GGUF model files.
//
// It never executes anything it reads. It looks for the supply-chain tricks
// documented for weaponised GGUF files: payloads appended after the last
// tensor, non-zero bytes hidden in alignment padding, tensors that point
// outside the file, known malware strings and poisoned chat templates.
//
// The design follows Root0ne/gguf-radar (MIT, https://github.com/Root0ne/gguf-radar)
// and ports a subset of its checks. See rules.go for the attribution of the
// ported detection rules.
package modelscan

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Verdict is the overall result of a scan.
type Verdict string

const (
	// VerdictClean means no check flagged the file.
	VerdictClean Verdict = "CLEAN"
	// VerdictSuspicious means something unexplained was found.
	VerdictSuspicious Verdict = "SUSPICIOUS"
	// VerdictMalicious means a signature, stub or known-bad pattern matched.
	VerdictMalicious Verdict = "MALICIOUS"
	// VerdictError means the file could not be analysed. It is never CLEAN.
	VerdictError Verdict = "ERROR"
)

// Process exit codes of the scan command, mirroring gguf-radar.
const (
	ExitClean   = 0
	ExitError   = 1
	ExitFlagged = 2
)

// Severity of a single finding.
type Severity string

const (
	SeverityInfo       Severity = "info"
	SeveritySuspicious Severity = "suspicious"
	SeverityMalicious  Severity = "malicious"
)

// Finding is one thing a check reported.
type Finding struct {
	// ID is a stable machine-readable identifier such as "overlay_signature".
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
}

// Report is the result of scanning one file.
type Report struct {
	Path          string    `json:"path"`
	Verdict       Verdict   `json:"verdict"`
	Size          int64     `json:"size"`
	GGUFVersion   uint32    `json:"gguf_version,omitempty"`
	TensorCount   uint64    `json:"tensor_count,omitempty"`
	TemplateCount int       `json:"template_count,omitempty"`
	Findings      []Finding `json:"findings"`
	Error         string    `json:"error,omitempty"`
}

func (r *Report) add(id string, sev Severity, msg string) {
	r.Findings = append(r.Findings, Finding{ID: id, Severity: sev, Message: SafeText(msg)})
}

// finalize derives the verdict from the findings. An error always wins over
// CLEAN but never hides a malicious finding.
func (r *Report) finalize() {
	v := VerdictClean
	for _, f := range r.Findings {
		switch f.Severity {
		case SeverityMalicious:
			v = VerdictMalicious
		case SeveritySuspicious:
			if v != VerdictMalicious {
				v = VerdictSuspicious
			}
		}
	}
	if r.Error != "" && v == VerdictClean {
		v = VerdictError
	}
	r.Verdict = v
}

// Flagged reports whether the verdict is SUSPICIOUS or MALICIOUS.
func (r *Report) Flagged() bool {
	return r.Verdict == VerdictSuspicious || r.Verdict == VerdictMalicious
}

// JSON renders the report as indented JSON.
func (r *Report) JSON() ([]byte, error) { return json.MarshalIndent(r, "", "  ") }

// ExitCode maps a set of reports to the process exit code: 2 when any file is
// flagged, else 1 when any could not be read, else 0.
func ExitCode(reports []*Report) int {
	code := ExitClean
	for _, r := range reports {
		switch {
		case r.Flagged():
			return ExitFlagged
		case r.Verdict == VerdictError:
			code = ExitError
		}
	}
	return code
}

// SafeText escapes control characters so attacker-controlled strings (tensor
// names, template snippets) cannot inject terminal escape sequences into logs.
func SafeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == unicode.ReplacementChar || unicode.IsControl(r):
			b.WriteString(`\u`)
			const hex = "0123456789abcdef"
			b.WriteByte(hex[(r>>12)&0xf])
			b.WriteByte(hex[(r>>8)&0xf])
			b.WriteByte(hex[(r>>4)&0xf])
			b.WriteByte(hex[r&0xf])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ReportsJSON renders several reports as one indented JSON array.
func ReportsJSON(reports []*Report) ([]byte, error) { return json.MarshalIndent(reports, "", "  ") }
