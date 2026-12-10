package wstest

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// RunReleaseSuite registers the checks of workspace.BlobReleaser. newStore
// returns an empty store that removes blobs at once (a negative BlobGrace),
// with the blob store it keeps its files in.
func RunReleaseSuite(newStore func() (workspace.Store, blob.Store)) {
	Describe("ReleaseBlobs", func() {
		var (
			s     workspace.Store
			blobs blob.Store
			r     workspace.BlobReleaser
		)
		put := func(content string) string {
			GinkgoHelper()
			sha, _, err := blobs.Put(Ctx(), strings.NewReader(content), 0)
			Expect(err).ToNot(HaveOccurred())
			return sha
		}
		has := func(sha string) bool {
			GinkgoHelper()
			ok, err := blobs.Exists(Ctx(), sha)
			Expect(err).ToNot(HaveOccurred())
			return ok
		}
		BeforeEach(func() {
			s, blobs = newStore()
			var ok bool
			r, ok = s.(workspace.BlobReleaser)
			Expect(ok).To(BeTrue(), "the store is not a workspace.BlobReleaser")
		})

		It("removes a blob that nothing refers to and keeps one a file refers to", func() {
			used := MustPut(s, AdminActor, "/a.txt", "a file of a person").Blob
			loose := put("staged only")
			r.ReleaseBlobs([]string{used, loose})
			Expect(has(loose)).To(BeFalse())
			Expect(has(used)).To(BeTrue())
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("a file of a person"))
		})

		It("keeps a blob that the process holds, also from a purge", func() {
			held := map[string]bool{}
			released := 0
			r.KeepBlobs(func([]string) (map[string]bool, func()) {
				return held, func() { released++ }
			})
			file := MustPut(s, AdminActor, "/a.txt", "held bytes").Blob
			loose := put("held, no file")
			held[file], held[loose] = true, true
			del := deleteAt(s, AdminActor, "/a.txt")
			_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			r.ReleaseBlobs([]string{loose})
			Expect(has(file)).To(BeTrue())
			Expect(has(loose)).To(BeTrue())
			Expect(released).To(Equal(2), "each pass releases what it asked")

			clear(held)
			r.ReleaseBlobs([]string{file, loose})
			Expect(has(file)).To(BeFalse())
			Expect(has(loose)).To(BeFalse())
		})
	})
}
