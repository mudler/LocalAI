package config_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("DistributedConfig backend NATS timeouts", func() {
	Context("BackendInstallTimeoutOrDefault", func() {
		It("returns 15 minutes when unset", func() {
			c := config.DistributedConfig{}
			Expect(c.BackendInstallTimeoutOrDefault()).To(Equal(15 * time.Minute))
		})

		It("returns the configured value when set", func() {
			c := config.DistributedConfig{BackendInstallTimeout: 42 * time.Minute}
			Expect(c.BackendInstallTimeoutOrDefault()).To(Equal(42 * time.Minute))
		})
	})

	Context("BackendUpgradeTimeoutOrDefault", func() {
		It("returns 15 minutes when unset", func() {
			c := config.DistributedConfig{}
			Expect(c.BackendUpgradeTimeoutOrDefault()).To(Equal(15 * time.Minute))
		})

		It("returns the configured value when set", func() {
			c := config.DistributedConfig{BackendUpgradeTimeout: 30 * time.Minute}
			Expect(c.BackendUpgradeTimeoutOrDefault()).To(Equal(30 * time.Minute))
		})
	})

	Context("ModelLoadTimeoutOrDefault", func() {
		It("returns 5 minutes when unset so existing clusters keep today's behaviour", func() {
			c := config.DistributedConfig{}
			Expect(c.ModelLoadTimeoutOrDefault()).To(Equal(5 * time.Minute))
		})

		It("returns the configured value when set", func() {
			c := config.DistributedConfig{ModelLoadTimeout: 45 * time.Minute}
			Expect(c.ModelLoadTimeoutOrDefault()).To(Equal(45 * time.Minute))
		})
	})
})

// Heartbeat checkpointing makes last_heartbeat up to one checkpoint interval
// stale by design, which is why the threshold defaults to 5 minutes. An
// operator who widens the checkpoint has to widen this to match, so it has to
// be reachable from the CLI rather than being a compile-time constant.
var _ = Describe("DistributedConfig stale node threshold", func() {
	It("defaults to 5 minutes, wide enough to cover a suppressed beat", func() {
		Expect(config.DistributedConfig{}.StaleNodeThresholdOrDefault()).
			To(Equal(5 * time.Minute))
		Expect(config.DefaultStaleNodeThreshold).
			To(BeNumerically(">", config.DefaultNodeHeartbeatCheckpoint),
				"a threshold at or below the checkpoint interval marks healthy, "+
					"beating nodes offline every cycle")
	})

	It("is configurable, so a widened checkpoint can be matched", func() {
		o := config.NewApplicationConfig(config.WithStaleNodeThreshold(20 * time.Minute))
		Expect(o.Distributed.StaleNodeThreshold).To(Equal(20 * time.Minute))
		Expect(o.Distributed.StaleNodeThresholdOrDefault()).To(Equal(20 * time.Minute))
	})
})

var _ = Describe("DistributedConfig flag-name constants", func() {
	// Pin the kebab-case strings so a rename of the Go field name (or a
	// CLI flag naming convention change) forces the constant to update,
	// keeping the Validate error messages and any future operator-facing
	// surface in sync with the actual CLI flag.
	DescribeTable("flag name constants",
		func(actual, expected string) {
			Expect(actual).To(Equal(expected))
		},
		Entry("MCP tool timeout", config.FlagMCPToolTimeout, "mcp-tool-timeout"),
		Entry("MCP discovery timeout", config.FlagMCPDiscoveryTimeout, "mcp-discovery-timeout"),
		Entry("worker wait timeout", config.FlagWorkerWaitTimeout, "worker-wait-timeout"),
		Entry("drain timeout", config.FlagDrainTimeout, "drain-timeout"),
		Entry("health check interval", config.FlagHealthCheckInterval, "health-check-interval"),
		Entry("stale node threshold", config.FlagStaleNodeThreshold, "stale-node-threshold"),
		Entry("node heartbeat checkpoint", config.FlagNodeHeartbeatCheckpoint, "node-heartbeat-checkpoint"),
		Entry("backend install timeout", config.FlagBackendInstallTimeout, "backend-install-timeout"),
		Entry("backend upgrade timeout", config.FlagBackendUpgradeTimeout, "backend-upgrade-timeout"),
		Entry("model load timeout", config.FlagModelLoadTimeout, "model-load-timeout"),
		Entry("model config resync interval", config.FlagModelConfigResyncInterval, "model-config-resync-interval"),
	)
})

var _ = Describe("DistributedConfig without a NATS URL", func() {
	It("is valid: a deployment with only PostgreSQL broadcasts over PostgreSQL", func() {
		Expect(config.DistributedConfig{Enabled: true}.Validate()).To(Succeed())
	})

	It("keeps the NATS URL when one is given", func() {
		o := config.NewApplicationConfig(config.WithNatsURL("nats://localhost:4222"))
		Expect(o.Distributed.NatsURL).To(Equal("nats://localhost:4222"))
	})
})

var _ = Describe("DistributedConfig.Validate negative-duration errors", func() {
	It("rejects a negative BackendInstallTimeout with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:               true,
			NatsURL:               "nats://localhost:4222",
			BackendInstallTimeout: -1 * time.Second,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagBackendInstallTimeout))
		Expect(err.Error()).To(ContainSubstring("must not be negative"))
	})

	It("rejects a negative ModelConfigResyncInterval with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:                   true,
			NatsURL:                   "nats://localhost:4222",
			ModelConfigResyncInterval: -1 * time.Second,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagModelConfigResyncInterval))
		Expect(err.Error()).To(ContainSubstring("must not be negative"))
	})

	It("defaults the model config resync interval", func() {
		Expect(config.DistributedConfig{}.ModelConfigResyncIntervalOrDefault()).To(Equal(config.DefaultModelConfigResyncInterval))
		Expect(config.DistributedConfig{ModelConfigResyncInterval: time.Minute}.ModelConfigResyncIntervalOrDefault()).To(Equal(time.Minute))
	})

	It("rejects a negative BackendUpgradeTimeout with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:               true,
			NatsURL:               "nats://localhost:4222",
			BackendUpgradeTimeout: -1 * time.Second,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagBackendUpgradeTimeout))
	})

	It("rejects a negative ModelLoadTimeout with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:          true,
			NatsURL:          "nats://localhost:4222",
			ModelLoadTimeout: -1 * time.Second,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagModelLoadTimeout))
		Expect(err.Error()).To(ContainSubstring("must not be negative"))
	})

	It("rejects a negative ChatWorkerMaxTurns with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:            true,
			NatsURL:            "nats://localhost:4222",
			ChatWorkerMaxTurns: -1,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagChatWorkerMaxTurns))
		Expect(err.Error()).To(ContainSubstring("must not be negative"))
	})

	It("rejects a negative ChatStartTimeout with the flag name in the error", func() {
		c := config.DistributedConfig{
			Enabled:          true,
			NatsURL:          "nats://localhost:4222",
			ChatStartTimeout: -1 * time.Second,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(config.FlagChatStartTimeout))
		Expect(err.Error()).To(ContainSubstring("must not be negative"))
	})

	It("accepts all-zero durations as valid (defaults apply)", func() {
		c := config.DistributedConfig{
			Enabled: true,
			NatsURL: "nats://localhost:4222",
		}
		Expect(c.Validate()).To(Succeed())
	})
})

var _ = Describe("DistributedConfig.Validate registration auth", func() {
	It("rejects an empty registration token when RequireAuth is set", func() {
		c := config.DistributedConfig{
			Enabled:                 true,
			NatsURL:                 "nats://localhost:4222",
			RegistrationRequireAuth: true,
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("LOCALAI_REGISTRATION_REQUIRE_AUTH"))
		Expect(err.Error()).To(ContainSubstring("LOCALAI_REGISTRATION_TOKEN"))
	})

	It("accepts a set registration token when RequireAuth is set", func() {
		c := config.DistributedConfig{
			Enabled:                 true,
			NatsURL:                 "nats://localhost:4222",
			RegistrationToken:       "s3cret",
			RegistrationRequireAuth: true,
		}
		Expect(c.Validate()).To(Succeed())
	})

	It("warns but succeeds with an empty token when RequireAuth is unset", func() {
		c := config.DistributedConfig{
			Enabled: true,
			NatsURL: "nats://localhost:4222",
		}
		Expect(c.Validate()).To(Succeed())
	})

	It("rejects an empty token when the umbrella RequireAuth is set", func() {
		c := config.DistributedConfig{
			Enabled:     true,
			NatsURL:     "nats://localhost:4222",
			RequireAuth: true,
			// Provide NATS creds so only the registration-token gap remains.
			NatsServiceJWT:  "jwt",
			NatsServiceSeed: "seed",
			NatsAccountSeed: "acct",
		}
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("LOCALAI_DISTRIBUTED_REQUIRE_AUTH"))
		Expect(err.Error()).To(ContainSubstring("LOCALAI_REGISTRATION_TOKEN"))
	})

	It("the umbrella implies NATS auth is required", func() {
		c := config.DistributedConfig{
			Enabled:           true,
			NatsURL:           "nats://localhost:4222",
			RegistrationToken: "tok", // registration layer satisfied
			RequireAuth:       true,  // umbrella → NATS creds now required
		}
		Expect(c.NatsAuthRequired()).To(BeTrue())
		Expect(c.RegistrationAuthRequired()).To(BeTrue())
		// Missing NATS service JWT/seed must now be fatal.
		err := c.Validate()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("LOCALAI_NATS_REQUIRE_AUTH"))
	})
})

var _ = Describe("the bucket of the prompt cache cluster copy", func() {
	with := func(s config.PromptCacheStorage) config.DistributedConfig {
		return config.DistributedConfig{
			Enabled: true, StorageURL: "http://s3", StorageBucket: "staging",
			StorageAccessKey: "worker", StorageSecretKey: "s", PromptCacheStorage: s,
		}
	}

	DescribeTable("tells whether the credentials of the workers open it", func(s config.PromptCacheStorage, open bool) {
		c := with(s)
		Expect(c.Validate()).To(Succeed())
		Expect(c.PromptCacheOpenToWorkers()).To(Equal(open))
		c.StorageURL, c.PromptCacheStorage.URL = "", "http://s3"
		Expect(c.PromptCacheOpenToWorkers()).To(BeFalse(), "without S3 for the file staging")
	},
		Entry("when none is set", config.PromptCacheStorage{}, true),
		Entry("with the credentials of the file staging", config.PromptCacheStorage{Bucket: "prompts"}, true),
		Entry("when it is the bucket of the file staging", config.PromptCacheStorage{Bucket: "staging", AccessKey: "frontend", SecretKey: "s"}, true),
		Entry("with a bucket and credentials of its own", config.PromptCacheStorage{Bucket: "prompts", AccessKey: "frontend", SecretKey: "s"}, false),
	)

	DescribeTable("is refused", func(s config.PromptCacheStorage, want string) {
		Expect(with(s).Validate()).To(MatchError(ContainSubstring(want)))
	},
		Entry("when only the credentials are set", config.PromptCacheStorage{AccessKey: "frontend", SecretKey: "s"}, "prompt-cache-storage-bucket must be set"),
		Entry("with half of the credentials", config.PromptCacheStorage{Bucket: "prompts", AccessKey: "frontend"}, "must both be set"),
	)

	It("needs an endpoint", func() {
		c := with(config.PromptCacheStorage{Bucket: "prompts"})
		c.StorageURL = ""
		Expect(c.Validate()).To(MatchError(ContainSubstring("needs prompt-cache-storage-url")))
	})
})

var _ = Describe("the message bus of the prompt cache pulls", func() {
	DescribeTable("tells whether a worker can read the messages of others", func(natsURL string, c config.DistributedConfig, open bool) {
		Expect(c.WorkersShareNATS(natsURL)).To(Equal(open))
	},
		Entry("without NATS", "", config.DistributedConfig{}, false),
		Entry("with an anonymous NATS", "nats://n:4222", config.DistributedConfig{}, true),
		Entry("with one credential for all", "nats://n:4222", config.DistributedConfig{NatsServiceJWT: "j", NatsServiceSeed: "s"}, true),
		Entry("with a credential for each worker", "nats://n:4222", config.DistributedConfig{NatsAccountSeed: "a", NatsServiceJWT: "j", NatsServiceSeed: "s"}, false),
	)
})
