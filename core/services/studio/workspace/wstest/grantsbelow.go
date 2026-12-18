package wstest

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// describeGrantsBelow checks GrantsBelow on a nested home: which grants count,
// and what a move and the Trash do to them.
func describeGrantsBelow(newStore NewStore) {
	Describe("GrantsBelow", func() {
		setup := func() (workspace.Store, workspace.GrantTree) {
			GinkgoHelper()
			s := newStore()
			tree, ok := s.(workspace.GrantTree)
			if !ok {
				Skip("the store does not list the grants of a tree")
			}
			MustPut(s, AdminActor, "/Home/a/x/y/z/f.txt", "f")
			MustPut(s, AdminActor, "/Home/a/x/other/f.txt", "f")
			MustPut(s, AdminActor, "/Home/a/w/f.txt", "f")
			MustPut(s, AdminActor, "/Home/ab/v/f.txt", "f")
			for _, p := range []string{"/Home", "/Home/a", "/Home/a/x", "/Home/a/x/y/z", "/Home/a/w", "/Home/ab/v"} {
				Expect(s.Grant(Ctx(), AdminActor, Bob.Principal, p, workspace.ModeRead)).To(Succeed(), p)
			}
			Expect(s.Grant(Ctx(), AdminActor, Alice.Principal, "/Home/a/x/y/z", workspace.ModeWrite)).To(Succeed())
			return s, tree
		}
		below := func(tree workspace.GrantTree, p string) []string {
			GinkgoHelper()
			got, err := tree.GrantsBelow(Ctx(), AdminActor, p)
			Expect(err).ToNot(HaveOccurred())
			out := []string{}
			for _, g := range got {
				Expect(g.NodeID).ToNot(BeZero())
				mode := "r"
				if g.Mode == workspace.ModeWrite {
					mode = "w"
				}
				out = append(out, g.Path+" "+g.Principal+" "+mode)
			}
			return out
		}

		It("lists the grants strictly below the folder, by path then principal", func() {
			_, tree := setup()
			Expect(below(tree, "/Home/a")).To(Equal([]string{
				"/Home/a/w user:bob r",
				"/Home/a/x user:bob r",
				"/Home/a/x/y/z user:alice w",
				"/Home/a/x/y/z user:bob r",
			}))
			Expect(below(tree, "/Home/a/x/y")).To(Equal([]string{"/Home/a/x/y/z user:alice w", "/Home/a/x/y/z user:bob r"}))
			Expect(below(tree, "/Home/a/x/y/z")).To(BeEmpty())
			Expect(below(tree, "/Home/a/x/other")).To(BeEmpty())
			Expect(below(tree, "/")).To(HaveLen(7))
		})

		It("follows a move and leaves out what is in the Trash", func() {
			s, tree := setup()
			_, err := s.Move(Ctx(), AdminActor, "/Home/a/x/y", "/Home/ab/v/y")
			Expect(err).ToNot(HaveOccurred())
			Expect(below(tree, "/Home/a")).To(Equal([]string{"/Home/a/w user:bob r", "/Home/a/x user:bob r"}))
			Expect(below(tree, "/Home/ab")).To(Equal([]string{
				"/Home/ab/v user:bob r",
				"/Home/ab/v/y/z user:alice w",
				"/Home/ab/v/y/z user:bob r",
			}))
			Expect(s.Delete(Ctx(), AdminActor, "/Home/ab/v/y")).To(Succeed())
			Expect(below(tree, "/Home/ab")).To(Equal([]string{"/Home/ab/v user:bob r"}))
			Expect(s.Delete(Ctx(), AdminActor, "/Home/ab")).To(Succeed())
			Expect(below(tree, "/Home")).To(Equal([]string{"/Home/a user:bob r", "/Home/a/w user:bob r", "/Home/a/x user:bob r"}))
		})

		It("refuses others and a missing folder", func() {
			_, tree := setup()
			_, err := tree.GrantsBelow(Ctx(), Alice, "/Home")
			Expect(err).To(MatchError(workspace.ErrNotAdmin))
			_, err = tree.GrantsBelow(Ctx(), AdminActor, "/nope")
			Expect(err).To(MatchError(workspace.ErrNotFound))
			Expect(below(tree, "/Home/a/w/f.txt")).To(BeEmpty())
		})
	})
}
