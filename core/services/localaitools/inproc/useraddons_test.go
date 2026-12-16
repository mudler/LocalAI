//go:build auth

package inproc

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("user add-on access", func() {
	ctx := context.Background()

	It("reports that there are no users without authentication", func() {
		_, err := (&Client{}).ListUserAddons(ctx)
		Expect(err).To(MatchError(errNoUsers))
		_, err = (&Client{AuthDB: func() *gorm.DB { return nil }}).SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u", Enabled: new(true)})
		Expect(err).To(MatchError(errNoUsers))
	})

	It("gives the ID instead of a name that is an address", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		// Local registration without a name stores the email as the name.
		for id, u := range map[string][2]string{
			"same":  {"ada@example.com", "ada@example.com"},
			"cased": {"  Bob@Example.com ", "bob@example.com"},
			"other": {"carol@elsewhere.org", "carol@example.com"},
			"plain": {"Dan", "dan@example.com"},
		} {
			Expect(db.Create(&auth.User{ID: id, Name: u[0], Email: u[1], Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		}
		out, err := (&Client{AuthDB: func() *gorm.DB { return db }}).ListUserAddons(ctx)
		Expect(err).NotTo(HaveOccurred())
		names := map[string]string{}
		for _, u := range out.Users {
			names[u.ID] = u.Name
		}
		Expect(names).To(Equal(map[string]string{"same": "same", "cased": "cased", "other": "other", "plain": "Dan"}))
	})

	It("saves with the rules of the REST endpoint and reads back", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "u", Name: "Ada", Email: "ada@example.com", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		metas := []auth.AddonMeta{{ID: "sample", Title: "Sample"}}
		var metasBy contract.Actor
		c := &Client{AuthDB: func() *gorm.DB { return db }, AddonMetas: func(_ context.Context, by contract.Actor) []auth.AddonMeta { metasBy = by; return metas }}

		_, err = c.SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "nobody", Enabled: new(true)})
		Expect(err).To(MatchError(ContainSubstring("user not found")))
		_, err = c.SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u", Enabled: new(true), Addons: []string{"../x"}})
		Expect(err).To(MatchError(ContainSubstring("invalid add-on id")))
		res, err := c.SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u", Enabled: new(true), Addons: []string{"sample", "sample"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.AllowedAddons).To(Equal(auth.AddonAllowlist{Enabled: true, Addons: []string{"sample"}}))

		// The add-on owner checks the reader of the list again: a frontend
		// asks it as the acting administrator.
		out, err := c.ListUserAddons(localaitools.WithUser(ctx, &auth.User{ID: "root", Role: auth.RoleAdmin}))
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Addons).To(Equal(metas))
		Expect(metasBy).To(Equal(contract.Actor{UserID: "root", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}))
		Expect(out.Users).To(HaveLen(1))
		Expect(out.Users[0].AllowedAddons).To(Equal(res.AllowedAddons))
		Expect(json.Marshal(out)).NotTo(ContainSubstring("ada@example.com"))

		_, err = c.SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u"})
		Expect(err).To(MatchError(ContainSubstring("enabled is required")))
		kept, err := auth.GetAddonAllowlist(db, "u")
		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(Equal(res.AllowedAddons))
	})

	It("saves through the application's revocation as the acting administrator and passes its warning on", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "u", Name: "Ada", Email: "ada@example.com", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		var by contract.Actor
		var got auth.AddonAllowlist
		c := &Client{AuthDB: func() *gorm.DB { return db }, SaveUserAddons: func(_ context.Context, admin contract.Actor, userID string, a auth.AddonAllowlist) (string, error) {
			by, got = admin, a
			_, _, err := auth.UpdateAddonAllowlist(db, userID, a)
			return "the running work of the user could not be stopped", err
		}}
		// Without the person who asked, the owner refuses to stop anything:
		// the call carries no administrator.
		_, err = c.SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u", Enabled: new(true)})
		Expect(err).NotTo(HaveOccurred())
		Expect(by).To(Equal(contract.Actor{}))

		root := &auth.User{ID: "root", Role: auth.RoleAdmin}
		res, err := c.SetUserAddons(localaitools.WithUser(ctx, root), localaitools.SetUserAddonsRequest{UserID: "u", Enabled: new(true), Addons: []string{"sample"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Warning).To(Equal("the running work of the user could not be stopped"))
		Expect(res.AllowedAddons).To(Equal(auth.AddonAllowlist{Enabled: true, Addons: []string{"sample"}}))
		Expect(got).To(Equal(res.AllowedAddons))
		Expect(by).To(Equal(contract.Actor{UserID: "root", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}))
		kept, err := auth.GetAddonAllowlist(db, "u")
		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(Equal(res.AllowedAddons))
	})
})
