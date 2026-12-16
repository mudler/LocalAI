// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type scopedLive struct {
	*liveAuthority
	scope CredentialScope
}

func (s scopedLive) CredentialScope(string) CredentialScope { return s.scope }

type fakeCredentials struct {
	set     []string
	deleted []string
	held    []managedcreds.HostStatus
	err     error
}

func (f *fakeCredentials) SetFor(addonID, key, host, _, _ string) error {
	if f.err == nil {
		f.set = append(f.set, addonID+" "+key+" "+host)
	}
	return f.err
}
func (f *fakeCredentials) Delete(addonID, host string) error {
	f.deleted = append(f.deleted, addonID+" "+host)
	return f.err
}
func (f *fakeCredentials) StatusFor(string, string) []managedcreds.HostStatus { return f.held }

var _ = Describe("Registry credential operations", func() {
	const addon, password = "fixture-distro", "s3cret-value"

	var (
		f       *fixture
		store   *fakeCredentials
		audited []string
		auditor error
		auth    scopedLive
	)
	BeforeEach(func() {
		store, audited, auditor = &fakeCredentials{}, nil, nil
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterCredentials(f.b, store, func(op, addonID, host, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" "+host+" "+outcome)
			return auditor
		})).To(Succeed())
		auth = scopedLive{
			liveAuthority: &liveAuthority{grants: map[string]Reason{OpCredentialsSet: ReasonNone, OpCredentialsDelete: ReasonNone, OpCredentialsStatus: ReasonNone}},
			scope:         CredentialScope{Key: "k1", Hosts: []string{"registry.example"}},
		}
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
	})
	call := func(op, args string) (int, string) {
		status, out := f.call("secret", "background", op, args)
		body, err := json.Marshal(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).NotTo(ContainSubstring(password))
		return status, string(body)
	}
	set := func(host string) (int, string) {
		return call(OpCredentialsSet, fmt.Sprintf(`{"host":%q,"username":"box","password":%q}`, host, password))
	}

	It("sets a credential for an allowed host and records it first", func() {
		status, body := set("Registry.Example:443")
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(store.set).To(Equal([]string{addon + " k1 registry.example"}))
		Expect(audited).To(Equal([]string{
			"credentials.set " + addon + " registry.example requested",
			"credentials.set " + addon + " registry.example done",
		}))
		// Nothing of the call is remembered.
		Expect(f.b.done).To(BeEmpty())
		Expect(f.b.background).To(BeEmpty())
	})

	DescribeTable("refuses a host that is not allowed",
		func(host string) {
			status, body := set(host)
			Expect(status).To(Equal(http.StatusForbidden), body)
			Expect(body).To(ContainSubstring("not allowed"))
			Expect(store.set).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		},
		Entry("another host", "other.example"),
		Entry("a subdomain", "a.registry.example"),
		Entry("a suffix of the allowed host", "registry.example.invalid"),
		Entry("another port", "registry.example:5000"),
	)

	It("refuses every host to a package with no identity", func() {
		auth.scope.Key = ""
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := set("registry.example")
		Expect(status).To(Equal(http.StatusForbidden))
	})

	DescribeTable("refuses bad arguments without echoing them",
		func(args string) {
			status, _ := call(OpCredentialsSet, args)
			Expect(status).To(Equal(http.StatusBadRequest))
			Expect(store.set).To(BeEmpty())
		},
		Entry("a path", `{"host":"registry.example/x","username":"u","password":"`+password+`"}`),
		Entry("userinfo", `{"host":"u:`+password+`@registry.example","username":"u","password":"p"}`),
		Entry("an unknown field", `{"host":"registry.example","`+password+`":1}`),
		Entry("a password that is not text", `{"host":"registry.example","password":["`+password+`"]}`),
	)

	It("changes nothing that cannot be recorded", func() {
		auditor = errors.New("disk full")
		status, _ := set("registry.example")
		Expect(status).NotTo(Equal(http.StatusOK))
		Expect(store.set).To(BeEmpty())
	})

	It("reports a host another add-on holds as a conflict", func() {
		store.err = managedcreds.ErrConflict
		status, _ := set("registry.example")
		Expect(status).To(Equal(http.StatusConflict))
	})

	DescribeTable("records how a change that was not made ended",
		func(failure error, outcome string) {
			store.err = failure
			set("registry.example")
			Expect(audited).To(Equal([]string{
				"credentials.set " + addon + " registry.example requested",
				"credentials.set " + addon + " registry.example " + outcome,
			}))
		},
		Entry("refused by the store", managedcreds.ErrForbidden, "refused"),
		Entry("held by another add-on", managedcreds.ErrConflict, "refused"),
		Entry("a write that failed", errors.New("disk full"), "failed"),
	)

	// The process of an upgrade that has not committed yet.
	Context("from a package that is not committed", func() {
		BeforeEach(func() {
			f.b.SetCandidate(func(_ string, generation uint64) (string, string, bool) {
				return "u1", "disk:fixture-distro", generation == 1
			})
		})

		It("answers a retryable code for a host it will be allowed, and changes nothing", func() {
			status, body := set("registry.example")
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring(`"code":"not_committed"`))
			_, body = call(OpCredentialsDelete, `{"host":"registry.example"}`)
			Expect(body).To(ContainSubstring(`"code":"not_committed"`))
			Expect(store.set).To(BeEmpty())
			Expect(store.deleted).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		})

		It("says not allowed for a host it will not get", func() {
			status, body := set("other.example")
			Expect(status).To(Equal(http.StatusForbidden), body)
			Expect(body).To(ContainSubstring("not allowed"))
			status, body = call(OpCredentialsDelete, `{"host":"other.example"}`)
			Expect(status).To(Equal(http.StatusForbidden), body)
			Expect(store.deleted).To(BeEmpty())
		})

		It("still reads the status", func() {
			status, body := call(OpCredentialsStatus, `{}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"host":"registry.example","present":false`))
		})
	})

	It("deletes a rule of a host that is no longer allowed", func() {
		status, body := call(OpCredentialsDelete, `{"host":"old.example"}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(store.deleted).To(Equal([]string{addon + " old.example"}))
	})

	It("reports hosts and presence, and no user name", func() {
		auth.scope.Hosts = []string{"registry.example", "second.example"}
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		store.held = []managedcreds.HostStatus{{Host: "second.example", Present: true}}
		status, body := call(OpCredentialsStatus, `{}`)
		Expect(status).To(Equal(http.StatusOK))
		Expect(body).To(ContainSubstring(`"host":"registry.example","present":false`))
		Expect(body).To(ContainSubstring(`"host":"second.example","present":true`))
		Expect(body).NotTo(ContainSubstring("username"))
	})

	// Only these operations are new enough to say "not allowed": the older
	// ones keep the answer their callers stop on.
	It("leaves the answer of the other operations' refusals as it was", func() {
		Expect(f.b.Register(Spec{Op: "system.closed", Scope: "read", System: true, Handler: func(context.Context, Call) (json.RawMessage, error) {
			return nil, ErrForbidden
		}})).To(Succeed())
		auth.set("system.closed", ReasonNone)
		status, body := call("system.closed", `{}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(body).To(ContainSubstring("no_live_operation"))
	})

	It("answers not allowed when the right went away during the call", func() {
		store.err = managedcreds.ErrForbidden
		status, body := set("registry.example")
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(body).To(ContainSubstring("not allowed"))
	})

	It("answers an add-on without the grant as for an unknown operation", func() {
		auth.set(OpCredentialsSet, ReasonNotGranted)
		status, body := set("registry.example")
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(body).To(ContainSubstring("unknown_op"))
	})

	It("limits how many background calls that change something run at once", func() {
		release, entered := make(chan struct{}), make(chan struct{}, 16)
		Expect(f.b.Register(Spec{Op: "system.slow", Scope: "apply", System: true, Handler: func(context.Context, Call) (json.RawMessage, error) {
			entered <- struct{}{}
			<-release
			return json.RawMessage(`{}`), nil
		}})).To(Succeed())
		auth.set("system.slow", ReasonNone)
		done := make(chan int, backgroundRunning)
		for range backgroundRunning {
			go func() {
				defer GinkgoRecover()
				status, _ := f.call("secret", "background", "system.slow", `{}`)
				done <- status
			}()
		}
		for range backgroundRunning {
			Eventually(entered).Should(Receive())
		}
		status, body := call("system.slow", `{}`)
		Expect(status).To(Equal(http.StatusConflict))
		Expect(body).To(ContainSubstring("too many"))
		close(release)
		for range backgroundRunning {
			Eventually(done).Should(Receive(Equal(http.StatusOK)))
		}
		status, _ = call("system.slow", `{}`)
		Expect(status).To(Equal(http.StatusOK), "the places are free again")
	})
})

var _ = Describe("fixed library readiness request", func() {
	It("runs only on opt-in for the committed package and its present granted hosts", func() {
		store := &fakeCredentials{held: []managedcreds.HostStatus{{Host: "approved.example", Present: true}, {Host: "removed.example", Present: true}}}
		n := 0
		c := credentialOps{store: store, probe: func(_ context.Context, id, key string, hosts []string) (json.RawMessage, error) {
			n++
			Expect(hosts).To(Equal([]string{"approved.example"}))
			Expect(id).To(Equal("fixture"))
			Expect(key).To(Equal("key"))
			return json.RawMessage(`{"ready":false,"sources":[]}`), nil
		}}
		call := Call{AddonID: "fixture", Credential: CredentialScope{Key: "key", Hosts: []string{"approved.example", "empty.example"}}, Arguments: json.RawMessage(`{}`)}
		b, err := c.status(context.Background(), call)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).NotTo(ContainSubstring("libraryReadiness"))
		call.Arguments = json.RawMessage(`{"verifyLibrarySources":true}`)
		call.Uncommitted = true
		_, err = c.status(context.Background(), call)
		Expect(err).To(MatchError(errNotCommitted))
		Expect(n).To(BeZero())
		call.Uncommitted = false
		b, err = c.status(context.Background(), call)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"libraryReadiness":{"ready":false`))
		Expect(n).To(Equal(1))
	})
})
