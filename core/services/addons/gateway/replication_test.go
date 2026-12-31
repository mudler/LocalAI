// SPDX-License-Identifier: MIT

package gateway

import (
	"context"
	"errors"
	"net/http/httptest"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication admission", func() {
	It("stops new mutations and leaves status checks available", func() {
		ctx := context.Background()
		pause := errors.New("write pause")
		g := Gateway{AdmitMutation: func() error { return pause }}
		actor := contract.Actor{}
		_, err := g.Dispatch(ctx, actor, contract.Request{Action: "install"})
		Expect(err).To(MatchError(pause))
		_, err = g.Act(ctx, actor, contract.Request{Action: "act"})
		Expect(err).To(MatchError(pause))
		_, err = g.Propose(ctx, actor, contract.Request{})
		Expect(err).To(MatchError(pause))
		_, err = g.HostGrants(ctx, actor, HostGrantsCall{Op: HostGrantsFileBegin})
		Expect(err).To(MatchError(pause))
		_, err = g.OAuth(ctx, actor, OAuthCall{Op: "set"})
		Expect(err).To(MatchError(pause))
		_, err = g.Publishers(ctx, actor, PublisherCall{Op: "remove"})
		Expect(err).To(MatchError(pause))
		for _, op := range []string{resourceSelPut, resourceSelClear, resourceCreate} {
			_, err = g.resourceCall(ctx, actor, "id", ResourceCall{Op: op})
			Expect(err).To(MatchError(pause))
		}
		Expect(g.Relay(ctx, actor, RelayRequest{Kind: "json"}, httptest.NewRecorder())).To(MatchError(pause))
		Expect(g.admit(mutation(ActionRecoveryStatus))).To(Succeed())
		Expect(g.admit(mutation("addons-installed"))).To(Succeed())
	})
})
