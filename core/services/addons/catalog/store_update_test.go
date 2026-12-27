// SPDX-License-Identifier: MIT
package catalog

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Sources.Update", func() {
	var (
		path string
		s    *Sources
	)
	str := func(v string) *string { return &v }
	stored := func(id string) Source {
		re, err := OpenStore(path)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range re.Entries() {
			if e.ID == id {
				return e
			}
		}
		return Source{}
	}

	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "addons", "sources.json")
		var err error
		s, err = OpenStore(path)
		Expect(err).NotTo(HaveOccurred())
		for _, src := range []Source{
			{ID: "lib", Name: "Lib", URL: "https://a.example/index.yaml", Enabled: true},
			{ID: "other", Name: "Other", URL: "https://b.example/index.yaml", Enabled: true},
			{ID: "fix", Name: "Fix", URL: "https://c.example/index.yaml", Enabled: true, Fixed: true},
			{ID: "gal", Name: "Gal", URL: "https://d.example/g.yaml", Enabled: true, Kind: KindModel, Format: FormatGallery, Mirrors: []string{"https://m.example/g.yaml"}},
			{ID: "gal2", Name: "Gal2", URL: "https://e.example/g.yaml", Enabled: true, Kind: KindBackend, Format: FormatGallery},
		} {
			Expect(s.AddUser(src)).To(Succeed())
		}
	})

	DescribeTable("a change of the url",
		func(id, url string, wantErr error, wantMoved bool) {
			s.cache[id] = cached{result: RefreshResult{SourceID: id, Count: 3}}
			before := stored(id)
			_, moved, err := s.Update(id, SourceChange{URL: &url})
			if wantErr != nil {
				Expect(err).To(MatchError(wantErr))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(moved).To(Equal(wantMoved))
			if wantMoved {
				Expect(stored(id).URL).To(Equal(url))
				Expect(s.cache).NotTo(HaveKey(id), "the index of the old address is not kept")
			} else {
				Expect(stored(id)).To(Equal(before))
				Expect(s.cache).To(HaveKey(id), "an unchanged source keeps what it fetched")
			}
		},
		Entry("a new address", "lib", "https://new.example/index.yaml", nil, true),
		Entry("the same address", "lib", "https://a.example/index.yaml", nil, false),
		Entry("a scheme that is not read", "lib", "ftp://x.example/index.yaml", ErrInvalid, false),
		Entry("the address of another source of the kind", "lib", "https://b.example/index.yaml", ErrExists, false),
		Entry("the address of a source of another kind", "gal2", "https://d.example/g.yaml", nil, true),
		Entry("a fixed source", "fix", "https://new.example/index.yaml", ErrFixed, false),
		Entry("a fixed source with its own address", "fix", "https://c.example/index.yaml", nil, false),
	)

	It("reports the old address and bumps the revision on a move", func() {
		rev := s.PublicationRevision()
		old, moved, err := s.Update("lib", SourceChange{URL: str("https://new.example/index.yaml")})
		Expect(err).NotTo(HaveOccurred())
		Expect(moved).To(BeTrue())
		Expect(old).To(Equal("https://a.example/index.yaml"))
		Expect(s.PublicationRevision()).To(BeNumerically(">", rev))
	})

	It("answers not found for an unknown or removed source", func() {
		_, _, err := s.Update("nope", SourceChange{URL: str("https://new.example/index.yaml")})
		Expect(err).To(MatchError(ErrNotFound))
		Expect(s.RemoveSource("lib")).To(Succeed())
		_, _, err = s.Update("lib", SourceChange{Mirrors: &[]string{}})
		Expect(err).To(MatchError(ErrNotFound))
	})

	It("leaves the fields that are not in the change as they are", func() {
		_, _, err := s.Update("gal", SourceChange{URL: str("https://f.example/g.yaml")})
		Expect(err).NotTo(HaveOccurred())
		got := stored("gal")
		Expect(got.URL).To(Equal("https://f.example/g.yaml"))
		Expect(got.Mirrors).To(Equal([]string{"https://m.example/g.yaml"}))
		Expect(got.Name).To(Equal("Gal"))
		Expect(got.Enabled).To(BeTrue())
		Expect(got.Format).To(Equal(FormatGallery))

		_, _, err = s.Update("gal", SourceChange{Mirrors: &[]string{}})
		Expect(err).NotTo(HaveOccurred())
		got = stored("gal")
		Expect(got.Mirrors).To(BeNil())
		Expect(got.URL).To(Equal("https://f.example/g.yaml"))
	})

	It("stores nothing when one of the two changes is refused", func() {
		_, _, err := s.Update("gal", SourceChange{URL: str("https://f.example/g.yaml"), Mirrors: &[]string{"ftp://x"}})
		Expect(err).To(MatchError(ErrInvalid))
		Expect(stored("gal").URL).To(Equal("https://d.example/g.yaml"))
	})
})
