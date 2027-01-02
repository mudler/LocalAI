// SPDX-License-Identifier: MIT
package cli

import (
	"reflect"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("explicitly set security settings", func() {
	noEnv := func(string) (string, bool) { return "", false }

	It("finds a flag or a variable set to the default value", func() {
		Expect(explicitRuntimeSettings([]string{"--p2p-mode=off"}, noEnv)).To(ConsistOf("p2p_mode"))
		Expect(explicitRuntimeSettings([]string{"--p2p-mode", "off"}, noEnv)).To(ConsistOf("p2p_mode"))
		env := func(k string) (string, bool) { return "false", k == "LOCALAI_DISABLE_CSRF" }
		Expect(explicitRuntimeSettings(nil, env)).To(ConsistOf("csrf"))
		Expect(explicitRuntimeSettings([]string{"--p2p-modes=off", "--", "--p2p-mode=off"}, noEnv)).To(BeEmpty())
	})

	// Every security setting is either in the table or named as one with
	// no flag, so a new security flag cannot be left out of the floor.
	It("covers every security setting", func() {
		covered := map[string]bool{}
		for _, s := range explicitSecuritySettings {
			covered[s.key] = true
		}
		for key, reason := range securitySettingsWithoutFlag {
			Expect(covered).ToNot(HaveKey(key), "%s is in both lists", key)
			Expect(reason).ToNot(BeEmpty())
			covered[key] = true
		}
		Expect(covered).To(HaveLen(len(config.SecuritySettingKeys())))
		for _, key := range config.SecuritySettingKeys() {
			Expect(covered).To(HaveKey(key), "security setting %s has no entry: add its flag, or say why it has none", key)
		}
	})

	// The table names real flags and variables of local-ai run, and only
	// security settings.
	It("names flags and variables of local-ai run", func() {
		envs := map[string]string{}
		var walk func(t reflect.Type)
		walk = func(t reflect.Type) {
			for i := range t.NumField() {
				f := t.Field(i)
				if f.Type.Kind() == reflect.Struct && (f.Anonymous || f.Tag.Get("embed") != "") {
					walk(f.Type)
					continue
				}
				for _, e := range strings.Split(f.Tag.Get("env"), ",") {
					envs[e] = f.Name
				}
			}
		}
		walk(reflect.TypeFor[RunCMD]())

		for _, s := range explicitSecuritySettings {
			Expect(config.SecuritySettingKeys()).To(ContainElement(s.key))
			for _, e := range s.envs {
				Expect(envs).To(HaveKey(e), "variable %s", e)
			}
			cmd := struct {
				Run RunCMD `cmd:""`
			}{}
			parser, err := kong.New(&cmd, kong.Vars{"backendssystempath": "/var/lib/local-ai/backends", "basepath": GinkgoT().TempDir(), "galleries": "[]", "backends": "[]",
				"generatedcontentpath": GinkgoT().TempDir(), "uploadpath": GinkgoT().TempDir(), "version": "test"})
			Expect(err).NotTo(HaveOccurred())
			value := "true"
			if slices.Contains([]string{"p2p-mode", "chats-host-exec", "mcp-stdio"}, s.flag) {
				value = "off"
			}
			_, err = parser.Parse([]string{"run", "--" + s.flag + "=" + value})
			Expect(err).NotTo(HaveOccurred(), "flag --%s", s.flag)
		}
	})
})
