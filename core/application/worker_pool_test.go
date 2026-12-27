package application

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/voiceprofile"
	"github.com/mudler/LocalAI/core/services/workerctl"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The worker pool of a single-machine instance", func() {
	var cfg *config.ApplicationConfig

	BeforeEach(func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		cfg = &config.ApplicationConfig{Context: ctx, DataPath: filepath.Join(GinkgoT().TempDir(), "data")}
	})

	Describe("the secret", func() {
		secretFile := func() string { return filepath.Join(cfg.DataPath, workerPoolSecretFile) }

		It("is made once, kept in a file of the owner, and read again", func() {
			first, err := workerPoolSecret(cfg)
			Expect(err).ToNot(HaveOccurred())
			Expect(first).To(MatchRegexp(`^[0-9a-f]{64}$`))

			info, err := os.Stat(secretFile())
			Expect(err).ToNot(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))

			second, err := workerPoolSecret(cfg)
			Expect(err).ToNot(HaveOccurred())
			Expect(second).To(Equal(first))
		})

		It("differs between two instances", func() {
			other := &config.ApplicationConfig{DataPath: filepath.Join(GinkgoT().TempDir(), "data")}
			a, err := workerPoolSecret(cfg)
			Expect(err).ToNot(HaveOccurred())
			b, err := workerPoolSecret(other)
			Expect(err).ToNot(HaveOccurred())
			Expect(a).ToNot(Equal(b))
		})

		It("is the registration token when the operator set one, and no file is made", func() {
			cfg.Distributed.RegistrationToken = "set-by-the-operator"
			got, err := workerPoolSecret(cfg)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal("set-by-the-operator"))
			Expect(secretFile()).ToNot(BeAnExistingFile())
		})

		It("refuses a file that is empty or too short, and does not replace it", func() {
			Expect(os.MkdirAll(cfg.DataPath, 0o750)).To(Succeed())
			for _, content := range []string{"", "\n", "short"} {
				Expect(os.WriteFile(secretFile(), []byte(content), 0o600)).To(Succeed())
				_, err := workerPoolSecret(cfg)
				Expect(err).To(MatchError(ContainSubstring("too short")))
				got, readErr := os.ReadFile(secretFile())
				Expect(readErr).ToNot(HaveOccurred())
				Expect(string(got)).To(Equal(content))
			}
		})
	})

	Describe("initWorkerPool", func() {
		It("builds nothing and creates no file when the pool is off", func() {
			pool, err := initWorkerPool(cfg, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(pool).To(BeNil())
			Expect(cfg.DataPath).ToNot(BeADirectory())
			Expect(cfg.Distributed.RegistrationToken).To(BeEmpty())
			// Shutdown of an instance with no pool.
			pool.Shutdown()
		})

		It("refuses distributed mode and a missing data path", func() {
			config.WithAcceptWorkers(cfg)
			cfg.Distributed.Enabled = true
			_, err := initWorkerPool(cfg, nil, nil)
			Expect(err).To(MatchError(config.ErrAcceptWorkersWithDistributed))

			cfg.Distributed.Enabled = false
			cfg.DataPath = ""
			_, err = initWorkerPool(cfg, nil, nil)
			Expect(err).To(MatchError(config.ErrAcceptWorkersNeedsDataPath))
		})

		It("opens a SQLite registry with no PostgreSQL and no NATS, and never leaves the data plane open", func() {
			config.WithAcceptWorkers(cfg)
			cfg.GeneratedContentDir = filepath.Join(cfg.DataPath, "generated")
			pool, err := initWorkerPool(cfg, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(pool).ToNot(BeNil())
			DeferCleanup(pool.Shutdown)

			Expect(filepath.Join(cfg.DataPath, workerPoolDBFile)).To(BeAnExistingFile())
			Expect(pool.db.Dialector.Name()).To(Equal("sqlite"))
			Expect(pool.Router.InputRoots()).To(Equal([]string{cfg.GeneratedContentDir, filepath.Join(cfg.DataPath, voiceprofile.DirectoryName)}))

			// The secret became the registration token, and the data plane
			// token derives from it: neither is empty.
			raw, err := os.ReadFile(filepath.Join(cfg.DataPath, workerPoolSecretFile))
			Expect(err).ToNot(HaveOccurred())
			secret := strings.TrimSpace(string(raw))
			Expect(cfg.Distributed.RegistrationToken).To(Equal(secret))
			Expect(cfg.Distributed.WorkerAuthToken()).To(Equal(workerctl.WorkerAuthToken(secret)))
			Expect(cfg.Distributed.WorkerAuthToken()).ToNot(BeEmpty())

			// The registry and the join tokens work on the file.
			ctx := GinkgoT().Context()
			all, err := pool.Registry.List(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(all).To(BeEmpty())
			token, row, err := pool.JoinTokens.Mint(ctx, cluster.JoinTokenRequest{CreatedBy: "spec"})
			Expect(err).ToNot(HaveOccurred())
			Expect(token).To(HavePrefix("ljt_"))
			used, err := pool.JoinTokens.Consume(ctx, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(used.ID).To(Equal(row.ID))
			_, err = pool.JoinTokens.Consume(ctx, token)
			Expect(err).To(HaveOccurred())

			// A broadcast stays in the process and arrives.
			got := make(chan []byte, 1)
			sub, err := pool.Broadcaster.Subscribe("staging.spec.progress", func(data []byte) { got <- data })
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = sub.Unsubscribe() })
			Expect(pool.Broadcaster.Publish("staging.spec.progress", map[string]string{"k": "v"})).To(Succeed())
			Eventually(got).Should(Receive(ContainSubstring(`"k":"v"`)))

			// No tunnel is held for a node that never connected.
			Expect(pool.Disconnect("no-such-node")).To(BeFalse())
		})

		It("keeps the same secret and registry across a restart", func() {
			config.WithAcceptWorkers(cfg)
			pool, err := initWorkerPool(cfg, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			ctx := GinkgoT().Context()
			_, row, err := pool.JoinTokens.Mint(ctx, cluster.JoinTokenRequest{CreatedBy: "spec"})
			Expect(err).ToNot(HaveOccurred())
			secret := cfg.Distributed.RegistrationToken
			pool.Shutdown()
			pool.Shutdown() // once is enough; twice must not panic

			again := &config.ApplicationConfig{Context: cfg.Context, DataPath: cfg.DataPath}
			config.WithAcceptWorkers(again)
			pool, err = initWorkerPool(again, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(pool.Shutdown)
			Expect(again.Distributed.RegistrationToken).To(Equal(secret))
			tokens, err := pool.JoinTokens.List(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(tokens).To(HaveLen(1))
			Expect(tokens[0].ID).To(Equal(row.ID))
		})
	})
})
