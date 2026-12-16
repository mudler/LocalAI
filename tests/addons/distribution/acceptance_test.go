// SPDX-License-Identifier: MIT
//go:build linux

package distribution_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Each Describe is one line of the Acceptance section of the design: an image
// with a preinstall file, a host policy and a seed package, against a
// registry that needs a key.

var _ = Describe("an image with a preinstall file and no key file", Ordered, func() {
	var (
		admin                    *client
		tunnels, registryAnswers int64
	)

	BeforeAll(func() {
		w.proxy.online.Store(false)
		Expect(os.RemoveAll(w.keyPath)).To(Succeed())
		// Other servers of the suite may have used the registry before.
		tunnels, registryAnswers = w.proxy.tunnels.Load(), w.registry.authorized.Load()+w.registry.refused.Load()
		startServer("image", serverOptions{preinstall: true})
		admin = newSession("admin")
	})

	It("boots with no network to the branded sign-in and the setup page", func() {
		// The sign-in page is the UI and the branding it reads before anyone
		// signs in.
		Eventually(func() any {
			return anonymous().get("/api/branding").JSON()["instance_name"]
		}, 60*time.Second, 500*time.Millisecond).Should(Equal(brand), "fixture: %s", distroNotes())
		page := anonymous().get("/")
		Expect(page.Status).To(Equal(200))
		Expect(string(page.Body)).To(ContainSubstring(`id="root"`))
		// The binary of the suite trusts a test authority, and says so.
		Expect(serverLog()).To(ContainSubstring("TEST BUILD: signatures are verified against a test trusted root"))

		a := admin.installed()
		Expect(a).NotTo(BeNil())
		Expect(a["state"]).To(Equal("running"), "%v", a)
		Expect(a["version"]).To(Equal("1.0.0"))
		Expect(a["required"]).To(BeTrue())
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(And(
			HaveKeyWithValue("addonId", addonID), HaveKeyWithValue("pending", true), HaveKeyWithValue("available", true)))

		// Nothing left the machine: the registry was never reached, and the
		// server did try it, through the proxy, which refused.
		Expect(w.proxy.tunnels.Load()).To(Equal(tunnels))
		Expect(w.registry.authorized.Load() + w.registry.refused.Load()).To(Equal(registryAnswers))
		Expect(w.proxy.refusedHosts()).To(ContainElement(registryHost + ":443"))
		GinkgoWriter.Printf("hosts the server tried while offline: %v\n", w.proxy.refusedHosts())
		Expect(backendInstalled()).To(BeFalse())

		// And there is no other way out: the server and the add-on run in the
		// network namespace of the suite, which has only a loopback interface.
		ours, err := os.Readlink("/proc/self/ns/net")
		Expect(err).NotTo(HaveOccurred())
		Expect(ours).NotTo(Equal(os.Getenv(outerNetnsEnv)))
		raw, err := os.ReadFile(filepath.Join(addonData(), "fixture.pid"))
		Expect(err).NotTo(HaveOccurred())
		for _, pid := range []string{strconv.Itoa(w.cmd.Process.Pid), strings.TrimSpace(string(raw))} {
			ns, err := os.Readlink("/proc/" + pid + "/ns/net")
			Expect(err).NotTo(HaveOccurred())
			Expect(ns).To(Equal(ours), "process %s", pid)
		}
		interfaces, err := net.Interfaces()
		Expect(err).NotTo(HaveOccurred())
		Expect(interfaces).To(HaveLen(1))
		Expect(interfaces[0].Name).To(Equal("lo"))
		_, err = net.DialTimeout("tcp", "192.0.2.1:443", 5*time.Second)
		Expect(err).To(MatchError(ContainSubstring("network is unreachable")))
	})

	It("installs the backend from the key typed in the setup page, with no restart", func() {
		w.proxy.online.Store(true)
		pid := w.cmd.Process.Pid
		authorized := w.registry.authorized.Load()
		r := admin.tool(map[string]any{"tool": "setup-key", "key": registryKey})
		Expect(r.Status).To(Equal(200), r.String())
		Expect(r.JSON()["payload"]).To(HaveKeyWithValue("outcome", "configured"), "%s\nfixture: %s", r, distroNotes())
		Eventually(backendInstalled, 120*time.Second, time.Second).Should(BeTrue(), "fixture: %s", distroNotes())
		Expect(w.registry.authorized.Load()).To(BeNumerically(">", authorized))
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(HaveKeyWithValue("pending", false))

		Expect(serverAlive()).To(BeTrue())
		Expect(w.cmd.Process.Pid).To(Equal(pid))
		// The key is kept by LocalAI in a private file and never logged.
		info, err := os.Stat(filepath.Join(w.dataDir, "addon-credentials.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		Expect(serverLog()).NotTo(ContainSubstring(registryKey))
		Expect(filesHolding(filepath.Dir(w.dataDir), registryKey)).To(ConsistOf("data/addon-credentials.yaml"))

		// A host that the deployment did not name gets no credential.
		refused := admin.hostOpWith("credentials.set", map[string]any{"host": "elsewhere.example", "username": "u", "password": "elsewhere-secret"})
		Expect(hostErrorCode(refused)).To(Equal("scope"), "%v", refused)
		Expect(filesHolding(filepath.Dir(w.dataDir), "elsewhere-secret")).To(BeEmpty())
	})

	It("upgrades the seeded add-on from a newer version in the library", func() {
		candidate := publishLibrary("1.1.0")
		op := opID("check")
		var check reply
		Eventually(func() any {
			check = admin.human("POST", "/api/addons/"+addonID+"/update/check", map[string]any{"operationId": op}, op)
			op = opID("check")
			return check.JSON()["state"]
		}, 60*time.Second, 2*time.Second).Should(Equal("update-available"), func() string { return check.String() })
		Expect(check.JSON()["candidateDigest"]).To(Equal(candidate))
		Expect(check.JSON()["candidateVersion"]).To(Equal("1.1.0"))
		installedDigest, _ := check.JSON()["installedDigest"].(string)
		up := opID("upgrade")
		r := admin.human("POST", "/api/addons/"+addonID+"/upgrade", map[string]any{"operationId": up, "expectedDigest": installedDigest, "candidateDigest": candidate}, up)
		Expect(r.Status).To(BeNumerically("<", 300), r.String())
		Eventually(func() any { return admin.installed()["version"] }, 120*time.Second, time.Second).Should(Equal("1.1.0"), "log: %v", logLines("fixture-distro"))
		Eventually(admin.state, 60*time.Second, 500*time.Millisecond).Should(Equal("running"))

		// The new version keeps the powers of the deployment: it is the same
		// library and signer.
		status := admin.hostOp("credentials.status")
		Expect(hostErrorCode(status)).To(BeEmpty(), "%v", status)
		Expect(status["result"]).To(HaveKeyWithValue("hosts", ContainElement(And(HaveKeyWithValue("host", registryHost), HaveKeyWithValue("present", true)))))
		Expect(anonymous().get("/api/branding").JSON()["instance_name"]).To(Equal(brand))
		// The new version started before the upgrade committed; it waited for
		// the commit and then set the brand again.
		Eventually(func() int { return strings.Count(distroNotes(), "branding.set: ok") }, 60*time.Second, time.Second).Should(Equal(2), distroNotes)
	})

	It("keeps the upgrade, the key and the finished setup across a restart, and the older seed never downgrades", func() {
		restartServer()
		admin = signIn("admin")
		a := admin.installed()
		Expect(a).NotTo(BeNil())
		Expect(a["version"]).To(Equal("1.1.0"))
		Eventually(admin.state, 60*time.Second, 500*time.Millisecond).Should(Equal("running"))
		failures, _ := admin.do("POST", "/api/addons/dispatch", map[string]any{"operationId": opID("list"), "addonId": addonID, "generation": 0, "action": "addons-installed", "arguments": map[string]any{}}, nil).JSON()["payload"].(map[string]any)
		Expect(failures["preinstallFailures"]).To(Or(BeNil(), BeEmpty()), "%v", failures)
		status := admin.hostOp("credentials.status")
		Expect(status["result"]).To(HaveKeyWithValue("hosts", ContainElement(And(HaveKeyWithValue("host", registryHost), HaveKeyWithValue("present", true)))))
		Expect(admin.setup()).To(HaveKeyWithValue("pending", false))
		Eventually(func() any { return anonymous().get("/api/branding").JSON()["instance_name"] }, 60*time.Second, time.Second).Should(Equal(brand))
	})

	It("upgrades the add-on at start from the newer seed of a newer image", func() {
		preinstall := filepath.Join(filepath.Dir(w.dataDir), "etc", "preinstall.json")
		raw, err := os.ReadFile(preinstall)
		Expect(err).NotTo(HaveOccurred())
		var doc map[string]any
		Expect(json.Unmarshal(raw, &doc)).To(Succeed())
		doc["addons"].([]any)[0].(map[string]any)["bundle"] = signedBundle("1.2.0")
		raw, err = json.Marshal(doc)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(preinstall, raw, 0o600)).To(Succeed())
		restartServer()
		admin = signIn("admin")
		Eventually(func() any { return admin.installed()["version"] }, 60*time.Second, time.Second).Should(Equal("1.2.0"))
		Eventually(admin.state, 60*time.Second, 500*time.Millisecond).Should(Equal("running"))
		status := admin.hostOp("credentials.status")
		Expect(status["result"]).To(HaveKeyWithValue("hosts", ContainElement(And(HaveKeyWithValue("host", registryHost), HaveKeyWithValue("present", true)))))
	})

	It("refuses to turn off a required add-on or to replace it with an uploaded file", func() {
		r := admin.dispatch(admin.generation(), "disable", nil)
		Expect(r.Status).NotTo(Equal(200), r.String())
		Expect(r.String()).To(ContainSubstring("required_by_deployment"))
		Expect(admin.state()).To(Equal("running"))

		staged := admin.upload(unsignedZip("9.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		fileID, _ := staged.JSON()["fileId"].(string)
		preview := admin.preview(fileID)
		r = admin.approveInstall(fileID, preview, privilegedOps, true)
		Expect(r.Status).To(Equal(403), r.String())
		Expect(r.ErrType()).To(Equal("required_by_deployment"))
		Consistently(func() any { return admin.installed()["version"] }, 3*time.Second, 500*time.Millisecond).Should(Equal("1.2.0"))
	})

	It("keeps a usable standard UI when the add-on is killed", func() {
		// The add-on asks for its setup page again, so a person would be sent there.
		Expect(hostErrorCode(admin.hostOp("setup.reopen"))).To(BeEmpty())
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(And(HaveKeyWithValue("pending", true), HaveKeyWithValue("available", true)))
		raw, err := os.ReadFile(filepath.Join(addonData(), "fixture.pid"))
		Expect(err).NotTo(HaveOccurred())
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		Expect(err).NotTo(HaveOccurred())
		// Each start of the add-on exits from now on, so the owner cannot
		// bring it back.
		Expect(os.WriteFile(filepath.Join(addonData(), "fixture.stop"), []byte("stop"), 0o600)).To(Succeed())
		Expect(syscall.Kill(pid, syscall.SIGKILL)).To(Succeed())
		Eventually(admin.state, 120*time.Second, time.Second).ShouldNot(Equal("running"))

		page := anonymous().get("/")
		Expect(page.Status).To(Equal(200))
		Expect(string(page.Body)).To(ContainSubstring(`id="root"`))
		Expect(anonymous().get("/api/branding").Status).To(Equal(200))
		second := signIn("admin")
		Expect(second.apiKey().get("/v1/models").Status).To(Equal(200))
		Expect(second.get("/api/addons/apps").Status).To(Equal(200))
		// The UI is told that the page cannot open, so it shows the standard
		// home page with a notice instead of sending the person there.
		Eventually(second.setup, 30*time.Second, 500*time.Millisecond).Should(And(HaveKeyWithValue("pending", true), HaveKeyWithValue("available", false)))
		Expect(serverAlive()).To(BeTrue())
	})
})

var _ = Describe("an image with a preinstall file and a key file", func() {
	It("installs the backend with no input", func() {
		w.proxy.online.Store(true)
		Expect(os.WriteFile(w.keyPath, []byte(registryKey+"\n"), 0o600)).To(Succeed())
		DeferCleanup(os.Remove, w.keyPath)
		startServer("image-with-key", serverOptions{preinstall: true})
		// No request of the suite: the add-on does it all at start.
		Eventually(backendInstalled, 180*time.Second, time.Second).Should(BeTrue(), "fixture: %s", distroNotes())
		Eventually(distroNotes, 30*time.Second, time.Second).Should(ContainSubstring("key file: configured"))
		admin := newSession("admin")
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(HaveKeyWithValue("pending", false))
		// The key stays in the operator's file and the managed credential file.
		Expect(filesHolding(filepath.Dir(w.dataDir), registryKey)).To(ConsistOf("data/addon-credentials.yaml"))
	})
})

var _ = Describe("an image whose seed package was changed", func() {
	It("still starts and lists the failure, with nothing installed", func() {
		seed := signedBundle("1.0.0")
		raw, err := os.ReadFile(seed)
		Expect(err).NotTo(HaveOccurred())
		bad := seed + ".truncated"
		Expect(os.WriteFile(bad, raw[:len(raw)/2], 0o600)).To(Succeed())
		startServer("bad-seed", serverOptions{preinstall: true, seed: bad})
		admin := newSession("admin")
		Expect(admin.installed()).To(BeNil())
		r := admin.do("POST", "/api/addons/dispatch", map[string]any{"operationId": opID("list"), "addonId": addonID, "generation": 0, "action": "addons-installed", "arguments": map[string]any{}}, nil)
		p, _ := r.JSON()["payload"].(map[string]any)
		Expect(p["preinstallFailures"]).To(ContainElement(And(HaveKeyWithValue("addonId", addonID), HaveKeyWithValue("code", "bundle_refused"))), r.String())
		Expect(anonymous().get("/").Status).To(Equal(200))
	})
})

var _ = Describe("a running instance with no preinstall file", Ordered, func() {
	var admin *client

	BeforeAll(func() {
		w.proxy.online.Store(true)
		Expect(os.RemoveAll(w.keyPath)).To(Succeed())
		startServer("manual", serverOptions{})
		admin = newSession("admin")
	})

	It("gives a signed file's add-on a new operation only after an administrator approves it", func() {
		staged := admin.upload(signedBundle("1.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		fileID, _ := staged.JSON()["fileId"].(string)
		Expect(staged.JSON()["signer"]).To(Equal(signer))
		preview := admin.preview(fileID)
		Expect(preview["acknowledgeUnsignedRequired"]).To(BeNil())

		// The install dialog with nothing ticked.
		r := admin.approveInstall(fileID, preview, []string{}, false)
		Expect(r.Status).To(Equal(200), r.String())
		admin.enable()
		Eventually(admin.state, 90*time.Second, 500*time.Millisecond).Should(Equal("running"))
		Expect(hostErrorCode(admin.hostOp("system.info"))).To(Equal("unknown_op"))

		// An API key cannot approve it.
		edit := map[string]any{"ops": []string{"system.info"}}
		Expect(admin.apiKey().do("PUT", "/api/addons/host-grants/"+addonID, edit, nil).Status).To(Equal(403))
		Expect(hostErrorCode(admin.hostOp("system.info"))).To(Equal("unknown_op"))

		// The administrator approves it on the Host access page: the next
		// call works, with no restart.
		rev, _ := admin.get("/api/addons/host-grants").JSON()["revision"].(float64)
		edit["operationId"], edit["revision"] = opID("grant"), uint64(rev)
		g := admin.human("PUT", "/api/addons/host-grants/"+addonID, edit, addonID)
		Expect(g.Status).To(Equal(200), g.String())
		Expect(hostErrorCode(admin.hostOp("system.info"))).To(BeEmpty())
	})

	It("gives the backend after the signed file is approved and the key is typed in its setup page", func() {
		staged := admin.upload(signedBundle("1.1.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		fileID, _ := staged.JSON()["fileId"].(string)
		preview := admin.preview(fileID)
		Expect(preview["credentialHosts"]).To(ConsistOf(registryHost))
		r := admin.approveInstall(fileID, preview, privilegedOps, false)
		Expect(r.Status).To(Equal(200), r.String())
		Eventually(func() any { return admin.installed()["version"] }, 90*time.Second, 500*time.Millisecond).Should(Equal("1.1.0"))
		Eventually(admin.state, 60*time.Second, 500*time.Millisecond).Should(Equal("running"))
		// After the approval the setup page is the one the UI opens.
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(And(
			HaveKeyWithValue("addonId", addonID), HaveKeyWithValue("pending", true), HaveKeyWithValue("available", true)))

		t := admin.tool(map[string]any{"tool": "setup-key", "key": registryKey})
		Expect(t.Status).To(Equal(200), t.String())
		Expect(t.JSON()["payload"]).To(HaveKeyWithValue("outcome", "configured"), "%s", t)
		Eventually(backendInstalled, 120*time.Second, time.Second).Should(BeTrue())
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(HaveKeyWithValue("pending", false))
	})

	It("takes away its brand, its registry credential and its setup page when it is uninstalled", func() {
		Eventually(func() any { return anonymous().get("/api/branding").JSON()["instance_name"] }, 30*time.Second, time.Second).Should(Equal(brand))
		r := admin.dispatch(admin.generation(), "uninstall", nil)
		Expect(r.Status).To(Equal(200), r.String())
		Eventually(admin.installed, 60*time.Second, time.Second).Should(BeNil())
		Eventually(func() any { return anonymous().get("/api/branding").JSON()["instance_name"] }, 30*time.Second, time.Second).ShouldNot(Equal(brand))
		Eventually(func() []string { return filesHolding(filepath.Dir(w.dataDir), registryKey) }, 30*time.Second, time.Second).Should(BeEmpty())
		Expect(admin.setup()).To(BeNil())
	})
})

var _ = Describe("a clean running instance with no preinstall file", func() {
	It("gives the backends that need a key from a signed file approved with all its operations and the key typed in its setup page", func() {
		w.proxy.online.Store(true)
		Expect(os.RemoveAll(w.keyPath)).To(Succeed())
		startServer("fresh", serverOptions{})
		admin := newSession("admin")
		Expect(admin.installed()).To(BeNil())
		Expect(admin.setup()).To(BeNil())

		staged := admin.upload(signedBundle("1.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		Expect(staged.JSON()["signer"]).To(Equal(signer))
		fileID, _ := staged.JSON()["fileId"].(string)
		preview := admin.preview(fileID)
		Expect(preview["credentialHosts"]).To(ConsistOf(registryHost))
		r := admin.approveInstall(fileID, preview, privilegedOps, false)
		Expect(r.Status).To(Equal(200), r.String())
		admin.enable()
		Eventually(admin.state, 90*time.Second, 500*time.Millisecond).Should(Equal("running"))
		Eventually(func() any { return anonymous().get("/api/branding").JSON()["instance_name"] }, 30*time.Second, time.Second).Should(Equal(brand))
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(And(
			HaveKeyWithValue("addonId", addonID), HaveKeyWithValue("pending", true), HaveKeyWithValue("available", true)))

		pid := w.cmd.Process.Pid
		t := admin.tool(map[string]any{"tool": "setup-key", "key": registryKey})
		Expect(t.Status).To(Equal(200), t.String())
		Expect(t.JSON()["payload"]).To(HaveKeyWithValue("outcome", "configured"), "%s\nfixture: %s", t, distroNotes())
		Eventually(backendInstalled, 120*time.Second, time.Second).Should(BeTrue(), "fixture: %s", distroNotes())
		Eventually(admin.setup, 30*time.Second, 500*time.Millisecond).Should(HaveKeyWithValue("pending", false))
		Expect(w.cmd.Process.Pid).To(Equal(pid))
		Expect(filesHolding(filepath.Dir(w.dataDir), registryKey)).To(ConsistOf("data/addon-credentials.yaml"))
	})
})

var _ = Describe("an unsigned zip on a running instance", func() {
	It("needs the extra tick before it gets any operation", func() {
		startServer("unsigned", serverOptions{})
		admin := newSession("admin")
		staged := admin.upload(unsignedZip("1.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		fileID, _ := staged.JSON()["fileId"].(string)
		preview := admin.preview(fileID)
		Expect(preview["acknowledgeUnsignedRequired"]).To(BeTrue())

		r := admin.approveInstall(fileID, preview, []string{"system.info"}, false)
		Expect(r.Status).To(Equal(403), r.String())
		Expect(r.ErrType()).To(Equal("unsigned_not_acknowledged"))
		Expect(admin.installed()).To(BeNil())

		preview = admin.preview(fileID)
		r = admin.approveInstall(fileID, preview, []string{"system.info"}, true)
		Expect(r.Status).To(Equal(200), r.String())
		admin.enable()
		Eventually(admin.state, 90*time.Second, 500*time.Millisecond).Should(Equal("running"))
		Expect(hostErrorCode(admin.hostOp("system.info"))).To(BeEmpty())
		// Only what was ticked.
		Expect(hostErrorCode(admin.hostOp("credentials.status"))).To(Equal("unknown_op"))
	})
})

var _ = Describe("a running instance that locks the UI grants", func() {
	It("gives neither a signed file nor an unsigned zip any operation", func() {
		startServer("locked", serverOptions{uiLocked: true})
		admin := newSession("admin")
		for _, file := range []string{signedBundle("1.0.0"), unsignedZip("1.0.0")} {
			// The file is refused at upload: no review is ever shown.
			staged := admin.upload(file)
			Expect(staged.Status).To(Equal(403), staged.String())
			Expect(staged.ErrType()).To(Equal("locked_by_deployment"))
			// An install request made by hand is refused the same way.
			fileID := strings.Repeat("0", 32)
			r := admin.approveInstall(fileID, map[string]any{"digest": "sha256:" + strings.Repeat("0", 64), "revision": float64(0), "nonce": "n"}, privilegedOps, true)
			Expect(r.Status).To(Equal(403), r.String())
			Expect(r.ErrType()).To(Equal("locked_by_deployment"))
			Expect(admin.installed()).To(BeNil())
		}
	})
})
