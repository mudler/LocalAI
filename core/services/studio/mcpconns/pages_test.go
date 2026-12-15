package mcpconns

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("collectPages", func() {
	It("follows the cursor until the server stops returning one", func() {
		items, err := collectPages(func(cursor string) ([]string, string, error) {
			switch cursor {
			case "":
				return []string{"a"}, "p2", nil
			default:
				return []string{"b"}, "", nil
			}
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(items).To(Equal([]string{"a", "b"}))
	})

	It("gives up on a server that never stops returning a cursor", func() {
		calls := 0
		_, err := collectPages(func(string) ([]int, string, error) {
			calls++
			return nil, "more", nil
		})
		Expect(err).To(HaveOccurred())
		Expect(calls).To(Equal(maxListPages))
	})

	It("fails the list when a page fails", func() {
		_, err := collectPages(func(string) ([]int, string, error) {
			return nil, "", errors.New("boom")
		})
		Expect(err).To(MatchError("boom"))
	})
})
