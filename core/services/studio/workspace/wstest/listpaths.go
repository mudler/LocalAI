package wstest

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// describeListPaths checks that an entry of List is the node that Stat gives.
func describeListPaths(newStore NewStore) {
	Describe("List", func() {
		It("names every entry as Stat does", func() {
			s := newStore()
			MustPut(s, AdminActor, "/A/b c/D.txt", "d")
			MustPut(s, AdminActor, "/A/b c/e/f", "f")
			_, err := s.Move(Ctx(), AdminActor, "/A/b c", "/g")
			Expect(err).ToNot(HaveOccurred())
			for _, dir := range []string{"/", "/g", "/g/e", "/A"} {
				kids, err := s.List(Ctx(), AdminActor, dir)
				Expect(err).ToNot(HaveOccurred())
				for _, k := range kids {
					st, err := s.Stat(Ctx(), AdminActor, k.Path)
					Expect(err).ToNot(HaveOccurred(), k.Path)
					k.Modified = st.Modified
					Expect(k).To(Equal(st))
				}
			}
		})
	})
}
