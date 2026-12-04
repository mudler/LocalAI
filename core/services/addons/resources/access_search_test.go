// SPDX-License-Identifier: MIT
package resources

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/policy/sharetest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// directory finds the same two people for every query.
type directory struct{ UserDirectory }

func (directory) found() []gateway.UserRef {
	return []gateway.UserRef{{ID: "carol", DisplayName: "Carol"}, {ID: "dave", DisplayName: "Dave"}}
}

func (d directory) Search(context.Context, string, int) ([]gateway.UserRef, error) {
	return d.found(), nil
}

func (d directory) Accounts(context.Context, string, int) ([]gateway.UserRef, error) {
	return d.found(), nil
}

var _ = Describe("the user searches and per-user add-on access", func() {
	bg := context.Background()
	alice := contract.Actor{UserID: "alice", CredentialID: "session:a", Mode: "named-user"}
	var (
		s     *Service
		key   policy.ResourceKey
		note  policy.Ref
		down  bool
		asked []string
	)
	BeforeEach(func() {
		down, asked = false, nil
		store, err := policy.OpenStore(filepath.Join(GinkgoT().TempDir(), "policy"), policy.ModeNamedUser)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		p := policy.New(store, policy.Options{
			Revalidate:      func(context.Context, contract.Actor) error { return nil },
			Account:         func(context.Context, contract.Actor, string) error { return nil },
			CreateAuthority: func(context.Context, contract.Actor, string) error { return nil },
		})
		Expect((&sharetest.Provider{
			Eligible: func(context.Context, contract.Actor, string) (bool, error) { return true, nil },
		}).RegisterKinds(p)).To(Succeed())
		key, err = p.Create(bg, alice, "tables", func(context.Context, policy.ResourceKey) error { return nil })
		Expect(err).NotTo(HaveOccurred())
		note, err = p.CreateRef(bg, alice, sharetest.Kind)
		Expect(err).NotTo(HaveOccurred())
		s = New(Options{Policy: p, Users: directory{}, Access: func(_ context.Context, userID, addonID string) error {
			asked = append(asked, userID+"/"+addonID)
			if down {
				return fmt.Errorf("permissions store down")
			}
			if userID == "dave" {
				return fmt.Errorf("add-on not allowed: %w", gateway.ErrForbidden)
			}
			return nil
		}})
	})
	ids := func(l gateway.UserList) []string {
		var out []string
		for _, u := range l.Users {
			out = append(out, u.ID)
		}
		return out
	}

	It("leaves out of an add-on resource's picker the people who may not use the add-on", func() {
		l, err := s.SearchUsers(bg, alice, key.ResourceID, "da", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(l)).To(Equal([]string{"carol"}))
		Expect(asked).To(ConsistOf("carol/tables", "dave/tables"))
	})

	It("is unavailable, and names nobody, when the access cannot be read", func() {
		down = true
		l, err := s.SearchUsers(bg, alice, key.ResourceID, "da", 10)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(l.Users).To(BeEmpty())
	})

	It("keeps them in the picker of a kind that is not an add-on", func() {
		l, err := s.SearchShareUsers(bg, alice, sharetest.Kind, note.ResourceID, "dav", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(l)).To(Equal([]string{"carol", "dave"}))
		Expect(asked).To(BeEmpty())
	})
})
