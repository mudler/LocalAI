// SPDX-License-Identifier: MIT
package scripted

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Host runs the scriptrt binary of this server. The binary executes the
// untrusted script (registration runs it once), so it runs in a child with a
// time limit, a cleared environment and bounded output.
type Host struct {
	// Binary is the path of scriptrt. It must be the one of the release.
	Binary string
	// Timeout bounds each run; zero means 30 seconds.
	Timeout time.Duration
}

// MaxOutputBytes bounds what a run of scriptrt may print.
const MaxOutputBytes = 1 << 20

// Derived is what the host made of a source.
type Derived struct {
	Meta     Meta
	Manifest []byte    // the derived manifest.json, with the platform of the host binary
	Check    string    // the report of scriptrt --check
	Findings []Finding // lint findings and failures, errors first
}

// Derive writes the source to a private folder, runs scriptrt --check and
// --describe there and lints the manifest. A failure of the script is a
// finding, not an error: the caller shows it to the model or the person. An
// error is a fault of the server: no binary, no folder.
func (h Host) Derive(ctx context.Context, src Source) (Derived, error) {
	var d Derived
	if err := Check(src); err != nil {
		d.Findings = append(d.Findings, Finding{SeverityError, "source_invalid", err.Error()})
		return d, nil
	}
	d.Meta, _ = ParseMeta(src)
	if h.Binary == "" {
		return d, errors.New("scriptrt is not available on this server")
	}
	if _, err := os.Stat(h.Binary); err != nil {
		return d, fmt.Errorf("scriptrt is not available on this server: %w", err)
	}
	dir, err := os.MkdirTemp("", "scripted-*")
	if err != nil {
		return d, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := WriteTree(dir, src); err != nil {
		return d, err
	}
	report, out, runErr := h.run(ctx, dir, "--check")
	d.Check = report
	if runErr != nil {
		d.Findings = append(d.Findings, Finding{SeverityError, "check_failed", strings.TrimSpace(out)})
		return d, nil
	}
	manifest, out, runErr := h.run(ctx, dir, "--describe")
	if runErr != nil {
		d.Findings = append(d.Findings, Finding{SeverityError, "describe_failed", strings.TrimSpace(out)})
		return d, nil
	}
	d.Manifest = []byte(manifest)
	d.Findings = append(d.Findings, Lint(d.Manifest)...)
	sort.SliceStable(d.Findings, func(i, j int) bool {
		return d.Findings[i].Severity == SeverityError && d.Findings[j].Severity != SeverityError
	})
	return d, nil
}

// run returns stdout, and the text to show when it failed (stderr, then
// stdout).
func (h Host) run(ctx context.Context, dir string, mode string) (stdout, failure string, err error) {
	limit := h.Timeout
	if limit <= 0 {
		limit = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.Binary, mode, dir) // #nosec G204 -- the binary is the release's own scriptrt, the mode is fixed
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C", "TZ=UTC"}
	// A grandchild that keeps the pipes open must not outlive the limit.
	cmd.WaitDelay = time.Second
	var so, se capped
	cmd.Stdout, cmd.Stderr = &so, &se
	err = cmd.Run()
	if ctx.Err() != nil {
		return so.String(), fmt.Sprintf("scriptrt %s ran longer than %s and was stopped", mode, limit), ctx.Err()
	}
	if err != nil {
		msg := se.String()
		if strings.TrimSpace(msg) == "" {
			msg = so.String()
		}
		return so.String(), msg, err
	}
	return so.String(), "", nil
}

// WriteTree writes the files under dir, creating folders.
func WriteTree(dir string, src Source) error {
	for p, text := range src {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// capped keeps the first MaxOutputBytes and drops the rest.
type capped struct{ b bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := MaxOutputBytes - c.b.Len(); room > 0 {
		c.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
func (c *capped) String() string { return c.b.String() }
