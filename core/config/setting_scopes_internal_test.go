package config

import (
	"os"
	"path/filepath"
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

	It("counts a setting set explicitly to its default as set by the environment", func() {
		o := NewApplicationConfig(WithExplicitSettings("csrf"))
		Expect(EnvClusterSettings(o).SetKeys()).To(ContainElement("csrf"))
		Expect(EnvClusterSettings(NewApplicationConfig()).SetKeys()).ToNot(ContainElement("csrf"))
	})

	It("does not count the default local_inference of a distributed frontend as set by the environment", func() {
		// The effective value depends on --distributed, so it differs from
		// the baseline on every distributed frontend. That alone must not
		// write the key into the cluster settings.
		o := NewApplicationConfig()
		o.Distributed.Enabled = true
		Expect(EnvClusterSettings(o).SetKeys()).ToNot(ContainElement("local_inference"))

		chosen := NewApplicationConfig(WithLocalInference("auto"))
		chosen.Distributed.Enabled = true
		Expect(EnvClusterSettings(chosen).SetKeys()).To(ContainElement("local_inference"))
	})

	It("finds the security values that are not stricter than the default", func() {
		s := RuntimeSettings{ChatsHostExec: new("on"), ApiKeys: &[]string{}, CSRF: new(false), ClientJobsAllowAllTools: new(true), ChatTraceCapture: new(true), InstanceName: new("x"), AutomationsSkipApprovals: new(false)}
		Expect(UnsafeSeeds(s).SetKeys()).To(ConsistOf("chats_host_exec", "api_keys", "csrf", "client_jobs_allow_all_tools", "chat_trace_capture", "automations_skip_approvals"))
		Expect(UnsafeSeeds(RuntimeSettings{ChatsHostExec: new("off"), ApiKeys: &[]string{"k"}, CSRF: new(true)}).SetKeys()).To(ConsistOf("csrf"))
		Expect(WithoutSettings(s, UnsafeSeeds(s)).SetKeys()).To(ConsistOf("instance_name"))
	})

	// The cache can hold API keys: a file left readable by others from an
	// earlier write must become private.
	It("replaces the cluster settings cache with a private file", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, clusterSettingsCacheFile)
		Expect(os.WriteFile(path, []byte("{not json"), 0o644)).To(Succeed())
		Expect(os.Chmod(path, 0o644)).To(Succeed())
		o := NewApplicationConfig(WithDynamicConfigDir(dir))
		Expect(o.WriteClusterSettingsCache(RuntimeSettings{ApiKeys: &[]string{"k"}})).To(Succeed())

		info, err := os.Stat(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		cached, err := o.ReadClusterSettingsCache()
		Expect(err).ToNot(HaveOccurred())
		Expect(*cached.ApiKeys).To(ConsistOf("k"))
	})

	// The "csrf" setting carries DisableCSRF: true turns the protection off.
	It("ranks CSRF protection on as stricter than off", func() {
		on := RuntimeSettings{CSRF: new(false)}
		off := RuntimeSettings{CSRF: new(true)}
		Expect(StricterSettings(on, off).SetKeys()).To(ConsistOf("csrf"))
		Expect(StricterSettings(off, on).IsEmpty()).To(BeTrue())
	})

	// cors on registers only the allowlist (or no CORS at all); off lets
	// every origin in.
	It("ranks CORS on as stricter than off", func() {
		Expect(StricterSettings(RuntimeSettings{CORS: new(true)}, RuntimeSettings{CORS: new(false)}).SetKeys()).To(ConsistOf("cors"))
	})

	// An empty value is a default, ranked as what it means: an empty egress
	// preset is off, and an empty host bash is off with accounts and ask
	// without, so it is stricter than ask and looser than off.
	It("ranks empty values as their effective value", func() {
		for _, v := range []string{"all", "registries"} {
			Expect(StricterSettings(RuntimeSettings{ChatsEgressCeiling: new("")}, RuntimeSettings{ChatsEgressCeiling: new(v)}).SetKeys()).
				To(ConsistOf("chats_egress_ceiling"), "empty (off) over %s", v)
			Expect(StricterSettings(RuntimeSettings{ChatsEgressDefault: new(v)}, RuntimeSettings{ChatsEgressDefault: new("")}).IsEmpty()).
				To(BeTrue(), "%s does not tighten empty (off)", v)
		}
		Expect(StricterSettings(RuntimeSettings{ChatsEgressCeiling: new("off")}, RuntimeSettings{ChatsEgressCeiling: new("")}).IsEmpty()).To(BeTrue())

		exec := func(v string) RuntimeSettings { return RuntimeSettings{ChatsHostExec: new(v)} }
		Expect(StricterSettings(exec(""), exec("ask")).SetKeys()).To(ConsistOf("chats_host_exec"))
		Expect(StricterSettings(exec("off"), exec("")).SetKeys()).To(ConsistOf("chats_host_exec"))
		stdio := func(v string) RuntimeSettings { return RuntimeSettings{MCPStdio: new(v)} }
		Expect(StricterSettings(stdio("on"), stdio("admin")).SetKeys()).To(BeEmpty())
		Expect(StricterSettings(stdio("admin"), stdio("")).SetKeys()).To(ConsistOf("mcp_stdio"))
		Expect(StricterSettings(stdio("off"), stdio("admin")).SetKeys()).To(ConsistOf("mcp_stdio"))
		Expect(StricterSettings(exec("ask"), exec("")).IsEmpty()).To(BeTrue())
	})
})
