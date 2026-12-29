// SPDX-License-Identifier: MIT
package account_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/nextcloud/internal/account"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestAccount(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Nextcloud add-on connection record")
}

func good() account.Account {
	return account.Account{Server: "https://cloud.example/nextcloud", Username: "alice", AppPassword: "abcde-fghij-klmno"}
}

var _ = Describe("the connection record", func() {
	It("round-trips through Encode and Parse", func() {
		tok, err := good().Encode()
		Expect(err).NotTo(HaveOccurred())
		a, err := account.Parse(tok)
		Expect(err).NotTo(HaveOccurred())
		Expect(a.Server).To(Equal("https://cloud.example/nextcloud"))
		Expect(a.Username).To(Equal("alice"))
		Expect(a.AppPassword).To(Equal("abcde-fghij-klmno"))
		Expect(a.Version).To(Equal(account.Version))
	})

	It("keeps a certificate pin in the server key", func() {
		a := good()
		a.Server = "https://cloud.example#sha256=" + strings.Repeat("ab", 32)
		tok, err := a.Encode()
		Expect(err).NotTo(HaveOccurred())
		b, err := account.Parse(tok)
		Expect(err).NotTo(HaveOccurred())
		srv, err := b.ServerAddr()
		Expect(err).NotTo(HaveOccurred())
		Expect(srv.Pin).To(Equal(strings.Repeat("ab", 32)))
	})

	DescribeTable("refuses to encode",
		func(edit func(*account.Account)) {
			a := good()
			edit(&a)
			_, err := a.Encode()
			Expect(err).To(MatchError(account.ErrInvalid))
			Expect(err.Error()).NotTo(ContainSubstring("abcde-fghij"))
		},
		Entry("an address that is not canonical", func(a *account.Account) { a.Server = "https://cloud.example/" }),
		Entry("an address with a password in it", func(a *account.Account) { a.Server = "https://u:p@cloud.example" }),
		Entry("no address", func(a *account.Account) { a.Server = "" }),
		Entry("no user name", func(a *account.Account) { a.Username = "" }),
		Entry("a control character in the user name", func(a *account.Account) { a.Username = "al\nice" }),
		Entry("a long user name", func(a *account.Account) { a.Username = strings.Repeat("a", account.MaxUsername+1) }),
		Entry("no app password", func(a *account.Account) { a.AppPassword = "" }),
		Entry("a space in the app password", func(a *account.Account) { a.AppPassword = "a b" }),
		Entry("a long app password", func(a *account.Account) { a.AppPassword = strings.Repeat("a", account.MaxAppPassword+1) }),
	)

	DescribeTable("refuses to parse",
		func(tok string) {
			_, err := account.Parse(tok)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).NotTo(ContainSubstring("SECRET"))
		},
		Entry("an empty token", ""),
		Entry("text", "SECRET"),
		Entry("a token above the size cap", strings.Repeat("a", account.MaxBytes+1)),
		Entry("an unknown field", `{"version":1,"server":"https://c.example","username":"a","appPassword":"SECRET","password":"main"}`),
		Entry("a second document", `{"version":1,"server":"https://c.example","username":"a","appPassword":"SECRET"}{}`),
		Entry("another version", `{"version":2,"server":"https://c.example","username":"a","appPassword":"SECRET"}`),
		Entry("no version", `{"server":"https://c.example","username":"a","appPassword":"SECRET"}`),
	)

	It("has no field for an account password", func() {
		tok, err := good().Encode()
		Expect(err).NotTo(HaveOccurred())
		var m map[string]any
		Expect(json.Unmarshal([]byte(tok), &m)).To(Succeed())
		Expect(m).To(HaveLen(4))
		Expect(m).To(HaveKey("appPassword"))
		Expect(m).NotTo(HaveKey("password"))
	})
})
