package auth

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("normalizeOIDCGroups", func() {
	It("lowercases, trims, deduplicates and sorts a claim list", func() {
		Expect(normalizeOIDCGroups([]any{" Admins ", "admins", "DevOps", ""})).To(Equal([]string{"admins", "devops"}))
		Expect(normalizeOIDCGroups([]string{"B", "a"})).To(Equal([]string{"a", "b"}))
	})

	It("accepts a single group given as a plain string", func() {
		Expect(normalizeOIDCGroups("Admins")).To(Equal([]string{"admins"}))
	})

	It("returns nil for absent, empty or non-string claims", func() {
		Expect(normalizeOIDCGroups(nil)).To(BeNil())
		Expect(normalizeOIDCGroups("")).To(BeNil())
		Expect(normalizeOIDCGroups("   ")).To(BeNil())
		Expect(normalizeOIDCGroups(42)).To(BeNil())
		Expect(normalizeOIDCGroups([]any{1, true})).To(BeNil())
	})

	It("skips non-string items in a mixed claim", func() {
		Expect(normalizeOIDCGroups([]any{1, "Devs"})).To(Equal([]string{"devs"}))
	})
})
