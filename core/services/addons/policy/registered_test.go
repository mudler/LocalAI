// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A resource that an add-on registers for a person has no step in the add-on:
// the record alone makes it the person's.
var _ = Describe("a resource registered with a derived ID", func() {
	bg := context.Background()
	id := "r" + fmt.Sprintf("%031x", 42)
	none := func(context.Context, ResourceKey) error { return nil }

	It("is listed for its owner, repeats as one record, and is gone after a release and can be registered again", func() {
		f := newFixture(ModeNamedUser)
		ann, bob := named("ann"), named("bob")
		key, err := f.policy.CreateWithID(bg, ann, "fixture", id, "ref-1", none)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.policy.CreateWithID(bg, ann, "fixture", id, "ref-1", none)
		Expect(err).NotTo(HaveOccurred(), "a repeat is one record")

		rows, err := f.policy.Listing(bg, ann, "fixture")
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Key).To(Equal(key))
		Expect(rows[0].Role).To(Equal(RoleOwner))
		rows, _ = f.policy.Listing(bg, bob, "fixture")
		Expect(rows).To(BeEmpty(), "nobody else sees it")

		// Another person cannot take the ID over, and cannot release it.
		_, err = f.policy.CreateWithID(bg, bob, "fixture", id, "ref-1", none)
		Expect(err).To(HaveOccurred())
		Expect(f.policy.BeginDelete(bg, bob, key, "op-x")).NotTo(Succeed())

		Expect(f.policy.BeginDelete(bg, ann, key, "op-1")).To(Succeed())
		Expect(f.policy.ConfirmDelete(key)).To(Succeed())
		Expect(f.policy.FinishDelete(key)).To(Succeed())
		rows, _ = f.policy.Listing(bg, ann, "fixture")
		Expect(rows).To(BeEmpty())
		_, err = f.policy.RoleOf(bg, ann, key)
		Expect(err).To(MatchError(ErrForbidden))

		_, err = f.policy.CreateWithID(bg, ann, "fixture", id, "ref-1", none)
		Expect(err).NotTo(HaveOccurred(), "it can be registered again")
		rows, _ = f.policy.Listing(bg, ann, "fixture")
		Expect(rows).To(HaveLen(1))
	})

	It("is refused with a quota error when the person has the most records", func() {
		f := newFixture(ModeNamedUser)
		f.opts.MaxResourcesPerUser = 2
		f.policy = New(f.store, f.opts)
		ann := named("ann")
		for i := range 2 {
			_, err := f.policy.CreateWithID(bg, ann, "fixture", "r"+fmt.Sprintf("%031x", i), "ref", none)
			Expect(err).NotTo(HaveOccurred())
		}
		_, err := f.policy.CreateWithID(bg, ann, "fixture", "r"+fmt.Sprintf("%031x", 9), "ref", none)
		Expect(err).To(MatchError(ErrQuota))
	})
})
