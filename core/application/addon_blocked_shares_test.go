// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the blocked shares of the apps list", func() {
	bg := context.Background()
	bob := contract.Actor{UserID: "bob", Mode: "named-user"}
	refused := func(context.Context, contract.Actor) ([]policy.RefusedShare, error) {
		return []policy.RefusedShare{
			{AddonID: "gone", Count: 1, Owners: []string{"u1"}},
			{AddonID: "tables", Count: 2, Owners: []string{"u1", "u2", "unknown"}},
		}, nil
	}
	installed := func(context.Context) ([]apps.App, error) {
		return []apps.App{{ID: "tables", Title: "Tables", Titles: map[string]string{"it": "Tabelle"}}}, nil
	}
	names := func(context.Context, []string) (map[string]string, error) {
		return map[string]string{"u1": "Alice", "u2": "Carol"}, nil
	}

	It("names the add-on and the owners, for installed and enabled add-ons only", func() {
		got, err := addonBlockedShares(refused, installed, names)(bg, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]apps.BlockedShare{{AddonID: "tables", Title: "Tables", Titles: map[string]string{"it": "Tabelle"}, Count: 2, Owners: []string{"Alice", "Carol"}}}))
	})

	It("never shows an identifier when the names cannot be read", func() {
		got, err := addonBlockedShares(refused, installed, func(context.Context, []string) (map[string]string, error) {
			return nil, errors.New("down")
		})(bg, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
		Expect(got[0].Owners).To(BeEmpty())
	})

	It("is unavailable when the add-ons or the shares cannot be read", func() {
		_, err := addonBlockedShares(refused, func(context.Context) ([]apps.App, error) {
			return nil, errors.New("down")
		}, names)(bg, bob)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = addonBlockedShares(func(context.Context, contract.Actor) ([]policy.RefusedShare, error) {
			return nil, policy.ErrUnavailable
		}, installed, names)(bg, bob)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
	})
})

var _ = Describe("creation authority and per-user add-on access", func() {
	actor := contract.Actor{UserID: "bob", Mode: "named-user"}
	allow := func(context.Context, contract.Actor) error { return nil }
	enabled := &statusFixture{}
	BeforeEach(func() {
		enabled.s.Installed, enabled.s.DesiredEnabled, enabled.s.StartEligible = true, true, true
	})
	check := func(answer error) error {
		return addonCreateAuthority(enabled, allow, func(context.Context, contract.Actor, string) error { return answer })(context.Background(), actor, "sample")
	}

	It("refuses a refused user like an add-on that is not there", func() {
		Expect(check(nil)).To(Succeed())
		Expect(gateway.StatusFor(check(gateway.ErrForbidden))).To(Equal(403))
	})

	It("is unavailable, never a grant, when the access cannot be read", func() {
		Expect(gateway.StatusFor(check(errors.New("down")))).To(Equal(503))
	})
})
