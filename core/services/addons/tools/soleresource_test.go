// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// unselectedBackend is a backend whose conversation has no selected resource.
type unselectedBackend struct{ *listingBackend }

func (unselectedBackend) ResolveSelection(context.Context, contract.Actor, string, string) (string, error) {
	return "", gateway.ErrNotSelected
}

var _ = Describe("a call that names no resource, in a chat with none selected", func() {
	ctx := context.Background()
	const query = "addon__tables__rows-query"
	var (
		b *listingBackend
		a *tools.ToolAdapter
	)
	call := func(c context.Context) tools.ToolResult {
		res, err := a.ExecuteIn(c, member, "conv1", query, args(`{"table":"t","limit":5}`))
		Expect(err).NotTo(HaveOccurred())
		return res
	}
	BeforeEach(func() {
		b = &listingBackend{fake: newFake(), resources: gateway.ResourceList{AddonID: "tables"}}
		a = tools.NewToolAdapter(unselectedBackend{b})
	})

	It("uses the only resource the person has, without asking", func() {
		b.resources.Resources = []gateway.ResourceInfo{{ID: "db-only", AddonID: "tables", Name: "Budget", Role: "owner"}}
		res := call(ctx)
		Expect(res.Kind).To(Equal(tools.ResultData))
		Expect(b.dispatched).To(HaveLen(1))
		Expect(b.dispatched[0].Request.ResourceID).To(Equal("db-only"))
	})

	It("does not store the choice: the next call looks again", func() {
		b.resources.Resources = []gateway.ResourceInfo{{ID: "db-only", AddonID: "tables", Role: "owner"}}
		call(ctx)
		b.resources.Resources = []gateway.ResourceInfo{{ID: "db-one", AddonID: "tables", Role: "owner"}, {ID: "db-two", AddonID: "tables", Role: "owner"}}
		Expect(call(ctx).Code).To(Equal(tools.CodeSelectResource))
	})

	DescribeTable("asks, and tells the model to look at the list first, when it is not exactly one",
		func(rows []gateway.ResourceInfo, listErr error) {
			b.resources.Resources, b.err = rows, listErr
			res := call(ctx)
			Expect(res.Kind).To(Equal(tools.ResultError))
			Expect(res.Code).To(Equal(tools.CodeSelectResource))
			Expect(res.Note).To(ContainSubstring(databaseListName), "the note names the tool that lists the resources")
			Expect(res.Note).To(ContainSubstring("exactly one"))
			Expect(b.dispatched).To(BeEmpty(), "nothing is sent to the add-on")
		},
		Entry("several", []gateway.ResourceInfo{{ID: "db-one", AddonID: "tables", Role: "owner"}, {ID: "db-two", AddonID: "tables", Role: "owner"}}, nil),
		Entry("none", nil, nil),
		Entry("the listing failed", []gateway.ResourceInfo{{ID: "db-one", AddonID: "tables", Role: "owner"}}, gateway.ErrUnavailable),
	)

	It("writes the note in the language of the request", func() {
		res := call(contract.WithLanguage(ctx, "it"))
		Expect(res.Code).To(Equal(tools.CodeSelectResource))
		Expect(res.Note).To(HavePrefix("Per questa conversazione non è selezionata alcuna risorsa"))
		Expect(res.Note).To(ContainSubstring(databaseListName))
		Expect(res.Note).To(ContainSubstring("resourceId"), "the argument keeps its wire name")
		Expect(strings.Contains(res.Note, "No database is selected")).To(BeFalse())
		en := call(contract.WithLanguage(ctx, "en"))
		Expect(en.Note).To(HavePrefix("No database is selected for this conversation"))
	})
})
