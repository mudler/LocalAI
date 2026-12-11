package gateway

import (
	"context"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("forwarded privacy level", func() {
	It("restores the level of the frontend's request in the owner call", func() {
		var seen []privacy.Level
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Revalidate: func(ctx context.Context, _ contract.Actor) error {
				seen = append(seen, privacy.FromContext(ctx))
				return nil
			}})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		a := contract.Actor{UserID: "u", CredentialID: "key:k", Mode: "named-user"}
		ctx := privacy.WithLevel(context.Background(), privacy.ZeroRetention)
		_, _ = cs["front-a"].Dispatch(ctx, a, contract.Request{OperationID: "op1", Action: "operation-status"})
		Expect(seen).NotTo(BeEmpty())
		Expect(seen[len(seen)-1]).To(Equal(privacy.ZeroRetention))
		seen = nil
		_, _ = cs["front-a"].Dispatch(context.Background(), a, contract.Request{OperationID: "op2", Action: "operation-status"})
		Expect(seen).To(HaveEach(privacy.Normal))
	})
})

var _ = Describe("forwarded agent limit", func() {
	It("restores the limit of the frontend's call in the owner call, and none when there was none", func() {
		var seen []*contract.AgentLimit
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Revalidate: func(ctx context.Context, _ contract.Actor) error {
				l, _ := contract.AgentLimitFrom(ctx)
				seen = append(seen, l)
				return nil
			}})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		a := contract.Actor{UserID: "u", CredentialID: "key:k", Mode: "named-user"}
		limit := &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "read"}}}
		_, _ = cs["front-a"].Dispatch(contract.WithAgentLimit(context.Background(), limit), a, contract.Request{OperationID: "op1", Action: "operation-status"})
		Expect(seen).NotTo(BeEmpty())
		Expect(seen[len(seen)-1]).To(Equal(limit))
		seen = nil
		_, _ = cs["front-a"].Dispatch(context.Background(), a, contract.Request{OperationID: "op2", Action: "operation-status"})
		Expect(seen).To(HaveEach(BeNil()))
	})
})
