package wstest

import (
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

func purger(s workspace.Store) workspace.Purger {
	GinkgoHelper()
	p, ok := s.(workspace.Purger)
	Expect(ok).To(BeTrue(), "the store is not a workspace.Purger")
	return p
}

// deleteAt deletes p in one change set and returns it.
func deleteAt(s workspace.Store, a workspace.Actor, p string) workspace.ChangeSet {
	GinkgoHelper()
	return commit(s, a, func(tx workspace.Tx) error { return tx.Delete(Ctx(), p) })
}

func describePurge(newStore NewStore) {
	Describe("Purge", func() {
		It("erases a deleted file for good", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "hello")
			MustPut(s, AdminActor, "/keep.txt", "keep")
			del := deleteAt(s, AdminActor, "/a.txt")

			res, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(1))
			Expect(res.Dirs).To(BeZero())
			Expect(res.Bytes).To(Equal(int64(5)))
			Expect(res.ByRev[del.Rev]).To(Equal(workspace.PurgeCount{Files: 1, Bytes: 5}))

			_, _, err = s.Undo(Ctx(), AdminActor, del.Rev, workspace.UndoOptions{})
			Expect(err).To(MatchError(workspace.ErrNotFound), "undo of a purged deletion")
			hist, err := s.History(Ctx(), AdminActor, workspace.HistoryQuery{Path: "/"})
			Expect(err).ToNot(HaveOccurred())
			for _, cs := range hist {
				for _, op := range cs.Ops {
					Expect(op.OldPath+op.NewPath).ToNot(ContainSubstring("a.txt"), "history keeps the purged file")
				}
			}
			Expect(Tree(s)).To(Equal(map[string]string{"/keep.txt": "keep"}))
			Expect(MustRead(s, AdminActor, "/keep.txt")).To(Equal("keep"))
			// The name is free for a new file.
			MustPut(s, AdminActor, "/a.txt", "again")
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("again"))
		})

		// A holder of a tree built from a view reuses it by the key of the view
		// and brings it up to date with the delta. A purge leaves no change set
		// behind, so it must show in both, or the purged files stay in the tree.
		It("changes the key of a view and ends the deltas that started before it", func() {
			s := newStore()
			MustPut(s, AdminActor, "/h/secret.txt", "secret")
			MustPut(s, AdminActor, "/h/keep.txt", "keep")
			view := func() workspace.View {
				GinkgoHelper()
				v, err := s.View(Ctx(), AdminActor, []workspace.MountRequest{{Path: "/h", At: "h", Mode: workspace.ModeRead}})
				Expect(err).ToNot(HaveOccurred())
				return v
			}
			key := workspace.ViewKey(view())
			base, err := s.Materialize(Ctx(), view(), GinkgoT().TempDir())
			Expect(err).ToNot(HaveOccurred())

			del := deleteAt(s, AdminActor, "/h/secret.txt")
			Expect(workspace.ViewKey(view())).To(Equal(key), "a delete is in the delta")
			_, err = purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, true)
			Expect(err).ToNot(HaveOccurred())
			Expect(workspace.ViewKey(view())).To(Equal(key), "a dry run removes nothing")
			_, err = purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())

			Expect(workspace.ViewKey(view())).ToNot(Equal(key))
			ds := s.(workspace.DeltaStore)
			d, err := ds.ViewDelta(Ctx(), view(), base, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Truncated).To(BeTrue(), "the delta since before the purge is not complete")
			Expect(d.Sets).To(BeEmpty())

			now, err := s.Materialize(Ctx(), view(), GinkgoT().TempDir())
			Expect(err).ToNot(HaveOccurred())
			Expect(now).To(BeNumerically(">", base))
			d, err = ds.ViewDelta(Ctx(), view(), now, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Truncated).To(BeFalse(), "a tree built after the purge follows the journal again")
			MustPut(s, AdminActor, "/h/new.txt", "new")
			d, err = ds.ViewDelta(Ctx(), view(), now, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Paths()).To(Equal([]string{"h/new.txt"}))
		})

		// A purge by one user must not make the holder of another tree read
		// everything again, unless the purged files may have been in it.
		Describe("which views it touches", func() {
			var s workspace.Store
			BeforeEach(func() { s = newStore() })
			view := func(p string) workspace.View {
				GinkgoHelper()
				v, err := s.View(Ctx(), AdminActor, []workspace.MountRequest{{Path: p, At: "m", Mode: workspace.ModeRead}})
				Expect(err).ToNot(HaveOccurred())
				return v
			}
			mkdir := func(p string) {
				GinkgoHelper()
				_, err := s.Mkdir(Ctx(), AdminActor, p)
				Expect(err).ToNot(HaveOccurred())
			}
			move := func(from, to string) {
				GinkgoHelper()
				_, err := s.Move(Ctx(), AdminActor, from, to)
				Expect(err).ToNot(HaveOccurred())
			}
			type held struct {
				key  string
				base int64
			}
			// hold is what a holder of a tree of the view keeps.
			hold := func(p string) held {
				GinkgoHelper()
				base, err := s.Materialize(Ctx(), view(p), GinkgoT().TempDir())
				Expect(err).ToNot(HaveOccurred())
				return held{workspace.ViewKey(view(p)), base}
			}
			purge := func(paths ...string) {
				GinkgoHelper()
				var revs []int64
				for _, p := range paths {
					revs = append(revs, deleteAt(s, AdminActor, p).Rev)
				}
				res, err := purger(s).Purge(Ctx(), AdminActor, "/", revs, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(res.Files + res.Dirs).To(BeNumerically(">", 0))
			}
			truncated := func(p string, h held) bool {
				GinkgoHelper()
				d, err := s.(workspace.DeltaStore).ViewDelta(Ctx(), view(p), h.base, 100)
				Expect(err).ToNot(HaveOccurred())
				return d.Truncated
			}
			touched := func(p string, h held) {
				GinkgoHelper()
				Expect(truncated(p, h)).To(BeTrue(), "the delta of %s is not complete", p)
				Expect(workspace.ViewKey(view(p))).ToNot(Equal(h.key), "the key of %s", p)
			}
			untouched := func(p string, h held) {
				GinkgoHelper()
				Expect(truncated(p, h)).To(BeFalse(), "the delta of %s", p)
				Expect(workspace.ViewKey(view(p))).To(Equal(h.key), "the key of %s", p)
			}

			It("leaves the views of other folders alone", func() {
				MustPut(s, AdminActor, "/a/sub/secret.txt", "s")
				MustPut(s, AdminActor, "/a/other/x.txt", "x")
				MustPut(s, AdminActor, "/b/y.txt", "y")
				all, a, sub, other, b := hold("/"), hold("/a"), hold("/a/sub"), hold("/a/other"), hold("/b")
				purge("/a/sub/secret.txt")
				touched("/", all)
				touched("/a", a)
				touched("/a/sub", sub)
				untouched("/a/other", other)
				untouched("/b", b)
				// And a later purge elsewhere leaves a tree of after alone.
				a = hold("/a")
				purge("/b/y.txt")
				untouched("/a", a)
			})

			It("touches the views of where a purged file was before a move", func() {
				MustPut(s, AdminActor, "/a/x/f.txt", "f")
				mkdir("/b")
				mkdir("/c")
				a, c := hold("/a"), hold("/c")
				move("/a/x/f.txt", "/b/f.txt")
				purge("/b/f.txt")
				touched("/a", a)
				untouched("/c", c)
			})

			It("touches the views of where a folder above a purged file was", func() {
				MustPut(s, AdminActor, "/a/g/f.txt", "f")
				mkdir("/b")
				mkdir("/c")
				a, c := hold("/a"), hold("/c")
				move("/a/g", "/b/g")
				purge("/b/g/f.txt")
				touched("/a", a)
				untouched("/c", c)
			})

			It("follows a file into a folder that is purged whole", func() {
				MustPut(s, AdminActor, "/a/f.txt", "f")
				mkdir("/b/d")
				mkdir("/c")
				a, c := hold("/a"), hold("/c")
				move("/a/f.txt", "/b/d/f.txt")
				purge("/b/d")
				touched("/a", a)
				untouched("/c", c)
			})

			It("remembers a folder purged before", func() {
				MustPut(s, AdminActor, "/a/d/f.txt", "f")
				mkdir("/b")
				mkdir("/c")
				move("/a/d/f.txt", "/b/f.txt")
				purge("/a/d")
				b, c := hold("/b"), hold("/c")
				purge("/b/f.txt")
				touched("/b", b)
				untouched("/c", c)
			})

			// The tree held is of a folder that is gone from the mount: what
			// it had must be removed, by name or by reading everything.
			DescribeTable("shows that a folder of the mount was replaced and purged",
				func(replace func()) {
					MustPut(s, AdminActor, "/h/a/proj/secret.txt", "s")
					MustPut(s, AdminActor, "/h/b/proj/new.txt", "n")
					h := hold("/h/a/proj")
					replace()
					d, err := s.(workspace.DeltaStore).ViewDelta(Ctx(), view("/h/a/proj"), h.base, 100)
					Expect(err).ToNot(HaveOccurred())
					Expect(d.Truncated || slices.Contains(d.Paths(), "m")).To(BeTrue(), "delta: %v", d.Paths())
					Expect(workspace.ViewKey(view("/h/a/proj"))).ToNot(Equal(h.key))
				},
				Entry("the folder itself", func() {
					del := deleteAt(s, AdminActor, "/h/a/proj")
					mkdir("/h/a/proj")
					_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
					Expect(err).ToNot(HaveOccurred())
				}),
				Entry("a folder above it", func() {
					del := deleteAt(s, AdminActor, "/h/a")
					move("/h/b", "/h/a")
					_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
					Expect(err).ToNot(HaveOccurred())
				}),
			)
		})

		It("gives two stores with the same content different keys", func() {
			key := func() string {
				GinkgoHelper()
				s := newStore()
				MustPut(s, AdminActor, "/h/a.txt", "a")
				v, err := s.View(Ctx(), AdminActor, []workspace.MountRequest{{Path: "/h", At: "h", Mode: workspace.ModeRead}})
				Expect(err).ToNot(HaveOccurred())
				return workspace.ViewKey(v)
			}
			// A store that was set up again starts its numbers at the beginning.
			Expect(key()).ToNot(Equal(key()))
		})

		It("erases a deleted folder with everything below it", func() {
			s := newStore()
			MustPut(s, AdminActor, "/d/a.txt", "aa")
			MustPut(s, AdminActor, "/d/sub/b.txt", "bbb")
			MustPut(s, AdminActor, "/other.txt", "o")
			del := deleteAt(s, AdminActor, "/d")

			res, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(2))
			Expect(res.Dirs).To(Equal(2))
			Expect(res.Bytes).To(Equal(int64(5)))
			Expect(Tree(s)).To(Equal(map[string]string{"/other.txt": "o"}))
		})

		It("a dry run counts and changes nothing", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "hello")
			del := deleteAt(s, AdminActor, "/a.txt")

			res, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, true)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(1))
			Expect(res.Bytes).To(Equal(int64(5)))
			mustUndo(s, del.Rev)
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("hello"))
		})

		It("keeps a node that is live again", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "hello")
			del := deleteAt(s, AdminActor, "/a.txt")
			mustUndo(s, del.Rev)

			res, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(BeZero())
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("hello"))
		})

		It("ignores a revision that deleted nothing", func() {
			s := newStore()
			cs := commit(s, AdminActor, func(tx workspace.Tx) error { return putIn(tx, "/a.txt", "a") })
			res, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{cs.Rev, 9999}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(BeZero())
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("a"))
		})

		It("keeps what an actor cannot write", func() {
			s := newStore()
			MustPut(s, AdminActor, "/alice/a.txt", "a")
			MustPut(s, AdminActor, "/bob/b.txt", "b")
			Expect(s.Grant(Ctx(), AdminActor, Alice.Principal, "/alice", workspace.ModeWrite)).To(Succeed())
			Expect(s.Grant(Ctx(), AdminActor, Alice.Principal, "/bob", workspace.ModeRead)).To(Succeed())
			Expect(s.Grant(Ctx(), AdminActor, Bob.Principal, "/bob", workspace.ModeWrite)).To(Succeed())
			da := deleteAt(s, AdminActor, "/alice/a.txt")
			db := deleteAt(s, AdminActor, "/bob/b.txt")

			res, err := purger(s).Purge(Ctx(), Alice, "/", []int64{da.Rev, db.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(1), "Alice purged more than her own")
			_, _, err = s.Undo(Ctx(), AdminActor, db.Rev, workspace.UndoOptions{})
			Expect(err).ToNot(HaveOccurred(), "Bob's deletion was purged by Alice")
		})

		It("stays inside the folder it is given", func() {
			s := newStore()
			MustPut(s, AdminActor, "/u1/a.txt", "a")
			MustPut(s, AdminActor, "/u2/b.txt", "b")
			both := commit(s, AdminActor, func(tx workspace.Tx) error {
				if err := tx.Delete(Ctx(), "/u1/a.txt"); err != nil {
					return err
				}
				return tx.Delete(Ctx(), "/u2/b.txt")
			})
			res, err := purger(s).Purge(Ctx(), AdminActor, "/u1", []int64{both.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(1))
			// Only the u2 deletion is left to restore.
			_, _, err = s.Undo(Ctx(), AdminActor, both.Rev, workspace.UndoOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(Tree(s)).To(Equal(map[string]string{"/u1": "/", "/u2": "/", "/u2/b.txt": "b"}))
		})

		It("a purge of a folder keeps files it moved out earlier", func() {
			s := newStore()
			MustPut(s, AdminActor, "/d/a.txt", "a")
			MustPut(s, AdminActor, "/d/b.txt", "b")
			commit(s, AdminActor, func(tx workspace.Tx) error {
				_, err := tx.Move(Ctx(), "/d/a.txt", "/a.txt")
				return err
			})
			del := deleteAt(s, AdminActor, "/d")
			_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(Tree(s)).To(Equal(map[string]string{"/a.txt": "a"}))
		})
	})

	Describe("PurgeAll", func() {
		It("erases every deleted node under a folder and only there", func() {
			s := newStore()
			for _, p := range []string{"/u1/a.txt", "/u1/d/b.txt", "/u1/live.txt", "/u2/c.txt"} {
				MustPut(s, AdminActor, p, "x")
			}
			deleteAt(s, AdminActor, "/u1/a.txt")
			deleteAt(s, AdminActor, "/u1/d")
			deleteAt(s, AdminActor, "/u2/c.txt")

			res, err := purger(s).PurgeAll(Ctx(), AdminActor, "/u1", true)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(2))
			Expect(res.Dirs).To(Equal(1))

			res, err = purger(s).PurgeAll(Ctx(), AdminActor, "/u1", false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(2))
			Expect(Tree(s)).To(Equal(map[string]string{"/u1": "/", "/u1/live.txt": "x", "/u2": "/"}))

			again, err := purger(s).PurgeAll(Ctx(), AdminActor, "/u1", false)
			Expect(err).ToNot(HaveOccurred())
			Expect(again.Files + again.Dirs).To(BeZero())
			// The other folder still has its deletion to restore.
			trash, err := s.History(Ctx(), AdminActor, workspace.HistoryQuery{Path: "/u2"})
			Expect(err).ToNot(HaveOccurred())
			Expect(trash).ToNot(BeEmpty())
		})

		It("a missing folder purges nothing", func() {
			s := newStore()
			res, err := purger(s).PurgeAll(Ctx(), AdminActor, "/nope", false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files + res.Dirs).To(BeZero())
		})

		It("keeps the nodes the actor cannot write", func() {
			s := newStore()
			MustPut(s, AdminActor, "/shared/a.txt", "a")
			Expect(s.Grant(Ctx(), AdminActor, Alice.Principal, "/shared", workspace.ModeRead)).To(Succeed())
			del := deleteAt(s, AdminActor, "/shared/a.txt")
			res, err := purger(s).PurgeAll(Ctx(), Alice, "/shared", false)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(BeZero())
			mustUndo(s, del.Rev)
			Expect(MustRead(s, AdminActor, "/shared/a.txt")).To(Equal("a"))
		})
	})
	Describe("PruneVersions", func() {
		// writes is the number of write operations the history of p holds.
		writes := func(s workspace.Store, p string) []workspace.ChangeSet {
			GinkgoHelper()
			hist, err := s.History(Ctx(), AdminActor, workspace.HistoryQuery{Path: p, Limit: 1000})
			Expect(err).ToNot(HaveOccurred())
			var out []workspace.ChangeSet
			for _, cs := range hist {
				for _, op := range cs.Ops {
					if op.Kind == workspace.OpWrite {
						out = append(out, cs)
						break
					}
				}
			}
			return out
		}
		prune := func(s workspace.Store, p string, keep int) int {
			GinkgoHelper()
			n, err := purger(s).PruneVersions(Ctx(), AdminActor, p, keep)
			Expect(err).ToNot(HaveOccurred())
			return n
		}

		It("keeps the newest versions of a file that was overwritten many times", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "v0")
			for i := 1; i <= 10; i++ {
				MustPut(s, AdminActor, "/a.txt", fmt.Sprintf("v%d", i))
			}
			Expect(writes(s, "/a.txt")).To(HaveLen(10))
			Expect(prune(s, "/a.txt", 3)).To(Equal(7))
			Expect(writes(s, "/a.txt")).To(HaveLen(3))
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("v10"))
			Expect(prune(s, "/a.txt", 3)).To(BeZero(), "a second prune finds nothing")
			// The file is still writable and the history still grows.
			MustPut(s, AdminActor, "/a.txt", "v11")
			Expect(writes(s, "/a.txt")).To(HaveLen(4))
		})

		It("keeps the undo of every version it keeps", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "v0")
			for i := 1; i <= 6; i++ {
				MustPut(s, AdminActor, "/a.txt", fmt.Sprintf("v%d", i))
			}
			Expect(prune(s, "/a.txt", 2)).To(Equal(4))
			kept := writes(s, "/a.txt") // newest first
			Expect(kept).To(HaveLen(2))
			mustUndo(s, kept[0].Rev)
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("v5"))
			mustUndo(s, kept[1].Rev)
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("v4"))
			// A pruned version is gone for good.
			_, _, err := s.Undo(Ctx(), AdminActor, kept[1].Rev-1, workspace.UndoOptions{})
			Expect(err).To(HaveOccurred())
		})

		It("touches no other file", func() {
			s := newStore()
			for i := 0; i < 5; i++ {
				MustPut(s, AdminActor, "/a.txt", fmt.Sprintf("a%d", i))
				MustPut(s, AdminActor, "/b.txt", fmt.Sprintf("b%d", i))
			}
			Expect(prune(s, "/a.txt", 1)).To(Equal(3))
			Expect(writes(s, "/a.txt")).To(HaveLen(1))
			Expect(writes(s, "/b.txt")).To(HaveLen(4))
			Expect(MustRead(s, AdminActor, "/b.txt")).To(Equal("b4"))
		})

		It("keeps a write that shares its change set with another file", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "a0")
			MustPut(s, AdminActor, "/b.txt", "b0")
			both := commit(s, AdminActor, func(tx workspace.Tx) error {
				if err := putIn(tx, "/a.txt", "a1"); err != nil {
					return err
				}
				return putIn(tx, "/b.txt", "b1")
			})
			MustPut(s, AdminActor, "/a.txt", "a2")
			MustPut(s, AdminActor, "/a.txt", "a3")
			Expect(prune(s, "/a.txt", 1)).To(Equal(1))
			// The shared change set still undoes both files.
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("a3"))
			Expect(MustRead(s, AdminActor, "/b.txt")).To(Equal("b1"))
			_, _, err := s.Undo(Ctx(), AdminActor, both.Rev, workspace.UndoOptions{SkipConflicts: true})
			Expect(err).ToNot(HaveOccurred())
			Expect(MustRead(s, AdminActor, "/b.txt")).To(Equal("b0"))
		})

		It("changes nothing for a write of identical content", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "same")
			for i := 0; i < 5; i++ {
				MustPut(s, AdminActor, "/a.txt", "same")
			}
			Expect(writes(s, "/a.txt")).To(BeEmpty(), "an identical write adds no version")
			Expect(prune(s, "/a.txt", 1)).To(BeZero())
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("same"))
		})

		It("is a no-op for a missing path, a folder and a file with fewer versions", func() {
			s := newStore()
			MustPut(s, AdminActor, "/d/a.txt", "a0")
			MustPut(s, AdminActor, "/d/a.txt", "a1")
			Expect(prune(s, "/nope.txt", 1)).To(BeZero())
			Expect(prune(s, "/d", 1)).To(BeZero())
			Expect(prune(s, "/d/a.txt", 5)).To(BeZero())
			Expect(writes(s, "/d/a.txt")).To(HaveLen(1))
			Expect(MustRead(s, AdminActor, "/d/a.txt")).To(Equal("a1"))
		})

		It("refuses a keep below one", func() {
			s := newStore()
			MustPut(s, AdminActor, "/a.txt", "a0")
			_, err := purger(s).PruneVersions(Ctx(), AdminActor, "/a.txt", 0)
			Expect(err).To(MatchError(workspace.ErrInvalid))
		})

		It("needs write access to the file", func() {
			s := newStore()
			MustPut(s, AdminActor, "/shared/a.txt", "a0")
			MustPut(s, AdminActor, "/shared/a.txt", "a1")
			MustPut(s, AdminActor, "/shared/a.txt", "a2")
			Expect(s.Grant(Ctx(), AdminActor, Alice.Principal, "/shared", workspace.ModeRead)).To(Succeed())
			_, err := purger(s).PruneVersions(Ctx(), Alice, "/shared/a.txt", 1)
			Expect(err).To(HaveOccurred())
			Expect(writes(s, "/shared/a.txt")).To(HaveLen(2))
		})
	})
}

// RunPurgeBlobs registers specs on the bytes a purge frees. newStore opens a
// store on blobs that removes unreferenced blobs at once (no grace period).
func RunPurgeBlobs(newStore func() (workspace.Store, blob.Store)) {
	Describe("Purge and the blob store", func() {
		exists := func(blobs blob.Store, sha string) bool {
			GinkgoHelper()
			ok, err := blobs.Exists(Ctx(), sha)
			Expect(err).ToNot(HaveOccurred())
			return ok
		}
		It("removes the bytes that nothing refers to and keeps shared ones", func() {
			s, blobs := newStore()
			solo := MustPut(s, AdminActor, "/solo.txt", "only here")
			twin1 := MustPut(s, AdminActor, "/twin1.txt", "same bytes")
			MustPut(s, AdminActor, "/twin2.txt", "same bytes")
			Expect(exists(blobs, solo.Blob)).To(BeTrue())

			ds := deleteAt(s, AdminActor, "/solo.txt")
			dt := deleteAt(s, AdminActor, "/twin1.txt")
			_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{ds.Rev, dt.Rev}, false)
			Expect(err).ToNot(HaveOccurred())

			Expect(exists(blobs, solo.Blob)).To(BeFalse(), "the freed blob is still stored")
			Expect(exists(blobs, twin1.Blob)).To(BeTrue(), "a blob that another file uses was removed")
			Expect(MustRead(s, AdminActor, "/twin2.txt")).To(Equal("same bytes"))
		})

		It("removes every version of a file, and keeps a version a live file has", func() {
			s, blobs := newStore()
			v1 := MustPut(s, AdminActor, "/a.txt", "version one")
			v2 := MustPut(s, AdminActor, "/a.txt", "version two")
			MustPut(s, AdminActor, "/b.txt", "version one")
			del := deleteAt(s, AdminActor, "/a.txt")
			_, err := purger(s).Purge(Ctx(), AdminActor, "/", []int64{del.Rev}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(exists(blobs, v2.Blob)).To(BeFalse())
			Expect(exists(blobs, v1.Blob)).To(BeTrue(), "b.txt lost its bytes")
			Expect(MustRead(s, AdminActor, "/b.txt")).To(Equal("version one"))
		})
		It("removes the bytes of the versions that a prune drops, and no others", func() {
			s, blobs := newStore()
			var vs []workspace.Node
			for i := 0; i < 8; i++ {
				vs = append(vs, MustPut(s, AdminActor, "/a.txt", fmt.Sprintf("version %d", i)))
			}
			other := MustPut(s, AdminActor, "/b.txt", "version 1") // shares the bytes of v1
			n, err := purger(s).PruneVersions(Ctx(), AdminActor, "/a.txt", 2)
			Expect(err).ToNot(HaveOccurred())
			Expect(n).To(Equal(5))
			// The create row keeps v0. The kept writes refer to v5..v7. The
			// bytes of v2..v4 go, and v1 stays because b.txt uses it.
			for i, v := range vs {
				switch {
				case i == 0, i >= 5: // the create, and the kept writes with the live file
					Expect(exists(blobs, v.Blob)).To(BeTrue(), "version %d", i)
				case i == 1:
					Expect(exists(blobs, v.Blob)).To(BeTrue(), "b.txt shares version 1")
				default:
					Expect(exists(blobs, v.Blob)).To(BeFalse(), "version %d is still stored", i)
				}
			}
			Expect(MustRead(s, AdminActor, "/b.txt")).To(Equal("version 1"))
			Expect(other.Blob).To(Equal(vs[1].Blob))
			Expect(MustRead(s, AdminActor, "/a.txt")).To(Equal("version 7"))
		})
	})
}
