// SPDX-License-Identifier: MIT
package application

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	oras "oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/registry/remote"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fakeCredentialOwner struct {
	pkg  hostops.Package
	off  bool
	sync func(map[string]managedcreds.Installed)
	// candidate is the generation of an upgrade that has not committed.
	candidate uint64
	// page is the setup page of the package, and setup what the host asks.
	page  string
	setup func() (setupstate.Status, bool)
}

func (o *fakeCredentialOwner) SetupPage(string) string { return o.page }
func (o *fakeCredentialOwner) SetSetupState(f func() (setupstate.Status, bool)) {
	o.setup = f
}

func (o *fakeCredentialOwner) CandidateGeneration(_ string, generation uint64) (string, string, bool) {
	return "u1", "disk:fixture-distro", o.candidate != 0 && generation == o.candidate
}

func (o *fakeCredentialOwner) CredentialPackage(string) (hostops.Package, bool) {
	return o.pkg, !o.off
}
func (o *fakeCredentialOwner) SetCredentialSync(f func(map[string]managedcreds.Installed)) {
	o.sync = f
}

// The whole way: the deployment names the host, the add-on sets the credential
// through a broker with the real authority, and the backend library behind it
// is listed with no restart.
var _ = Describe("registry credentials set by an add-on", func() {
	const id, password = "fixture-distro", "s3cret-value"
	var (
		a     *Application
		owner *fakeCredentialOwner
		logs  *syncBuffer
		data  string
		serve func(hostops.Package) func(op, args string) (int, string)
		// generation is the one of the process that serve starts.
		generation uint64
		lib        config.Gallery
	)

	BeforeEach(func() {
		logs = &syncBuffer{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), xlog.LogLevel("debug")))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		previous := credentials.Default()
		DeferCleanup(func() {
			credentials.SetDefault(previous)
			gallery.ForgetGalleryIndexes()
			gallery.ForgetGalleryFailures()
		})

		// A registry that asks for the password, published to without it.
		upstream := registry.New()
		open := httptest.NewServer(upstream)
		DeferCleanup(open.Close)
		publishBackendLibrary(strings.TrimPrefix(open.URL, "http://") + "/lib")
		closed := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if user, pass, ok := r.BasicAuth(); !ok || user != "box" || pass != password {
				w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			upstream.ServeHTTP(w, r)
		}))
		DeferCleanup(closed.Close)
		// registry.example is the TLS server above, for this spec only.
		original := http.DefaultTransport
		transport := original.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.TLSClientConfig = &tls.Config{RootCAs: closed.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, ServerName: "example.com", MinVersion: tls.VersionTLS12}
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == "registry.example:443" {
				addr = closed.Listener.Addr().String()
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		http.DefaultTransport = transport
		DeferCleanup(func() { http.DefaultTransport = original })

		data = realTempDir()
		for _, dir := range []string{"backends", "models"} {
			Expect(os.MkdirAll(filepath.Join(data, dir), 0700)).To(Succeed())
		}
		entry := config.AddonPreinstallEntry{ID: id, CredentialHosts: []string{"registry.example"},
			Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/addons:latest", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid"}}
		a = &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background(), DataPath: data,
			Addons:          config.AddonConfig{Enabled: true, InstanceID: "owner", OwnerID: "owner", Root: filepath.Join(data, "addons")},
			AddonHostOps:    map[string][]string{id: {"credentials."}},
			AddonPreinstall: config.AddonPreinstall{SchemaVersion: 1, Addons: []config.AddonPreinstallEntry{entry}}}}
		root := filepath.Join(data, "addons")
		Expect(os.MkdirAll(root, 0700)).To(Succeed())
		a.applicationConfig.AddonHostUIGrantsWithoutAuth = true
		a.openAddonHostGrants(root)
		DeferCleanup(func() { _ = a.addonGrants.store.Close() })

		l := entry.Library
		owner = &fakeCredentialOwner{pkg: hostops.Package{Library: packages.LibraryIdentity(l.ID, l.URL, l.Channel, l.Issuer, l.Identity), Key: "signer:a", CredentialHosts: "registry.example"}}
		a.openAddonCredentials(owner, nil)
		Expect(a.addonCredentials).NotTo(BeNil())

		generation = 1
		serve = func(pkg hostops.Package) func(string, string) (int, string) {
			broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
			Expect(a.registerAddonCredentialOps(broker)).To(Succeed())
			broker.SetCandidate(owner.CandidateGeneration)
			h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), pkg), generation, "inc")
			return func(op, args string) (int, string) {
				body, err := json.Marshal(contract.HostRequest{OperationID: "background", Op: op, Arguments: json.RawMessage(args)})
				Expect(err).NotTo(HaveOccurred())
				req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
				req.Header.Set(contract.HostCredentialHeader, "secret")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				out, err := io.ReadAll(rec.Result().Body)
				Expect(err).NotTo(HaveOccurred())
				Expect(string(out)).NotTo(ContainSubstring(password))
				return rec.Code, string(out)
			}
		}
		lib = config.Gallery{Name: "closed", URL: "oci://registry.example/lib:latest", Library: true}
	})

	list := func() ([]string, error) {
		state, err := system.GetSystemState(system.WithBackendPath(filepath.Join(data, "backends")), system.WithModelPath(filepath.Join(data, "models")))
		Expect(err).NotTo(HaveOccurred())
		found, _, err := gallery.AvailableBackendsUnfiltered([]config.Gallery{lib}, state)
		var names []string
		for _, b := range found {
			names = append(names, b.Name)
		}
		return names, err
	}
	set := `{"host":"registry.example","username":"box","password":"` + password + `"}`

	It("opens the backend library with no restart, and closes it on uninstall", func() {
		call := serve(owner.pkg)
		names, _ := list()
		Expect(names).To(BeEmpty())

		status, body := call("credentials.set", set)
		Expect(status).To(Equal(http.StatusOK), body)
		Eventually(list).Should(ContainElement("llama-cpp"))

		file := filepath.Join(data, addonCredentialsFile)
		info, err := os.Stat(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0600)))

		status, body = call("credentials.status", `{}`)
		Expect(status).To(Equal(http.StatusOK))
		Expect(body).To(ContainSubstring(`"present":true`))

		// Uninstall: the journal no longer holds the add-on.
		owner.sync(map[string]managedcreds.Installed{})
		_, found := credentials.Default().Match("https://registry.example/v2/")
		Expect(found).To(BeFalse())
		stored, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(stored)).NotTo(ContainSubstring(password))

		audit, err := os.ReadFile(filepath.Join(data, "addons", addonHostGrantsAudit))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(audit)).To(ContainSubstring("credentials-set"))
		Expect(string(audit)).NotTo(ContainSubstring(password))
		Expect(logs.String()).NotTo(ContainSubstring(password))
	})

	// The candidate of an upgrade starts before the commit and keeps running
	// after it, with another key.
	It("holds a candidate of an upgrade until the commit, and keeps the old rules until then", func() {
		old := owner.pkg
		old.Key = "signer:old"
		next := owner.pkg
		owner.pkg = old
		status, body := serve(old)("credentials.set", set)
		Expect(status).To(Equal(http.StatusOK), body)

		generation, owner.candidate = 2, 2
		call := serve(next)
		_, body = call("credentials.set", set)
		Expect(body).To(ContainSubstring(`"code":"not_committed"`))
		status, body = call("credentials.status", `{}`)
		Expect(status).To(Equal(http.StatusOK))
		Expect(body).To(ContainSubstring(`"present":false`))
		_, found := credentials.Default().Match("https://registry.example/v2/")
		Expect(found).To(BeTrue(), "the running package keeps its rule")
		Expect(os.ReadFile(filepath.Join(data, addonCredentialsFile))).To(ContainSubstring("signer:old"))

		owner.pkg, owner.candidate = next, 0
		owner.sync(map[string]managedcreds.Installed{id: {Key: next.Key, Enabled: true}})
		_, found = credentials.Default().Match("https://registry.example/v2/")
		Expect(found).To(BeFalse())
		status, body = call("credentials.set", set)
		Expect(status).To(Equal(http.StatusOK), body)
		Eventually(list).Should(ContainElement("llama-cpp"))
	})

	// A person approved the hosts of another signer; the approval counts only
	// once the upgrade completes.
	It("answers the retryable code to a candidate whose approval is still pending", func() {
		other := owner.pkg
		other.Library, other.Key = "another signer", "signer:b"
		Expect(a.addonGrants.Stage(context.Background(), addons.GrantStage{AddonID: id, Identity: "disk:fixture-distro", Generation: 2,
			OperationID: "u1", Action: "upgrade", Version: "2.0.0", Digest: "sha256:" + strings.Repeat("a", 64), SourceID: "fixture", Key: other.Key,
			Ops: []string{"credentials.delete", "credentials.set", "credentials.status"}, CredentialHosts: []string{"registry.example"},
			Actor: contract.Actor{UserID: "admin"}})).To(Succeed())

		_, body := serve(other)("credentials.set", set)
		Expect(body).To(ContainSubstring("unknown_op"), "the old process of that package gets nothing")
		generation, owner.candidate = 2, 2
		status, answered := serve(other)("credentials.set", set)
		Expect(status).To(Equal(http.StatusConflict), answered)
		Expect(answered).To(ContainSubstring(`"code":"not_committed"`))
	})

	It("shows the branding of a granted add-on after a restart and removes it on uninstall", func() {
		a.applicationConfig.DynamicConfigsDir = filepath.Join(data, "configuration")
		a.applicationConfig.AddonHostOps = map[string][]string{id: {"branding."}}
		floor := a.addonGrants.floor
		floor.Grants = a.applicationConfig.AddonHostOps
		a.addonGrants.floor = floor
		a.openAddonCredentials(owner, nil)
		owner.sync(map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}})
		broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		Expect(a.registerAddonInstanceOps(broker)).To(Succeed())
		h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), owner.pkg), 1, "inc")
		req := httptest.NewRequest(http.MethodPost, "/host", strings.NewReader(`{"operationId":"background","op":"branding.set","arguments":{"name":"Example Box"}}`))
		req.Header.Set(contract.HostCredentialHeader, "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(a.applicationConfig.EffectiveBranding().InstanceName).To(Equal("Example Box"))
		audit, err := os.ReadFile(filepath.Join(data, "addons", addonHostGrantsAudit))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(audit)).To(ContainSubstring("branding-set"))
		Expect(string(audit)).NotTo(ContainSubstring("Example Box"))

		// A restart reads the layer from disk.
		a.applicationConfig.BrandingLayer = nil
		a.openAddonCredentials(owner, nil)
		owner.sync(map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}})
		Expect(a.applicationConfig.EffectiveBranding().InstanceName).To(Equal("Example Box"))

		owner.off = true
		owner.sync(map[string]managedcreds.Installed{})
		Expect(a.applicationConfig.EffectiveBranding().InstanceName).To(BeEmpty())
		Expect(filepath.Join(a.applicationConfig.DynamicConfigsDir, "branding", "addon", "layer.json")).NotTo(BeAnExistingFile())
	})

	It("limits the accounts for a granted add-on, keeps it after a restart and removes it on uninstall", func() {
		DeferCleanup(func() { auth.SetUserLimitSource(nil) })
		a.applicationConfig.AddonHostOps = map[string][]string{id: {"users.limit."}}
		floor := a.addonGrants.floor
		floor.Grants = a.applicationConfig.AddonHostOps
		a.addonGrants.floor = floor
		a.openAddonCredentials(owner, nil)
		owner.sync(map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}})
		broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		Expect(a.registerAddonInstanceOps(broker)).To(Succeed())
		h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), owner.pkg), 1, "inc")
		call := func(op, args string) (int, string) {
			req := httptest.NewRequest(http.MethodPost, "/host", strings.NewReader(`{"operationId":"background","op":"`+op+`","arguments":`+args+`}`))
			req.Header.Set(contract.HostCredentialHeader, "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code, rec.Body.String()
		}
		Expect(auth.UserLimit()).To(BeZero())
		status, body := call("users.limit.set", `{"max":7}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(auth.UserLimit()).To(Equal(7))
		status, body = call("users.limit.status", `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"max":7`))
		audit, err := os.ReadFile(filepath.Join(data, "addons", addonHostGrantsAudit))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(audit)).To(ContainSubstring("user-limit-set"))

		// A restart reads the limit from disk.
		auth.SetUserLimitSource(nil)
		a.openAddonCredentials(owner, nil)
		owner.sync(map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}})
		Expect(auth.UserLimit()).To(Equal(7))

		owner.off = true
		owner.sync(map[string]managedcreds.Installed{})
		Expect(auth.UserLimit()).To(BeZero())
	})

	Describe("the setup page of an add-on", func() {
		installed := func() map[string]managedcreds.Installed {
			return map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}}
		}
		pending := func() bool {
			s, ok := owner.setup()
			Expect(ok).To(BeTrue())
			Expect(s.AddonID).To(Equal(id))
			Expect(s.Page).To(Equal("welcome"))
			return s.Pending
		}
		complete := func() (int, string) {
			broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
			Expect(a.registerAddonInstanceOps(broker)).To(Succeed())
			h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), owner.pkg), 1, "inc")
			req := httptest.NewRequest(http.MethodPost, "/host", strings.NewReader(`{"operationId":"background","op":"setup.complete","arguments":{}}`))
			req.Header.Set(contract.HostCredentialHeader, "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code, rec.Body.String()
		}
		BeforeEach(func() {
			owner.page = "welcome"
			a.addonGrants.floor.Grants = map[string][]string{id: {"setup."}}
			a.openAddonCredentials(owner, nil)
			owner.sync(installed())
		})

		It("is pending until the add-on says it is done, over a restart, and until it is uninstalled", func() {
			Expect(pending()).To(BeTrue())
			status, body := complete()
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(pending()).To(BeFalse())
			audit, err := os.ReadFile(filepath.Join(data, "addons", addonHostGrantsAudit))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(audit)).To(ContainSubstring("setup-complete"))

			a.openAddonCredentials(owner, nil)
			owner.sync(installed())
			Expect(pending()).To(BeFalse())

			owner.sync(map[string]managedcreds.Installed{})
			owner.sync(installed())
			Expect(pending()).To(BeTrue())
		})

		// A package that could never finish the setup must not hold the page,
		// or it would keep one that can from it.
		It("is not held by a package that may only ask for it again", func() {
			a.addonGrants.floor.Grants = map[string][]string{id: {"setup.reopen"}}
			a.hostAuthority, a.addonAuthorityOnce = nil, sync.Once{}
			owner.sync(installed())
			_, held := owner.setup()
			Expect(held).To(BeFalse())
			a.addonGrants.floor.Grants = map[string][]string{id: {"setup.complete"}}
			a.hostAuthority, a.addonAuthorityOnce = nil, sync.Once{}
			Expect(pending()).To(BeTrue())
		})

		It("keeps the state while the grants store cannot be used", func() {
			status, body := complete()
			Expect(status).To(Equal(http.StatusOK), body)
			file := filepath.Join(data, addonSetupFile)
			before, err := os.ReadFile(file)
			Expect(err).NotTo(HaveOccurred())
			Expect(a.addonGrants.store.Close()).To(Succeed())
			owner.sync(installed())
			a.AddonHostGrantsAfterChange([]string{id})
			Expect(os.ReadFile(file)).To(Equal(before))
		})

		It("forgets the state on a deny rule of a usable store, and holds nothing then", func() {
			status, body := complete()
			Expect(status).To(Equal(http.StatusOK), body)
			deny := map[string][]string{id: {"setup."}}
			_, err := a.addonGrants.store.Update(context.Background(), hostgrants.Patch{Deny: &deny}, a.addonGrants.store.View().Revision, "deny")
			Expect(err).NotTo(HaveOccurred())
			a.AddonHostGrantsAfterChange([]string{id})
			_, held := owner.setup()
			Expect(held).To(BeFalse())
			Expect(os.ReadFile(filepath.Join(data, addonSetupFile))).NotTo(ContainSubstring(id))
		})
	})

	Describe("the branding of an add-on and the grants store", func() {
		var layer string
		installed := func() map[string]managedcreds.Installed {
			return map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}}
		}
		BeforeEach(func() {
			a.applicationConfig.DynamicConfigsDir = filepath.Join(data, "configuration")
			a.addonGrants.floor.Grants = map[string][]string{id: {"branding."}}
			a.openAddonCredentials(owner, nil)
			owner.sync(installed())
			Expect(a.addonBranding.Set(id, owner.pkg.Key, brandlayer.Layer{Name: "Example Box"})).To(Succeed())
			layer = filepath.Join(a.applicationConfig.DynamicConfigsDir, "branding", "addon", "layer.json")
		})

		It("hides the layer and keeps the file while the store cannot be used", func() {
			Expect(a.addonGrants.store.Close()).To(Succeed())
			owner.sync(installed())
			a.AddonHostGrantsAfterChange([]string{id})
			Expect(a.applicationConfig.EffectiveBranding().InstanceName).To(BeEmpty())
			Expect(layer).To(BeAnExistingFile())
		})

		It("deletes the layer on a deny rule of a usable store", func() {
			deny := map[string][]string{id: {"branding."}}
			_, err := a.addonGrants.store.Update(context.Background(), hostgrants.Patch{Deny: &deny}, a.addonGrants.store.View().Revision, "deny")
			Expect(err).NotTo(HaveOccurred())
			a.AddonHostGrantsAfterChange([]string{id})
			Expect(layer).NotTo(BeAnExistingFile())
		})

		It("deletes the layer when no source grants it any more", func() {
			a.addonGrants.floor.Grants = map[string][]string{}
			a.hostAuthority, a.addonAuthorityOnce = nil, sync.Once{}
			owner.sync(installed())
			Expect(layer).NotTo(BeAnExistingFile())
		})
	})

	It("refuses a host the deployment did not name", func() {
		status, _ := serve(owner.pkg)("credentials.set", strings.Replace(set, "registry.example", "other.example", 1))
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("gives another package with the same ID nothing", func() {
		other := owner.pkg
		other.Library, other.Key = "another signer", "signer:b"
		status, _ := serve(other)("credentials.set", set)
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("stops using a credential once a deny rule covers the operation", func() {
		status, body := serve(owner.pkg)("credentials.set", set)
		Expect(status).To(Equal(http.StatusOK), body)
		deny := map[string][]string{id: {"credentials."}}
		_, err := a.addonGrants.store.Update(context.Background(), hostgrants.Patch{Deny: &deny}, a.addonGrants.store.View().Revision, "deny")
		Expect(err).NotTo(HaveOccurred())
		// The hook of every grant write, with no add-on manager to ask.
		a.AddonHostGrantsAfterChange([]string{id})
		_, found := credentials.Default().Match("https://registry.example/v2/")
		Expect(found).To(BeFalse())
	})

	// The runtime that serves the call still holds its package while the
	// uninstall or disable commits.
	It("refuses a set that lands after the add-on is gone", func() {
		call := serve(owner.pkg)
		owner.off = true
		owner.sync(map[string]managedcreds.Installed{})
		status, body := call("credentials.set", set)
		Expect(status).To(Equal(http.StatusForbidden), body)
		_, found := credentials.Default().Match("https://registry.example/v2/")
		Expect(found).To(BeFalse())
	})

	It("keeps no managed credentials on a frontend", func() {
		b := &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background(), DataPath: data,
			Addons: config.AddonConfig{Enabled: true, InstanceID: "frontend", OwnerID: "owner"}}}
		b.openAddonCredentials(&fakeCredentialOwner{}, nil)
		Expect(b.addonCredentials).To(BeNil())
		Expect(b.addonBranding).To(BeNil())
		Expect(b.addonSetup).To(BeNil())
		Expect(b.applicationConfig.BrandingLayer).To(BeNil())
	})

	It("starts with a damaged file and leaves it as it is", func() {
		file := filepath.Join(data, addonCredentialsFile)
		Expect(os.WriteFile(file, []byte("{{ not yaml"), 0600)).To(Succeed())
		a.openAddonCredentials(owner, nil)
		status, _ := serve(owner.pkg)("credentials.set", set)
		Expect(status).NotTo(Equal(http.StatusOK))
		Expect(os.ReadFile(file)).To(Equal([]byte("{{ not yaml")))
	})
})

// publishBackendLibrary pushes the shipped backend library to a registry.
func publishBackendLibrary(repository string) {
	GinkgoHelper()
	ctx := context.Background()
	index, err := os.ReadFile("../../gallery/backends/index.yaml")
	Expect(err).NotTo(HaveOccurred())

	store := memory.New()
	layer := content.NewDescriptorFromBytes("application/yaml", index)
	layer.Annotations = map[string]string{ocispec.AnnotationTitle: "index.yaml"}
	Expect(store.Push(ctx, layer, bytes.NewReader(index))).To(Succeed())
	manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "application/vnd.localai.gallery.v1",
		oras.PackManifestOptions{Layers: []ocispec.Descriptor{layer}})
	Expect(err).NotTo(HaveOccurred())
	Expect(store.Tag(ctx, manifest, "latest")).To(Succeed())
	repo, err := remote.NewRepository(repository)
	Expect(err).NotTo(HaveOccurred())
	repo.PlainHTTP = true
	_, err = oras.Copy(ctx, store, "latest", repo, "latest", oras.DefaultCopyOptions)
	Expect(err).NotTo(HaveOccurred())
}

// Every process that owns the add-ons opens the three stores, whatever the
// topology. A frontend opens none.
var _ = Describe("where an add-on owner keeps its stores", func() {
	const id, key = "fixture-distro", "fake-key-7d41c0"
	var (
		a     *Application
		owner *fakeCredentialOwner
		data  string
		root  string
	)

	// build makes an application of the given role over a new data folder.
	build := func(instance, ownerID string, dedicated, distributed, frontend bool) {
		data = realTempDir()
		root = filepath.Join(data, "addons")
		Expect(os.MkdirAll(root, 0700)).To(Succeed())
		entry := config.AddonPreinstallEntry{ID: id, CredentialHosts: []string{"registry.example"},
			Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/addons:latest", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid"}}
		c := &config.ApplicationConfig{Context: context.Background(), DataPath: data,
			AddonPreinstall:   config.AddonPreinstall{SchemaVersion: 1, Addons: []config.AddonPreinstallEntry{entry}},
			DynamicConfigsDir: filepath.Join(data, "configuration"),
			Addons: config.AddonConfig{Enabled: true, InstanceID: instance, OwnerID: ownerID, Root: root,
				DedicatedOwner: dedicated, Frontend: frontend},
			AddonHostOps:                 map[string][]string{id: {"credentials.", "branding.", "setup."}},
			AddonHostUIGrantsWithoutAuth: true}
		c.Distributed.Enabled = distributed
		a = &Application{applicationConfig: c}
		a.openAddonHostGrants(root)
		DeferCleanup(func() {
			if a.addonGrants != nil && a.addonGrants.store != nil {
				_ = a.addonGrants.store.Close()
			}
		})
		previous := credentials.Default()
		DeferCleanup(func() { credentials.SetDefault(previous) })
		l := entry.Library
		owner = &fakeCredentialOwner{page: "welcome", pkg: hostops.Package{Library: packages.LibraryIdentity(l.ID, l.URL, l.Channel, l.Issuer, l.Identity), Key: "signer:a", CredentialHosts: "registry.example"}}
	}
	installed := func() map[string]managedcreds.Installed {
		return map[string]managedcreds.Installed{id: {Key: owner.pkg.Key, Enabled: true}}
	}
	call := func(op, args string) (int, string) {
		broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		Expect(a.registerAddonCredentialOps(broker)).To(Succeed())
		Expect(a.registerAddonInstanceOps(broker)).To(Succeed())
		h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), owner.pkg), 1, "inc")
		body, err := json.Marshal(contract.HostRequest{OperationID: "background", Op: op, Arguments: json.RawMessage(args)})
		Expect(err).NotTo(HaveOccurred())
		req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
		req.Header.Set(contract.HostCredentialHeader, "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	writeAll := func() {
		status, body := call("credentials.set", `{"host":"registry.example","username":"box","password":"`+key+`"}`)
		ExpectWithOffset(1, status).To(Equal(http.StatusOK), "credentials.set %s", body)
		status, body = call("branding.set", `{"name":"Example Box"}`)
		ExpectWithOffset(1, status).To(Equal(http.StatusOK), "branding.set %s", body)
		status, body = call("setup.complete", `{}`)
		ExpectWithOffset(1, status).To(Equal(http.StatusOK), "setup.complete %s", body)
	}

	It("opens all three under the instance folder of a dedicated owner", func() {
		build("owner", "owner", true, false, false)
		a.openAddonCredentials(owner, nil)
		Expect(a.addonCredentials).NotTo(BeNil())
		Expect(a.addonBranding).NotTo(BeNil())
		Expect(a.addonSetup).NotTo(BeNil())
		owner.sync(installed())
		writeAll()

		instance := filepath.Join(root, "instance")
		info, err := os.Stat(filepath.Join(instance, "addon-credentials.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0600)))
		Expect(filepath.Join(instance, "addon-setup.json")).To(BeARegularFile())
		Expect(filepath.Join(instance, "branding", "layer.json")).To(BeARegularFile())
		// Nothing is written where a single node keeps them, and the owner
		// does not need a configuration folder.
		Expect(filepath.Join(data, addonCredentialsFile)).NotTo(BeAnExistingFile())
		Expect(filepath.Join(data, addonSetupFile)).NotTo(BeAnExistingFile())
		Expect(filepath.Join(data, "configuration")).NotTo(BeADirectory())
	})

	It("opens them at the old paths in a combined process of a distributed deployment", func() {
		build("owner", "owner", false, true, false)
		a.openAddonCredentials(owner, nil)
		owner.sync(installed())
		writeAll()
		Expect(filepath.Join(data, addonCredentialsFile)).To(BeARegularFile())
		Expect(filepath.Join(data, addonSetupFile)).To(BeARegularFile())
		Expect(filepath.Join(data, "configuration", "branding", "addon", "layer.json")).To(BeARegularFile())
		Expect(filepath.Join(root, "instance")).NotTo(BeADirectory())
	})

	It("opens nothing, and says so once, on a dedicated owner that has no root", func() {
		build("owner", "owner", true, false, false)
		a.applicationConfig.Addons.Root = ""
		logs := &syncBuffer{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), xlog.LogLevel("debug")))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		a.openAddonCredentials(owner, nil)
		Expect(a.addonCredentials).To(BeNil())
		Expect(a.addonBranding).To(BeNil())
		Expect(a.addonSetup).To(BeNil())
		Expect(strings.Count(logs.String(), "no add-on root")).To(Equal(1))
		Expect(filepath.Join(data, addonCredentialsFile)).NotTo(BeAnExistingFile())
		Expect(filepath.Join(data, "configuration")).NotTo(BeADirectory())
	})

	It("opens none on a frontend", func() {
		build("front-a", "owner", false, true, true)
		a.openAddonCredentials(owner, nil)
		Expect(a.addonCredentials).To(BeNil())
		Expect(a.addonBranding).To(BeNil())
		Expect(a.addonSetup).To(BeNil())
		Expect(owner.sync).To(BeNil())
		Expect(owner.setup).To(BeNil())
		Expect(a.applicationConfig.BrandingLayer).To(BeNil())
		entries, err := os.ReadDir(data)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range entries {
			Expect(e.Name()).To(Equal("addons"), "a frontend writes nothing but the grants store of this fixture")
		}
		Expect(filepath.Join(root, "instance")).NotTo(BeADirectory())
	})

	It("keeps the key in the credential file and in no other file", func() {
		build("owner", "owner", true, false, false)
		a.openAddonCredentials(owner, nil)
		owner.sync(installed())
		writeAll()
		holds := map[string]bool{}
		Expect(filepath.Walk(data, func(p string, i os.FileInfo, err error) error {
			if err != nil || !i.Mode().IsRegular() {
				return err
			}
			b, rerr := os.ReadFile(p)
			Expect(rerr).NotTo(HaveOccurred())
			if bytes.Contains(b, []byte(key)) {
				holds[p] = true
			}
			return nil
		})).To(Succeed())
		Expect(holds).To(Equal(map[string]bool{filepath.Join(root, "instance", "addon-credentials.yaml"): true}))
	})
})

// The setup page is told to administrators only, on a dedicated owner too.
// The deployment here has no account database, so the local owner is the
// administrator; the check is the one startAddons wires, which a dedicated
// owner must have.
var _ = Describe("the setup page of a dedicated owner", func() {
	It("goes to an administrator and to nobody else", func() {
		requireAddonRuntime()
		keys := filepath.Join(realTempDir(), "keys")
		Expect(gateway.GenerateCarrierKeys(keys, []string{"127.0.0.1"})).To(Succeed())
		l, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		port := l.Addr().(*net.TCPAddr).Port
		Expect(l.Close()).To(Succeed())
		transport, err := gateway.LoadCarrierConfig(keys, "owner", "https://127.0.0.1:"+strconv.Itoa(port))
		Expect(err).NotTo(HaveOccurred())

		data := realTempDir()
		ctx, cancel := context.WithCancel(context.Background())
		a := &Application{applicationConfig: &config.ApplicationConfig{Context: ctx, DataPath: data}}
		a.applicationConfig.Addons = config.AddonConfig{Enabled: true, DedicatedOwner: true,
			InstanceID: transport.InstanceID, OwnerID: gateway.OwnerIdentity, OwnerAddress: "https://127.0.0.1:" + strconv.Itoa(port),
			StorageID: "local", Root: filepath.Join(data, "addons"), ListenAddress: "127.0.0.1:" + strconv.Itoa(port),
			Transport: transport, OwnershipMode: auth.AddonModeLocalOwner,
			Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"}}
		Expect(a.startAddons()).To(Succeed())
		DeferCleanup(func() { cancel(); _ = a.Shutdown() })

		// The stores are open under the instance folder of the owner volume.
		Expect(a.addonSetup).NotTo(BeNil())
		Expect(a.addonCredentials).NotTo(BeNil())
		Expect(a.addonBranding).NotTo(BeNil())
		// No add-on is installed here, so name a holder of the page.
		a.addonManager.SetSetupState(func() (setupstate.Status, bool) {
			return setupstate.Status{AddonID: "fixture-distro", Page: "welcome", Pending: true}, true
		})
		admin := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}
		other := contract.Actor{UserID: "someone", CredentialID: "key:someone", Mode: auth.AddonModeNamedUser}
		Expect(a.addonManager.AppSetup(context.Background(), admin, nil)).NotTo(BeNil())
		Expect(a.addonManager.AppSetup(context.Background(), other, nil)).To(BeNil())
	})
})
