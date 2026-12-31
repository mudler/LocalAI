// SPDX-License-Identifier: MIT
package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("addons lint", func() {
	manifest := `{"schemaVersion":1,"id":"sample","version":"1.2.3","executable":"bin/sample","os":"linux","arch":"amd64","host":{"min":1,"max":2},"api":{"min":2,"max":2},"protocol":{"min":1,"max":1},"dataFormat":{"min":1,"max":2},"capabilities":{"service":true}}`
	writeZip := func(exec bool) string {
		var b bytes.Buffer
		Expect(zipformat.Write(&b, "sample", "1.2.3", "linux", "amd64", "bin/sample", []zipformat.Entry{
			{Name: "manifest.json", Data: []byte(manifest)}, {Name: "bin/sample", Data: []byte("x"), Exec: exec},
		})).To(Succeed())
		p := filepath.Join(GinkgoT().TempDir(), "sample.zip")
		Expect(os.WriteFile(p, b.Bytes(), 0o600)).To(Succeed())
		return p
	}
	parse := func(args ...string) *AddonsLintCMD {
		var command struct {
			Addons AddonsCMD `cmd:"" name:"addons"`
		}
		p, err := kong.New(&command, kong.Vars{"basepath": GinkgoT().TempDir()})
		Expect(err).NotTo(HaveOccurred())
		_, err = p.Parse(append([]string{"addons", "lint"}, args...))
		Expect(err).NotTo(HaveOccurred())
		return &command.Addons.Lint
	}

	It("passes a good zip", func() {
		c := parse(writeZip(true))
		var out bytes.Buffer
		c.output = &out
		Expect(c.Run(nil)).To(Succeed())
		Expect(out.String()).To(ContainSubstring("sample 1.2.3"))
		Expect(out.String()).To(ContainSubstring("ok: no errors"))
	})

	It("names the broken rule of a zip and fails", func() {
		c := parse(writeZip(false))
		var out bytes.Buffer
		c.output = &out
		Expect(c.Run(nil)).To(MatchError(errLintFailed))
		Expect(out.String()).To(ContainSubstring("executable_not_runnable"))
		Expect(out.String()).To(ContainSubstring("failed: 1 error(s)"))
	})

	It("refuses a file that is not a zip, as a finding", func() {
		p := filepath.Join(GinkgoT().TempDir(), "x.zip")
		Expect(os.WriteFile(p, []byte("nope"), 0o600)).To(Succeed())
		c := parse(p)
		var out bytes.Buffer
		c.output = &out
		Expect(c.Run(nil)).To(MatchError(errLintFailed))
		Expect(out.String()).To(ContainSubstring("zip_invalid:bad_zip"))
	})

	It("lints a folder, and a source tree with --source", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600)).To(Succeed())

		c := parse(dir)
		c.output = &bytes.Buffer{}
		Expect(c.Run(nil)).To(MatchError(errLintFailed))

		c = parse("--source", dir)
		var out bytes.Buffer
		c.output = &out
		Expect(c.Run(nil)).To(Succeed())
		Expect(out.String()).To(ContainSubstring("ok: no errors"))
	})

	It("writes a JSON report", func() {
		c := parse("--json", writeZip(false))
		var out bytes.Buffer
		c.output = &out
		Expect(c.Run(nil)).To(MatchError(errLintFailed))
		var rep struct {
			ID       string
			Findings []struct{ Severity, Code string }
		}
		Expect(json.Unmarshal(out.Bytes(), &rep)).To(Succeed())
		Expect(rep.ID).To(Equal("sample"))
		Expect(rep.Findings).NotTo(BeEmpty())
		// On a host that is not linux/amd64 the report also carries an
		// other_platform warning, so look the finding up by its code.
		var codes []string
		for _, f := range rep.Findings {
			codes = append(codes, f.Code)
		}
		Expect(codes).To(ContainElement("executable_not_runnable"))
	})

	It("reports a path that does not exist", func() {
		c := parse(filepath.Join(GinkgoT().TempDir(), "missing"))
		c.output = &bytes.Buffer{}
		Expect(c.Run(nil)).To(HaveOccurred())
	})
})
