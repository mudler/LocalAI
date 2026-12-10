// SPDX-License-Identifier: MIT
package artifacts

import (
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// addonRequest is a read that names no resource.
func (f *fixture) addonRequest(op string) contract.Request {
	r := f.request(op)
	r.ResourceID = ""
	return r
}

func (f *fixture) ingestAddon(actor contract.Actor, op, handle, body string) Artifact {
	f.rt.text(handle, body)
	art, err := f.arts.Ingest(context.Background(), actor, f.addonRequest(op), out(handle, "report.csv", "text/csv", len(body)))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, art.State).To(Equal(gateway.ArtifactComplete))
	return art
}

// stallWriter blocks on its first write until released.
type stallWriter struct {
	bytes.Buffer
	started, release chan struct{}
	stalled          bool
}

func (w *stallWriter) Write(p []byte) (int, error) {
	if !w.stalled {
		w.stalled = true
		close(w.started)
		<-w.release
	}
	return w.Buffer.Write(p)
}

var _ = Describe("file results of a read that names no resource", func() {
	bg := context.Background()
	source := []gateway.ArtifactResource{{AddonID: "sample", ResourceID: "*"}}

	// refusals are the changes after which the principal may not have the file.
	refusals := map[string]func(*fixture) (undo func()){
		"an account without the add-on": func(f *fixture) func() {
			f.accounts.deny("alice", "sample", true)
			return func() { f.accounts.deny("alice", "sample", false) }
		},
		"a held add-on": func(f *fixture) func() {
			release, err := f.policy.HoldAddon(bg, "sample")
			Expect(err).NotTo(HaveOccurred())
			return release
		},
		"a disabled add-on": func(f *fixture) func() {
			f.addon.set(func(s *AddonState) { s.Enabled = false })
			return func() { f.addon.set(func(s *AddonState) { s.Enabled = true }) }
		},
		"a new generation": func(f *fixture) func() {
			f.addon.set(func(s *AddonState) { s.Generation = 2 })
			return func() { f.addon.set(func(s *AddonState) { s.Generation = 1 }) }
		},
	}

	It("ingests and downloads for its principal, with the add-on as the source", func() {
		f := newFixture()
		art := f.ingestAddon(f.alice, "export-1", "h1", "mine")
		Expect(art.Sources).To(Equal(source))
		body, err := f.download(f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal("mine"))
		env := f.rt.envelopes()
		Expect(env).To(HaveLen(1))
		Expect(env[0].Authority.Actor).To(Equal(f.alice))
		Expect(env[0].Request.ResourceID).To(BeEmpty())
	})

	It("finishes a background transfer", func() {
		f := newFixture()
		f.rt.text("h1", "mine")
		art, err := f.arts.Start(bg, f.alice, f.addonRequest("export-1"), out("h1", "report.csv", "text/csv", 4))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.settled(f.alice, art.ID).State).To(Equal(gateway.ArtifactComplete))
	})

	It("answers another principal like an unknown identifier", func() {
		f := newFixture()
		art := f.ingestAddon(f.alice, "export-1", "h1", "mine")
		_, err := f.arts.Status(bg, f.bob, art.ID)
		Expect(err).To(MatchError(ErrNotFound))
		body, err := f.download(f.bob, art.ID)
		Expect(err).To(MatchError(ErrNotFound))
		Expect(body).To(BeEmpty())
		// The same operation and handle of another person is another artifact.
		other := f.ingestAddon(f.bob, "export-1", "h1", "mine")
		Expect(other.ID).NotTo(Equal(art.ID))
	})

	for name, refuse := range refusals {
		It("refuses the download for "+name, func() {
			f := newFixture()
			art := f.ingestAddon(f.alice, "export-1", "h1", "mine")
			undo := refuse(f)
			body, err := f.download(f.alice, art.ID)
			Expect(err).To(HaveOccurred())
			Expect(body).To(BeEmpty())
			undo()
			body, err = f.download(f.alice, art.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal("mine"))
		})

		It("refuses the completion for "+name, func() {
			f := newFixture()
			b := newBlocking("ab", "cd")
			f.rt.set("slow", func(context.Context) (io.ReadCloser, error) { return b, nil })
			art, err := f.arts.Start(bg, f.alice, f.addonRequest("export-1"), out("slow", "r.csv", "text/csv", 4))
			Expect(err).NotTo(HaveOccurred())
			Eventually(b.started).Should(BeClosed())
			undo := refuse(f)
			close(b.release)
			Eventually(f.arts.liveJobs).Should(BeZero())
			undo()
			Expect(f.settled(f.alice, art.ID).State).To(Equal(gateway.ArtifactFailed))
			Expect(f.stagedFiles()).To(BeEmpty())
		})
	}

	It("reserves nothing for an account without the add-on or a held add-on", func() {
		for _, name := range []string{"an account without the add-on", "a held add-on"} {
			f := newFixture()
			f.rt.text("h1", "mine")
			undo := refusals[name](f)
			_, err := f.arts.Start(bg, f.alice, f.addonRequest("export-1"), out("h1", "r.csv", "text/csv", 4))
			Expect(err).To(HaveOccurred(), name)
			Expect(f.arts.meta.all()).To(BeEmpty(), name)
			Expect(f.rt.totalOpens()).To(BeZero(), name)
			undo()
		}
	})

	It("stops a running download when the person loses the add-on", func() {
		f := newFixture()
		art := f.ingestAddon(f.alice, "export-1", "h1", strings.Repeat("x", 4*copyBufferSize))
		w := &stallWriter{started: make(chan struct{}), release: make(chan struct{})}
		done := make(chan error, 1)
		go func() {
			_, err := f.arts.Download(bg, f.alice, art.ID, w)
			done <- err
		}()
		Eventually(w.started).Should(BeClosed())
		cancelled := make(chan error, 1)
		go func() { cancelled <- f.policy.CancelUser(bg, "alice", "sample") }()
		Eventually(func() error { return f.spy.run("alice", "*").Err() }).Should(HaveOccurred())
		close(w.release)
		Eventually(done).Should(Receive(MatchError(gateway.ErrForbidden)))
		Eventually(cancelled).Should(Receive(Succeed()))
		Expect(w.Len()).To(BeNumerically("<", 4*copyBufferSize))
	})

	It("keeps the sentinel source across a restart", func() {
		f := newFixture()
		art := f.ingestAddon(f.alice, "export-1", "h1", "mine")
		Expect(f.arts.Close()).To(Succeed())
		Expect(f.store.Close()).To(Succeed())
		again := openFixture(f.dir, f)
		got, err := again.arts.Status(bg, f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Sources).To(Equal(source))
		body, err := again.download(f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal("mine"))
	})

	It("returns the same artifact for the same operation and handle, and never one of another add-on", func() {
		f := newFixture()
		art := f.ingestAddon(f.alice, "page-1", "h1", "mine")
		same := f.ingestAddon(f.alice, "page-1", "h1", "mine")
		Expect(same.ID).To(Equal(art.ID))
		Expect(f.rt.opened("h1")).To(Equal(1))
		Expect(f.arts.meta.all()).To(HaveLen(1))

		other := f.addonRequest("page-1")
		other.AddonID = "other"
		got, err := f.arts.Ingest(bg, f.alice, other, out("h1", "report.csv", "text/csv", 4))
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ID).NotTo(Equal(art.ID))
		Expect(got.AddonID).To(Equal("other"))
		desc, err := f.arts.Output(bg, f.alice, other, "h1")
		Expect(err).NotTo(HaveOccurred())
		Expect(desc.Handle).To(Equal(got.ID))
		desc, err = f.arts.Output(bg, f.alice, f.addonRequest("page-1"), "h1")
		Expect(err).NotTo(HaveOccurred())
		Expect(desc.Handle).To(Equal(art.ID))
	})

	It("keeps no copy for a zero-retention request", func() {
		f := newFixture()
		f.rt.text("h1", "mine")
		private := privacy.WithLevel(bg, privacy.ZeroRetention)
		_, err := f.arts.Start(private, f.alice, f.addonRequest("export-1"), out("h1", "r.csv", "text/csv", 4))
		Expect(err).To(MatchError(gateway.ErrForbidden))
		_, err = f.arts.Ingest(private, f.alice, f.addonRequest("export-1"), out("h1", "r.csv", "text/csv", 4))
		Expect(err).To(MatchError(gateway.ErrForbidden))
		Expect(f.arts.meta.all()).To(BeEmpty())
		Expect(f.rt.totalOpens()).To(BeZero())
	})
})

func (a *Artifacts) liveJobs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.jobs)
}

var _ = Describe("a repeated request after an add-on upgrade", func() {
	bg := context.Background()

	It("gets a new artifact of the current generation, not the old one that is never served", func() {
		for _, request := range []func(*fixture, string) contract.Request{(*fixture).addonRequest, (*fixture).request} {
			f := newFixture()
			f.rt.text("h1", "old!")
			old, err := f.arts.Ingest(bg, f.alice, request(f, "page-1"), out("h1", "r.csv", "text/csv", 4))
			Expect(err).NotTo(HaveOccurred())

			f.addon.set(func(s *AddonState) { s.Generation = 2 })
			f.inst.mu.Lock()
			f.inst.gen = 2
			f.inst.mu.Unlock()
			f.rt.text("h1", "new!")
			upgraded := request(f, "page-1")
			upgraded.Generation = 2
			_, err = f.arts.Output(bg, f.alice, upgraded, "h1")
			Expect(err).To(MatchError(ErrNotFound))

			got, err := f.arts.Ingest(bg, f.alice, upgraded, out("h1", "r.csv", "text/csv", 4))
			Expect(err).NotTo(HaveOccurred())
			Expect(got.ID).NotTo(Equal(old.ID))
			Expect(got.Generation).To(Equal(uint64(2)))
			body, err := f.download(f.alice, got.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal("new!"))
			desc, err := f.arts.Output(bg, f.alice, upgraded, "h1")
			Expect(err).NotTo(HaveOccurred())
			Expect(desc.Handle).To(Equal(got.ID))
			// The dead record and its bytes are gone, and use no quota.
			Expect(f.arts.meta.all()).To(HaveLen(1))
			Expect(f.stagedFiles()).To(HaveLen(1))
		}
	})
})
