// SPDX-License-Identifier: MIT
package catalog

import (
	"net/http"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The index of an official library is read from its mirror first and from its
// own address second. These specs serve both from test servers and name the
// mirror in OfficialIndexMirrors, the way the two official defaults name theirs.
var _ = Describe("the index mirror of an official library", func() {
	var primaryHits, mirrorHits atomic.Int64

	serveIndex := func(hits *atomic.Int64, status int, body func(http.ResponseWriter)) string {
		return library(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			if status != http.StatusOK {
				http.Error(w, "unavailable", status)
				return
			}
			body(w)
		}).URL
	}
	good := func(w http.ResponseWriter) { _ = WriteIndex(w, []Release{release()}) }

	// preferred points the mirror table at the test mirror for one primary.
	preferred := func(primary, mirror string) {
		saved := OfficialIndexMirrors
		OfficialIndexMirrors = map[string][]string{primary: {mirror}}
		DeferCleanup(func() { OfficialIndexMirrors = saved })
	}

	refresh := func(src Source) (*Sources, error) {
		s := setup()
		src.Enabled, src.AllowLoopbackHTTP = true, true
		Expect(s.Save(ctx, admin, src)).To(Succeed())
		_, err := s.Refresh(ctx, src.ID)
		return s, err
	}

	BeforeEach(func() {
		primaryHits.Store(0)
		mirrorHits.Store(0)
		indexMirrorFailures.Lock()
		indexMirrorFailures.at = map[string]time.Time{}
		indexMirrorFailures.Unlock()
	})

	It("reads the mirror first and does not touch the primary when it answers", func() {
		primary := serveIndex(&primaryHits, http.StatusOK, good)
		mirror := serveIndex(&mirrorHits, http.StatusOK, good)
		preferred(primary, mirror)

		s, err := refresh(Source{ID: "lib", Name: "lib", URL: primary})
		Expect(err).NotTo(HaveOccurred())
		Expect(mirrorHits.Load()).To(BeEquivalentTo(1))
		Expect(primaryHits.Load()).To(BeZero(), "the primary was read although the mirror answered")
		got, err := (Catalog{Sources: s, TargetOS: "linux", TargetArch: "amd64"}).Releases(ctx, "lib", "tables")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
		// The entries name the source by its own address, not by the mirror
		// that served them: receipts and the official check go by it.
		Expect(got[0].SourceURL).To(Equal(primary))
	})

	DescribeTable("falls back to the primary when the mirror cannot serve a valid index", func(status int, body func(http.ResponseWriter)) {
		primary := serveIndex(&primaryHits, http.StatusOK, good)
		mirror := serveIndex(&mirrorHits, status, body)
		preferred(primary, mirror)

		s, err := refresh(Source{ID: "lib", Name: "lib", URL: primary})
		Expect(err).NotTo(HaveOccurred())
		Expect(mirrorHits.Load()).To(BeEquivalentTo(1), "the mirror was not tried first")
		Expect(primaryHits.Load()).To(BeEquivalentTo(1))
		got, err := (Catalog{Sources: s, TargetOS: "linux", TargetArch: "amd64"}).Releases(ctx, "lib", "tables")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
	},
		Entry("an error status", http.StatusInternalServerError, nil),
		Entry("an empty body", http.StatusOK, func(http.ResponseWriter) {}),
		Entry("an error page with status 200", http.StatusOK, func(w http.ResponseWriter) { _, _ = w.Write([]byte("<html>maintenance</html>")) }),
		Entry("a document that is not a list", http.StatusOK, func(w http.ResponseWriter) { _, _ = w.Write([]byte("key: value\n")) }),
	)

	It("skips a mirror that just failed until the cooldown ends", func() {
		primary := serveIndex(&primaryHits, http.StatusOK, good)
		mirror := serveIndex(&mirrorHits, http.StatusInternalServerError, nil)
		preferred(primary, mirror)

		s, err := refresh(Source{ID: "lib", Name: "lib", URL: primary})
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Refresh(ctx, "lib")
		Expect(err).NotTo(HaveOccurred())
		Expect(mirrorHits.Load()).To(BeEquivalentTo(1), "a failed mirror was dialled again within its cooldown")
		Expect(primaryHits.Load()).To(BeEquivalentTo(2))
	})

	It("fails the refresh, and keeps no stale rows, when both are down", func() {
		primary := serveIndex(&primaryHits, http.StatusBadGateway, nil)
		mirror := serveIndex(&mirrorHits, http.StatusInternalServerError, nil)
		preferred(primary, mirror)

		_, err := refresh(Source{ID: "lib", Name: "lib", URL: primary})
		Expect(err).To(MatchError(ErrRefresh))
		Expect(mirrorHits.Load()).To(BeEquivalentTo(1))
		Expect(primaryHits.Load()).To(BeEquivalentTo(1))
	})

	It("keeps a source with one address as it was: that address only", func() {
		primary := serveIndex(&primaryHits, http.StatusOK, good)
		other := serveIndex(&mirrorHits, http.StatusOK, good)
		// The table names a mirror for another address, not for this source.
		preferred("https://example.invalid/other", other)

		_, err := refresh(Source{ID: "lib", Name: "lib", URL: primary})
		Expect(err).NotTo(HaveOccurred())
		Expect(primaryHits.Load()).To(BeEquivalentTo(1))
		Expect(mirrorHits.Load()).To(BeZero())
	})

	It("never sends the mirror a source that uses a credential", func() {
		Expect(indexCandidates(Source{URL: OfficialBackendLibraryURL, AuthReference: "cred"})).To(Equal([]string{OfficialBackendLibraryURL}))
	})

	It("orders a user's own mirrors after the address, and the official mirror before it", func() {
		Expect(indexCandidates(Source{Kind: KindBackend, URL: OfficialBackendLibraryURL, Mirrors: []string{"https://own.example/b", OfficialBackendLibraryURL}})).
			To(Equal([]string{OfficialBackendLibraryMirrorURL, OfficialBackendLibraryURL, "https://own.example/b"}))
		Expect(indexCandidates(Source{Kind: KindBackend, URL: "https://own.example/b", Mirrors: []string{"https://own.example/c"}})).
			To(Equal([]string{"https://own.example/b", "https://own.example/c"}))
	})

	It("mirrors the two official defaults, and a saved one with the old address is read the same", func() {
		Expect(PreferredIndexMirrors(OfficialModelLibraryURL)).To(Equal([]string{OfficialModelLibraryMirrorURL}))
		Expect(PreferredIndexMirrors(OfficialBackendLibraryURL)).To(Equal([]string{OfficialBackendLibraryMirrorURL}))
		Expect(PreferredIndexMirrors(OfficialLibraryURL)).To(BeEmpty(), "the add-on library is not mirrored")

		// A record saved before the mirror existed has the GitHub address and
		// no mirrors. It is kept as it is on disk and the order comes from the
		// address, so nothing has to be migrated.
		s := setup()
		old := OfficialBackendLibrary()
		Expect(s.Save(ctx, admin, old)).To(Succeed())
		saved, err := s.Get(ctx, admin, old.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(saved.URL).To(Equal(OfficialBackendLibraryURL))
		Expect(saved.Mirrors).To(BeEmpty())
		Expect(indexCandidates(saved)).To(Equal([]string{OfficialBackendLibraryMirrorURL, OfficialBackendLibraryURL}))
		// The signature policy of the library is the one it had.
		Expect(saved.Policy).To(Equal(OfficialBackendLibrary().Policy))
		Expect(saved.Policy.RequireSignature).To(BeTrue())

		// An admin who pointed the source elsewhere gets no mirror.
		moved := old
		moved.URL = "https://own.example/backends/index.yaml"
		Expect(indexCandidates(moved)).To(Equal([]string{moved.URL}))
	})
})
