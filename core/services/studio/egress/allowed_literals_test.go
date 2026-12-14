package egress_test

import (
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/pkg/egresspolicy"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The administrator's lists are decided in advance, so that a chat nobody
// watches can use them: a listed host never raises a card, and a host that is
// not listed is blocked with a reason, never asked, when nobody can answer.
var _ = Describe("decisions without a person to ask", func() {
	hosts := func(raw string) []egress.AllowedHost {
		list, err := egresspolicy.ParseEgressAllowedHosts(raw, true)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	unattended := egress.Chat{Preset: egress.PresetOff}
	attended := egress.Chat{Preset: egress.PresetOff, Attended: true}

	It("allows a listed name on a pinned port with no card", func() {
		s := egress.Settings{Ceiling: egress.PresetAll, Ports: []int{80, 443, 8443}, AllowedHosts: hosts("api.example.com:8443")}
		r := egress.Request{Host: "api.example.com", Port: 8443, Kind: egress.KindConnect}
		Expect(egress.Decide(s, attended, r, reg)).To(Equal(egress.Verdict{Action: egress.Allow, Reason: egress.ReasonAllowedHost}))
		Expect(egress.Decide(s, unattended, r, reg)).To(Equal(egress.Verdict{Action: egress.Allow, Reason: egress.ReasonAllowedHost}))
	})

	It("blocks what is not listed, with a reason and without a card", func() {
		s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("api.example.com")}
		Expect(egress.Decide(s, unattended, tlsReq("other.example.com"), reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonUnattended}))
		Expect(egress.Decide(s, egress.Chat{Preset: egress.PresetOff, Pending: nil}, tlsReq("93.184.216.34"), reg).Action).To(Equal(egress.Block))
	})

	It("still lets the person's explicit Off and a ceiling of off win", func() {
		s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("api.example.com")}
		Expect(egress.Decide(s, egress.Chat{Preset: egress.PresetOff, ExplicitOff: true}, tlsReq("api.example.com"), reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonOff}))
		s.Ceiling = egress.PresetOff
		Expect(egress.Decide(s, unattended, tlsReq("api.example.com"), reg).Reason).To(Equal(egress.ReasonCeiling))
	})

	Describe("IP addresses and ranges", func() {
		It("allows a listed public IP address, IPv4 and IPv6, with no card", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("93.184.216.34, [2606:2800:220:1::1]:443")}
			for _, host := range []string{"93.184.216.34", "2606:2800:220:1::1"} {
				for _, chat := range []egress.Chat{attended, unattended} {
					Expect(egress.Decide(s, chat, tlsReq(host), reg)).To(Equal(egress.Verdict{Action: egress.Allow, Reason: egress.ReasonAllowedHost}), host)
				}
			}
			Expect(egress.Decide(s, unattended, tlsReq("93.184.216.35"), reg).Action).To(Equal(egress.Block))
		})

		It("allows an address inside a listed range, but a range needs the all ceiling as a wildcard does", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("93.184.216.0/24")}
			Expect(egress.Decide(s, unattended, tlsReq("93.184.216.200"), reg).Reason).To(Equal(egress.ReasonAllowedHost))
			Expect(egress.Decide(s, unattended, tlsReq("93.184.217.1"), reg).Action).To(Equal(egress.Block))
			s.Ceiling = egress.PresetRegistries
			Expect(egress.Decide(s, unattended, tlsReq("93.184.216.200"), reg).Action).To(Equal(egress.Block))
		})

		It("does not take a name that resolves into a range or an address", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("93.184.216.0/24, 93.184.216.34")}
			Expect(egress.Decide(s, unattended, tlsReq("example.com"), reg).Action).To(Equal(egress.Block))
		})

		It("reaches a private address only through a listed address or range with the private switch on", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowedHosts: hosts("10.1.2.3:443, 192.168.0.0/16, [fd00::/8]:443")}
			for _, host := range []string{"10.1.2.3", "192.168.7.7", "fd00::5"} {
				Expect(egress.Decide(s, unattended, tlsReq(host), reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonPrivate}), host)
			}
			s.AllowPrivate = true
			for _, host := range []string{"10.1.2.3", "192.168.7.7", "fd00::5"} {
				Expect(egress.Decide(s, unattended, tlsReq(host), reg)).To(Equal(egress.Verdict{Action: egress.Allow, Reason: egress.ReasonAllowedHost, AllowPrivate: true}), host)
			}
			// Not listed: the private switch alone reaches nothing, and nobody is asked.
			Expect(egress.Decide(s, unattended, tlsReq("10.9.9.9"), reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonUnattended}))
			// A registries ceiling cannot admit a private address.
			s.Ceiling = egress.PresetRegistries
			Expect(egress.Decide(s, unattended, tlsReq("10.1.2.3"), reg).Action).To(Equal(egress.Block))
		})

		It("never lets a wildcard or a listed name reach a private address, even a name found to be private", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowPrivate: true, AllowedHosts: hosts("*, internal.example.com, 10.0.0.0/8")}
			Expect(egress.Decide(s, unattended, tlsReq("10.1.2.3"), reg).AllowPrivate).To(BeTrue(), "the range is the administrator's own entry")
			r := tlsReq("internal.example.com")
			r.Private = true // an earlier dial found that the name resolves to a private address
			Expect(egress.Decide(s, unattended, r, reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonUnattended}))
			Expect(egress.Decide(s, attended, r, reg).Action).To(Equal(egress.Ask), "a person can still answer an administrator card")
			s.AllowPrivate = false
			Expect(egress.Decide(s, unattended, r, reg)).To(Equal(egress.Verdict{Action: egress.Block, Reason: egress.ReasonPrivate}))
			// A name that is private by resolution is not a literal even when a range is listed that holds its answer.
			r.Host = "10.1.2.3"
			Expect(egress.Decide(s, unattended, r, reg).AllowPrivate).To(BeFalse())
		})

		It("keeps the metadata and loopback addresses out of the list", func() {
			s := egress.Settings{Ceiling: egress.PresetAll, AllowPrivate: true, AllowedHosts: []egress.AllowedHost{{Host: "10.0.0.0/8"}, {Host: "*"}}}
			Expect(egress.Decide(s, unattended, tlsReq("169.254.169.254"), reg).AllowPrivate).To(BeFalse())
			Expect(egress.Decide(s, unattended, tlsReq("127.0.0.1"), reg).Action).To(Equal(egress.Block))
		})

		It("writes a range as the setting does", func() {
			s := egress.Settings{AllowedHosts: hosts("93.184.216.0/24:8443, [2606:2800:220::/48]:443, 2606:2800:221::/48")}
			Expect(s.AllowedHostList()).To(Equal([]string{"93.184.216.0/24:8443", "[2606:2800:220::/48]:443", "2606:2800:221::/48"}))
		})
	})

	It("allows an exact destination of a public IP address, in a chat that has no preset", func() {
		s := egress.Settings{Ceiling: egress.PresetAll, AllowedDestinations: map[string][]egress.AllowedHost{"sandbox": {{Host: "93.184.216.34", Port: 22}}}}
		r := egress.Request{ExactDestinations: true, AddonID: "sandbox", Host: "93.184.216.34", Port: 22, Kind: egress.KindConnect}
		Expect(egress.Decide(s, unattended, r, reg)).To(Equal(egress.Verdict{Action: egress.Allow, Reason: egress.ReasonAllowedDestination}))
		r.Port = 23
		Expect(egress.Decide(s, unattended, r, reg).Reason).To(Equal(egress.ReasonPort))
	})
})
