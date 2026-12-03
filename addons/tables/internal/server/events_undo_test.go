// SPDX-License-Identifier: MIT
package server_test

import (
	"context"

	"github.com/mudler/LocalAI/addons/tables/internal/server"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the row events of an undo", func() {
	var (
		r  *exportRig
		em *fakeEmitter
	)
	BeforeEach(func() {
		r = newExportRig()
		em = &fakeEmitter{}
		r.t.Emitter = em
	})
	undo := func(change contract.Receipt) {
		GinkgoHelper()
		em.got = nil
		u, e := r.t.Apply(context.Background(), r.env("owner", "op-undo", "apply", "undo",
			map[string]any{"tool": "changes-undo", "change": change.OperationID}), change.Revision)
		Expect(e).NotTo(HaveOccurred())
		Expect(u.State).To(Equal(contract.ReceiptCommitted), "%s", u.Result.Payload)
	}
	add := func() contract.Receipt {
		GinkgoHelper()
		return rowChange(r, "op-add", map[string]any{"tool": "rows-insert", "table": "People", "rows": []map[string]any{{"Name": "Ada"}}})
	}

	It("reports the rows that an undone insert removed", func() {
		undo(add())
		Expect(em.got).To(HaveLen(1))
		Expect(em.got[0].typ).To(Equal(server.EventRowDeleted))
		Expect(em.got[0].op).To(Equal("op-undo"))
	})

	It("reports the rows that an undone delete put back, with their values", func() {
		add()
		id := em.got[0].payload()["row"].(map[string]any)["id"]
		undo(rowChange(r, "op-del", map[string]any{"tool": "rows-delete", "table": "People", "ids": []any{id}}))
		Expect(em.got).To(HaveLen(1))
		Expect(em.got[0].typ).To(Equal(server.EventRowCreated))
		Expect(em.got[0].payload()["row"].(map[string]any)["title"]).To(Equal("Ada"))
	})
})
