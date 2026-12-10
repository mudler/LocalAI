// SPDX-License-Identifier: MIT
//go:build linux

package distribution_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/phayes/freeport"
)

// The split topology: one add-on owner and two frontends, three processes of
// the real binary. They share the account database, as the processes of a
// distributed deployment share one, and the key set of the carrier that the
// frontends use to reach the owner. Each has its own data directory. Only the
// owner opens the add-on root, so everything an add-on keeps is on the owner.

const (
	// splitHMACSecret is a made-up secret that makes an API key valid on every
	// process of the topology. It protects nothing.
	splitHMACSecret = "acceptance-split-secret-0b7d"
	// splitPoll is how often a frontend asks the owner for the branding layer.
	// The binary of the suite reads it from LOCALAI_ACCEPTANCE_BRANDING_POLL.
	splitPoll = "1s"
	// splitWithin is how long a change of the owner may take to show on a
	// frontend: a few polls and the time of one answer.
	splitWithin = 10 * time.Second
)

type splitNode struct {
	name, role string
	dir        string
	base       string
	args       []string
	logPath    string
	cmd        *exec.Cmd
}

type splitWorld struct {
	owner, a, b *splitNode
	env         []string
	policy      string
}

func (n *splitNode) data() string { return filepath.Join(n.dir, "data") }

func (n *splitNode) start() {
	GinkgoHelper()
	n.cmd = exec.Command(w.bin, n.args...) // #nosec G204 -- the binary under test
	n.cmd.Env = append(slicesClone(sw.env), "HOME="+filepath.Join(n.dir, "home"))
	n.cmd.Dir = n.dir
	logFile, err := os.OpenFile(n.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the suite's own scratch directory
	Expect(err).NotTo(HaveOccurred())
	n.cmd.Stdout, n.cmd.Stderr = logFile, logFile
	Expect(n.cmd.Start()).To(Succeed())
	cmd := n.cmd
	go func() { _ = cmd.Wait(); _ = logFile.Close() }()
	Eventually(func() error {
		resp, err := http.Get(n.base + "/api/features") // #nosec G107 -- loopback server under test
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		return nil
	}, 180*time.Second, 250*time.Millisecond).Should(Succeed(), "%s did not start; see %s", n.name, n.logPath)
}

func (n *splitNode) stop() {
	if n.cmd == nil || n.cmd.Process == nil {
		return
	}
	cmd := n.cmd
	n.cmd = nil
	_ = cmd.Process.Signal(os.Interrupt)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if cmd.Process.Signal(syscall.Signal(0)) != nil || cmd.ProcessState != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
}

func (n *splitNode) log() string {
	raw, _ := os.ReadFile(n.logPath)
	return string(raw)
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

var sw splitWorld

// startSplit prepares the three processes and starts none of them.
func startSplit(name string) {
	GinkgoHelper()
	root := filepath.Join(w.work, name)
	forceRemove(root)
	Expect(os.MkdirAll(root, 0o700)).To(Succeed())
	keys := filepath.Join(root, "carrier")
	run(w.root, nil, w.bin, "util", "addons-carrier-keys", "--out", keys, "--owner-host", "127.0.0.1")
	ports := map[string]int{}
	for _, n := range []string{"owner", "carrier", "a", "b"} {
		p, err := freeport.GetFreePort()
		Expect(err).NotTo(HaveOccurred())
		ports[n] = p
	}
	ownerAddress := fmt.Sprintf("https://127.0.0.1:%d", ports["carrier"])

	// The owner grants the add-on every operation it declares: a deployment
	// policy, as an image carries. A frontend never reads it.
	sw.policy = filepath.Join(root, "host-policy.json")
	writeJSON(sw.policy, map[string]any{"schemaVersion": 1,
		"grants": map[string][]string{addonID: {"system.", "credentials.", "backends.", "models.", "branding.", "setup."}}})

	gallery, err := json.Marshal([]map[string]string{{"name": galleryName, "url": "https://" + registryHost + "/galleries/backends.yaml"}})
	Expect(err).NotTo(HaveOccurred())
	sw.env = cleanEnv("LOCALAI_AUTH=true", "LOCALAI_AUTH_DATABASE_URL="+filepath.Join(root, "auth.db"), "LOCALAI_AUTH_HMAC_SECRET="+splitHMACSecret,
		"LOCALAI_BACKEND_GALLERIES="+string(gallery), "LOCALAI_GALLERIES=[]",
		"HTTPS_PROXY="+w.proxy.addr, "HTTP_PROXY="+w.proxy.addr, "NO_PROXY=", "SSL_CERT_FILE="+w.caPath,
		"LOCALAI_ACCEPTANCE_TRUSTED_ROOT="+w.trustPath, "LOCALAI_ACCEPTANCE_BRANDING_POLL="+splitPoll)

	make := func(id, role string, port int, extra ...string) *splitNode {
		n := &splitNode{name: id, role: role, dir: filepath.Join(root, id)}
		n.base = fmt.Sprintf("http://127.0.0.1:%d", port)
		n.logPath = filepath.Join(root, id+".log")
		for _, d := range []string{"data", "models", "backends", "home"} {
			Expect(os.MkdirAll(filepath.Join(n.dir, d), 0o700)).To(Succeed())
		}
		n.args = append([]string{"run", "--address", fmt.Sprintf("127.0.0.1:%d", port),
			"--models-path", filepath.Join(n.dir, "models"), "--data-path", n.data(), "--backends-path", filepath.Join(n.dir, "backends"),
			"--localai-config-dir", filepath.Join(n.dir, "configuration"), "--addons-backend-library=false",
			"--addons-role=" + role, "--addons-owner-address", ownerAddress, "--addons-carrier-dir", keys}, extra...)
		return n
	}
	sw.owner = make("owner", "owner", ports["owner"], "--addons-owner-listen", fmt.Sprintf("127.0.0.1:%d", ports["carrier"]), "--addon-host-policy", sw.policy)
	sw.a = make("front-a", "frontend", ports["a"])
	sw.b = make("front-b", "frontend", ports["b"])
	DeferCleanup(func() {
		for _, n := range []*splitNode{sw.b, sw.a, sw.owner} {
			n.stop()
		}
	})
}

// front is one frontend with an administrator and an ordinary user signed in.
type front struct {
	node        *splitNode
	admin, user *client
}

func (f front) look() *client { return anonymousAt(f.node.base) }

// brandName is the name that the sign-in page shows, from /api/branding.
func (f front) brandName() any { return f.look().get("/api/branding").JSON()["instance_name"] }

// logo is the answer for /branding/asset/logo.
func (f front) logo() reply { return f.look().get("/branding/asset/logo") }

// seesLayer reports whether the add-on's name and logo show.
func (f front) seesLayer() bool {
	l := f.logo()
	return f.brandName() == brand && l.Status == http.StatusOK && bytes.HasPrefix(l.Body, []byte("\x89PNG"))
}

// seesBundledLook reports whether neither shows.
func (f front) seesBundledLook() bool {
	return f.brandName() != brand && f.logo().Status == http.StatusNotFound
}

// ownerFront is the same view on the owner itself.
func ownerFront() front { return front{node: sw.owner} }

// appsAnswer is the apps list of a caller.
func appsAnswer(c *client) reply { return c.get("/api/addons/apps") }

var _ = Describe("an add-on owner and two frontends", Ordered, func() {
	var fronts []front

	// both runs check on each frontend and says which one failed.
	both := func(check func(f front)) {
		GinkgoHelper()
		for _, f := range fronts {
			check(f)
		}
	}

	BeforeAll(func() {
		w.proxy.online.Store(true)
		Expect(os.RemoveAll(w.keyPath)).To(Succeed())
		startSplit("split")
		sw.owner.start()
		sw.a.start()
		sw.b.start()

		// The first account is the administrator. Accounts live in the shared
		// database, so a registration through one frontend is valid on both.
		adminA := signInAt(sw.a.base, "admin", "/api/auth/register")
		userA := signInAt(sw.a.base, "member", "/api/auth/register")
		fronts = []front{
			{node: sw.a, admin: adminA, user: userA},
			{node: sw.b, admin: signInAt(sw.b.base, "admin"), user: signInAt(sw.b.base, "member")},
		}

		// The administrator installs the add-on through frontend A. A frontend
		// has no preinstall file: the owner stages the file and keeps it.
		staged := adminA.upload(signedSplitBundle("1.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		Expect(staged.JSON()["signer"]).To(Equal(signer))
		fileID, _ := staged.JSON()["fileId"].(string)
		preview := adminA.preview(fileID)
		Expect(preview["credentialHosts"]).To(ConsistOf(registryHost))
		// The install dialog lists what this deployment cannot run, and does
		// not offer it.
		Expect(preview["unavailable"]).To(ContainElements(
			HaveKeyWithValue("op", "models.install"), HaveKeyWithValue("op", "backends.install")), "%v", preview)
		r := adminA.approveInstall(fileID, preview, append(slices.Clone(privilegedOps), "models.install"), false)
		Expect(r.Status).To(Equal(200), r.String())
		adminA.enable()
		Eventually(adminA.state, 90*time.Second, 500*time.Millisecond).Should(Equal("running"), "owner log:\n%s", tail(sw.owner.log()))
	})

	It("tells an administrator on each frontend that the setup page is pending, and an ordinary user nothing", func() {
		both(func(f front) {
			Eventually(f.admin.setup, 30*time.Second, 500*time.Millisecond).Should(And(
				HaveKeyWithValue("addonId", addonID), HaveKeyWithValue("pending", true), HaveKeyWithValue("available", true)), f.node.name)
			// An ordinary user either has no access to the apps list or has a
			// list with no setup in it. Never the setup page.
			a := appsAnswer(f.user)
			Expect(a.Status).To(BeElementOf(http.StatusOK, http.StatusForbidden), "%s: %s", f.node.name, a)
			Expect(a.JSON()).NotTo(HaveKey("setup"), f.node.name)
			// The owner has not been branded yet: the bundled look shows.
			Expect(f.seesBundledLook()).To(BeTrue(), "%s: name %v, logo %d", f.node.name, f.brandName(), f.logo().Status)
		})
	})

	It("completes the activation from the key typed through frontend A, and frontend B sees it done", func() {
		a, b := fronts[0], fronts[1]
		t := a.admin.tool(map[string]any{"tool": "setup-key", "key": registryKey})
		Expect(t.Status).To(Equal(200), t.String())
		Expect(t.JSON()["payload"]).To(HaveKeyWithValue("outcome", "configured"), "%s\nowner log:\n%s", t, tail(sw.owner.log()))
		both(func(f front) {
			Expect(f.admin.setup()).To(HaveKeyWithValue("pending", false), f.node.name)
		})
		Expect(b.admin.setup()).To(HaveKeyWithValue("pending", false))

		// The key sits in one private file of the owner and nowhere else.
		file := filepath.Join(sw.owner.data(), "addons", "instance", "addon-credentials.yaml")
		info, err := os.Stat(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		Expect(filesHolding(filepath.Dir(sw.owner.dir), registryKey)).To(ConsistOf(filepath.Join("owner", "data", "addons", "instance", "addon-credentials.yaml")))
		for _, n := range []*splitNode{sw.owner, sw.a, sw.b} {
			Expect(n.log()).NotTo(ContainSubstring(registryKey), n.name)
		}
	})

	It("shows the name and the logo of the add-on on both frontends after the activation", func() {
		both(func(f front) {
			Eventually(f.seesLayer, splitWithin, 250*time.Millisecond).Should(BeTrue(), "%s: name %v, logo %d", f.node.name, f.brandName(), f.logo().Status)
			Expect(f.logo().Status).To(Equal(200))
		})
		Expect(ownerFront().seesLayer()).To(BeTrue())
	})

	It("never grants a node-bound operation on this topology, and says so on every frontend", func() {
		// The install dialog lists what this deployment cannot run, and the
		// installed add-on holds none of it.
		staged := fronts[0].admin.upload(signedSplitBundle("1.0.0"))
		Expect(staged.Status).To(Equal(200), staged.String())
		fileID, _ := staged.JSON()["fileId"].(string)
		Expect(fronts[0].admin.preview(fileID)["unavailable"]).To(ContainElement(HaveKeyWithValue("op", "models.install")))

		both(func(f front) {
			// The Host access view does not show it as allowed.
			grants := f.admin.get("/api/addons/host-grants").JSON()
			Expect(grants).To(HaveKey("addons"), f.node.name)
			found := false
			for _, a := range grants["addons"].([]any) {
				entry := a.(map[string]any)
				if entry["id"] != addonID {
					continue
				}
				for _, op := range entry["ops"].([]any) {
					if m := op.(map[string]any); m["name"] == "models.install" {
						found = true
						Expect(m["status"]).NotTo(Equal("allowed"), f.node.name)
					}
				}
			}
			Expect(found).To(BeTrue(), "%s: models.install is listed for %s", f.node.name, addonID)
			// An administrator cannot add it on the Host access page either.
			rev, _ := grants["revision"].(float64)
			edit := map[string]any{"ops": []string{"models.install"}, "operationId": opID("grant"), "revision": uint64(rev)}
			g := f.admin.human("PUT", "/api/addons/host-grants/"+addonID, edit, addonID)
			Expect(g.Status).To(Equal(409), "%s: %s", f.node.name, g)
			Expect(g.ErrType()).To(Equal("operation_unavailable"), "%s: %s", f.node.name, g)
			e, _ := g.JSON()["error"].(map[string]any)
			Expect(e["operation"]).To(Equal("models.install"), f.node.name)
			// So the add-on, asking for it, is told it has no such operation.
			answer := f.admin.hostOpWith("models.install", map[string]any{"id": "example"})
			Expect(hostErrorCode(answer)).To(Equal("unknown_op"), "%s: %v", f.node.name, answer)
		})
	})

	It("keeps the layer, the setup and the credential across a restart of the owner, and takes no second key", func() {
		credentials := filepath.Join(sw.owner.data(), "addons", "instance", "addon-credentials.yaml")
		before, err := os.ReadFile(credentials)
		Expect(err).NotTo(HaveOccurred())
		notes := func() string {
			raw, _ := os.ReadFile(filepath.Join(sw.owner.data(), "addons", "data", addonID, "fixture.distro"))
			return string(raw)
		}
		Expect(notes()).NotTo(ContainSubstring("key file: "))
		starts := strings.Count(notes(), "no key file")

		sw.owner.stop()
		// While the owner is away the frontends keep the last layer.
		Consistently(func() bool {
			ok := true
			for _, f := range fronts {
				ok = ok && f.seesLayer()
			}
			return ok
		}, 4*time.Second, 500*time.Millisecond).Should(BeTrue())
		sw.owner.start()

		both(func(f front) {
			Eventually(f.admin.state, 90*time.Second, time.Second).Should(Equal("running"), "%s\nowner log:\n%s", f.node.name, tail(sw.owner.log()))
			Expect(f.admin.setup()).To(HaveKeyWithValue("pending", false), f.node.name)
			Eventually(f.seesLayer, splitWithin, 250*time.Millisecond).Should(BeTrue(), f.node.name)
		})
		Expect(ownerFront().seesLayer()).To(BeTrue())
		// The add-on started again, and found no key to take: no key file, the
		// stored credential unchanged, and the setup page did not come back.
		Eventually(func() int { return strings.Count(notes(), "no key file") }, 30*time.Second, time.Second).Should(Equal(starts + 1))
		Expect(notes()).NotTo(ContainSubstring("key file: "))
		after, err := os.ReadFile(credentials)
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(Equal(before))
		status := fronts[0].admin.hostOp("credentials.status")
		Expect(status["result"]).To(HaveKeyWithValue("hosts", ContainElement(And(HaveKeyWithValue("host", registryHost), HaveKeyWithValue("present", true)))))
	})

	It("shows the bundled look when the frontends start with no owner, and the layer soon after the owner returns", func() {
		for _, n := range []*splitNode{sw.b, sw.a, sw.owner} {
			n.stop()
		}
		sw.a.start()
		sw.b.start()
		both(func(f front) {
			Expect(f.seesBundledLook()).To(BeTrue(), "%s: name %v, logo %d", f.node.name, f.brandName(), f.logo().Status)
			Expect(f.look().get("/").Status).To(Equal(200), f.node.name)
		})
		// Still bundled a few polls later: nothing invents a layer.
		Consistently(func() bool {
			ok := true
			for _, f := range fronts {
				ok = ok && f.seesBundledLook()
			}
			return ok
		}, 3*time.Second, 500*time.Millisecond).Should(BeTrue())

		sw.owner.start()
		returned := time.Now()
		// A frontend that started with no owner has no answer yet, so it asks
		// every poll (remoteFirstRetry). Were the owner to answer "not served"
		// it would wait remoteBackoff (5 min) instead; this owner serves the
		// route, so the layer must show within a few polls.
		both(func(f front) {
			Eventually(f.seesLayer, splitWithin, 250*time.Millisecond).Should(BeTrue(), "%s: %s after the owner answered; frontend log:\n%s", f.node.name, time.Since(returned), tail(f.node.log()))
		})
	})

	It("takes away the layer, the credential and the setup state when the add-on is uninstalled", func() {
		a := fronts[0]
		Eventually(a.admin.state, 90*time.Second, time.Second).Should(Equal("running"))
		r := a.admin.dispatch(a.admin.generation(), "uninstall", nil)
		Expect(r.Status).To(Equal(200), r.String())
		both(func(f front) {
			Eventually(f.admin.installed, 60*time.Second, time.Second).Should(BeNil(), f.node.name)
		})
		// The owner at once, a frontend within the poll interval.
		Eventually(ownerFront().seesBundledLook, 30*time.Second, time.Second).Should(BeTrue())
		both(func(f front) {
			Eventually(f.seesBundledLook, splitWithin, 250*time.Millisecond).Should(BeTrue(), "%s: name %v, logo %d", f.node.name, f.brandName(), f.logo().Status)
			Eventually(f.admin.setup, 30*time.Second, 500*time.Millisecond).Should(BeNil(), f.node.name)
		})
		Eventually(func() []string { return filesHolding(filepath.Dir(sw.owner.dir), registryKey) }, 30*time.Second, time.Second).Should(BeEmpty())
		Expect(strings.Join(filesHolding(filepath.Dir(sw.owner.dir), "addon-credentials"), "")).NotTo(ContainSubstring("frontend"))
	})
})

// tail is the end of a log, for a failure message.
func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 25 {
		lines = lines[len(lines)-25:]
	}
	return strings.Join(lines, "\n")
}
