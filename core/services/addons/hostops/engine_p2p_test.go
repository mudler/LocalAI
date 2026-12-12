package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeRelayHost struct {
	set       [][]P2PRelayEntry
	setErr    error
	hosts     map[string]string
	status    P2PStatusInfo
	statusErr error
	changed   int
	count     int
}

func (f *fakeRelayHost) SetRelays(_ context.Context, r []P2PRelayEntry) error {
	if f.setErr == nil {
		f.set = append(f.set, r)
	}
	return f.setErr
}
func (f *fakeRelayHost) RelayCount() int                    { return f.count }
func (f *fakeRelayHost) RelayHost(id string) (string, bool) { h, ok := f.hosts[id]; return h, ok }
func (f *fakeRelayHost) P2PStatus(context.Context) (P2PStatusInfo, error) {
	return f.status, f.statusErr
}
func (f *fakeRelayHost) CredentialChanged() { f.changed++ }

type fakeRelayTokens struct {
	set     []string
	deleted []string
	held    []managedcreds.RelayStatus
	err     error
}

func (f *fakeRelayTokens) SetRelayFor(addonID, key, host, relayID, _ string) error {
	if f.err == nil {
		f.set = append(f.set, addonID+" "+key+" "+host+" "+relayID)
	}
	return f.err
}
func (f *fakeRelayTokens) DeleteRelay(addonID, relayID string) error {
	f.deleted = append(f.deleted, addonID+" "+relayID)
	return f.err
}
func (f *fakeRelayTokens) RelayStatusFor(string, string) []managedcreds.RelayStatus { return f.held }

var _ = Describe("Relay operations", func() {
	const (
		addon   = "fixture-distro"
		token   = "tok-s3cret-value"
		relayID = "12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
	)
	all := []string{OpP2PRelaysSet, OpP2PRelayCredentialSet, OpP2PRelayCredentialDelete, OpP2PStatus}
	var (
		f       *fixture
		host    *fakeRelayHost
		tokens  *fakeRelayTokens
		audited []string
		auditor error
		auth    scopedLive
	)
	BeforeEach(func() {
		host = &fakeRelayHost{hosts: map[string]string{relayID: "relay.example.test"}, count: 3}
		tokens, audited, auditor = &fakeRelayTokens{}, nil, nil
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterP2P(f.b, host, tokens, func(op, addonID, target, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" ["+target+"] "+outcome)
			return auditor
		})).To(Succeed())
		grants := map[string]Reason{}
		for _, op := range all {
			grants[op] = ReasonNone
		}
		auth = scopedLive{liveAuthority: &liveAuthority{grants: grants}, scope: CredentialScope{Key: "k1", Hosts: []string{"relay.example.test"}}}
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
	})
	call := func(op, args string) (int, string) {
		status, out := f.call("secret", "background", op, args)
		body, err := json.Marshal(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).NotTo(ContainSubstring(token))
		return status, string(body)
	}
	setToken := func(id string) (int, string) {
		return call(OpP2PRelayCredentialSet, `{"relayId":"`+id+`","enrolmentToken":"`+token+`"}`)
	}

	It("registers each operation with the scope of its neighbours", func() {
		Expect(f.b.specs[OpP2PRelaysSet].Scope).To(Equal("apply"))
		Expect(f.b.specs[OpP2PRelayCredentialSet].Scope).To(Equal("apply"))
		Expect(f.b.specs[OpP2PRelayCredentialDelete].Scope).To(Equal("apply"))
		Expect(f.b.specs[OpP2PStatus].Scope).To(Equal("read"))
		for _, op := range all {
			Expect(f.b.specs[op].System).To(BeTrue(), op)
			Expect(Privileged(op)).To(BeTrue(), op)
			Expect(answersCandidate(op)).To(BeTrue(), op)
		}
	})

	DescribeTable("answers an add-on without the grant as for an unknown operation",
		func(op, args string) {
			auth.set(op, ReasonNotGranted)
			status, body := call(op, args)
			Expect(status).To(Equal(http.StatusForbidden))
			Expect(body).To(ContainSubstring("unknown_op"))
			Expect(host.set).To(BeEmpty())
			Expect(tokens.set).To(BeEmpty())
			Expect(tokens.deleted).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		},
		Entry("relays.set", OpP2PRelaysSet, `{"relays":[]}`),
		Entry("credential.set", OpP2PRelayCredentialSet, `{"relayId":"`+relayID+`","enrolmentToken":"`+token+`"}`),
		Entry("credential.delete", OpP2PRelayCredentialDelete, `{"relayId":"`+relayID+`"}`),
		Entry("status", OpP2PStatus, `{}`),
	)

	Describe("p2p.relays.set", func() {
		const two = `{"relays":[{"addr":"/dns4/relay.example.test/tcp/4001/p2p/` + relayID + `","label":"main"},{"addr":"/dns4/Relay.Example.Test/udp/4002/quic-v1/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"}]}`
		It("replaces the list and records it first", func() {
			status, body := call(OpP2PRelaysSet, two)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(host.set).To(HaveLen(1))
			Expect(host.set[0]).To(Equal([]P2PRelayEntry{
				{Addr: "/dns4/relay.example.test/tcp/4001/p2p/" + relayID, Label: "main"},
				{Addr: "/dns4/Relay.Example.Test/udp/4002/quic-v1/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"},
			}))
			Expect(audited).To(Equal([]string{
				"p2p.relays.set " + addon + " [replace 3 relays with 2] requested",
				"p2p.relays.set " + addon + " [replace 3 relays with 2] done",
			}))
		})
		It("accepts an empty list, which gives the default back", func() {
			status, _ := call(OpP2PRelaysSet, `{"relays":[]}`)
			Expect(status).To(Equal(http.StatusOK))
			Expect(host.set).To(HaveLen(1))
			Expect(host.set[0]).To(BeEmpty())
		})
		DescribeTable("refuses bad arguments",
			func(args string) {
				status, _ := call(OpP2PRelaysSet, args)
				Expect(status).To(Equal(http.StatusBadRequest))
				Expect(host.set).To(BeEmpty())
			},
			Entry("no list", `{}`),
			Entry("an unknown field", `{"relays":[],"x":1}`),
			Entry("an unknown relay field", `{"relays":[{"addr":"/ip4/127.0.0.1/tcp/1/p2p/x","secret":"`+token+`"}]}`),
			Entry("a control character", `{"relays":[{"addr":"/ip4/127.0.0.1/tcp/1/p2p/x","label":"a\u0007"}]}`),
			Entry("an empty address", `{"relays":[{"addr":""}]}`),
			Entry("too many relays", `{"relays":[`+strings.TrimSuffix(strings.Repeat(`{"addr":"/ip4/127.0.0.1/tcp/1/p2p/x"},`, 40), ",")+`]}`),
		)
		// The rule of credentials.set: a relay the add-on sets is at a host
		// the deployment named for it, or a person approved. Otherwise an
		// add-on with this operation alone could send the server, its devices
		// and its invites to a relay it runs.
		DescribeTable("refuses a relay at a host the add-on was not granted, records it and changes nothing",
			func(addr string) {
				status, body := call(OpP2PRelaysSet, `{"relays":[{"addr":"/dns4/relay.example.test/tcp/4001/p2p/`+relayID+`"},{"addr":"`+addr+`"}]}`)
				Expect(status).To(Equal(http.StatusForbidden), body)
				Expect(body).To(ContainSubstring("not allowed"))
				Expect(body).NotTo(ContainSubstring("192.0.2"))
				Expect(host.set).To(BeEmpty())
				Expect(audited).To(Equal([]string{
					"p2p.relays.set " + addon + " [replace 3 relays with 2] requested",
					"p2p.relays.set " + addon + " [replace 3 relays with 2] refused",
				}))
			},
			Entry("another name", "/dns4/other.example.test/tcp/4001/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"),
			Entry("an address", "/ip4/192.0.2.1/tcp/4001/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"),
			Entry("a dnsaddr, resolved to hosts nobody named", "/dnsaddr/relay.example.test/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"),
			Entry("a circuit", "/dns4/relay.example.test/tcp/4001/p2p/"+relayID+"/p2p-circuit/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"),
		)
		It("refuses every relay to a package with no identity and still lets it clear the list", func() {
			auth.scope.Key = ""
			f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
			status, _ := call(OpP2PRelaysSet, two)
			Expect(status).To(Equal(http.StatusForbidden))
			Expect(host.set).To(BeEmpty())
			status, _ = call(OpP2PRelaysSet, `{"relays":[]}`)
			Expect(status).To(Equal(http.StatusOK))
			Expect(host.set).To(Equal([][]P2PRelayEntry{{}}))
		})
		It("tells the add-on when the operator fixed the list", func() {
			host.setErr = Refuse("the relays were set when the server started; they take precedence")
			status, body := call(OpP2PRelaysSet, two)
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring("precedence"))
			Expect(audited[len(audited)-1]).To(HaveSuffix("refused"))
		})
		It("changes nothing that cannot be recorded", func() {
			auditor = errors.New("disk full")
			status, _ := call(OpP2PRelaysSet, two)
			Expect(status).NotTo(Equal(http.StatusOK))
			Expect(host.set).To(BeEmpty())
		})
		It("holds a package that has not committed", func() {
			f.b.SetCandidate(func(string, uint64) (string, string, bool) { return "u1", "id", true })
			f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
			status, body := call(OpP2PRelaysSet, two)
			Expect(status).To(Equal(http.StatusConflict))
			Expect(body).To(ContainSubstring("not_committed"))
			Expect(host.set).To(BeEmpty())
		})
	})

	Describe("p2p.relays.credential.set", func() {
		It("stores a token for a relay on a host the add-on was granted and says only that it is there", func() {
			status, body := setToken(relayID)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"present":true`))
			Expect(tokens.set).To(Equal([]string{addon + " k1 relay.example.test " + relayID}))
			Expect(audited).To(Equal([]string{
				"p2p.relays.credential.set " + addon + " [" + relayID + "] requested",
				"p2p.relays.credential.set " + addon + " [" + relayID + "] done",
			}))
			Expect(host.changed).To(Equal(1))
			Expect(f.b.done).To(BeEmpty())
			Expect(f.b.background).To(BeEmpty())
			for _, line := range audited {
				Expect(line).NotTo(ContainSubstring(token))
			}
		})
		It("refuses a relay whose host the add-on was not granted", func() {
			host.hosts[relayID] = "other.example.test"
			status, body := setToken(relayID)
			Expect(status).To(Equal(http.StatusForbidden), body)
			Expect(body).To(ContainSubstring("not allowed"))
			Expect(tokens.set).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		})
		It("refuses every relay to a package with no identity", func() {
			auth.scope.Key = ""
			f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
			status, _ := setToken(relayID)
			Expect(status).To(Equal(http.StatusForbidden))
			Expect(tokens.set).To(BeEmpty())
		})
		It("refuses a relay the server does not list", func() {
			status, _ := setToken("12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm")
			Expect(status).To(Equal(http.StatusNotFound))
			Expect(tokens.set).To(BeEmpty())
		})
		DescribeTable("refuses bad arguments without echoing them",
			func(args string) {
				status, _ := call(OpP2PRelayCredentialSet, args)
				Expect(status).To(Equal(http.StatusBadRequest))
				Expect(tokens.set).To(BeEmpty())
			},
			Entry("an unknown field", `{"relayId":"`+relayID+`","`+token+`":1}`),
			Entry("a token that is not text", `{"relayId":"`+relayID+`","enrolmentToken":["`+token+`"]}`),
			Entry("no token", `{"relayId":"`+relayID+`"}`),
			Entry("no relay", `{"enrolmentToken":"`+token+`"}`),
		)
		It("changes nothing that cannot be recorded", func() {
			auditor = errors.New("disk full")
			status, _ := setToken(relayID)
			Expect(status).NotTo(Equal(http.StatusOK))
			Expect(tokens.set).To(BeEmpty())
		})
		DescribeTable("maps a store failure and keeps the token out of the audit",
			func(failure error, code int, outcome string) {
				tokens.err = failure
				status, _ := setToken(relayID)
				Expect(status).To(Equal(code))
				Expect(audited[len(audited)-1]).To(HaveSuffix(" " + outcome))
				for _, line := range audited {
					Expect(line).NotTo(ContainSubstring(token))
				}
			},
			Entry("another add-on holds it", managedcreds.ErrConflict, http.StatusConflict, "refused"),
			Entry("no longer allowed", managedcreds.ErrForbidden, http.StatusForbidden, "refused"),
			Entry("invalid", managedcreds.ErrInvalid, http.StatusBadRequest, "refused"),
			Entry("a disk failure", errors.New("write /secret/path failed"), http.StatusServiceUnavailable, "failed"),
		)
	})

	Describe("p2p.relays.credential.delete", func() {
		It("removes the token, records it and tells the host", func() {
			status, body := call(OpP2PRelayCredentialDelete, `{"relayId":"`+relayID+`"}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"present":false`))
			Expect(tokens.deleted).To(Equal([]string{addon + " " + relayID}))
			Expect(audited).To(Equal([]string{
				"p2p.relays.credential.delete " + addon + " [" + relayID + "] requested",
				"p2p.relays.credential.delete " + addon + " [" + relayID + "] done",
			}))
			Expect(host.changed).To(Equal(1))
		})
		It("is never refused for a relay that left the list", func() {
			host.hosts = nil
			status, _ := call(OpP2PRelayCredentialDelete, `{"relayId":"`+relayID+`"}`)
			Expect(status).To(Equal(http.StatusOK))
		})
	})

	Describe("p2p.status", func() {
		It("gives the peer ID and each relay, with the presence of the add-on's token and no token", func() {
			host.status = P2PStatusInfo{PeerID: "12D3KooWPeerOfThisServer", Relays: []P2PRelayState{
				{ID: relayID, Label: "main", State: "in_sync"},
				{ID: "r2", State: "unauthorised"},
				{ID: "r3", State: "no_tokens"},
			}}
			tokens.held = []managedcreds.RelayStatus{{RelayID: relayID, Host: "relay.example.test", Present: true, ChangedAt: "2026-12-12T10:00:00Z"}}
			status, body := call(OpP2PStatus, `{}`)
			Expect(status).To(Equal(http.StatusOK), body)
			var got struct {
				Result struct {
					PeerID string `json:"peerId"`
					Relays []struct {
						ID         string `json:"id"`
						State      string `json:"state"`
						Credential struct {
							Present   bool   `json:"present"`
							ChangedAt string `json:"changedAt"`
						} `json:"credential"`
					} `json:"relays"`
				} `json:"result"`
			}
			Expect(json.Unmarshal([]byte(body), &got)).To(Succeed(), body)
			Expect(got.Result.PeerID).To(Equal("12D3KooWPeerOfThisServer"))
			Expect(got.Result.Relays).To(HaveLen(3))
			Expect(got.Result.Relays[0].State).To(Equal("in_sync"))
			Expect(got.Result.Relays[0].Credential.Present).To(BeTrue())
			Expect(got.Result.Relays[0].Credential.ChangedAt).To(Equal("2026-12-12T10:00:00Z"))
			Expect(got.Result.Relays[1].State).To(Equal("unauthorised"))
			Expect(got.Result.Relays[1].Credential.Present).To(BeFalse())
			Expect(got.Result.Relays[2].State).To(Equal("no_tokens"))
		})
		It("answers unavailable while P2P does not run", func() {
			host.statusErr = fmt.Errorf("P2P does not run: %w", ErrUnavailable)
			status, body := call(OpP2PStatus, `{}`)
			Expect(status).To(Equal(http.StatusServiceUnavailable))
			Expect(body).To(ContainSubstring(contract.HostUnavailable))
			Expect(body).ToNot(ContainSubstring("P2P does not run"))
		})
		It("answers an empty relay list as a list", func() {
			host.status = P2PStatusInfo{PeerID: "p"}
			_, body := call(OpP2PStatus, `{}`)
			Expect(body).To(ContainSubstring(`"relays":[]`))
		})
	})
})

var _ = DescribeTable("the host of a relay address",
	func(addr, want string) {
		got, ok := RelayAddrHost(addr)
		if want == "" {
			Expect(ok).To(BeFalse(), "got %q", got)
			return
		}
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(want))
	},
	Entry("a dns4 name", "/dns4/relay.example.test/tcp/4001", "relay.example.test"),
	Entry("a dns name", "/dns/relay.example.test/tcp/4001/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp", "relay.example.test"),
	Entry("an ip4 address", "/ip4/127.0.0.1/udp/4001/quic-v1", "127.0.0.1"),
	Entry("an ip6 address", "/ip6/::1/tcp/4001", "[::1]"),
	Entry("upper case is the same host", "/dns4/Relay.Example.Test/tcp/4001", "relay.example.test"),
	Entry("punycode in ASCII form", "/dns4/xn--bcher-kva.example.test/tcp/4001", "xn--bcher-kva.example.test"),
	Entry("a dns name before an ip", "/dns4/a.example.test/ip4/192.0.2.1/tcp/4001", ""),
	Entry("an ip before a dns name", "/ip4/192.0.2.1/dns4/a.example.test/tcp/4001", ""),
	Entry("two names", "/dns4/a.example.test/dns6/b.example.test/tcp/4001", ""),
	Entry("a circuit address", "/ip4/192.0.2.1/tcp/4001/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp/p2p-circuit", ""),
	Entry("a circuit address with no host before it", "/p2p-circuit/dns4/a.example.test/tcp/4001", ""),
	Entry("a trailing dot", "/dns4/relay.example.test./tcp/4001", ""),
	Entry("dnsaddr", "/dnsaddr/relay.example.test", ""),
	Entry("no host at all", "/tcp/4001", ""),
	Entry("not an address", "relay.example.test", ""),
)
