// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("OAuth logins and the add-ons a user may use", func() {
	ctx := context.Background()
	var (
		r     *oauthRig
		gate  *addonGate
		owner studio.OAuthOwner
		b     connectors.Binding
	)
	actor := contract.Actor{UserID: alice, CredentialID: "session:a", Mode: "named-user"}
	BeforeEach(func() {
		r, gate = newOAuthRig(connStore()), &addonGate{}
		r.access = gate.check
		b = r.connect()
		owner = studio.OAuthOwner{
			Connectors: func() *studio.Connectors { return r.conns },
			Principal:  func(a contract.Actor) string { return a.UserID },
		}
	})
	start := func() error {
		_, err := owner.ServeOAuth(ctx, actor, gateway.OAuthCall{Op: gateway.OAuthStart, BindingID: b.ID, RedirectURI: oauthRedirect, ReturnTo: oauthReturn})
		return err
	}
	disconnect := func() error {
		_, err := owner.ServeOAuth(ctx, actor, gateway.OAuthCall{Op: gateway.OAuthDisconnect, BindingID: b.ID})
		return err
	}
	credential := func() error {
		_, err := r.conns.CredentialFor(ctx, alice, oauthAddon, b.ID, "acme/widgets")
		return err
	}
	renew := func(final bool) error {
		_, err := r.conns.RenewCredential(ctx, alice, oauthAddon, b.ID, "acme/widgets", r.grant(b.ID).Version, final)
		return err
	}

	It("refuses to start, use or renew a login, and touches nothing", func() {
		before := r.grant(b.ID)
		gate.set(true, false)
		Expect(start()).To(MatchError(gateway.ErrForbidden))
		Expect(credential()).To(MatchError(connectors.ErrForbidden))
		Expect(renew(false)).To(MatchError(connectors.ErrForbidden))
		Expect(renew(true)).To(MatchError(connectors.ErrForbidden))
		_, err := r.conns.TestConnector(ctx, alice, b.ID)
		Expect(err).To(MatchError(studio.ErrConnectorAddon))
		Expect(r.grant(b.ID)).To(Equal(before))
	})

	// Taking the login away is never refused: the delete of a connection
	// revokes it through this call.
	It("lets a refused owner disconnect", func() {
		gate.set(true, false)
		Expect(disconnect()).To(Succeed())
		_, err := r.st.GetGrant(ctx, b.ID)
		Expect(err).To(MatchError(connectors.ErrNotFound))
	})

	It("answers unavailable while the check cannot tell", func() {
		before := r.grant(b.ID)
		gate.set(false, true)
		Expect(start()).To(MatchError(gateway.ErrUnavailable))
		Expect(credential()).To(MatchError(gateway.ErrUnavailable))
		Expect(renew(false)).To(MatchError(gateway.ErrUnavailable))
		_, err := r.conns.TestConnector(ctx, alice, b.ID)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(r.grant(b.ID)).To(Equal(before))
	})

	It("checks again at the callback of a login", func() {
		for _, down := range []bool{false, true} {
			gate.set(false, false)
			ls, state := r.start(b)
			before := r.grant(b.ID)
			gate.set(!down, down)
			res, err := r.conns.CompleteLogin(ctx, alice, ls.Nonce, state, oauthCode, "")
			if down {
				Expect(res.Outcome).To(Equal(studio.LoginUnavailable))
				Expect(err).To(MatchError(gateway.ErrUnavailable))
			} else {
				Expect(res.Outcome).To(Equal(studio.LoginInvalidState))
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(r.grant(b.ID)).To(Equal(before))
		}
	})
})
