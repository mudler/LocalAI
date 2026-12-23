package gallery_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Gallery simulator", func() {
	var state *system.SystemState

	BeforeEach(func() {
		dir, err := os.MkdirTemp("", "simulate")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(dir) })
		state, err = system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
	})

	issues := func(e gallery.SimulatedEntry, level string) string {
		var out []string
		for _, i := range e.Issues {
			if i.Level == level {
				out = append(out, i.Message)
			}
		}
		return strings.Join(out, "\n")
	}

	It("accepts an entry that describes itself through overrides and files", func() {
		entry := `
name: demo
description: a demo
license: mit
tags: [llm]
overrides:
  backend: llama-cpp
  parameters:
    model: demo.gguf
files:
  - filename: demo.gguf
    uri: https://example.com/demo.gguf
    sha256: ` + strings.Repeat("a", 64) + `
`
		report := gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{})
		Expect(report.Errors).To(BeEmpty())
		Expect(report.Entries).To(HaveLen(1))
		Expect(issues(report.Entries[0], "error")).To(BeEmpty())
		Expect(report.OK).To(BeTrue())
		Expect(report.Entries[0].Backend).To(Equal("llama-cpp"))
		Expect(report.Entries[0].Files).To(HaveLen(1))
		Expect(report.Entries[0].Files[0].Probe).To(Equal("skipped"))
	})

	It("uses the supplied shared config instead of fetching the entry url", func() {
		entry := `
name: shared
description: d
license: mit
tags: [llm]
url: http://127.0.0.1:9/base.yaml
`
		base := "name: base\nconfig_file: |\n  backend: llama-cpp\n  parameters:\n    model: x.gguf\n"
		report := gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{BaseConfig: base})
		Expect(issues(report.Entries[0], "error")).To(BeEmpty())
		Expect(report.Entries[0].Backend).To(Equal("llama-cpp"))
		Expect(report.Entries[0].BaseConfig).To(ContainSubstring("supplied"))
	})

	It("still refuses a loopback base config url", func() {
		entry := "name: loop\ndescription: d\nlicense: mit\ntags: [a]\nurl: http://127.0.0.1:9/base.yaml\n"
		report := gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{})
		Expect(report.OK).To(BeFalse())
		Expect(issues(report.Entries[0], "error")).To(ContainSubstring("refused"))
	})

	It("reports a missing name, an escaping filename and a malformed sha256", func() {
		report := gallery.SimulateGalleryEntries(context.Background(), state, "description: nameless\n", gallery.SimulateOptions{})
		Expect(report.OK).To(BeFalse())
		Expect(issues(report.Entries[0], "error")).To(ContainSubstring("no name"))

		entry := `
name: bad
overrides:
  backend: llama-cpp
files:
  - filename: ../escape.gguf
    uri: https://example.com/a
    sha256: abc
`
		report = gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{})
		Expect(report.OK).To(BeFalse())
		errs := issues(report.Entries[0], "error")
		Expect(errs).To(ContainSubstring("escapes"))
		Expect(errs).To(ContainSubstring("sha256"))
	})

	It("rejects an entry that installs nothing", func() {
		report := gallery.SimulateGalleryEntries(context.Background(), state, "name: empty\n", gallery.SimulateOptions{})
		Expect(report.OK).To(BeFalse())
		Expect(issues(report.Entries[0], "error")).To(ContainSubstring("installs nothing"))
	})

	It("checks every entry of a list", func() {
		list := "- name: a\n  overrides:\n    backend: llama-cpp\n- name: b\n"
		report := gallery.SimulateGalleryEntries(context.Background(), state, list, gallery.SimulateOptions{})
		Expect(report.Entries).To(HaveLen(2))
		Expect(report.OK).To(BeFalse())
		Expect(report.Entries[0].OK).To(BeTrue())
		Expect(report.Entries[1].OK).To(BeFalse())
	})

	It("probes file uris and reports an unreachable one", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ok" {
				w.WriteHeader(http.StatusPartialContent)
				return
			}
			http.NotFound(w, r)
		}))
		DeferCleanup(srv.Close)
		entry := "name: p\noverrides:\n  backend: llama-cpp\nfiles:\n  - filename: a.gguf\n    uri: " + srv.URL + "/ok\n    sha256: " + strings.Repeat("b", 64) +
			"\n  - filename: b.gguf\n    uri: " + srv.URL + "/missing\n    sha256: " + strings.Repeat("c", 64) + "\n"
		report := gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{Probe: true, ProbeClient: srv.Client()})
		files := report.Entries[0].Files
		Expect(files).To(HaveLen(2))
		Expect(files[0].Probe).To(Equal("reachable"))
		Expect(files[1].Probe).To(Equal("unreachable"))
		Expect(report.OK).To(BeFalse())
	})

	It("blocks a loopback file uri when probing with the real policy", func() {
		entry := "name: p\noverrides:\n  backend: llama-cpp\nfiles:\n  - filename: a.gguf\n    uri: http://127.0.0.1:9/a\n    sha256: " + strings.Repeat("b", 64) + "\n"
		report := gallery.SimulateGalleryEntries(context.Background(), state, entry, gallery.SimulateOptions{Probe: true})
		Expect(report.Entries[0].Files[0].Probe).To(Equal("blocked"))
		Expect(report.OK).To(BeFalse())
	})
})
