// SPDX-License-Identifier: MIT
package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("add-on preinstall file", func() {
	const valid = `{"schemaVersion":1,"trustedRoot":"/abs/trusted_root.json","addons":[
 {"id":"fixture-distro","bundle":"/abs/file.zip","required":true,
  "credentialHosts":["registry.example"],
  "library":{"id":"fixture","url":"oci://registry.example/lib:latest","channel":"","issuer":"https://issuer.example","identity":"builder@example.invalid"}}]}`

	resolve := func(body string) (config.AddonPreinstall, error) {
		GinkgoHelper()
		p := filepath.Join(GinkgoT().TempDir(), "preinstall.json")
		Expect(os.WriteFile(p, []byte(body), 0o600)).To(Succeed())
		return config.ResolveAddonPreinstall(p)
	}
	with := func(old, new string) string {
		GinkgoHelper()
		Expect(valid).To(ContainSubstring(old))
		return strings.Replace(valid, old, new, 1)
	}

	It("reads every field", func() {
		p, err := resolve(valid)
		Expect(err).NotTo(HaveOccurred())
		Expect(p).To(Equal(config.AddonPreinstall{SchemaVersion: 1, TrustedRoot: "/abs/trusted_root.json", Addons: []config.AddonPreinstallEntry{{
			ID: "fixture-distro", Bundle: "/abs/file.zip", Required: true, CredentialHosts: []string{"registry.example"},
			Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/lib:latest", Issuer: "https://issuer.example", Identity: "builder@example.invalid"},
		}}}))
	})

	It("is empty without a path", func() {
		p, err := config.ResolveAddonPreinstall("")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Addons).To(BeEmpty())
	})

	It("refuses a relative or missing path", func() {
		_, err := config.ResolveAddonPreinstall("preinstall.json")
		Expect(err).To(MatchError(ContainSubstring("absolute")))
		_, err = config.ResolveAddonPreinstall(filepath.Join(GinkgoT().TempDir(), "none.json"))
		Expect(err).To(HaveOccurred())
	})

	DescribeTable("refuses",
		func(old, new string) {
			_, err := resolve(with(old, new))
			Expect(err).To(HaveOccurred())
		},
		Entry("an unknown top field", `"schemaVersion":1,`, `"schemaVersion":1,"extra":1,`),
		Entry("an unknown entry field", `"required":true,`, `"require":true,`),
		Entry("an unknown library field", `"channel":""`, `"chanel":""`),
		Entry("a field in another case", `"required":true,`, `"Required":true,`),
		Entry("a duplicate field", `"required":true,`, `"required":true,"required":false,`),
		Entry("a null value", `"required":true,`, `"required":null,`),
		Entry("another schema version", `"schemaVersion":1`, `"schemaVersion":2`),
		Entry("a relative trust root", `/abs/trusted_root.json`, `trusted_root.json`),
		Entry("no trust root", `"trustedRoot":"/abs/trusted_root.json",`, ``),
		Entry("a relative bundle", `/abs/file.zip`, `file.zip`),
		Entry("an invalid add-on ID", `"fixture-distro"`, `"../x"`),
		Entry("an invalid library ID", `"id":"fixture",`, `"id":"Not An ID",`),
		Entry("the local file library", `"id":"fixture",`, `"id":"local-file",`),
		Entry("no library URL", `oci://registry.example/lib:latest`, ``),
		Entry("a library URL with userinfo", `oci://registry.example/lib:latest`, `oci://user:pw@registry.example/lib:latest`),
		Entry("no issuer", `https://issuer.example`, ``),
		Entry("no identity", `builder@example.invalid`, ``),
		Entry("trailing data", `}}]}`, `}}]}{}`),
	)

	It("refuses an add-on listed twice, and one library described twice differently", func() {
		var doc map[string]any
		Expect(json.Unmarshal([]byte(valid), &doc)).To(Succeed())
		first := doc["addons"].([]any)[0]
		doc["addons"] = []any{first, first}
		raw, err := json.Marshal(doc)
		Expect(err).NotTo(HaveOccurred())
		_, err = resolve(string(raw))
		Expect(err).To(MatchError(ContainSubstring("twice")))
		second := strings.NewReplacer("fixture-distro", "fixture-two", "builder@example.invalid", "other@example.invalid").Replace(valid[strings.Index(valid, ` {"id"`):strings.LastIndex(valid, "]}")])
		_, err = resolve(with(`}}]}`, `}},`+second+`]}`))
		Expect(err).To(MatchError(ContainSubstring("library")))
	})

	DescribeTable("normalises a credential host",
		func(in, out string) {
			p, err := resolve(with(`["registry.example"]`, `["`+in+`"]`))
			Expect(err).NotTo(HaveOccurred())
			Expect(p.Addons[0].CredentialHosts).To(Equal([]string{out}))
		},
		Entry("case", "Registry.Example", "registry.example"),
		// The port stays: dropping it would allow every port of the host.
		Entry("case with a port", "Registry.Example:443", "registry.example"),
		Entry("an IPv4 address", "192.0.2.1:5000", "192.0.2.1:5000"),
		Entry("an IPv6 address", "[2001:DB8::1]:5000", "[2001:db8::1]:5000"),
	)

	DescribeTable("refuses a credential host",
		func(host string) {
			raw, err := json.Marshal([]string{host})
			Expect(err).NotTo(HaveOccurred())
			_, err = resolve(with(`["registry.example"]`, string(raw)))
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", ""),
		Entry("a scheme", "https://registry.example"),
		Entry("a path", "registry.example/lib"),
		Entry("a trailing slash", "registry.example/"),
		Entry("a wildcard", "*.example"),
		Entry("a bare wildcard", "*"),
		Entry("userinfo", "user@registry.example"),
		Entry("a query", "registry.example?x"),
		Entry("a space", "registry.example "),
		Entry("an empty port", "registry.example:"),
		Entry("a port of zero", "registry.example:0"),
		Entry("a port out of range", "registry.example:70000"),
		Entry("a leading dot", ".example"),
		Entry("a trailing dot", "registry.example."),
		Entry("a short numeric form", "127.1"),
		Entry("a last label with a leading zero", "1.2.3.09"),
		Entry("a numeric last label that is no number in any base", "host.09"),
		Entry("an unbracketed IPv6 address", "2001:db8::1"),
		Entry("a zone", "[fe80::1%eth0]"),
		Entry("a non-ASCII letter", "regKistry.example"),
	)
})
