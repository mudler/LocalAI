package cli

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	cliContext "github.com/mudler/LocalAI/core/cli/context"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/skilltree"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/lint"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

// AddonsLintCMD checks an add-on against the add-on contract before it is
// installed. It applies the rules of the installer to a package and reports
// every finding, not only the first.
type AddonsLintCMD struct {
	Path   string `arg:"" name:"path" type:"path" help:"An add-on zip file, or the folder of an unpacked package"`
	Source bool   `name:"source" help:"The folder is a source tree: the executable is not built yet, so it is not checked"`
	JSON   bool   `name:"json" help:"Write the report as JSON"`

	// output receives the report. It is stdout when nil.
	output io.Writer
}

// errLintFailed is returned when the report holds an error, so the command
// exits with a failure status. The report itself has been written already.
var errLintFailed = errors.New("the add-on does not meet the contract")

func (c *AddonsLintCMD) Run(_ *cliContext.Context) error {
	w := c.output
	if w == nil {
		w = os.Stdout
	}
	rep, err := c.lint(context.Background())
	if err != nil {
		return err
	}
	if c.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		writeLintReport(w, c.Path, rep)
	}
	if !rep.OK() {
		return errLintFailed
	}
	return nil
}

func (c *AddonsLintCMD) lint(ctx context.Context) (lint.Report, error) {
	info, err := os.Stat(c.Path)
	if err != nil {
		return lint.Report{}, err
	}
	opt := lint.Options{Source: c.Source, Skills: verifyLintSkills}
	if info.IsDir() {
		return lint.Dir(c.Path, opt), nil
	}
	// A zip is checked as the installer checks it (shape, paths, sizes,
	// digests, manifest) and then, when that holds, unpacked into a private
	// folder and linted like any other package.
	if _, err := packages.InspectFile(ctx, c.Path, 0, 0); err != nil {
		rep := lint.Report{Findings: []lint.Finding{}}
		var fe *packages.FileError
		if errors.As(err, &fe) {
			rep.AddZipError(fe.Code, fe.Msg)
		} else {
			rep.AddZipError("", err.Error())
		}
		return rep, nil
	}
	dir, err := os.MkdirTemp("", "addon-lint-")
	if err != nil {
		return lint.Report{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	executable, err := unpackLintZip(c.Path, dir)
	if err != nil {
		return lint.Report{}, err
	}
	opt.Source = false
	opt.ExecBit = func(name string) bool { return executable[name] }
	return lint.Dir(dir, opt), nil
}

// verifyLintSkills is the check of the installer for the skills of a package.
func verifyLintSkills(skills fs.FS, m contract.Manifest) error {
	_, err := skilltree.Verify(skills, m)
	return err
}

// unpackLintZip writes the files of a zip that InspectFile has accepted into
// dir. The paths, entry types and sizes were verified there; the digest list
// is not a file of the package. It returns the names whose entry has the owner
// execute bit.
func unpackLintZip(p, dir string) (map[string]bool, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	executable := map[string]bool{}
	for _, zf := range zr.File {
		name, safe := zipformat.CleanName(zf)
		if !safe {
			return nil, fmt.Errorf("unsafe path in %s", p)
		}
		if zf.Mode().IsDir() || name == zipformat.ManifestName {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, err
		}
		mode := os.FileMode(0o600)
		if zf.Mode().Perm()&0o111 != 0 {
			mode = 0o700
		}
		executable[name] = zf.Mode().Perm()&0o100 != 0
		if err := copyZipEntry(zf, target, mode); err != nil {
			return nil, err
		}
	}
	return executable, nil
}

func copyZipEntry(zf *zip.File, target string, mode os.FileMode) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- inside a fresh private folder, the name was cleaned by zipformat.CleanName
	if err != nil {
		return err
	}
	if _, err = io.CopyN(out, rc, int64(zf.UncompressedSize64)); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeLintReport(w io.Writer, path string, rep lint.Report) {
	name := path
	if rep.ID != "" {
		name = fmt.Sprintf("%s %s (%s)", rep.ID, rep.Version, path)
	}
	_, _ = fmt.Fprintf(w, "lint: %s\n", name)
	warnings := 0
	for _, f := range rep.Findings {
		if f.Severity == lint.Warning {
			warnings++
		}
		where := ""
		if f.Path != "" {
			where = f.Path + ": "
		}
		_, _ = fmt.Fprintf(w, "%-8s%-24s %s%s\n", f.Severity, f.Code, where, f.Message)
	}
	if rep.OK() {
		_, _ = fmt.Fprintf(w, "ok: no errors, %d warning(s)\n", warnings)
		return
	}
	_, _ = fmt.Fprintf(w, "failed: %d error(s), %d warning(s)\n", rep.Errors(), warnings)
}
