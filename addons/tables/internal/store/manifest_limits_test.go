// SPDX-License-Identifier: MIT
package store_test

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/addons/tables"
	"github.com/mudler/LocalAI/addons/tables/internal/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The model picks a limit from the manifest, so the store must accept every
// value that the manifest allows.
var _ = Describe("the row limits of the manifest", func() {
	advertised := func(tool string) int {
		type definition struct {
			Name        string
			InputSchema struct {
				Properties map[string]struct{ Maximum int }
			}
		}
		var m struct {
			Capabilities struct{ ToolDefinitions []definition }
		}
		Expect(json.Unmarshal(tables.Manifest, &m)).To(Succeed())
		for _, t := range m.Capabilities.ToolDefinitions {
			if t.Name == tool {
				return t.InputSchema.Properties["limit"].Maximum
			}
		}
		Fail("no tool " + tool)
		return 0
	}

	It("advertises only row limits that the store accepts", func() {
		r := newRowsRig(store.Options{})
		max := advertised("rows-query")
		Expect(max).To(Equal(store.MaxPage))
		_, err := r.s.Query(context.Background(), idA, store.Query{Table: "People", Limit: max})
		Expect(err).NotTo(HaveOccurred())
		max = advertised("rows-aggregate")
		Expect(max).To(Equal(store.MaxGroups))
		_, err = r.s.Aggregate(context.Background(), idA, store.AggregateQuery{Table: "People", Aggregates: []store.Aggregation{{Fn: "count"}}, Limit: max})
		Expect(err).NotTo(HaveOccurred())
	})
})
