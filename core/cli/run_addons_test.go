// SPDX-License-Identifier: MIT
package cli

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"github.com/alecthomas/kong"
	cliContext "github.com/mudler/LocalAI/core/cli/context"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// realPath resolves the links of a temporary folder: on macOS it lies behind
// the /var link, and the add-on root is always the resolved path.
func realPath(dir string) string {
	resolved, err := filepath.EvalSymlinks(dir)
	Expect(err).NotTo(HaveOccurred())
	return resolved
}

var _ = Describe("Add-on owner flags", Serial, func() {
	parse := func(args ...string) (*RunCMD, error) {
		command := struct {
			cliContext.Context `embed:""`
			Run                RunCMD `cmd:"" default:"withargs"`
		}{}
		p, err := kong.New(&command, kong.Vars{"backendssystempath": "/var/lib/local-ai/backends",
			"basepath":             kong.ExpandPath("."),
			"generatedcontentpath": DefaultGeneratedContentPath(),
			"uploadpath":           DefaultUploadPath(),
			"galleries":            config.DefaultGalleriesJSON,
			"backends":             config.DefaultBackendGalleriesJSON,
		})
		if err != nil {
			return &command.Run, err
		}
		_, err = p.Parse(args)
		return &command.Run, err
	}
	BeforeEach(func() {
		for _, key := range []string{"LOCALAI_ADDONS_ENABLED", "LOCALAI_ADDONS_OWNERSHIP_MODE", "LOCALAI_ADDONS_OFFICIAL_LIBRARY", "LOCALAI_ADDONS_ROLE", "LOCALAI_ADDONS_OWNER_ADDRESS", "LOCALAI_ADDONS_OWNER_LISTEN", "LOCALAI_ADDONS_CARRIER_DIR"} {
			value, present := os.LookupEnv(key)
			DeferCleanup(func() {
				if present {
					Expect(os.Setenv(key, value)).To(Succeed())
				} else {
					Expect(os.Unsetenv(key)).To(Succeed())
				}
			})
			Expect(os.Unsetenv(key)).To(Succeed())
		}
	})

	It("turns the owner on by default, in named-user mode when authentication is on", func() {
		r, err := parse()
		Expect(err).NotTo(HaveOccurred())
		Expect(r.AddonsEnabled).To(BeTrue())
		Expect(r.AddonsOwnershipMode).To(BeEmpty())
		Expect(r.AddonsOfficialLibrary).To(BeTrue())
		// The pilot backend library is a default source too.
		Expect(r.AddonsBackendLibrary).To(BeTrue())
		dir := GinkgoT().TempDir()
		c, err := addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, dir, true, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Enabled).To(BeTrue())
		Expect(c.InstanceID).To(Equal(c.OwnerID))
		Expect(c.OwnershipMode).To(Equal("named-user"))
		Expect(c.SharedStorage).To(BeFalse())
		Expect(c.StorageID).To(Equal("local"))
		Expect(c.Root).To(Equal(filepath.Join(realPath(dir), "addons")))
		Expect(c.Transport).NotTo(BeNil())
		Expect(c.ListenAddress).NotTo(BeEmpty())
		Expect(c.OwnerAddress).To(Equal("https://" + c.ListenAddress))
		Expect(c.Transport.OwnerAddress).To(Equal(c.OwnerAddress))
	})

	It("defaults to local-owner when authentication is off", func() {
		r, err := parse()
		Expect(err).NotTo(HaveOccurred())
		c, err := addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, GinkgoT().TempDir(), false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Enabled).To(BeTrue())
		Expect(c.OwnershipMode).To(Equal("local-owner"))
	})

	// docker --user with a data volume of another owner: the start must go on
	// without add-ons instead of stopping on the add-on folder.
	It("turns add-ons off when the add-on folder cannot be written", func() {
		if runtime.GOOS == "windows" {
			Skip("Windows ignores the read-only mode of a folder")
		}
		if os.Getuid() == 0 {
			Skip("root writes a read-only folder; this needs an unprivileged user")
		}
		data := GinkgoT().TempDir()
		Expect(os.Chmod(data, 0o555)).To(Succeed())
		DeferCleanup(func() { _ = os.Chmod(data, 0o755) })
		r, err := parse()
		Expect(err).NotTo(HaveOccurred())
		c, err := addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, data, false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		// Marked apart from the operator turning add-ons off: a preinstall
		// file must not stop this start.
		Expect(c).To(Equal(config.AddonConfig{Unwritable: true}))
		_, err = os.Stat(filepath.Join(data, "addons"))
		Expect(os.IsNotExist(err)).To(BeTrue())
	})

	It("lets an explicit named-user win over the auth-off default", func() {
		r, err := parse("--addons-ownership-mode=named-user")
		Expect(err).NotTo(HaveOccurred())
		c, err := addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, GinkgoT().TempDir(), false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c).To(Equal(config.AddonConfig{}))
	})

	It("reads the ownership mode and the official library from the environment", func() {
		Expect(os.Setenv("LOCALAI_ADDONS_OWNERSHIP_MODE", "named-user")).To(Succeed())
		Expect(os.Setenv("LOCALAI_ADDONS_OFFICIAL_LIBRARY", "false")).To(Succeed())
		r, err := parse()
		Expect(err).NotTo(HaveOccurred())
		Expect(r.AddonsOwnershipMode).To(Equal("named-user"))
		Expect(r.AddonsOfficialLibrary).To(BeFalse())
	})

	It("turns the owner off completely with --addons-enabled=false", func() {
		r, err := parse("--addons-enabled=false")
		Expect(err).NotTo(HaveOccurred())
		Expect(r.AddonsEnabled).To(BeFalse())
		c, err := addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, GinkgoT().TempDir(), true, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c).To(Equal(config.AddonConfig{}))
		Expect(c.Transport).To(BeNil())
	})

	It("turns the owner off from the environment", func() {
		Expect(os.Setenv("LOCALAI_ADDONS_ENABLED", "false")).To(Succeed())
		r, err := parse()
		Expect(err).NotTo(HaveOccurred())
		Expect(r.AddonsEnabled).To(BeFalse())
	})

	It("refuses an unknown ownership mode", func() {
		r, err := parse("--addons-ownership-mode=everyone")
		Expect(err).NotTo(HaveOccurred())
		_, err = addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, GinkgoT().TempDir(), true, addonRoleFlags{})
		Expect(err).To(MatchError(ContainSubstring("--addons-ownership-mode")))
	})

	It("accepts local-owner without authentication", func() {
		c, err := addonConfigFor(true, "local-owner", GinkgoT().TempDir(), false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Enabled).To(BeTrue())
		Expect(c.OwnershipMode).To(Equal("local-owner"))
	})

	It("resolves a link above the data folder, so the owner can start", func() {
		if runtime.GOOS == "windows" {
			Skip("symbolic links need extra rights on Windows")
		}
		// Fedora Atomic desktops (Silverblue, Kinoite, Bazzite) link /home to
		// /var/home. The owner refuses a link anywhere in its root, so a root
		// that kept the link stopped the server at start.
		base := realPath(GinkgoT().TempDir())
		Expect(os.MkdirAll(filepath.Join(base, "var", "home", "user"), 0o755)).To(Succeed())
		Expect(os.Symlink(filepath.Join("var", "home"), filepath.Join(base, "home"))).To(Succeed())
		data := filepath.Join(base, "home", "user", ".localai", "data")

		c, err := addonConfigFor(true, "local-owner", data, false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Enabled).To(BeTrue())
		Expect(c.Root).To(Equal(filepath.Join(base, "var", "home", "user", ".localai", "data", "addons")))
	})

	It("keeps named-user off, without failing, when authentication is off", func() {
		c, err := addonConfigFor(true, "named-user", GinkgoT().TempDir(), false, addonRoleFlags{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Enabled).To(BeFalse())
	})
	Context("roles", func() {
		const ownerAddress = "https://owner.example:8443"
		var keys string
		BeforeEach(func() {
			keys = filepath.Join(GinkgoT().TempDir(), "keys")
			Expect(gateway.GenerateCarrierKeys(keys, []string{"owner.example"})).To(Succeed())
		})
		resolve := func(dataPath string, args ...string) (config.AddonConfig, error) {
			r, err := parse(args...)
			Expect(err).NotTo(HaveOccurred())
			return addonConfigFor(r.AddonsEnabled, r.AddonsOwnershipMode, dataPath, true, addonRoleFlags{Role: r.AddonsRole, OwnerAddress: r.AddonsOwnerAddress, OwnerListen: r.AddonsOwnerListen, CarrierDir: r.AddonsCarrierDir})
		}

		It("defaults to the combined role", func() {
			r, err := parse()
			Expect(err).NotTo(HaveOccurred())
			Expect(r.AddonsRole).To(Equal("combined"))
			Expect(r.AddonsOwnerAddress).To(BeEmpty())
			Expect(r.AddonsCarrierDir).To(BeEmpty())
		})

		It("keeps the combined output of a single node", func() {
			dir := GinkgoT().TempDir()
			explicit, err := resolve(dir, "--addons-role=combined")
			Expect(err).NotTo(HaveOccurred())
			plain, err := addonConfigFor(true, "", dir, true, addonRoleFlags{})
			Expect(err).NotTo(HaveOccurred())
			// The carrier keys are made fresh at every call; the rest is equal.
			Expect(explicit.Transport).NotTo(BeNil())
			explicit.Transport, plain.Transport = nil, nil
			Expect(explicit).To(Equal(plain))
			Expect(plain.InstanceID).To(Equal("local"))
			Expect(plain.OwnerID).To(Equal("local"))
			Expect(plain.Root).To(Equal(filepath.Join(realPath(dir), "addons")))
			Expect(plain.OwnerAddress).To(Equal("https://" + plain.ListenAddress))
		})

		It("gives the owner role its own root, identity and listen address", func() {
			dir := GinkgoT().TempDir()
			c, err := resolve(dir, "--addons-role=owner", "--addons-owner-address="+ownerAddress, "--addons-carrier-dir="+keys)
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Enabled).To(BeTrue())
			Expect(c.InstanceID).To(Equal("local"))
			Expect(c.OwnerID).To(Equal("local"))
			Expect(c.OwnerAddress).To(Equal(ownerAddress))
			Expect(c.Root).To(Equal(filepath.Join(realPath(dir), "addons")))
			Expect(c.ListenAddress).To(Equal(":8443"))
			Expect(c.StorageID).To(Equal("local"))
			Expect(c.Transport).NotTo(BeNil())
			Expect(c.Transport.InstanceID).To(Equal(c.InstanceID))
			Expect(c.Transport.OwnerAddress).To(Equal(ownerAddress))
			Expect(c.Transport.VerificationKeys).To(HaveKey("frontend"))
		})

		It("builds no carrier for a frontend with add-ons off, whatever the role flags say", func() {
			c, err := resolve(GinkgoT().TempDir(), "--addons-enabled=false", "--addons-role=frontend")
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Enabled).To(BeFalse())
			Expect(c.Transport).To(BeNil())
			Expect(c).To(Equal(config.AddonConfig{}))
			// A set flag is ignored, and a key directory that does not exist is
			// never read.
			c, err = resolve(GinkgoT().TempDir(), "--addons-enabled=false", "--addons-role=frontend", "--addons-owner-address="+ownerAddress, "--addons-carrier-dir=/does/not/exist")
			Expect(err).NotTo(HaveOccurred())
			Expect(c).To(Equal(config.AddonConfig{}))
		})

		It("lets the owner listen on another address", func() {
			c, err := resolve(GinkgoT().TempDir(), "--addons-role=owner", "--addons-owner-address="+ownerAddress, "--addons-carrier-dir="+keys, "--addons-owner-listen=127.0.0.1:9443")
			Expect(err).NotTo(HaveOccurred())
			Expect(c.ListenAddress).To(Equal("127.0.0.1:9443"))
		})

		It("gives the frontend role no listener and creates no addons directory", func() {
			dir := GinkgoT().TempDir()
			c, err := resolve(dir, "--addons-role=frontend", "--addons-owner-address="+ownerAddress, "--addons-carrier-dir="+keys)
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Enabled).To(BeTrue())
			Expect(c.InstanceID).To(Equal("frontend"))
			Expect(c.OwnerID).To(Equal("local"))
			Expect(c.OwnerAddress).To(Equal(ownerAddress))
			// A frontend has no state root.
			Expect(c.Root).To(BeEmpty())
			Expect(c.ListenAddress).To(BeEmpty())
			Expect(c.Transport).NotTo(BeNil())
			Expect(c.Transport.SigningKey).NotTo(BeEmpty())
			Expect(filepath.Join(dir, "addons")).NotTo(BeADirectory())
			entries, err := os.ReadDir(dir)
			Expect(err).NotTo(HaveOccurred())
			Expect(entries).To(BeEmpty())
		})

		It("reads the role flags from the environment", func() {
			Expect(os.Setenv("LOCALAI_ADDONS_ROLE", "frontend")).To(Succeed())
			Expect(os.Setenv("LOCALAI_ADDONS_OWNER_ADDRESS", ownerAddress)).To(Succeed())
			Expect(os.Setenv("LOCALAI_ADDONS_CARRIER_DIR", keys)).To(Succeed())
			c, err := resolve(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			Expect(c.InstanceID).To(Equal("frontend"))
		})

		DescribeTable("refuses a bad role setup and names the flag",
			func(flag string, args ...string) {
				_, err := resolve(GinkgoT().TempDir(), args...)
				Expect(err).To(MatchError(ContainSubstring(flag)))
			},
			Entry("unknown role", "--addons-role", "--addons-role=worker"),
			Entry("owner without an address", "--addons-owner-address", "--addons-role=owner", "--addons-carrier-dir=/keys"),
			Entry("owner without a key directory", "--addons-carrier-dir", "--addons-role=owner", "--addons-owner-address="+ownerAddress),
			Entry("frontend without an address", "--addons-owner-address", "--addons-role=frontend", "--addons-carrier-dir=/keys"),
			Entry("frontend without a key directory", "--addons-carrier-dir", "--addons-role=frontend", "--addons-owner-address="+ownerAddress),
			Entry("combined with an address", "--addons-owner-address", "--addons-owner-address="+ownerAddress),
			Entry("combined with a key directory", "--addons-carrier-dir", "--addons-carrier-dir=/keys"),
			Entry("an address that is not https", "--addons-owner-address", "--addons-role=frontend", "--addons-owner-address=http://owner.example:8443", "--addons-carrier-dir=/keys"),
			Entry("an address with a path", "--addons-owner-address", "--addons-role=frontend", "--addons-owner-address=https://owner.example:8443/addons", "--addons-carrier-dir=/keys"),
			Entry("an address without a port", "--addons-owner-address", "--addons-role=owner", "--addons-owner-address=https://owner.example", "--addons-carrier-dir=/keys"),
		)

		It("names the key directory when it holds no key set", func() {
			_, err := resolve(GinkgoT().TempDir(), "--addons-role=frontend", "--addons-owner-address="+ownerAddress, "--addons-carrier-dir="+GinkgoT().TempDir())
			Expect(err).To(MatchError(ContainSubstring("--addons-carrier-dir")))
		})

		It("ignores the role when add-ons are off", func() {
			c, err := resolve(GinkgoT().TempDir(), "--addons-enabled=false", "--addons-role=worker")
			Expect(err).NotTo(HaveOccurred())
			Expect(c).To(Equal(config.AddonConfig{}))
		})
	})
})

var _ = Describe("oci:// add-on library without credentials", Serial, func() {
	const warning = "a private registry needs a credentials file rule (in <data-path>/credentials.yaml or the file LOCALAI_CREDENTIALS_FILE names) or a docker login"
	var (
		logs *bytes.Buffer
		dir  string
	)
	add := func(src catalog.Source) {
		GinkgoHelper()
		store, err := library.Open(dir, false, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(store.AddUser(src)).To(Succeed())
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		logs = &bytes.Buffer{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, nil), "debug"))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger("info", "text")) })
		previous := credentials.SetDefault(nil)
		DeferCleanup(func() { credentials.SetDefault(previous) })
	})

	It("warns once when an enabled oci:// add-on source exists", func() {
		add(catalog.Source{ID: "one", Name: "one", URL: "oci://registry.example/fixture-addon/library:1", Enabled: true})
		add(catalog.Source{ID: "two", Name: "two", URL: "oci://registry.example/other/library:1", Enabled: true})
		warnOCISourcesWithoutCredentials(dir, false, false)
		Expect(bytes.Count(logs.Bytes(), []byte(warning))).To(Equal(1))
	})

	It("warns for an oci:// address written in upper case", func() {
		add(catalog.Source{ID: "upper", Name: "upper", URL: "OCI://registry.example/fixture-addon/library:1", Enabled: true})
		warnOCISourcesWithoutCredentials(dir, false, false)
		Expect(bytes.Count(logs.Bytes(), []byte(warning))).To(Equal(1))
	})

	It("stays quiet when a credentials file was loaded", func() {
		add(catalog.Source{ID: "one", Name: "one", URL: "oci://registry.example/fixture-addon/library:1", Enabled: true})
		store, err := credentials.Parse([]byte("[]\n"), os.LookupEnv)
		Expect(err).NotTo(HaveOccurred())
		credentials.SetDefault(store)
		warnOCISourcesWithoutCredentials(dir, false, false)
		Expect(logs.String()).NotTo(ContainSubstring(warning))
	})

	It("stays quiet for a disabled source and for an https source", func() {
		add(catalog.Source{ID: "off", Name: "off", URL: "oci://registry.example/fixture-addon/library:1", Enabled: false})
		add(catalog.Source{ID: "web", Name: "web", URL: "https://registry.example/index.yaml", Enabled: true})
		warnOCISourcesWithoutCredentials(dir, false, false)
		Expect(logs.String()).NotTo(ContainSubstring(warning))
	})
})
