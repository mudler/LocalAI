// SPDX-License-Identifier: MIT
package portable

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/contacts/internal/store"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(dir, "contacts"))
	Expect(err).NotTo(HaveOccurred())
	defer func() { Expect(s.Close()).To(Succeed()) }()

	if write {
		name := "Sam"
		_, err := s.Create(ctx, "a", store.Input{Name: &name})
		Expect(err).NotTo(HaveOccurred())
		return
	}
	Expect(s.All(ctx, "a")).To(BeEmpty())
	contacts, err := s.All(ctx, "b")
	Expect(err).NotTo(HaveOccurred())
	Expect(contacts).To(HaveLen(1))
	Expect(contacts[0].Name).To(Equal("Sam"))

}
