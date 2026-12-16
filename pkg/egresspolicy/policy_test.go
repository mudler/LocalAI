// SPDX-License-Identifier: MIT
package egresspolicy_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/pkg/egresspolicy"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestEgressPolicy(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Egress policy parser") }

var _ = Describe("Wildcard parser", func() {
	It("canonicalizes and deduplicates exact and pattern entries independently", func() {
		list, err := egresspolicy.ParseEgressAllowedHosts("*.BÜCHER.Example., *.xn--bcher-kva.example, BÜCHER.example, *, *:8443", false)
		Expect(err).NotTo(HaveOccurred())
		var entries []string
		for _, h := range list {
			entries = append(entries, h.String())
		}
		Expect(entries).To(Equal([]string{"*.xn--bcher-kva.example", "xn--bcher-kva.example", "*", "*:8443"}))
	})
	It("counts wildcard entries against the same bound", func() {
		var entries []string
		for i := range 65 {
			entries = append(entries, fmt.Sprintf("*.h%d.example", i))
		}
		_, err := egresspolicy.ParseEgressAllowedHosts(strings.Join(entries[:64], ","), false)
		Expect(err).NotTo(HaveOccurred())
		_, err = egresspolicy.ParseEgressAllowedHosts(strings.Join(entries, ","), false)
		Expect(err).To(HaveOccurred())
	})
	It("keeps wildcard matching public-only regardless of parser private switch", func() {
		list, err := egresspolicy.ParseEgressAllowedHosts("*", true)
		Expect(err).NotTo(HaveOccurred())
		for _, host := range []string{"10.0.0.1", "127.0.0.1", "169.254.169.254", "::1", "fd00::1", "localhost", "a.localhost"} {
			Expect(list[0].Matches(host, 443)).To(BeFalse(), host)
		}
	})
	It("keeps the apex separate from descendants", func() {
		list, err := egresspolicy.ParseEgressAllowedHosts("*.example.com,example.com", false)
		Expect(err).NotTo(HaveOccurred())
		Expect(list[0].Matches("example.com", 443)).To(BeFalse())
		Expect(list[1].Matches("example.com", 443)).To(BeTrue())
	})
})

var _ = Describe("allowed destinations", func() {
	It("canonicalizes exact DNS endpoints without changing the general port list", func() {
		entries, err := egresspolicy.ParseAllowedDestinations("XN--BCHER-KVA.Example.:22, xn--bcher-kva.example:22, xn--bcher-kva.example:65535, edge.example:1, mail.example:25")
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(Equal([]egresspolicy.EgressAllowedHost{{Host: "xn--bcher-kva.example", Port: 22}, {Host: "xn--bcher-kva.example", Port: 65535}, {Host: "edge.example", Port: 1}, {Host: "mail.example", Port: 25}}))
		Expect(egresspolicy.ParseAllowedDestinations("")).To(BeEmpty())
		for _, p := range []string{"22", "25"} {
			_, err := egresspolicy.ParseEgressPorts(p)
			Expect(err).To(HaveOccurred())
			_, err = egresspolicy.ParseEgressAllowedHosts("git.example:"+p, true)
			Expect(err).To(HaveOccurred())
		}
	})
	It("refuses ambiguous, non-DNS, and oversized lists", func() {
		for _, raw := range []string{"bücher.example:22", "*.example:22", "*:22", "git.example", "git.example:0", "git.example:65536", "git.example:+22", "git.example:1-22", "git.example:*", "ssh://git.example:22", "git.example:22/path", "git@example:22", "[git.example]:22", "a..b:22", "-bad.example:22", "git.example:22,", "localhost:22", "10.0.0.1:22", "0x7f.1:22", "[::1]:22", "169.254.169.254:80", "[fd00::1]:22", "93.184.216.34", "2606:2800:220:1::1:22", "[93.184.216.34]:22", "93.184.216.0/24:22"} {
			_, err := egresspolicy.ParseAllowedDestinations(raw)
			Expect(err).To(HaveOccurred(), raw)
		}
		var entries []string
		for i := 0; i <= egresspolicy.MaxEgressAllowedHosts; i++ {
			entries = append(entries, fmt.Sprintf("git%d.example:22", i))
		}
		_, err := egresspolicy.ParseAllowedDestinations(strings.Join(entries, ","))
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("IP addresses in the allowed lists", func() {
	parse := func(raw string, private bool) []string {
		list, err := egresspolicy.ParseEgressAllowedHosts(raw, private)
		Expect(err).NotTo(HaveOccurred(), raw)
		var out []string
		for _, h := range list {
			out = append(out, h.String())
		}
		return out
	}
	It("accepts public IPv4 and IPv6 addresses with or without a port", func() {
		Expect(parse("93.184.216.34, 93.184.216.35:8443, 2606:2800:220:1::1, [2606:2800:220:1::2]:8443, [2606:2800:220:1::3]", false)).To(Equal([]string{
			"93.184.216.34", "93.184.216.35:8443", "2606:2800:220:1::1", "[2606:2800:220:1::2]:8443", "2606:2800:220:1::3"}))
	})
	It("accepts CIDR ranges, canonical and with a port", func() {
		Expect(parse("93.184.216.99/24, 93.184.216.0/24:8443, 2606:2800:220::/48, [2606:2800:220::/48]:8443", false)).To(Equal([]string{
			"93.184.216.0/24", "93.184.216.0/24:8443", "2606:2800:220::/48", "[2606:2800:220::/48]:8443"}))
	})
	It("keeps private addresses and ranges behind the private switch", func() {
		for _, raw := range []string{"10.0.0.5", "10.0.0.5:8080", "192.168.0.0/16", "fd00::1", "[fd00::1]:8080", "[fd00::/8]:8080"} {
			_, err := egresspolicy.ParseEgressAllowedHosts(raw, false)
			Expect(err).To(HaveOccurred(), raw)
			Expect(parse(raw, true)).To(HaveLen(1), raw)
		}
	})
	It("never accepts a metadata, unspecified or malformed address, with the switch on or off", func() {
		for _, raw := range []string{"169.254.169.254", "169.254.169.254/32", "[fd00:ec2::254]:80", "0.0.0.0", "0.0.0.0/0", "::/0", "10.0.0.0/33", "10.0.0.0/x", "93.184.216.0/24/8", "::ffff:93.184.216.0/120", "fe80::1%eth0", "0x5db8d822", "2130706433", "93.184.216/24", "93.184.216.34/24x", "example.com/24"} {
			for _, private := range []bool{false, true} {
				_, err := egresspolicy.ParseEgressAllowedHosts(raw, private)
				Expect(err).To(HaveOccurred(), raw)
			}
		}
	})
	It("matches a range only against an IP address inside it, never against a name", func() {
		list, err := egresspolicy.ParseEgressAllowedHosts("93.184.216.0/24:8443, 2606:2800:220::/48", false)
		Expect(err).NotTo(HaveOccurred())
		Expect(list[0].Matches("93.184.216.7", 8443)).To(BeTrue())
		Expect(list[0].Matches("93.184.216.7", 443)).To(BeFalse())
		Expect(list[0].Matches("93.184.217.7", 8443)).To(BeFalse())
		Expect(list[0].Matches("example.com", 8443)).To(BeFalse())
		Expect(list[1].Matches("2606:2800:220:1::9", 443)).To(BeTrue())
		Expect(list[1].Matches("2606:2800:221::9", 443)).To(BeFalse())
		Expect(list[0].Literal() && list[1].Literal()).To(BeTrue())
	})
	It("accepts public IP addresses as exact destinations", func() {
		entries, err := egresspolicy.ParseAllowedDestinations("93.184.216.34:22, [2606:2800:220:1::1]:2222, git.example:22")
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(Equal([]egresspolicy.EgressAllowedHost{{Host: "93.184.216.34", Port: 22}, {Host: "2606:2800:220:1::1", Port: 2222}, {Host: "git.example", Port: 22}}))
	})
})
