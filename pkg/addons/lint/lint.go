// SPDX-License-Identifier: MIT

// Package lint checks an unpacked add-on against the add-on contract before it
// is installed. It applies the same rules the installer applies when it stages
// a package (manifest, declared files, images, skills), but it keeps going
// after the first failure and reports every finding, so an author fixes a
// package in one round instead of one refusal at a time. It installs nothing,
// runs nothing and writes nothing.
package lint

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Severity of a finding.
type Severity string

const (
	// Error is a rule the installer refuses a package for.
	Error Severity = "error"
	// Warning is something the installer accepts but an author should fix.
	Warning Severity = "warning"
)

// Codes of a finding. They are stable: scripts may match on them.
const (
	CodeManifestMissing   = "manifest_missing"
	CodeManifestInvalid   = "manifest_invalid"
	CodeHostIncompatible  = "host_incompatible"
	CodeExecutableMissing = "executable_missing"
	CodeExecutableMode    = "executable_not_runnable"
	CodeAssetMissing      = "ui_asset_missing"
	CodeImageInvalid      = "image_invalid"
	CodeSkillsInvalid     = "skills_invalid"
	CodeNoSkill           = "no_skill"
	CodeOtherPlatform     = "other_platform"
	CodeZipInvalid        = "zip_invalid"
)

// Finding is one broken rule.
type Finding struct {
	Severity Severity `json:"severity"`
	Code     string   `json:"code"`
	// Path is the file of the package the finding is about, when there is one.
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// Report is the result of a lint run.
type Report struct {
	// ID and Version are those of the manifest, empty when it cannot be read.
	ID       string    `json:"id,omitempty"`
	Version  string    `json:"version,omitempty"`
	Findings []Finding `json:"findings"`
}

// Errors counts the findings the installer would refuse the package for.
func (r Report) Errors() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == Error {
			n++
		}
	}
	return n
}

// OK reports whether the package has no error. Warnings do not count.
func (r Report) OK() bool { return r.Errors() == 0 }

func (r *Report) add(s Severity, code, p, format string, a ...any) {
	r.Findings = append(r.Findings, Finding{Severity: s, Code: code, Path: p, Message: fmt.Sprintf(format, a...)})
}

// AddZipError records the refusal of a zip (its shape, paths, sizes or digests)
// as a finding. Callers that verify a zip before they unpack it use it so that
// the report has one format. reason is the code of the refusal, such as
// "digest_mismatch"; the finding code is CodeZipInvalid with it appended.
func (r *Report) AddZipError(reason, message string) {
	code := CodeZipInvalid
	if reason != "" {
		code += ":" + reason
	}
	r.add(Error, code, "", "%s", message)
}

// Options tune a run.
type Options struct {
	// Host is the host the manifest is checked against. The zero value is
	// this build of LocalAI on the platform the manifest names.
	Host *contract.HostCompatibility
	// Skills verifies the skills/ folder of the package, nil when the package
	// has none. Wiring the verifier of the installer keeps the two in step;
	// when it is nil the skills are not checked.
	Skills func(skills fs.FS, m contract.Manifest) error
	// GOOS is the system whose rule for a runnable executable applies. It is
	// the system the manifest names when empty.
	GOOS string
	// Source says the folder is a source tree, not a built package: the
	// executable is not built yet, so it is not checked. UI files and images
	// still are.
	Source bool
	// ExecBit reports whether the package records the owner execute bit of a
	// file. A caller that unpacked a zip sets it from the zip entries, because
	// Windows does not keep the bit on disk. When it is nil the mode of the
	// file is read, and on Windows the bit is not checked.
	ExecBit func(name string) bool
}

// Dir lints the unpacked package in dir.
func Dir(dir string, opt Options) Report {
	rep := Report{Findings: []Finding{}}
	root, err := os.OpenRoot(dir)
	if err != nil {
		rep.add(Error, CodeManifestMissing, "", "cannot open %s: %v", dir, err)
		return rep
	}
	defer func() { _ = root.Close() }()

	m, parsed, ok := readManifest(root, &rep)
	if !ok {
		return rep
	}
	rep.ID, rep.Version = m.ID, m.Version

	// A manifest that failed to parse has been reported already; checking it
	// against the host would repeat the same finding.
	host := hostFor(m, opt)
	if err := contract.ValidateManifest(m, host); err != nil && parsed {
		var fl *contract.FeatureLevelRefusal
		var sdk *contract.SDKRefusal
		if errors.As(err, &fl) || errors.As(err, &sdk) {
			rep.add(Error, CodeHostIncompatible, "manifest.json", "%v: %s", err, refusalDetail(err))
		} else {
			rep.add(Error, CodeHostIncompatible, "manifest.json", "%v", err)
		}
	}
	if opt.Host == nil && (m.OS != runtime.GOOS || m.Arch != runtime.GOARCH) {
		rep.add(Warning, CodeOtherPlatform, "manifest.json", "the package is for %s/%s; this machine is %s/%s, so it cannot be installed here", m.OS, m.Arch, runtime.GOOS, runtime.GOARCH)
	}

	goos := opt.GOOS
	if goos == "" {
		goos = m.OS
	}
	if !opt.Source {
		lintExecutable(root, m, goos, opt.ExecBit, &rep)
	}
	if u := m.Capabilities.UI; u != nil {
		for _, a := range append([]string{u.Entry}, u.CSS...) {
			if !regularFile(root, a) {
				rep.add(Error, CodeAssetMissing, a, "the UI file %s is declared by the manifest but is not a regular file in the package", a)
			}
		}
		if u.Icon != "" {
			checkImage(root, u.Icon, contract.IconTypes, &rep)
		}
		if u.Glyph != "" {
			checkImage(root, u.Glyph, contract.GlyphTypes, &rep)
		}
	}
	lintSkills(root, m, opt, &rep)
	return rep
}

func refusalDetail(err error) string {
	var fl *contract.FeatureLevelRefusal
	var sdk *contract.SDKRefusal
	switch {
	case errors.As(err, &fl):
		return fmt.Sprintf("the manifest needs feature level %d, this LocalAI has %d", fl.Need, fl.Host)
	case errors.As(err, &sdk):
		return fmt.Sprintf("the UI needs SDK %d to %d, this LocalAI has %d", sdk.Min, sdk.Max, sdk.Host)
	}
	return ""
}

func hostFor(m contract.Manifest, opt Options) contract.HostCompatibility {
	if opt.Host != nil {
		return *opt.Host
	}
	return contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion, DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: m.OS, Arch: m.Arch}
}

// readManifest returns the manifest, whether it passed the host-free rules of
// ParseManifest, and whether the run can go on to check the files.
func readManifest(root *os.Root, rep *Report) (m contract.Manifest, parsed, ok bool) {
	info, err := root.Lstat("manifest.json")
	if err != nil || !info.Mode().IsRegular() {
		rep.add(Error, CodeManifestMissing, "manifest.json", "the package has no manifest.json at its root")
		return m, false, false
	}
	if info.Size() > contract.DefaultLimits().ManifestBytes {
		rep.add(Error, CodeManifestInvalid, "manifest.json", "manifest.json is larger than %d bytes", contract.DefaultLimits().ManifestBytes)
		return m, false, false
	}
	f, err := root.Open("manifest.json")
	if err != nil {
		rep.add(Error, CodeManifestMissing, "manifest.json", "manifest.json cannot be read")
		return m, false, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, contract.DefaultLimits().ManifestBytes+1))
	if err != nil {
		rep.add(Error, CodeManifestMissing, "manifest.json", "manifest.json cannot be read")
		return m, false, false
	}
	m, err = contract.ParseManifest(b)
	if err != nil {
		// ParseManifest also applies the rules of the contract that need no
		// host. Its message names the rule; it never echoes file content.
		rep.add(Error, CodeManifestInvalid, "manifest.json", "%v", err)
		// A manifest that parsed far enough to have an identity still gets the
		// file checks, so one round shows every problem.
		return m, false, m.ID != "" && m.Executable != ""
	}
	return m, true, true
}

func regularFile(root *os.Root, name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	info, err := root.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

// lintExecutable applies the installer's rule: the declared executable is a
// regular file, and it is runnable on the system the package is for. Windows
// has no execute bit, so there the name must end in .exe; a package that runs
// in WSL 2 is a Linux program and is not checked for a bit.
func lintExecutable(root *os.Root, m contract.Manifest, goos string, execBit func(string) bool, rep *Report) {
	if !fs.ValidPath(m.Executable) {
		return // ValidateManifest already reported the path
	}
	info, err := root.Lstat(m.Executable)
	if err != nil || !info.Mode().IsRegular() {
		rep.add(Error, CodeExecutableMissing, m.Executable, "the executable %s named by the manifest is not a regular file in the package", m.Executable)
		return
	}
	if m.RunsInWSL() {
		return
	}
	if goos == "windows" {
		if !strings.EqualFold(path.Ext(m.Executable), ".exe") {
			rep.add(Error, CodeExecutableMode, m.Executable, "a Windows executable must have a name that ends in .exe")
		}
		return
	}
	if execBit == nil {
		if runtime.GOOS == "windows" {
			return // the file system cannot say
		}
		execBit = func(string) bool { return info.Mode()&0o100 != 0 }
	}
	if !execBit(m.Executable) {
		rep.add(Error, CodeExecutableMode, m.Executable, "the executable %s does not have the owner execute bit (chmod +x)", m.Executable)
	}
}

// checkImage mirrors the installer's image rule: an allowed extension, a
// regular file of a bounded size, and bytes that carry the signature of the
// type the extension claims.
func checkImage(root *os.Root, name string, types map[string]string, rep *Report) {
	media := types[strings.ToLower(path.Ext(name))]
	if media == "" || !fs.ValidPath(name) {
		rep.add(Error, CodeImageInvalid, name, "%s is not an image path of an allowed type", name)
		return
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		rep.add(Error, CodeImageInvalid, name, "the image %s is declared by the manifest but is not a regular file in the package", name)
		return
	}
	if info.Size() <= 0 || info.Size() > contract.MaxIconBytes {
		rep.add(Error, CodeImageInvalid, name, "the image %s must be between 1 and %d bytes", name, contract.MaxIconBytes)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		rep.add(Error, CodeImageInvalid, name, "the image %s cannot be read", name)
		return
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 12)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	var ok bool
	switch media {
	case "image/png":
		ok = bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		ok = bytes.HasPrefix(head, []byte{0xff, 0xd8, 0xff})
	case "image/webp":
		ok = len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP"
	}
	if !ok {
		rep.add(Error, CodeImageInvalid, name, "the bytes of %s are not a %s image", name, media)
	}
}

func lintSkills(root *os.Root, m contract.Manifest, opt Options, rep *Report) {
	if len(m.Capabilities.Tools) > 0 && len(m.Capabilities.SkillDefinitions) == 0 {
		rep.add(Warning, CodeNoSkill, "", "the add-on has tools but no skill; the assistant gets no guidance on when to use them")
	}
	if opt.Skills == nil {
		return
	}
	var skills fs.FS
	if info, err := root.Lstat(contract.SkillsDir); err == nil {
		if !info.IsDir() {
			rep.add(Error, CodeSkillsInvalid, contract.SkillsDir, "%s is not a folder", contract.SkillsDir)
			return
		}
		sub, err := fs.Sub(root.FS(), contract.SkillsDir)
		if err != nil {
			rep.add(Error, CodeSkillsInvalid, contract.SkillsDir, "%s cannot be read", contract.SkillsDir)
			return
		}
		skills = sub
	}
	if err := opt.Skills(skills, m); err != nil {
		rep.add(Error, CodeSkillsInvalid, contract.SkillsDir, "%v", err)
	}
}
