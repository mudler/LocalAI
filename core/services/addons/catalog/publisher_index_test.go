// SPDX-License-Identifier: MIT
package catalog

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a private publisher OCI index", func() {
	It("authenticates registry reads, pins the library independently, and withdraws cached rows on a policy change", func() {
		var locked atomic.Bool
		var reads atomic.Int64
		upstream := registry.New()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if locked.Load() {
				u, p, ok := r.BasicAuth()
				if !ok || u != "reader" || p != "fixture-secret" {
					w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				reads.Add(1)
			}
			upstream.ServeHTTP(w, r)
		}))
		DeferCleanup(srv.Close)
		host := strings.TrimPrefix(srv.URL, "http://")
		repo := host + "/libs/private"
		const identity = "builder@example.invalid"
		index := pushLibrary(srv.URL, "libs/private", LibraryArtifactType, libraryIndexBody()+libraryEntry)
		private, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		signLibrary(private, index, identity, pinRepo)
		locked.Store(true)
		home := GinkgoT().TempDir()
		docker := filepath.Join(home, ".docker")
		Expect(os.Mkdir(docker, 0700)).To(Succeed())
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("DOCKER_CONFIG", docker)
		GinkgoT().Setenv("REGISTRY_AUTH_FILE", filepath.Join(home, "no-auth"))
		GinkgoT().Setenv("XDG_RUNTIME_DIR", home)
		s := setup()
		s.signatureTrust, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		store, err := publishers.Open(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		s.SetIndexPublishers(store)
		raw, err := private.TrustedRootJSON()
		Expect(err).NotTo(HaveOccurred())
		draft := publishers.Draft{Label: "fixture", Issuer: pinIssuer, Identity: identity, Repositories: []string{repo}, TrustedRoot: raw}
		enroll := func(d publishers.Draft) publishers.Review {
			review, e := store.Preview("admin", d)
			Expect(e).NotTo(HaveOccurred())
			saved, e := store.Save("admin", publishers.Enrollment{Draft: d, ExpectedFingerprint: review.Publisher.Fingerprint, ReviewToken: review.ReviewToken})
			Expect(e).NotTo(HaveOccurred())
			return saved
		}
		saved := enroll(draft)
		src := Source{ID: "library", Name: "Library", URL: index, Enabled: true, Policy: VerificationPolicy{RequireSignature: true, Issuer: pinIssuer, Identity: identity, SourceRepository: pinRepo}}
		Expect(s.Save(ctx, admin, src)).To(Succeed())
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).To(MatchError(ErrCredential))
		Expect(reads.Load()).To(BeZero())
		config := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, host, base64.StdEncoding.EncodeToString([]byte("reader:fixture-secret")))
		Expect(os.WriteFile(filepath.Join(docker, "config.json"), []byte(config), 0600)).To(Succeed())
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(reads.Load()).To(BeNumerically(">", 0))
		resolver := Catalog{Sources: s, TargetOS: "linux", TargetArch: "amd64"}
		resolve := func() (Release, error) { return resolver.Resolve(ctx, src.ID, "tables", "1.0.0") }
		r, err := resolve()
		Expect(err).NotTo(HaveOccurred())
		Expect(r.IndexPublisher().ProfileID).To(Equal(saved.Publisher.ID))
		Expect(r.Policy).To(Equal(src.Policy))
		_, err = os.Stat(s.libraryCacheDir(src))
		Expect(os.IsNotExist(err)).To(BeTrue())
		other := draft
		other.Repositories = []string{host + "/libs/sibling"}
		bump := enroll(other)
		_, err = resolve()
		Expect(err).To(MatchError(ErrUnavailable))
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).NotTo(HaveOccurred())
		bad := src
		bad.Policy.SourceRepository = "https://github.com/wrong/caller"
		Expect(s.Save(ctx, admin, bad)).To(Succeed())
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).To(MatchError(ErrRefresh))
		Expect(s.Save(ctx, admin, src)).To(Succeed())
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).NotTo(HaveOccurred())
		probe := func() bool {
			return s.probeIndex(ctx, fixedSource{ID: src.ID, Name: src.Name, URL: index, Kind: KindAddon, Policy: src.Policy}, nil).Verified
		}
		Expect(probe()).To(BeTrue())
		// Readiness probes also publish into the shared resolver cache.
		_, err = resolver.ResolveKind(ctx, KindBackend, src.ID, "cuda12-demo", "latest")
		Expect(err).To(MatchError(ErrNotFound))
		// Replacing the mixed index with a backend-only private index also
		// clears previously visible add-ons. A probe cannot declare it ready.
		locked.Store(false)
		index = pushLibrary(srv.URL, "libs/private", LibraryArtifactType, libraryEntry)
		signLibrary(private, index, identity, pinRepo)
		locked.Store(true)
		Expect(probe()).To(BeFalse())
		_, err = resolve()
		Expect(err).To(MatchError(ErrNotFound))
		refresh, err := s.Refresh(ctx, src.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(refresh.Count).To(BeZero())
		Expect(refresh.SkippedKinds).To(ConsistOf("backend"))

		_, err = store.Remove("admin", saved.Publisher.ID, bump.Revision)
		Expect(err).NotTo(HaveOccurred())
		_, err = resolve()
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(probe()).To(BeFalse())
		_, err = resolver.Search(ctx, Query{SourceID: src.ID})
		Expect(err).To(MatchError(ErrUnavailable))
		_, err = resolver.KindReleases(ctx, KindAddon, src.ID, "tables")
		Expect(err).To(MatchError(ErrUnavailable))
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).To(MatchError(ErrRefresh))
		srv.Close()
		_, err = s.Refresh(ctx, src.ID)
		Expect(err).To(MatchError(ErrRefresh))
		_, err = resolve()
		Expect(err).To(MatchError(ErrRefresh))
	})
})
