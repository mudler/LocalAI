// SPDX-License-Identifier: MIT
package wstest

import (
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func describeTrash(newStore NewStore) {
	It("indexes remaining Trash members across purge, pagination and restore", func() {
		s := newStore()
		r := s.(workspace.TrashReader)
		ctx := Ctx()
		MustPut(s, AdminActor, "/alice/zero", "")
		MustPut(s, AdminActor, "/bob/b", "b")
		MustPut(s, AdminActor, "/alice/sub/n", "n")
		Expect(s.Grant(ctx, AdminActor, Alice.Principal, "/alice", workspace.ModeWrite)).To(Succeed())
		both := commit(s, AdminActor, func(tx workspace.Tx) error {
			if err := tx.Delete(ctx, "/alice/zero"); err != nil {
				return err
			}
			return tx.Delete(ctx, "/bob/b")
		})
		folder := deleteAt(s, AdminActor, "/alice/sub")
		Expect(r.TrashCount(ctx, Alice, "/alice")).To(Equal(int64(2)))
		_, err := r.TrashCount(ctx, Alice, "/bob")
		Expect(err).To(MatchError(workspace.ErrNotFound))
		page, err := r.TrashEntries(ctx, Alice, "/alice", 0, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(1))
		Expect(page[0].Rev).To(Equal(folder.Rev))
		Expect(page[0].Ops).To(HaveLen(1))
		Expect(page[0].Ops[0].OldPath).To(Equal("/alice/sub"))
		page, err = r.TrashEntries(ctx, Alice, "/alice", folder.Rev, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(1))
		Expect(page[0].Ops).To(HaveLen(1))
		Expect(page[0].Ops[0].OldPath).To(Equal("/alice/zero"))
		for range 2 {
			_, err = purger(s).Purge(ctx, AdminActor, "/alice", []int64{both.Rev}, false)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(r.TrashCount(ctx, AdminActor, "/bob")).To(Equal(int64(1)))
		_, _, err = s.Undo(ctx, AdminActor, folder.Rev, workspace.UndoOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.TrashCount(ctx, Alice, "/alice")).To(BeZero())
	})
	It("revalidates Trash scope and fenced history after parent moves", func() {
		s := newStore()
		ctx := Ctx()
		r := s.(workspace.TrashReader)
		MustPut(s, AdminActor, "/alice/sub/private", "")
		MustPut(s, AdminActor, "/bob/live", "")
		Expect(s.Grant(ctx, AdminActor, Alice.Principal, "/alice", workspace.ModeRead)).To(Succeed())
		Expect(s.Grant(ctx, AdminActor, Bob.Principal, "/bob", workspace.ModeRead)).To(Succeed())
		f := Alice.Fenced(workspace.FenceRoot{Node: adminStat(s, "/alice").ID, Mode: workspace.ModeRead})
		Expect(s.Delete(ctx, AdminActor, "/alice/sub/private")).To(Succeed())
		page, err := r.TrashEntries(ctx, f, "/alice", 0, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(1))
		Expect(page[0].Title).To(Equal("Delete /alice/sub/private"))
		Expect(r.TrashCount(ctx, f, "/alice")).To(Equal(int64(1)))
		_, err = s.Move(ctx, AdminActor, "/alice/sub", "/alice/renamed")
		Expect(err).NotTo(HaveOccurred())
		Expect(r.TrashCount(ctx, f, "/alice")).To(BeZero())
		Expect(r.TrashCount(ctx, Alice, "/alice")).To(Equal(int64(1)))
		_, err = s.Move(ctx, AdminActor, "/alice/renamed", "/bob/sub")
		Expect(err).NotTo(HaveOccurred())
		Expect(r.TrashCount(ctx, Alice, "/alice")).To(BeZero())
		Expect(r.TrashCount(ctx, Bob, "/bob")).To(BeZero())
	})
}

func describeRecreatedTrash(newStore NewStore) {
	It("does not give a recreated home the tombstones of the old home", func() {
		s := newStore()
		ctx := Ctx()
		r := s.(workspace.TrashReader)
		MustPut(s, AdminActor, "/home/private", "")
		deleteAt(s, AdminActor, "/home/private")
		deleteAt(s, AdminActor, "/home")
		MustPut(s, AdminActor, "/home/new", "")
		Expect(s.Grant(ctx, AdminActor, Alice.Principal, "/home", workspace.ModeRead)).To(Succeed())
		Expect(r.TrashCount(ctx, Alice, "/home")).To(BeZero())
		Expect(r.TrashEntries(ctx, Alice, "/home", 0, 10)).To(BeEmpty())
	})
}
