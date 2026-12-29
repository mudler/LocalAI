// SPDX-License-Identifier: MIT
package platform_test

import (
	"context"
	"testing"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/account"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/platform"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPlatform(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Nextcloud add-on connector route")
}

var _ = Describe("the connector route", func() {
	serve := func(token, op string) contract.ConnectorResponse {
		out, err := connector.Serve(context.Background(), platform.Platform{}, contract.ConnectorRequest{Op: op, Kind: "nextcloud", Token: token})
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	It("names the login of a valid record on me, without the app password", func() {
		tok, err := account.Account{Server: "https://c.example", Username: "alice", AppPassword: "SECRET-app-pass"}.Encode()
		Expect(err).NotTo(HaveOccurred())
		out := serve(tok, contract.ConnectorOpMe)
		Expect(out.Error).To(BeNil())
		Expect(out.BotUsername).To(Equal("alice"))
		Expect(out.BotID).NotTo(ContainSubstring("SECRET"))
		Expect(out.AccountID).To(HaveLen(64))
		Expect(out.AccountID).NotTo(ContainSubstring("alice"))
	})
	It("gives one account id to one login on one server, whatever the app password", func() {
		id := func(server, user, pass string) string {
			tok, err := account.Account{Server: server, Username: user, AppPassword: pass}.Encode()
			Expect(err).NotTo(HaveOccurred())
			return serve(tok, contract.ConnectorOpMe).AccountID
		}
		Expect(id("https://c.example", "alice", "one-app-pass")).To(Equal(id("https://c.example", "alice", "two-app-pass")))
		Expect(id("https://c.example", "alice", "p")).NotTo(Equal(id("https://c.example", "bob", "p")))
		Expect(id("https://c.example", "alice", "p")).NotTo(Equal(id("https://d.example", "alice", "p")))
	})
	It("refuses a token that is not a record", func() {
		for _, k := range []string{"a-plain-password", `{"version":1}`} {
			out := serve(k, contract.ConnectorOpMe)
			Expect(out.Error).NotTo(BeNil())
			Expect(out.Error.Code).To(Equal(contract.ConnectorUnauthorized))
		}
	})
	It("polls without messages and sends nothing", func() {
		Expect(serve("k", contract.ConnectorOpPoll).Updates).To(BeEmpty())
		out, err := connector.Serve(context.Background(), platform.Platform{}, contract.ConnectorRequest{Op: contract.ConnectorOpSend, Kind: "nextcloud", Token: "k", Chat: "c", Text: "hi"})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Error).NotTo(BeNil())
	})
	It("waits for the time the host allows and stops with the context", func() {
		p := platform.Platform{}
		got, err := p.Poll(context.Background(), "k", 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = p.Poll(ctx, "k", 0, 30)
		Expect(err).To(MatchError(context.Canceled))
		got, err = p.Poll(context.Background(), "k", 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
		Expect(p.Typing(context.Background(), contract.ConnectorRequest{})).To(Succeed())
		Expect(p.Edit(context.Background(), contract.ConnectorRequest{})).To(MatchError(platform.ErrNoMessages))
		Expect(p.Kind()).To(Equal("nextcloud"))
		Expect(p.MaxRunes()).To(BeNumerically(">", 0))
	})
})
