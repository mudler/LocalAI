// SPDX-License-Identifier: MIT
package preinstall_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	addonID    = "fixture-distro"
	signer     = "builder@example.invalid"
	other      = "other@example.invalid"
	issuer     = "https://issuer.invalid"
	libraryURL = "oci://registry.example/lib:latest"
)

var ctx = context.Background()
var admin = contract.Actor{UserID: "admin", CredentialID: "key", Mode: "named-user"}

type fakePolicy struct{ export func() }

func (fakePolicy) Mode() string                                 { return "named-user" }
func (fakePolicy) Hold(context.Context, string) (func(), error) { return func() {}, nil }
func (p fakePolicy) Export(context.Context, string) (recovery.PolicyExport, error) {
	p.export()
	return recovery.PolicyExport{}, nil
}
func (fakePolicy) Restore(context.Context, string, recovery.PolicyExport, recovery.RestoreOptions) (recovery.RestoreReport, error) {
	return recovery.RestoreReport{}, nil
}
func (fakePolicy) LostWrites(context.Context, string, time.Time) (int, error) { return 0, nil }
func (fakePolicy) Forget(context.Context, string) (int, error)                { return 0, nil }

// denying adds deny rules over an authority.
type denying struct {
	hostops.Authority
	ops []string
}

func (d denying) Allows(id, op string) (bool, hostops.Reason) {
	if slices.Contains(d.ops, op) {
		return false, hostops.ReasonDeniedByPolicyFile
	}
	return d.Authority.Allows(id, op)
}

// grantStore is a store of UI grants that would grant everything: blanket
// approval on and first-install defaults on. It records what it is asked.
type grantStore struct{ staged []addons.GrantStage }

func (g *grantStore) Stage(_ context.Context, s addons.GrantStage) error {
	g.staged = append(g.staged, s)
	return nil
}
func (g *grantStore) StageInstallDefaults(ctx context.Context, s addons.GrantStage, _ packages.PackageReceipt) error {
	return g.Stage(ctx, s)
}
func (*grantStore) Abort(context.Context, string) error                                   { return nil }
func (*grantStore) Remove(context.Context, string, bool) error                            { return nil }
func (*grantStore) Reconcile(context.Context, map[string]string, func(string) bool) error { return nil }
func (*grantStore) InstallDefaultsEnabled() bool                                          { return true }
func (*grantStore) Blanket(_ context.Context, q addons.BlanketQuery) ([]string, string) {
	return append(slices.Clone(q.Required), q.Optional...), "blanket:any@rev1"
}

// rig is one host that can be restarted: dir holds all its durable state.
type rig struct {
	revoked   string
	dir       string
	installer *packages.Installer
	authority *signing.Authority
	trust     string
	grants    map[string][]string
	deny      []string
	store     addons.GrantStore
	locked    bool
	// exporting runs while a backup is written.
	exporting func()
	manager   *addons.Manager
	recovery  *recovery.Recovery
	// deployment is the preinstall file the next start reads.
	deployment config.AddonPreinstall
	sources    *catalog.Sources
}

// seed describes one bundle file.
type seed struct {
	publisherRepo                              string
	sources                                    []map[string]any
	id, version, signer, library, url, channel string
	dataMax                                    int
	regex, repository, issuer                  string
	required                                   []string
	optional                                   []string
}

func writableAgain(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
}

func newRig() *rig {
	GinkgoHelper()
	r := &rig{dir: GinkgoT().TempDir(), grants: map[string][]string{}}
	DeferCleanup(writableAgain, r.dir)
	var err error
	r.authority, err = signing.New()
	Expect(err).NotTo(HaveOccurred())
	r.trust = filepath.Join(r.dir, "trusted_root.json")
	Expect(bundles.WriteTrust(r.trust, r.authority)).To(Succeed())
	r.start()
	DeferCleanup(func() { Expect(r.manager.Close()).To(Succeed()) })
	return r
}

// start opens the owner as a server start does, without add-on processes.
func (r *rig) start() {
	GinkgoHelper()
	check := func(_ context.Context, a contract.Actor) error {
		if r.revoked != "" && r.revoked == a.CredentialID {
			return addons.ErrForbidden
		}
		return nil
	}
	ownerRoot := filepath.Join(r.dir, "owner")
	Expect(os.MkdirAll(ownerRoot, 0o700)).To(Succeed())
	var err error
	r.sources, err = catalog.NewSources(filepath.Join(ownerRoot, "sources.json"), check, catalog.CredentialResolver{})
	Expect(err).NotTo(HaveOccurred())
	cat := catalog.Catalog{Sources: r.sources, TargetOS: "linux", TargetArch: "amd64"}
	r.installer = &packages.Installer{Root: filepath.Join(ownerRoot, "packages"), Catalog: cat, Host: contract.HostCompatibility{FeatureLevel: contract.HostFeatureLevel, Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"},
		SignatureTrust: r.authority}
	cfg := addons.OwnerConfig{InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "disk", Root: ownerRoot}
	r.manager, err = addons.NewManager(ctx, cfg, cat, r.installer, check)
	Expect(err).NotTo(HaveOccurred())
	r.manager.SetHostOps(r.grants)
	r.manager.SetAuthority(denying{hostops.NewStaticAuthority(r.grants), r.deny})
	r.manager.SetGrantStore(r.store)
	if r.locked {
		r.manager.LockHostGrants()
	}
	rec, err := recovery.New(recovery.Config{Root: ownerRoot, Host: r.manager.RecoveryHost(), Policy: fakePolicy{export: func() {
		if r.exporting != nil {
			r.exporting()
		}
	}}, Admin: check})
	Expect(err).NotTo(HaveOccurred())
	r.manager.SetRecovery(rec)
	r.recovery = rec
	r.manager.SetRequired(preinstall.Required(r.deployment))
	Expect(r.manager.Reconcile(ctx)).To(Succeed())
}

func (r *rig) restart() {
	GinkgoHelper()
	Expect(r.manager.Close()).To(Succeed())
	r.start()
}

// bundleFile exports a signed bundle of the fixture add-on.
func (r *rig) bundleFile(s seed) string {
	GinkgoHelper()
	if s.id == "" {
		s.id = addonID
	}
	if s.signer == "" {
		s.signer = signer
	}
	if s.library == "" {
		s.library, s.url = "fixture", libraryURL
	}
	if s.issuer == "" {
		s.issuer = issuer
	}
	if s.dataMax == 0 {
		s.dataMax = 2
	}
	caps := map[string]any{"service": true}
	if len(s.required)+len(s.optional) > 0 {
		caps["hostOperations"] = map[string]any{"required": s.required, "optional": s.optional}
	}
	one := map[string]int{"min": 1, "max": 1}
	doc := map[string]any{"schemaVersion": 1, "id": s.id, "version": s.version, "executable": "bin/sample", "os": "linux", "arch": "amd64",
		"host": map[string]int{"min": 1, "max": 2}, "api": map[string]uint64{"min": contract.HostAPIVersion, "max": contract.HostAPIVersion}, "protocol": one,
		"dataFormat": map[string]int{"min": 1, "max": s.dataMax}, "capabilities": caps}
	if s.sources != nil {
		doc["librarySources"] = s.sources
		doc["featureLevel"] = 23
	}
	manifest, err := json.Marshal(doc)
	Expect(err).NotTo(HaveOccurred())
	p := filepath.Join(GinkgoT().TempDir(), "seed.zip")
	fixture := bundles.Bundle{Authority: r.authority, Signer: s.signer, Issuer: s.issuer, IdentityRegex: s.regex, SourceRepository: s.repository, AddonID: s.id, Version: s.version,
		Library: bundle.Library{ID: s.library, URL: s.url, Channel: s.channel},
		Files:   map[string][]byte{"manifest.json": manifest, "bin/sample": []byte("binary " + s.version)}}
	if s.publisherRepo != "" {
		Expect(bundles.WritePublisherPair(ctx, p, p+".unbound", s.publisherRepo, fixture)).To(Succeed())
	} else {
		Expect(bundles.Write(ctx, p, fixture)).To(Succeed())
	}
	return p
}

// file is a preinstall file with one entry per bundle, signed for by who.
func (r *rig) file(path, who string) config.AddonPreinstall {
	if who == "" {
		who = signer
	}
	return config.AddonPreinstall{SchemaVersion: 1, TrustedRoot: r.trust, Addons: []config.AddonPreinstallEntry{{
		ID: addonID, Bundle: path,
		Library: config.AddonPreinstallLibrary{ID: "fixture", URL: libraryURL, Issuer: issuer, Identity: who},
	}}}
}

func (r *rig) status() addons.Status {
	GinkgoHelper()
	s, err := r.manager.Status(ctx, addonID)
	Expect(err).NotTo(HaveOccurred())
	return s
}

func (r *rig) version() string {
	GinkgoHelper()
	s := r.status()
	for _, g := range s.Generations {
		if g.Number == s.Generation {
			return g.Receipt.Manifest.Version
		}
	}
	return ""
}

func (r *rig) keepData() {
	GinkgoHelper()
	dir := filepath.Join(r.dir, "owner", "data", addonID)
	Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "kept"), []byte("data"), 0o600)).To(Succeed())
}

func (r *rig) command(op, action string) {
	GinkgoHelper()
	_, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: op, AddonID: addonID, Action: action})
	Expect(err).NotTo(HaveOccurred())
}

func (r *rig) removeLibrary() {
	GinkgoHelper()
	Expect(r.sources.Save(ctx, admin, catalog.Source{ID: "fixture", Removed: true})).To(Succeed())
}
