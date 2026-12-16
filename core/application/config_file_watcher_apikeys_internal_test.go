package application

import (
	"context"
	"os"
	"path/filepath"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/system"
)

// The API keys come from three places: the environment, api_keys.json and
// the runtime settings (runtime_settings.json, or the cluster settings in
// distributed mode). A change of one must never bring back a key another
// source removed, nor drop the keys of the others.
var _ = Describe("API keys from the watched files", func() {
	write := func(dir, name, body string) {
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(Succeed())
	}

	// handle runs the watcher's handler of one file, as an event does.
	handle := func(h configFileHandler, name string) {
		h.callHandler(name, h.handlers[name])
	}

	It("does not bring back a key removed from api_keys.json when runtime_settings.json changes", func() {
		dir := GinkgoT().TempDir()
		write(dir, "api_keys.json", `["sk-json"]`)
		cfg := config.NewApplicationConfig(config.WithDynamicConfigDir(dir), config.WithApiKeys([]string{"sk-env"}))
		h := newConfigFileHandler(cfg)
		Expect(cfg.ApiKeys).To(ContainElements("sk-env", "sk-json"))

		write(dir, "api_keys.json", `[]`)
		handle(h, "api_keys.json")
		Expect(cfg.ApiKeys).ToNot(ContainElement("sk-json"))

		write(dir, "runtime_settings.json", `{"api_keys": ["sk-runtime"]}`)
		handle(h, "runtime_settings.json")

		Expect(cfg.ApiKeys).To(ConsistOf("sk-env", "sk-runtime"), "the removed key came back")
	})

	It("keeps the runtime keys when api_keys.json changes", func() {
		dir := GinkgoT().TempDir()
		write(dir, "runtime_settings.json", `{"api_keys": ["sk-runtime"]}`)
		cfg := config.NewApplicationConfig(config.WithDynamicConfigDir(dir), config.WithApiKeys([]string{"sk-env"}))
		h := newConfigFileHandler(cfg)
		Expect(cfg.ApiKeys).To(ContainElements("sk-env", "sk-runtime"))

		write(dir, "api_keys.json", `["sk-json"]`)
		handle(h, "api_keys.json")

		Expect(cfg.ApiKeys).To(ConsistOf("sk-env", "sk-runtime", "sk-json"))
	})

	It("does not bring back a key the cluster removed when api_keys.json changes (distributed)", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err := clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())

		dir := GinkgoT().TempDir()
		write(dir, "runtime_settings.json", `{"api_keys": ["sk-shared"]}`)
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir))
		Expect(err).ToNot(HaveOccurred())
		cfg := app.ApplicationConfig()
		cfg.Distributed.Enabled = true
		Expect(app.StartClusterSettings(ctx, testutil.NewFakeBus(), store)).To(Succeed())
		DeferCleanup(func() { _ = app.ClusterSettings().Close() })
		// The watcher starts after the cluster settings, as in a real start.
		h := newConfigFileHandler(cfg)
		Expect(cfg.ApiKeys).To(ContainElement("sk-shared"))

		_, err = app.UpdateClusterSettings(ctx, config.RuntimeSettings{ApiKeys: &[]string{}}, nil, "admin")
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.ApiKeys).ToNot(ContainElement("sk-shared"))

		write(dir, "api_keys.json", `["sk-json"]`)
		handle(h, "api_keys.json")

		Expect(cfg.ApiKeys).To(ConsistOf("sk-json"), "the key removed on the cluster came back")
	})
})
