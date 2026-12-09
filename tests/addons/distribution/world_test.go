// SPDX-License-Identifier: MIT
//go:build linux

package distribution_test

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"debug/buildinfo"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/phayes/freeport"
	oras "oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	orasremote "oras.land/oras-go/v2/registry/remote"
)

// The suite runs the real local-ai binary and the real fixture add-on
// (fixture-distro, tests/addons/fixture/cmd in "distro" mode) against a
// registry that needs a key. Stand-ins, each the smallest that works:
//
//   - registry.example is an in-process OCI registry behind basic auth, served
//     over TLS with a test CA (SSL_CERT_FILE of the server). The server reaches
//     it through an HTTP proxy of the suite (HTTPS_PROXY), which refuses every
//     other host and, while the suite says the box is offline, this one too.
//   - Public Sigstore is replaced by a test authority. Seeds use it through the
//     preinstall file's trustedRoot, as in production. Library upgrades and
//     signed uploads verify against public Sigstore in production; the binary
//     is built with the tag localai_acceptance_trust, which reads the same
//     trusted root from LOCALAI_ACCEPTANCE_TRUSTED_ROOT instead.
//   - The backend that needs the key is an image with a run.sh that does nothing.
//   - The setup page is driven through the request its page sends (the add-on
//     read tool setup-key), not a browser.
//
// Environment:
//
//	LOCALAI_DISTRIBUTION_BINARY  a local-ai built with -tags auth,localai_acceptance_trust; built when unset
//	LOCALAI_DISTRIBUTION_WORK    scratch directory; a temporary one when unset

const (
	addonID       = "fixture-distro"
	registryHost  = "registry.example"
	registryUser  = "instance-1"
	registryKey   = "acceptance-key-6f1d2c"
	signer        = "release@ci.example"
	issuer        = "https://issuer.example"
	libraryID     = "fixture"
	libraryURL    = "oci://" + registryHost + "/libraries/fixture:latest"
	backendName   = "keyed-cpu"
	galleryName   = "keyed"
	brand         = "Fixture Distribution"
	adminPassword = "correct-horse-battery"
)

// The host operations the fixture may ask for. All are optional, so a
// package runs with none of them and the specs can see each one arrive.
var privilegedOps = []string{"system.info", "credentials.set", "credentials.status", "backends.install", "backends.status", "branding.set", "setup.complete", "setup.reopen"}

type world struct {
	root, work, bin, fixture string
	authority                *signing.Authority
	trustPath, caPath        string
	keyPath                  string
	registry                 *testRegistry
	proxy                    *testProxy
	// server
	cmd      *exec.Cmd
	base     string
	dataDir  string
	backends string
	logPath  string
	args     []string
	env      []string
}

var w world

func repoRoot() string {
	dir, err := os.Getwd()
	Expect(err).NotTo(HaveOccurred())
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		Expect(parent).NotTo(Equal(dir), "go.mod not found")
		dir = parent
	}
}

func run(dir string, env []string, name string, args ...string) {
	GinkgoHelper()
	cmd := exec.Command(name, args...) // #nosec G204 -- the suite builds the programs it tests
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), "%s %s\n%s", name, strings.Join(args, " "), out)
}

func setupWorld() {
	w.root = repoRoot()
	w.work = os.Getenv("LOCALAI_DISTRIBUTION_WORK")
	if w.work == "" {
		w.work = GinkgoT().TempDir()
		DeferCleanup(func() { forceRemove(w.work) })
	}
	Expect(os.MkdirAll(w.work, 0o755)).To(Succeed())
	w.bin = os.Getenv("LOCALAI_DISTRIBUTION_BINARY")
	if w.bin == "" {
		w.bin = filepath.Join(w.work, "local-ai")
		run(w.root, nil, "go", "build", "-tags", "auth,nosqlite,purego_utp,localai_acceptance_trust", "-o", w.bin, "./cmd/local-ai")
	}
	Expect(checkBinaryTags(w.bin)).To(Succeed())
	w.fixture = filepath.Join(w.work, "fixture")
	run(w.root, []string{"CGO_ENABLED=0"}, "go", "build", "-o", w.fixture, "./tests/addons/fixture/cmd")

	var err error
	w.authority, err = signing.New()
	Expect(err).NotTo(HaveOccurred())
	w.trustPath = filepath.Join(w.work, "trusted_root.json")
	Expect(bundles.WriteTrust(w.trustPath, w.authority)).To(Succeed())
	w.keyPath = filepath.Join(w.work, "etc", "registry.key")
	Expect(os.MkdirAll(filepath.Dir(w.keyPath), 0o700)).To(Succeed())

	w.registry = startRegistry()
	w.proxy = startProxy(w.registry.public)
	publishBackend()
}

// ---- the registry that needs a key ----------------------------------------

type testRegistry struct {
	upstream   http.Handler
	public     string // the TLS listener the proxy reaches
	admin      string // a plain loopback listener the suite pushes to
	gallery    []byte
	authorized atomic.Int64
	refused    atomic.Int64
}

func startRegistry() *testRegistry {
	GinkgoHelper()
	r := &testRegistry{upstream: registry.New()}
	caPEM, cert := testCertificate(registryHost)
	w.caPath = filepath.Join(w.work, "ca.pem")
	Expect(os.WriteFile(w.caPath, caPEM, 0o600)).To(Succeed())
	public := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		user, pass, ok := req.BasicAuth()
		if !ok || user != registryUser || pass != registryKey {
			r.refused.Add(1)
			rw.Header().Set("WWW-Authenticate", `Basic realm="`+registryHost+`"`)
			http.Error(rw, `{"errors":[{"code":"UNAUTHORIZED"}]}`, http.StatusUnauthorized)
			return
		}
		r.authorized.Add(1)
		if req.URL.Path == "/galleries/backends.yaml" {
			_, _ = rw.Write(r.gallery)
			return
		}
		r.upstream.ServeHTTP(rw, req)
	}))
	public.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	public.StartTLS()
	DeferCleanup(public.Close)
	r.public = public.Listener.Addr().String()
	admin := httptest.NewServer(r.upstream)
	DeferCleanup(admin.Close)
	r.admin = strings.TrimPrefix(admin.URL, "http://")
	return r
}

// testCertificate makes a CA and a server certificate for host.
func testCertificate(host string) ([]byte, tls.Certificate) {
	GinkgoHelper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "acceptance CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caKey.Public(), caKey)
	Expect(err).NotTo(HaveOccurred())
	ca, err := x509.ParseCertificate(caDER)
	Expect(err).NotTo(HaveOccurred())
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, key.Public(), caKey)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// ref names a repository of the registry as the suite pushes to it.
func (r *testRegistry) ref(repo string) string { return r.admin + "/" + repo }

// publishBackend pushes the backend image and the gallery that lists it.
func publishBackend() {
	GinkgoHelper()
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	script := []byte("#!/bin/sh\n# a stand-in backend of the acceptance suite\nexit 0\n")
	Expect(tw.WriteHeader(&tar.Header{Name: "run.sh", Mode: 0o755, Size: int64(len(script))})).To(Succeed())
	_, err := tw.Write(script)
	Expect(err).NotTo(HaveOccurred())
	Expect(tw.Close()).To(Succeed())
	data := archive.Bytes()
	layer, err := tarball.LayerFromReader(bytes.NewReader(data))
	Expect(err).NotTo(HaveOccurred())
	img, err := mutate.AppendLayers(empty.Image, layer)
	Expect(err).NotTo(HaveOccurred())
	cf, err := img.ConfigFile()
	Expect(err).NotTo(HaveOccurred())
	cf.OS, cf.Architecture = "linux", "amd64"
	img, err = mutate.ConfigFile(img, cf)
	Expect(err).NotTo(HaveOccurred())
	ref, err := name.ParseReference(w.registry.ref("backends/" + backendName + ":1.0.0"))
	Expect(err).NotTo(HaveOccurred())
	Expect(remote.Write(ref, img)).To(Succeed())
	w.registry.gallery = []byte(fmt.Sprintf("- name: %s\n  description: A backend of the registry that needs a key.\n  uri: oci://%s/backends/%s:1.0.0\n", backendName, registryHost, backendName))
}

// ---- the proxy: the only way out of the server -----------------------------

type testProxy struct {
	addr    string
	online  atomic.Bool
	tunnels atomic.Int64
	mu      sync.Mutex
	refused []string
}

func startProxy(registryAddr string) *testProxy {
	GinkgoHelper()
	p := &testProxy{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		target := req.Host
		if req.Method != http.MethodConnect {
			target = req.URL.Host
		}
		if req.Method != http.MethodConnect || target != registryHost+":443" || !p.online.Load() {
			p.mu.Lock()
			p.refused = append(p.refused, target)
			p.mu.Unlock()
			http.Error(rw, "refused by the acceptance proxy", http.StatusForbidden)
			return
		}
		upstream, err := net.Dial("tcp", registryAddr)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		p.tunnels.Add(1)
		rw.WriteHeader(http.StatusOK)
		conn, buf, err := rw.(http.Hijacker).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		go func() {
			_, _ = io.Copy(upstream, buf)
			_ = upstream.Close()
		}()
		go func() {
			_, _ = io.Copy(conn, upstream)
			_ = conn.Close()
		}()
	}))
	DeferCleanup(srv.Close)
	p.addr = srv.URL
	return p
}

func (p *testProxy) refusedHosts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.refused...)
}

// ---- packages ---------------------------------------------------------------

// packageFiles are the files of a fixture-distro release.
func packageFiles(version string, withSetup bool) map[string][]byte {
	return packageFilesFor(version, withSetup, false)
}

// packageFilesFor are the files of a release. With split the add-on also
// declares models.install, which an owner of a split deployment refuses, and it
// sets its look and logo when it takes the key, not at each start, so a test
// sees the look change at activation.
func packageFilesFor(version string, withSetup, split bool) map[string][]byte {
	GinkgoHelper()
	optional := privilegedOps
	if split {
		optional = append(slices.Clone(privilegedOps), "models.install")
	}
	program, err := os.ReadFile(w.fixture)
	Expect(err).NotTo(HaveOccurred())
	schema := func(props map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	}
	caps := map[string]any{
		"service": true,
		"tools":   []string{"host", "setup-key"},
		"toolDefinitions": []any{
			map[string]any{"name": "host", "description": "Send one host operation.", "kind": "read",
				"inputSchema": schema(map[string]any{"op": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}, "op")},
			map[string]any{"name": "setup-key", "description": "Store the registry key.", "kind": "read",
				"inputSchema": schema(map[string]any{"key": map[string]any{"type": "string"}}, "key")},
		},
		"hostOperations":  map[string]any{"optional": optional},
		"credentialHosts": []string{registryHost},
	}
	if withSetup {
		caps["ui"] = map[string]any{"entry": "ui.js", "sdk": map[string]any{"min": 1, "max": 2}, "pages": []string{"setup"}, "setup": "setup"}
	}
	manifest := map[string]any{"schemaVersion": 1, "id": addonID, "version": version, "executable": "bin/fixture", "os": "linux", "arch": "amd64",
		"host": map[string]any{"min": 1, "max": 2}, "api": map[string]any{"min": 2, "max": 2}, "protocol": map[string]any{"min": 1, "max": 1},
		"dataFormat": map[string]any{"min": 1, "max": 2}, "featureLevel": 18, "capabilities": caps}
	raw, err := json.Marshal(manifest)
	Expect(err).NotTo(HaveOccurred())
	config, err := json.Marshal(map[string]any{"mode": "distro", "distro": map[string]any{
		"keyFile": w.keyPath, "registry": registryHost, "username": registryUser, "backend": backendFor(split), "brand": brand, "brandOnKey": split, "logo": split}})
	Expect(err).NotTo(HaveOccurred())
	files := map[string][]byte{"manifest.json": raw, "bin/fixture": program, "fixture.json": config}
	if withSetup {
		files["ui.js"] = []byte("export function createAddon() { return { Component: () => null, dispose() {} } }\n")
	}
	return files
}

// signedBundle writes a signed bundle of a fixture-distro release.
func signedBundle(version string) string {
	GinkgoHelper()
	p := filepath.Join(w.work, "bundles", addonID+"-"+version+".bundle.zip")
	Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
	Expect(bundles.Write(context.Background(), p, bundles.Bundle{Authority: w.authority, Signer: signer, Issuer: issuer,
		AddonID: addonID, Version: version, Library: bundle.Library{ID: libraryID, URL: libraryURL},
		Files: packageFiles(version, true)})).To(Succeed())
	return p
}

// backendFor is the backend the add-on installs with the key. A split
// deployment cannot install backends, and the add-on is not granted the
// operation there, so it asks for none.
func backendFor(split bool) string {
	if split {
		return ""
	}
	return galleryName + "@" + backendName
}

// signedSplitBundle writes a signed bundle of the release that a split
// deployment installs.
func signedSplitBundle(version string) string {
	GinkgoHelper()
	p := filepath.Join(w.work, "bundles", addonID+"-"+version+".split.bundle.zip")
	Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
	Expect(bundles.Write(context.Background(), p, bundles.Bundle{Authority: w.authority, Signer: signer, Issuer: issuer,
		AddonID: addonID, Version: version, Library: bundle.Library{ID: libraryID, URL: libraryURL},
		Files: packageFilesFor(version, true, true)})).To(Succeed())
	return p
}

// unsignedZip writes an add-on zip of a fixture-distro release.
func unsignedZip(version string) string {
	GinkgoHelper()
	var entries []zipformat.Entry
	for n, data := range packageFiles(version, true) {
		entries = append(entries, zipformat.Entry{Name: n, Data: data, Exec: n == "bin/fixture"})
	}
	p := filepath.Join(w.work, "bundles", zipformat.FileName(addonID, version, "linux", "amd64"))
	Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
	f, err := os.Create(p) // #nosec G304 -- the suite's own scratch directory
	Expect(err).NotTo(HaveOccurred())
	Expect(zipformat.Write(f, addonID, version, "linux", "amd64", "bin/fixture", entries)).To(Succeed())
	Expect(f.Close()).To(Succeed())
	return p
}

// sign publishes a Sigstore bundle for the artifact at ref, as a referrer.
func sign(ref name.Reference) {
	GinkgoHelper()
	desc, err := remote.Head(ref)
	Expect(err).NotTo(HaveOccurred())
	digest := desc.Digest.String()
	blob, err := w.authority.Bundle(digest[7:], signer, issuer)
	Expect(err).NotTo(HaveOccurred())
	bundleType := types.MediaType("application/vnd.dev.sigstore.bundle.v0.3+json")
	img, err := mutate.AppendLayers(empty.Image, static.NewLayer(blob, bundleType))
	Expect(err).NotTo(HaveOccurred())
	Expect(remote.Write(ref.Context().Tag("signature-"+digest[7:19]), img)).To(Succeed())
	hash, err := img.Digest()
	Expect(err).NotTo(HaveOccurred())
	size, err := img.Size()
	Expect(err).NotTo(HaveOccurred())
	index := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Digest: hash, Size: size, MediaType: types.DockerManifestSchema2, ArtifactType: string(bundleType)}})
	Expect(remote.WriteIndex(ref.Context().Tag(strings.Replace(digest, ":", "-", 1)), index)).To(Succeed())
}

// publishLibrary pushes a signed release of fixture-distro and a signed
// library index that lists it.
func publishLibrary(version string) string {
	GinkgoHelper()
	img, err := bundles.Image(packageFiles(version, true))
	Expect(err).NotTo(HaveOccurred())
	ref, err := name.ParseReference(w.registry.ref("addons/" + addonID + ":" + version))
	Expect(err).NotTo(HaveOccurred())
	Expect(remote.Write(ref, img)).To(Succeed())
	sign(ref)
	digest, err := img.Digest()
	Expect(err).NotTo(HaveOccurred())

	var index bytes.Buffer
	Expect(catalog.WriteIndex(&index, []catalog.Release{{ID: addonID, Name: "Fixture distribution", Version: version, OS: "linux", Arch: "amd64",
		Artifact: "oci://" + registryHost + "/addons/" + addonID, Digest: digest.String()}})).To(Succeed())
	ctx := context.Background()
	store := memory.New()
	body := index.Bytes()
	desc := content.NewDescriptorFromBytes("application/yaml", body)
	desc.Annotations = map[string]string{ocispec.AnnotationTitle: "index.yaml"}
	Expect(store.Push(ctx, desc, bytes.NewReader(body))).To(Succeed())
	manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, catalog.LibraryArtifactType, oras.PackManifestOptions{Layers: []ocispec.Descriptor{desc}})
	Expect(err).NotTo(HaveOccurred())
	Expect(store.Tag(ctx, manifest, "latest")).To(Succeed())
	repo, err := orasremote.NewRepository(w.registry.ref("libraries/fixture"))
	Expect(err).NotTo(HaveOccurred())
	repo.PlainHTTP = true
	_, err = oras.Copy(ctx, store, "latest", repo, "latest", oras.DefaultCopyOptions)
	Expect(err).NotTo(HaveOccurred())
	libRef, err := name.ParseReference(w.registry.ref("libraries/fixture:latest"))
	Expect(err).NotTo(HaveOccurred())
	sign(libRef)
	return digest.String()
}

// ---- the server -------------------------------------------------------------

type serverOptions struct {
	preinstall bool
	uiLocked   bool
	// seed replaces the seed bundle of the preinstall file.
	seed string
}

func writeJSON(p string, v any) {
	GinkgoHelper()
	raw, err := json.Marshal(v)
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(p, raw, 0o600)).To(Succeed())
}

// startServer starts local-ai on a fresh data directory, as an image would.
func startServer(name string, o serverOptions) {
	GinkgoHelper()
	dir := filepath.Join(w.work, name)
	forceRemove(dir)
	w.dataDir = filepath.Join(dir, "data")
	w.backends = filepath.Join(dir, "backends")
	models := filepath.Join(dir, "models")
	Expect(os.MkdirAll(filepath.Join(w.dataDir, "addons"), 0o700)).To(Succeed())
	for _, d := range []string{models, w.backends} {
		Expect(os.MkdirAll(d, 0o755)).To(Succeed())
	}
	port, err := freeport.GetFreePort()
	Expect(err).NotTo(HaveOccurred())
	w.base = fmt.Sprintf("http://127.0.0.1:%d", port)
	// The deployment reads its backends from its own gallery: a build that
	// reads the official backend library ignores LOCALAI_BACKEND_GALLERIES.
	args := []string{"run", "--address", fmt.Sprintf("127.0.0.1:%d", port), "--models-path", models, "--data-path", w.dataDir, "--backends-path", w.backends,
		"--localai-config-dir", filepath.Join(filepath.Dir(w.dataDir), "configuration"),
		"--addons-backend-library=false"}
	if o.preinstall {
		etc := filepath.Join(dir, "etc")
		Expect(os.MkdirAll(etc, 0o700)).To(Succeed())
		writeJSON(filepath.Join(etc, "host-policy.json"), map[string]any{"schemaVersion": 1,
			"grants": map[string][]string{addonID: {"system.", "credentials.", "backends.", "branding.", "setup."}}})
		seed := o.seed
		if seed == "" {
			seed = signedBundle("1.0.0")
		}
		writeJSON(filepath.Join(etc, "preinstall.json"), map[string]any{"schemaVersion": 1, "trustedRoot": w.trustPath,
			"addons": []any{map[string]any{"id": addonID, "bundle": seed, "required": true, "credentialHosts": []string{registryHost},
				"library": map[string]any{"id": libraryID, "url": libraryURL, "channel": "", "issuer": issuer, "identity": signer}}}})
		args = append(args, "--addon-preinstall", filepath.Join(etc, "preinstall.json"), "--addon-host-policy", filepath.Join(etc, "host-policy.json"))
	}
	if o.uiLocked {
		args = append(args, "--addon-host-ui-grants=false")
	}
	gallery, err := json.Marshal([]map[string]string{{"name": galleryName, "url": "https://" + registryHost + "/galleries/backends.yaml"}})
	Expect(err).NotTo(HaveOccurred())
	env := cleanEnv("LOCALAI_AUTH=true", "LOCALAI_AUTH_DATABASE_URL="+filepath.Join(dir, "auth.db"),
		"LOCALAI_BACKEND_GALLERIES="+string(gallery), "LOCALAI_GALLERIES=[]",
		"HTTPS_PROXY="+w.proxy.addr, "HTTP_PROXY="+w.proxy.addr, "NO_PROXY=", "SSL_CERT_FILE="+w.caPath,
		"LOCALAI_ACCEPTANCE_TRUSTED_ROOT="+w.trustPath, "HOME="+filepath.Join(dir, "home"))
	w.args, w.env = args, env
	w.logPath = filepath.Join(dir, "server.log")
	launch()
	DeferCleanup(stopServer)
}

// restartServer stops the server and starts it again on the same data, as a
// reboot of the machine does.
func restartServer() {
	GinkgoHelper()
	stopServer()
	launch()
}

func launch() {
	GinkgoHelper()
	w.cmd = exec.Command(w.bin, w.args...) // #nosec G204 -- the binary under test
	w.cmd.Env = w.env
	// Nothing the server writes to a relative path lands in the tree.
	w.cmd.Dir = filepath.Dir(w.dataDir)
	logFile, err := os.OpenFile(w.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the suite's own scratch directory
	Expect(err).NotTo(HaveOccurred())
	w.cmd.Stdout, w.cmd.Stderr = logFile, logFile
	Expect(w.cmd.Start()).To(Succeed())
	Eventually(func() error {
		resp, err := http.Get(w.base + "/api/features") // #nosec G107 -- loopback server under test
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		return nil
	}, 180*time.Second, 500*time.Millisecond).Should(Succeed(), "the server did not start; see %s", w.logPath)
}

func cleanEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "API_KEY" || k == "OPENAI_API_KEY" || k == "LOCALAI_API_KEY":
		case strings.HasSuffix(strings.ToUpper(k), "_PROXY"):
		case k == "SSL_CERT_FILE" || k == "SSL_CERT_DIR" || k == "HOME":
		default:
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}

func stopServer() {
	if w.cmd == nil || w.cmd.Process == nil {
		return
	}
	_ = w.cmd.Process.Signal(os.Interrupt)
	done := make(chan struct{})
	go func() { _ = w.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		_ = w.cmd.Process.Kill()
		<-done
	}
	w.cmd = nil
}

func serverAlive() bool {
	return w.cmd != nil && w.cmd.Process != nil && w.cmd.Process.Signal(syscall.Signal(0)) == nil
}

func serverLog() string {
	raw, _ := os.ReadFile(w.logPath)
	return string(raw)
}

// addonData is the data folder of the add-on, where the fixture notes what it did.
func addonData() string { return filepath.Join(w.dataDir, "addons", "data", addonID) }

func distroNotes() string {
	raw, _ := os.ReadFile(filepath.Join(addonData(), "fixture.distro"))
	return string(raw)
}

func backendInstalled() bool {
	_, err := os.Stat(filepath.Join(w.backends, backendName, "run.sh"))
	return err == nil
}

// ---- clients ----------------------------------------------------------------

type client struct {
	http  *http.Client
	token string
	// base is the server the client talks to; empty is the single server w.
	base string
}

func (c *client) url() string {
	if c.base != "" {
		return c.base
	}
	return w.base
}

type reply struct {
	Status int
	Body   []byte
}

func (r reply) JSON() map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(r.Body, &out)
	return out
}

func (r reply) String() string { return fmt.Sprintf("[%d] %s", r.Status, r.Body) }

func (r reply) ErrType() string {
	e, _ := r.JSON()["error"].(map[string]any)
	s, _ := e["type"].(string)
	return s
}

var ids atomic.Int64

func opID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano()%1_000_000, ids.Add(1))
}

func anonymous() *client { return &client{http: &http.Client{Timeout: 60 * time.Second}} }

// anonymousAt is a client with no account, of the server at base.
func anonymousAt(base string) *client {
	return &client{http: &http.Client{Timeout: 60 * time.Second}, base: base}
}

func (c *client) send(req *http.Request, headers map[string]string) reply {
	GinkgoHelper()
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Origin", c.url())
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return reply{Status: resp.StatusCode, Body: raw}
}

func (c *client) do(method, path string, body any, headers map[string]string) reply {
	GinkgoHelper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.url()+path, rd)
	Expect(err).NotTo(HaveOccurred())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.send(req, headers)
}

func (c *client) get(path string) reply { return c.do("GET", path, nil, nil) }

// human is a request of the person's own browser session.
func (c *client) human(method, path string, body any, confirm string) reply {
	GinkgoHelper()
	return c.do(method, path, body, map[string]string{"X-LocalAI-Confirm": confirm})
}

// newSession creates the account (the first one is the administrator) and
// signs in. signIn signs in to an account that exists.
func newSession(user string) *client {
	GinkgoHelper()
	c := signIn(user, "/api/auth/register")
	return c
}

func signIn(user string, path ...string) *client {
	GinkgoHelper()
	return signInAt("", user, path...)
}

// signInAt signs in to the server at base; empty is the single server w.
func signInAt(base, user string, path ...string) *client {
	GinkgoHelper()
	jar, _ := cookiejar.New(nil)
	c := &client{http: &http.Client{Jar: jar, Timeout: 120 * time.Second}, base: base}
	route := "/api/auth/login"
	if len(path) > 0 {
		route = path[0]
	}
	r := c.do("POST", route, map[string]string{"email": user + "@acceptance.test", "password": adminPassword, "name": user}, nil)
	Expect(r.Status).To(BeNumerically("<", 300), r.String())
	return c
}

func (c *client) apiKey() *client {
	GinkgoHelper()
	r := c.do("POST", "/api/auth/api-keys", map[string]string{"name": "acceptance"}, nil)
	Expect(r.Status).To(BeNumerically("<", 300), r.String())
	tok, _ := r.JSON()["key"].(string)
	Expect(tok).NotTo(BeEmpty(), r.String())
	return &client{http: &http.Client{Timeout: 60 * time.Second}, token: tok, base: c.base}
}

func (c *client) dispatch(generation uint64, action string, args map[string]any) reply {
	GinkgoHelper()
	if args == nil {
		args = map[string]any{}
	}
	return c.do("POST", "/api/addons/dispatch", map[string]any{"operationId": opID("op"), "addonId": addonID, "generation": generation, "action": action, "arguments": args}, nil)
}

// installed is the installed view of fixture-distro, or nil.
func (c *client) installed() map[string]any {
	GinkgoHelper()
	r := c.do("POST", "/api/addons/dispatch", map[string]any{"operationId": opID("list"), "addonId": addonID, "generation": 0, "action": "addons-installed", "arguments": map[string]any{}}, nil)
	Expect(r.Status).To(Equal(200), r.String())
	p, _ := r.JSON()["payload"].(map[string]any)
	list, _ := p["addons"].([]any)
	for _, a := range list {
		if m := a.(map[string]any); m["id"] == addonID {
			return m
		}
	}
	return nil
}

func (c *client) state() string {
	if a := c.installed(); a != nil {
		s, _ := a["state"].(string)
		return s
	}
	return "absent"
}

func (c *client) generation() uint64 {
	GinkgoHelper()
	a := c.installed()
	Expect(a).NotTo(BeNil())
	g, _ := a["generation"].(float64)
	return uint64(g)
}

// enable turns the installed add-on on, as the second half of the dialog's
// "Install and turn on" does. The install itself leaves it off.
func (c *client) enable() {
	GinkgoHelper()
	Eventually(func() string {
		if a := c.installed(); a != nil {
			s, _ := a["state"].(string)
			return s
		}
		return "absent"
	}, 90*time.Second, 500*time.Millisecond).ShouldNot(Equal("absent"))
	r := c.dispatch(c.generation(), "enable", nil)
	Expect(r.Status).To(Equal(200), r.String())
}

// tool calls a read tool of the fixture, as its page does.
func (c *client) tool(args map[string]any) reply {
	GinkgoHelper()
	return c.dispatch(c.generation(), "read", args)
}

// hostOp makes the fixture send one host operation and returns the host's answer.
func (c *client) hostOp(op string) map[string]any {
	GinkgoHelper()
	return c.hostOpWith(op, map[string]any{})
}

func (c *client) hostOpWith(op string, arguments map[string]any) map[string]any {
	GinkgoHelper()
	r := c.tool(map[string]any{"tool": "host", "op": op, "arguments": arguments})
	Expect(r.Status).To(Equal(200), r.String())
	p, _ := r.JSON()["payload"].(map[string]any)
	return p
}

func hostErrorCode(answer map[string]any) string {
	e, _ := answer["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// setup is the setup page that the apps list tells an administrator of.
func (c *client) setup() map[string]any {
	GinkgoHelper()
	r := c.get("/api/addons/apps")
	Expect(r.Status).To(Equal(200), r.String())
	s, _ := r.JSON()["setup"].(map[string]any)
	return s
}

// upload stages a file for Install from file.
func (c *client) upload(path string) reply {
	GinkgoHelper()
	raw, err := os.ReadFile(path) // #nosec G304 -- the suite's own scratch directory
	Expect(err).NotTo(HaveOccurred())
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filepath.Base(path))
	Expect(err).NotTo(HaveOccurred())
	_, err = part.Write(raw)
	Expect(err).NotTo(HaveOccurred())
	Expect(mw.Close()).To(Succeed())
	req, err := http.NewRequest("POST", c.url()+"/api/addons/files", &body)
	Expect(err).NotTo(HaveOccurred())
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return c.send(req, nil)
}

// preview is the host access step of the install dialog for a staged file.
func (c *client) preview(fileID string) map[string]any {
	GinkgoHelper()
	r := c.do("POST", "/api/addons/host-grants/preview", map[string]any{"sourceId": "local-file", "addonId": addonID, "version": fileID}, nil)
	Expect(r.Status).To(Equal(200), r.String())
	return r.JSON()
}

// approveInstall confirms the install dialog with the operations ticked.
// An installed add-on is upgraded, as the dialog does.
func (c *client) approveInstall(fileID string, preview map[string]any, ops []string, acknowledge bool) reply {
	GinkgoHelper()
	op := opID("install")
	action := "install"
	if installed, _ := preview["installed"].(bool); installed {
		action = "upgrade"
	}
	rev, _ := preview["revision"].(float64)
	approve := map[string]any{"digest": preview["digest"], "ops": ops, "revision": uint64(rev), "nonce": preview["nonce"]}
	if acknowledge {
		approve["acknowledgeUnsigned"] = true
	}
	return c.human("POST", "/api/addons/host-grants/install", map[string]any{"operationId": op, "action": action, "sourceId": "local-file",
		"addonId": addonID, "version": fileID, "approve": approve}, addonID+"@"+preview["digest"].(string))
}

// ---- files ------------------------------------------------------------------

// forceRemove deletes a directory, including the read-only trees of an
// unpacked add-on package.
func forceRemove(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// logLines returns the lines of the server log that hold s.
func logLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(serverLog()))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.Contains(sc.Text(), s) {
			out = append(out, sc.Text())
		}
	}
	return out
}

// filesHolding lists the files under dir whose content holds s.
func filesHolding(dir, s string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p) // #nosec G304 -- the suite's own scratch directory
		if err == nil && bytes.Contains(raw, []byte(s)) {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// checkBinaryTags refuses a server binary without the build tags the suite
// needs, before any spec fails for a reason that does not say so.
func checkBinaryTags(bin string) error {
	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		return fmt.Errorf("LOCALAI_DISTRIBUTION_BINARY %s is not a Go binary: %w", bin, err)
	}
	var tags []string
	for _, s := range info.Settings {
		if s.Key == "-tags" {
			tags = strings.Split(s.Value, ",")
		}
	}
	for _, need := range []string{"auth", "localai_acceptance_trust"} {
		if !slices.Contains(tags, need) {
			return fmt.Errorf("the server binary %s was built without the tag %s (tags: %q); build it with -tags auth,nosqlite,purego_utp,localai_acceptance_trust or leave LOCALAI_DISTRIBUTION_BINARY unset", bin, need, tags)
		}
	}
	return nil
}
