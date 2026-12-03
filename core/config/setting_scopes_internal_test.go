package config

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Setting scopes", func() {
	// A new runtime setting must say whether every frontend of a cluster
	// shares it. Without a class it would stay on the frontend that served
	// the save, and the other frontends would quietly keep their own value.
	It("classifies every runtime setting exactly once", func() {
		for _, key := range runtimeSettingNames() {
			_, ok := SettingScopeOf(key)
			Expect(ok).To(BeTrue(), "%s has no scope: add it to clusterSettingKeys, or to instanceSettingReasons with the reason (core/config/setting_scopes.go)", key)
			classes := 0
			for _, in := range [][]string{MemorySettingKeys, clusterSettingKeys, assetOwnedSettings} {
				if slices.Contains(in, key) {
					classes++
				}
			}
			if instanceSettingReasons[key] != "" {
				classes++
			}
			Expect(classes).To(Equal(1), "%s is in more than one scope", key)
		}
	})

	It("names only real settings", func() {
		names := runtimeSettingNames()
		for _, key := range slices.Concat(clusterSettingKeys, assetOwnedSettings, SecuritySettingKeys()) {
			Expect(names).To(ContainElement(key))
		}
		for key := range instanceSettingReasons {
			Expect(names).To(ContainElement(key))
		}
		for key := range securityRank {
			Expect(names).To(ContainElement(key))
		}
	})

	It("keeps the security settings in the cluster document", func() {
		for _, key := range SecuritySettingKeys() {
			scope, _ := SettingScopeOf(key)
			Expect(scope).To(Equal(ScopeCluster), key)
		}
	})

	It("splits cluster settings from the others", func() {
		threads := 4
		s := RuntimeSettings{ChatsHostExec: new("off"), Threads: &threads, ModelSwap: new(false)}
		cluster, rest := SplitClusterSettings(s)
		Expect(cluster.SetKeys()).To(Equal([]string{"chats_host_exec"}))
		Expect(rest.SetKeys()).To(ConsistOf("threads", "model_swap"))
	})

	It("finds the stricter security values", func() {
		local := RuntimeSettings{ChatsHostExec: new("off"), ChatsWebAllowPrivate: new(true), ApiKeys: &[]string{"k"}, InstanceName: new("a")}
		doc := RuntimeSettings{ChatsHostExec: new("on"), ChatsWebAllowPrivate: new(false), ApiKeys: &[]string{}, InstanceName: new("b")}
		Expect(StricterSettings(local, doc).SetKeys()).To(ConsistOf("chats_host_exec", "api_keys"))
		Expect(StricterSettings(doc, local).SetKeys()).To(ConsistOf("chats_web_allow_private"))
		Expect(DifferingSettings(local, doc)).To(ConsistOf("chats_host_exec", "chats_web_allow_private", "api_keys", "instance_name"))
	})
})
