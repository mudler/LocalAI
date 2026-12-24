// SPDX-License-Identifier: MIT
package transport_test

import (
	"context"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/addons/slack/slacktest"
	"github.com/mudler/LocalAI/addons/slack/transport"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the op places", func() {
	var (
		f  *slacktest.Server
		rt *transport.Runtime
	)
	BeforeEach(func() {
		f = fake()
		rt = transport.New(apiOf(f))
		DeferCleanup(rt.Close)
	})
	list := func(ctx context.Context) contract.ConnectorResponse {
		out, err := rt.Connector(ctx, contract.ConnectorRequest{Op: contract.ConnectorOpPlaces, Kind: "slack", Token: botToken + " " + appToken})
		Expect(err).NotTo(HaveOccurred())
		return out
	}

	It("lists the public and private channels of the bot, over every page", func() {
		f.AddChannel(botToken, slacktest.Channel{ID: "C1", Name: "ops"})
		f.AddChannel(botToken, slacktest.Channel{ID: "C2", Name: "random"})
		f.AddChannel(botToken, slacktest.Channel{ID: "G3", Name: "secret", Private: true})
		f.PageSize(2)
		out := list(context.Background())
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(Equal([]contract.ConnectorPlace{{ID: "C1", Name: "ops"}, {ID: "C2", Name: "random"}, {ID: "G3", Name: "secret", Private: true}}))
		Expect(f.Calls("users.conversations")).To(Equal(2))
	})

	It("stops at the bound of the contract", func() {
		for i := range contract.MaxConnectorPlaces + 5 {
			f.AddChannel(botToken, slacktest.Channel{ID: fmt.Sprintf("C%d", i), Name: "c"})
		}
		out := list(context.Background())
		Expect(out.Places).To(HaveLen(contract.MaxConnectorPlaces))
		Expect(out.Truncated).To(BeTrue())
	})

	It("names the scope that the app lacks, without a token", func() {
		f.AddChannel(botToken, slacktest.Channel{ID: "C1", Name: "ops"})
		f.MissingScope("users.conversations", "channels:read")
		out := list(context.Background())
		Expect(out.Error).NotTo(BeNil())
		Expect(out.Error.Code).To(Equal(contract.ConnectorMissingScope))
		Expect(out.Error.Scope).To(Equal("channels:read"))
		Expect(out.Error.Message).NotTo(ContainSubstring(botToken))
		Expect(out.Places).To(BeEmpty())
	})

	It("still lists the public channels when only groups:read is missing", func() {
		f.AddChannel(botToken, slacktest.Channel{ID: "C1", Name: "ops"})
		f.AddChannel(botToken, slacktest.Channel{ID: "G2", Name: "secret", Private: true})
		f.MissingScope("users.conversations", "groups:read")
		out := list(context.Background())
		Expect(out.Error).NotTo(BeNil())
		Expect(out.Error.Code).To(Equal(contract.ConnectorMissingScope))
		Expect(out.Error.Scope).To(Equal("groups:read"))
		Expect(out.Places).To(Equal([]contract.ConnectorPlace{{ID: "C1", Name: "ops"}}))
	})

	It("gives up when the host does", func() {
		f.Stall("users.conversations", time.Minute)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		out := list(ctx)
		Expect(out.Error).NotTo(BeNil())
		Expect(out.Error.Code).To(Equal(contract.ConnectorFailed))
	})
})
