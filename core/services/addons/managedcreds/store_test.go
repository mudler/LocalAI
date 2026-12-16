// SPDX-License-Identifier: MIT
package managedcreds_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/pkg/credentials"
)

const secret = "s3ntinel-password"

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func userFor(url string) string {
	c, ok := credentials.Default().Match(url)
	if !ok {
		return ""
	}
	h := http.Header{}
	Expect(c.ApplyHeaders(h)).To(Succeed())
	u, _, _ := (&http.Request{Header: h}).BasicAuth()
	return u
}

var _ = Describe("the managed credential file", func() {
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

	It("applies a rule at once, keeps it 0600 and says no secret", func() {
		changes := 0
		m := open(managedcreds.WithOnChange(func() { changes++ }))
		Expect(m.Set("fixture-distro", "Registry.Example:443", "box", secret)).To(Succeed())
		Expect(m.RequiresReauthorization("fixture-distro")).To(BeTrue())
		Expect(m.RequiresReauthorization("other")).To(BeFalse())
		Expect(userFor("https://registry.example/v2/")).To(Equal("box"))
		Expect(changes).To(Equal(1))
		info, err := os.Stat(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		status := m.Status("fixture-distro")
		Expect(status).To(HaveLen(1))
		Expect(status[0].Host).To(Equal("registry.example"))
		Expect(status[0].Present).To(BeTrue())
		Expect(status[0].ChangedAt).NotTo(BeEmpty())
		Expect(fmt.Sprintf("%v %+v %#v %v", status, m, m, credentials.Default())).NotTo(ContainSubstring(secret))
		Expect(open().Status("fixture-distro")).To(Equal(status))
		entries, err := os.ReadDir(filepath.Dir(path))
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1), "no temporary file stays")
	})

	It("refuses another add-on's host and values that cannot be stored", func() {
		m := open()
		Expect(m.Set("one", "registry.example", "box", secret)).To(Succeed())
		Expect(m.Set("two", "registry.example", "box", "x")).To(MatchError(managedcreds.ErrConflict))
		for _, bad := range [][3]string{{"a.example/x", "u", "p"}, {"a.example", "u:v", "p"}, {"a.example", "", "p"}, {"a.example", "u", ""}, {"a.example", "u", secret + "\n"}} {
			err := m.Set("one", bad[0], bad[1], bad[2])
			Expect(err).To(MatchError(managedcreds.ErrInvalid))
			Expect(err.Error()).NotTo(ContainSubstring(secret))
		}
		Expect(m.Delete("two", "registry.example")).To(Succeed())
		Expect(userFor("https://registry.example/")).To(Equal("box"))
		Expect(m.Delete("one", "registry.example")).To(Succeed())
		Expect(userFor("https://registry.example/")).To(BeEmpty())
	})

	DescribeTable("what the journal removes",
		func(installed map[string]managedcreds.Installed, kept bool) {
			m := open()
			Expect(m.SetFor("one", "key-a", "registry.example", "box", secret)).To(Succeed())
			m.Sync(installed)
			Expect(m.Status("one")).To(HaveLen(map[bool]int{true: 1}[kept]))
			Expect(userFor("https://registry.example/") != "").To(Equal(kept))
		},
		Entry("the same package, enabled", map[string]managedcreds.Installed{"one": {Key: "key-a", Enabled: true}}, true),
		Entry("uninstalled", map[string]managedcreds.Installed{}, false),
		Entry("disabled", map[string]managedcreds.Installed{"one": {Key: "key-a"}}, false),
		Entry("another package key", map[string]managedcreds.Installed{"one": {Key: "key-b", Enabled: true}}, false),
	)

	It("keeps but does not use a rule that is not permitted", func() {
		allowed := []string{"registry.example"}
		m := open(managedcreds.WithAllowed(func(string, string) []string { return allowed }))
		Expect(m.Set("one", "registry.example", "box", secret)).To(Succeed())
		allowed = nil
		m.Refresh()
		Expect(userFor("https://registry.example/")).To(BeEmpty())
		Expect(m.Status("one")).To(HaveLen(1))
	})

	// The broker read what the package may do before an uninstall committed.
	It("refuses a set that arrives after the right to it is gone", func() {
		allowed := []string{"registry.example"}
		m := open(managedcreds.WithAllowed(func(string, string) []string { return allowed }))
		allowed = nil
		m.Sync(map[string]managedcreds.Installed{})
		Expect(m.SetFor("one", "key-a", "registry.example", "box", secret)).To(MatchError(managedcreds.ErrForbidden))
		Expect(m.Status("one")).To(BeEmpty())
		Expect(path).NotTo(BeAnExistingFile())
	})

	It("gives a rule the other hosts of its add-on, and follows a change of them", func() {
		allowed := []string{"registry.example", "token.example"}
		m := open(managedcreds.WithAllowed(func(string, string) []string { return allowed }))
		Expect(m.Set("one", "registry.example", "box", secret)).To(Succeed())
		reaches := func() error {
			req, err := http.NewRequest(http.MethodGet, "https://token.example/token", nil)
			Expect(err).NotTo(HaveOccurred())
			req.SetBasicAuth("box", secret)
			_, err = credentials.Guard(roundTrip(func(*http.Request) (*http.Response, error) { return &http.Response{}, nil })).RoundTrip(req) //nolint:bodyclose // no body
			return err
		}
		Expect(reaches()).To(Succeed())
		allowed = []string{"registry.example"}
		m.Refresh()
		Expect(reaches()).To(MatchError(credentials.ErrWithheld))
	})

	DescribeTable("does not report a rule of a plain-http registry as present",
		func(host string) {
			m := open()
			Expect(m.Set("one", host, "box", secret)).To(Succeed())
			Expect(m.Status("one")).To(HaveLen(1))
			Expect(m.Status("one")[0].Present).To(BeFalse())
		},
		Entry("a private address", "192.168.1.5:5000"),
		Entry("localhost", "localhost:5000"),
	)

	It("opens a damaged file, leaves it alone and says nothing of its content", func() {
		content := []byte("version: 1\nrules: " + secret + "\n")
		Expect(os.WriteFile(path, content, 0o644)).To(Succeed())
		m, err := managedcreds.Open(path, nil)
		Expect(err).To(MatchError(managedcreds.ErrUnavailable))
		Expect(err.Error()).NotTo(ContainSubstring(secret))
		Expect(m).NotTo(BeNil())
		Expect(m.Set("one", "registry.example", "box", "p")).To(MatchError(managedcreds.ErrUnavailable))
		m.Remove("one")
		Expect(os.ReadFile(path)).To(Equal(content))
	})

	It("reports a file that cannot be written and keeps what applies", func() {
		blocker := filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(blocker, nil, 0o600)).To(Succeed())
		path = filepath.Join(blocker, "addon-credentials.yaml")
		m, _ := managedcreds.Open(path, nil)
		Expect(m.Set("one", "registry.example", "box", secret)).To(MatchError(managedcreds.ErrUnavailable))
		Expect(userFor("https://registry.example/")).To(BeEmpty())
	})
})
