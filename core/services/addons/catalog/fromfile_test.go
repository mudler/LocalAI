package catalog

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func (f *fixture) fromFile(id, addon string, ids ...string) {
	GinkgoHelper()
	Expect(f.s.AddFromFile(Source{ID: id, Name: id, URL: index(f.t, ids...), Enabled: true}, addon)).To(Succeed())
	f.refresh(id)
}

func (f *fixture) want(list string) {
	GinkgoHelper()
	got := f.listed()
	slices.Sort(got)
	Expect(strings.Join(got, ",")).To(Equal(list))
}

// versions serves one library that lists each id at each version.
func versions(down *atomic.Bool, ids []string, vs ...string) string {
	GinkgoHelper()
	var rs []Release
	for _, id := range ids {
		for _, v := range vs {
			r := release()
			r.ID, r.Name, r.Version = id, id, v
			rs = append(rs, r)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down != nil && down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = WriteIndex(w, rs)
	}))
	DeferCleanup(srv.Close)
	return srv.URL
}

// onlyOwn checks that the file library "dropped" serves sample and no more.
func (f *fixture) onlyOwn() {
	GinkgoHelper()
	page, err := f.c.Search(ctx, Query{SourceID: "dropped"})
	Expect(err).NotTo(HaveOccurred())
	for _, r := range page.Releases {
		Expect(r.ID).To(Equal("sample"))
	}
	Expect(page.Total).To(Equal(2), "releases of the installed add-on")
	for _, id := range []string{"notes", "extra"} {
		_, err := f.c.Resolve(ctx, "dropped", id, "2.0.0")
		Expect(err).To(MatchError(ErrShadowed), "resolve %s", id)
		// The update check reads this list; it must not offer what Resolve refuses.
		_, err = f.c.Releases(ctx, "dropped", id)
		Expect(err).To(MatchError(ErrNotFound), "releases of %s", id)
	}
	r, err := f.c.Resolve(ctx, "dropped", "sample", "2.0.0")
	Expect(err).NotTo(HaveOccurred(), "upgrade of the installed add-on")
	Expect(r.Version).To(Equal("2.0.0"))
	rs, err := f.c.Releases(ctx, "dropped", "sample")
	Expect(err).NotTo(HaveOccurred())
	Expect(rs).To(HaveLen(2), "releases of the installed add-on")
}

var _ = Describe("a library added by a file", func() {
	var f *fixture
	BeforeEach(func() { f = newFixture(GinkgoTB()) })

	DescribeTable("serves only the add-ons installed from it",
		func(regular func(*fixture)) {
			ids := []string{"notes", "sample", "extra"}
			regular(f)
			Expect(f.s.AddFromFile(Source{ID: "dropped", Name: "d", URL: versions(nil, ids, "1.0.0", "2.0.0"), Enabled: true}, "sample")).To(Succeed())
			f.refresh("dropped")
			f.onlyOwn()
			Expect(f.s.Conflicts()).To(BeEmpty())
		},
		Entry("no other library", func(*fixture) {}),
		Entry("listing", func(f *fixture) { f.user("mine", "notes") }),
		Entry("disabled", func(f *fixture) {
			f.user("mine", "notes")
			Expect(f.s.SetEnabled("mine", false)).To(Succeed())
		}),
		Entry("never fetched", func(f *fixture) {
			Expect(f.s.AddUser(Source{ID: "mine", Name: "m", URL: index(f.t, "notes"), Enabled: true})).To(Succeed())
		}),
		Entry("failing", func(f *fixture) {
			down := &atomic.Bool{}
			down.Store(true)
			Expect(f.s.AddUser(Source{ID: "mine", Name: "m", URL: versions(down, []string{"notes"}, "1.0.0"), Enabled: true})).To(Succeed())
			_, err := f.s.Refresh(ctx, "mine")
			Expect(err).To(HaveOccurred(), "the library did not fail")
		}),
	)

	It("leaves the others as they were", func() {
		f.shipped("official", "sample")
		f.user("mine", "sample", "wiki")
		f.fromFile("dropped", "sample", "sample", "wiki")
		f.want("dropped/sample,mine/sample,mine/wiki")
		_, err := f.c.Resolve(ctx, "official", "sample", "1.0.0")
		Expect(err).To(MatchError(ErrShadowed))
		// A later file of the same library adds its add-on.
		Expect(f.s.ServeFileAddon("dropped", "wiki")).To(Succeed())
		f.want("dropped/sample,dropped/wiki,mine/sample,mine/wiki")
	})

	It("can be made the administrator's own", func() {
		f.fromFile("dropped", "sample", "sample", "extra")
		have, _ := f.s.Configured("dropped")
		// By hand under another ID: the address check is only for files.
		Expect(f.s.AddUser(Source{ID: "byhand", Name: "b", URL: have.URL, Enabled: true})).To(Succeed())
		f.refresh("byhand")
		f.want("byhand/extra,byhand/sample,dropped/sample")
		Expect(f.s.RemoveSource("byhand")).To(Succeed())
		// Or in place: remove it and add it again.
		Expect(f.s.RemoveSource("dropped")).To(Succeed())
		Expect(f.s.AddUser(Source{ID: "dropped", Name: "d", URL: have.URL, Enabled: true})).To(Succeed())
		f.refresh("dropped")
		f.want("dropped/extra,dropped/sample")
	})

	It("keeps its rank when saved, and a client cannot set it", func() {
		f.shipped("official", "notes")
		f.fromFile("dropped", "sample", "notes")
		src, _ := f.s.Configured("dropped")
		src.FromFile, src.FileAddons = false, []string{"notes"}
		next, err := f.s.apply(src)
		Expect(err).NotTo(HaveOccurred())
		Expect(next["dropped"].FromFile).To(BeTrue(), "after save")
		Expect(next["dropped"].FileAddons).To(Equal([]string{"sample"}))
		Expect(f.s.AddUser(Source{ID: "mine", Name: "m", URL: "https://x.example/i", FromFile: true, FileAddons: []string{"notes"}})).To(Succeed())
		got, _ := f.s.Configured("mine")
		Expect(got.FromFile).To(BeFalse(), "client set")
		Expect(got.FileAddons).To(BeNil())
	})

	It("does not rank a deployment library as a file library", func() {
		src := Source{ID: "deployed", Name: "d", URL: "https://x.example/i", Enabled: true}
		Expect(f.s.AddIfAbsent(src)).To(Succeed())
		got, _ := f.s.Configured("deployed")
		Expect(got.FromFile).To(BeFalse(), "deployment add")
		// The deployment naming a library a file added makes it its own.
		file := Source{ID: "dropped", Name: "d", URL: "https://y.example/i", Enabled: true}
		Expect(f.s.AddFromFile(file, "sample")).To(Succeed())
		got, _ = f.s.Configured("dropped")
		Expect(got.FromFile).To(BeTrue(), "file add is not limited")
		Expect(f.s.AddIfAbsent(file)).To(Succeed())
		got, _ = f.s.Configured("dropped")
		Expect(got.FromFile).To(BeFalse(), "after the deployment")
	})

	DescribeTable("cannot reuse the address of another library",
		func(have, claim string) {
			Expect(f.s.AddUser(Source{ID: "mine", Name: "m", URL: have})).To(Succeed(), have)
			Expect(f.s.URLInUse(claim)).To(BeTrue(), "%s is not seen as %s", claim, have)
			Expect(f.s.AddFromFile(Source{ID: "dropped", Name: "d", URL: claim, Enabled: true}, "sample")).NotTo(Succeed(), "added %s beside %s", claim, have)
		},
		Entry("a default tag", "oci://registry.example/lib:latest", "oci://registry.example/lib"),
		Entry("a default port and a case change", "oci://registry.example/lib:latest", "oci://REGISTRY.example:443/lib:latest"),
		Entry("the Docker Hub names", "oci://docker.io/library/lib", "oci://index.docker.io/library/lib:latest"),
		Entry("an equivalent URL", "https://x.example/i/releases.yaml", "HTTPS://X.Example.:443/i//releases.yaml/#a"),
		Entry("an escaped path", "https://x.example/i", "https://x.example/%69/"),
	)

	It("cannot take the address of a removed library", func() {
		f.shipped("official", "notes")
		url := f.s.Entries()[0].URL
		Expect(f.s.RemoveSource("official")).To(Succeed())
		Expect(f.s.URLInUse(url)).To(BeTrue(), "the address of a removed library is free")
		Expect(f.s.URLInUse("https://other.example/i")).To(BeFalse())
		Expect(f.s.URLInUse("oci://registry.example/other")).To(BeFalse())
	})
})
