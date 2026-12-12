package managedcreds_test

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/pkg/credentials"
)

var _ = Describe("relay enrolment tokens in the managed credential file", func() {
	const (
		relayID = "12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
		token   = "tok-s3cret-value"
	)
	var path string
	BeforeEach(func() {
		previous := credentials.SetDefault(nil)
		DeferCleanup(func() { credentials.SetDefault(previous) })
		path = filepath.Join(GinkgoT().TempDir(), "addon-credentials.yaml")
	})
	open := func(opts ...managedcreds.Option) *managedcreds.Manager {
		m, err := managedcreds.Open(path, nil, opts...)
		Expect(err).NotTo(HaveOccurred())
		return m
	}

	It("keeps a token for a relay, gives it back by relay ID and never as a registry rule", func() {
		m := open()
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		got, ok := m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(token))
		_, found := credentials.Default().Match("https://relay.example.test/v2/")
		Expect(found).To(BeFalse(), "a relay token is no registry credential")
		Expect(m.StatusFor("a", "k1")).To(BeEmpty(), "credentials.status lists registry hosts only")
		st := m.RelayStatusFor("a", "k1")
		Expect(st).To(HaveLen(1))
		Expect(st[0].RelayID).To(Equal(relayID))
		Expect(st[0].Present).To(BeTrue())
		Expect(st[0].ChangedAt).NotTo(BeEmpty())
		Expect(fmt.Sprintf("%v %+v %#v", st, m, m)).NotTo(ContainSubstring(token))
		// It survives a reopen.
		got, ok = open().RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(token))
		info, err := os.Stat(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	It("does not mix with registry rules of the same host", func() {
		m := open()
		Expect(m.SetFor("a", "k1", "relay.example.test", "box", "pw")).To(Succeed())
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		Expect(m.StatusFor("a", "k1")).To(HaveLen(1))
		Expect(m.Delete("a", "relay.example.test")).To(Succeed())
		_, ok := m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeTrue(), "deleting the registry rule leaves the token")
		Expect(m.DeleteRelay("a", relayID)).To(Succeed())
		_, ok = m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeFalse())
		Expect(m.RelayStatusFor("a", "k1")).To(BeEmpty())
	})

	It("refuses the token of a relay another add-on holds, and bad values", func() {
		m := open()
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		Expect(m.SetRelayFor("b", "k2", "relay.example.test", relayID, "other")).To(MatchError(managedcreds.ErrConflict))
		for _, bad := range [][3]string{{"relay.example.test/x", relayID, token}, {"relay.example.test", "", token}, {"relay.example.test", "a:b", token}, {"relay.example.test", relayID, ""}, {"relay.example.test", relayID, token + "\n"}} {
			err := m.SetRelayFor("a", "k1", bad[0], bad[1], bad[2])
			Expect(err).To(MatchError(managedcreds.ErrInvalid))
			Expect(err.Error()).NotTo(ContainSubstring(token))
		}
	})

	It("asks the permit before it stores and before it gives the token", func() {
		hosts := []string{"relay.example.test"}
		m := open(managedcreds.WithAllowed(func(string, string) []string { return hosts }))
		Expect(m.SetRelayFor("a", "k1", "other.example.test", relayID, token)).To(MatchError(managedcreds.ErrForbidden))
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		hosts = nil
		m.Refresh()
		_, ok := m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeFalse(), "a rule that is no longer allowed is not used")
		hosts = []string{"relay.example.test"}
		m.Refresh()
		_, ok = m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeTrue())
	})

	It("gives the token only for the host it was set for", func() {
		m := open()
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		_, ok := m.RelayToken(relayID, "other.example.test")
		Expect(ok).To(BeFalse())
		_, ok = m.RelayToken(relayID, "")
		Expect(ok).To(BeFalse())
	})

	It("drops the tokens the list no longer justifies", func() {
		m := open()
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		n, err := m.DropRelaysWhere(func(string, string) bool { return true })
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeZero())
		n, err = m.DropRelaysWhere(func(id, host string) bool { return id != relayID })
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(1))
		Expect(m.RelayStatusFor("a", "k1")).To(BeEmpty())
		Expect(open().RelayStatusFor("a", "k1")).To(BeEmpty(), "kept on disk too")
	})

	It("drops the token with the add-on", func() {
		m := open()
		Expect(m.SetRelayFor("a", "k1", "relay.example.test", relayID, token)).To(Succeed())
		m.Sync(map[string]managedcreds.Installed{})
		_, ok := m.RelayToken(relayID, "relay.example.test")
		Expect(ok).To(BeFalse())
	})
})
