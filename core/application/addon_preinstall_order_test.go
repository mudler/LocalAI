// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These specs start the application with a real add-on process, and fail when
// a step of the preinstall moves to another place of startAddons.
var _ = Describe("addon preinstall order at startup", func() {
	var (
		root, keys string
		authority  *signing.Authority
		executable []byte
		running    *Application
		require    bool
		stop       context.CancelFunc
	)

	BeforeEach(func() {
		requireAddonRuntime()
		root = realTempDir()
		DeferCleanup(func() {
			_ = filepath.Walk(root, func(p string, i os.FileInfo, err error) error {
				if err == nil && i.IsDir() {
					return os.Chmod(p, 0o700)
				}
				return nil
			})
		})
		var err error
		authority, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		Expect(bundles.WriteTrust(filepath.Join(root, "trusted_root.json"), authority)).To(Succeed())
		binary := filepath.Join(root, "fixture")
		out, err := exec.Command("go", "build", "-o", binary, "../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		executable, err = os.ReadFile(binary)
		Expect(err).NotTo(HaveOccurred())
		keys = filepath.Join(root, "keys")
		Expect(gateway.GenerateCarrierKeys(keys, []string{"127.0.0.1"})).To(Succeed())
		running, stop = nil, nil
		require = false
	})

	shutdown := func() {
		if running == nil {
			return
		}
		stop()
		_ = running.Shutdown()
		running = nil
	}
	AfterEach(func() { shutdown() })

	seedFile := func(version string, program []byte) string {
		GinkgoHelper()
		raw, err := os.ReadFile("../../tests/addons/fixtures/packages/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		var manifest map[string]any
		Expect(json.Unmarshal(raw, &manifest)).To(Succeed())
		manifest["id"], manifest["version"] = "fixture-distro", version
		raw, err = json.Marshal(manifest)
		Expect(err).NotTo(HaveOccurred())
		p := filepath.Join(root, "seed-"+version+".zip")
		Expect(bundles.Write(context.Background(), p, bundles.Bundle{Authority: authority, Signer: "builder@example.invalid", Issuer: "https://issuer.invalid",
			AddonID: "fixture-distro", Version: version, Library: bundle.Library{ID: "fixture", URL: "oci://registry.example/lib:latest"},
			Files: map[string][]byte{"manifest.json": raw, "bin/sample": program}})).To(Succeed())
		return p
	}

	// boot starts the add-on part of the application over the same data.
	boot := func(seed string) *Application {
		GinkgoHelper()
		shutdown()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		address := listener.Addr().String()
		Expect(listener.Close()).To(Succeed())
		transport, err := gateway.LoadCarrierConfig(keys, "owner", "https://"+address)
		Expect(err).NotTo(HaveOccurred())
		var started *Application
		// The stores of the previous owner are released on their own goroutine.
		Eventually(func() error {
			ctx, cancel := context.WithCancel(context.Background())
			a := &Application{applicationConfig: &config.ApplicationConfig{Context: ctx,
				Addons: config.AddonConfig{Enabled: true, InstanceID: transport.InstanceID, OwnerID: transport.OwnerID, OwnerAddress: transport.OwnerAddress,
					StorageID: "local", Root: filepath.Join(root, "addons"), ListenAddress: address, Transport: transport, OwnershipMode: auth.AddonModeLocalOwner,
					AdminCheck: func(context.Context, contract.Actor) error { return nil },
					Host:       contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"}},
				AddonPreinstall: config.AddonPreinstall{SchemaVersion: 1, TrustedRoot: filepath.Join(root, "trusted_root.json"), Addons: []config.AddonPreinstallEntry{{
					ID: "fixture-distro", Bundle: seed, Required: require,
					Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/lib:latest", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid"},
				}}}}}
			if err := a.startAddons(); err != nil {
				cancel()
				return err
			}
			started, stop = a, cancel
			return nil
		}).Should(Succeed())
		running = started
		return started
	}

	failures := func(a *Application) []string {
		GinkgoHelper()
		list, err := a.AddonManager().PreinstallFailures(context.Background(), localOwner)
		Expect(err).NotTo(HaveOccurred())
		var out []string
		for _, f := range list {
			out = append(out, f.Code)
		}
		return out
	}
	state := func(a *Application) (string, bool) {
		GinkgoHelper()
		s, err := a.AddonManager().Status(context.Background(), "fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		for _, g := range s.Generations {
			if g.Number == s.Generation {
				return g.Receipt.Manifest.Version, s.DesiredEnabled
			}
		}
		return "", s.DesiredEnabled
	}
	keepData := func() {
		GinkgoHelper()
		dir := filepath.Join(root, "addons", "data", "fixture-distro")
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "kept"), []byte("data"), 0o600)).To(Succeed())
	}

	It("installs before add-on processes start", func() {
		// A program that cannot start. Installed before the processes start,
		// that is a start failure of the add-on; installed after, the install
		// itself would answer with it and fail the entry.
		a := boot(seedFile("1.2.3", []byte("not a program")))
		Expect(failures(a)).To(BeEmpty())
		version, enabled := state(a)
		Expect(version).To(Equal("1.2.3"))
		Expect(enabled).To(BeTrue())
	})

	It("proves a new version with the running owner before it replaces the old one", func() {
		a := boot(seedFile("1.2.3", executable))
		Expect(failures(a)).To(BeEmpty())
		_, err := a.AddonManager().Runtime(context.Background(), "fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		a = boot(seedFile("1.3.0", []byte("not a program")))
		Expect(failures(a)).To(Equal([]string{"install_failed"}))
		version, _ := state(a)
		Expect(version).To(Equal("1.2.3"))
		_, err = a.AddonManager().Runtime(context.Background(), "fixture-distro")
		Expect(err).NotTo(HaveOccurred())
	})

	It("upgrades an add-on with data under the owner gateway's recovery policy", func() {
		boot(seedFile("1.2.3", executable))
		keepData()
		a := boot(seedFile("1.3.0", executable))
		Expect(failures(a)).To(BeEmpty())
		version, enabled := state(a)
		Expect(version).To(Equal("1.3.0"))
		Expect(enabled).To(BeTrue())
	})

	// A requirement refuses a person, never the server's own work on the
	// process.
	It("lets a required add-on be restarted, rolled back, upgraded and shut down", func() {
		require = true
		serving := func(a *Application, want string) {
			GinkgoHelper()
			_, err := a.AddonManager().Runtime(context.Background(), "fixture-distro")
			Expect(err).NotTo(HaveOccurred())
			version, enabled := state(a)
			Expect(version).To(Equal(want))
			Expect(enabled).To(BeTrue())
			_, err = a.AddonManager().Submit(context.Background(), localOwner, disableCommand())
			Expect(err).To(MatchError(ContainSubstring(addons.CauseRequiredByDeployment)))
		}
		serving(boot(seedFile("1.2.3", executable)), "1.2.3")
		serving(boot(seedFile("1.2.3", executable)), "1.2.3")
		a := boot(seedFile("1.3.0", []byte("not a program")))
		Expect(failures(a)).To(Equal([]string{"install_failed"}))
		serving(a, "1.2.3")
		keepData()
		a = boot(seedFile("1.4.0", executable))
		Expect(failures(a)).To(BeEmpty())
		serving(a, "1.4.0")
		// Close is what the shutdown of LocalAI runs to stop the processes.
		Expect(a.AddonManager().Close()).To(Succeed())
		_, err := a.AddonManager().Runtime(context.Background(), "fixture-distro")
		Expect(err).To(HaveOccurred())
	})

	It("restores a running required add-on, and starts it after a purge of data that needs recovery", func() {
		require = true
		a := boot(seedFile("1.2.3", executable))
		keepData()
		rec := a.AddonManager().DataRecovery()
		running := func(a *Application) error {
			_, err := a.AddonManager().Runtime(context.Background(), "fixture-distro")
			return err
		}
		backup, err := rec.Backup(context.Background(), "fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		Expect(running(a)).To(Succeed())
		Expect(rec.Restore(context.Background(), localOwner, backup.ID, nil)).To(Succeed())
		Expect(running(a)).To(Succeed())

		state := filepath.Join(root, "addons", "recovery", "fixture-distro", "state.json")
		Expect(os.WriteFile(state, []byte(`{"state":"needs-recovery"}`), 0o600)).To(Succeed())
		a = boot(seedFile("1.2.3", executable))
		Expect(running(a)).NotTo(Succeed())
		_, err = a.AddonManager().DataRecovery().Purge(context.Background(), localOwner, "fixture-distro", recovery.PurgeScope{Data: true}, "fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		Expect(running(a)).To(Succeed())
	})

	It("keeps a disabled add-on disabled across an upgrade with data", func() {
		a := boot(seedFile("1.2.3", executable))
		_, err := a.AddonManager().Submit(context.Background(), localOwner, disableCommand())
		Expect(err).NotTo(HaveOccurred())
		keepData()
		a = boot(seedFile("1.3.0", executable))
		Expect(failures(a)).To(BeEmpty())
		version, enabled := state(a)
		Expect(version).To(Equal("1.3.0"))
		Expect(enabled).To(BeFalse())
		_, err = a.AddonManager().Runtime(context.Background(), "fixture-distro")
		Expect(err).To(HaveOccurred())
	})
})

func disableCommand() addons.LifecycleCommand {
	return addons.LifecycleCommand{OperationID: "off", AddonID: "fixture-distro", Action: "disable"}
}

var localOwner = contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}
