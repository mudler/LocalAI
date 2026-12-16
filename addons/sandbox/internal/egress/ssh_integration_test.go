//go:build linux

// SPDX-License-Identifier: MIT
package egress_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"

	"github.com/mudler/LocalAI/addons/sandbox/internal/egress"
	"github.com/mudler/LocalAI/addons/ssh/sshtest"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	policy "github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type gitClient func(string) (int, string, string)

// Exercise the image's ProxyCommand even on builders without a sandbox runtime.
// Substitute only installation paths and the port of the guest-side listener.
// -F, an explicit identity and an empty environment keep host credentials out.
func localGitClient(ports map[int]sandbox.PortHandler) gitClient {
	home := GinkgoT().TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(ln.Close)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go ports[egress.Port](context.Background(), c)
		}
	}()
	image, err := filepath.Abs("../../images/guest")
	Expect(err).NotTo(HaveOccurred())
	config, err := os.ReadFile(filepath.Join(image, "ssh-egress.conf"))
	Expect(err).NotTo(HaveOccurred())
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	cfg := strings.Replace(string(config), "/usr/local/lib/localai/ssh-egress 3128", fmt.Sprintf("'%s/ssh-egress' %s", image, port), 1)
	cfg += fmt.Sprintf("    UserKnownHostsFile \"%s/.ssh/known_hosts\"\n    GlobalKnownHostsFile /dev/null\n    IdentityFile \"%s/.ssh/id_ed25519\"\n", home, home)
	Expect(os.WriteFile(filepath.Join(home, "ssh.conf"), []byte(cfg), 0600)).To(Succeed())
	return func(script string) (int, string, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", "-c", script)
		cmd.Dir = home
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_SSH_COMMAND=ssh -F '" + home + "/ssh.conf'", "https_proxy=http://" + ln.Addr().String(), "http_proxy=http://" + ln.Addr().String()}
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if err != nil {
			Expect(err).To(BeAssignableToTypeOf(&exec.ExitError{}))
		}
		return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
	}
}

// Only the public half leaves the client. The server serves one fixed path
// with git-upload-pack; a client command is never passed to a shell.
func gitOverSSH(client func(map[int]sandbox.PortHandler) gitClient) {
	repo := GinkgoT().TempDir()
	git := func(args ...string) *exec.Cmd {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + repo, "GIT_CONFIG_NOSYSTEM=1"}
		return cmd
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"-c", "user.name=Fixture", "-c", "user.email=test@invalid", "commit", "--quiet", "--allow-empty", "-m", "seed"},
		{"update-server-info"},
	} {
		out, err := git(args...).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), "%s", out)
	}
	revision, err := git("rev-parse", "HEAD").Output()
	Expect(err).NotTo(HaveOccurred())
	https := httptest.NewTLSServer(http.FileServer(http.Dir(filepath.Join(repo, ".git"))))
	DeferCleanup(https.Close)
	tlsPort := portOf(https.URL)
	// Port 25 is a TCP destination, not a promise that the service speaks SMTP.
	// Serve a real HTTP resource there without binding either privileged port.
	const body = "fixture status: ready"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
	statusServer := httptest.NewServer(mux)
	DeferCleanup(statusServer.Close)
	owner := newGitOwner(tlsPort)
	p := egress.New(egress.Options{
		Host: owner, TLSPort: tlsPort,
		Resolver:      stubResolver{"git.test": {loopback}, "alias.test": {loopback}, "https.example.com": {loopback}},
		TreatAsPublic: []netip.Addr{loopback}, DenyAddrs: func() []netip.Prefix { return nil },
	})
	var sshPort atomic.Int32
	egress.RedirectGitFixture(p, func() int { return int(sshPort.Load()) }, portOf(statusServer.URL))
	run := client(p.Ports("alice", "git"))
	end := p.Begin(context.Background(), "alice", "git", "clone")
	DeferCleanup(end)
	ok := func(script string) string {
		code, out, errOut := run(script)
		Expect(code).To(BeZero(), "%s", errOut)
		return out
	}
	fail := func(script, reason string) {
		code, _, errOut := run(script)
		Expect(code).NotTo(BeZero())
		Expect(errOut).To(ContainSubstring(reason))
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(ok(`umask 077; mkdir -p "$HOME/.ssh" && ssh-keygen -q -t ed25519 -N '' -f "$HOME/.ssh/id_ed25519" && cat "$HOME/.ssh/id_ed25519.pub"`)))
	Expect(err).NotTo(HaveOccurred())
	server := sshtest.New(sshtest.Options{User: "git", Key: pub, Handler: func(command string, streams sshtest.Streams) int {
		if command != "git-upload-pack '/seed'" {
			return 1
		}
		cmd := git("upload-pack", ".")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = streams.Stdin, streams.Stdout, streams.Stderr
		if cmd.Run() != nil {
			return 1
		}
		return 0
	}})
	DeferCleanup(server.Close)
	port, err := strconv.Atoi(server.Port())
	Expect(err).NotTo(HaveOccurred())
	sshPort.Store(int32(port))
	ok(fmt.Sprintf(`printf '%%s\n' 'git.test %s' > "$HOME/.ssh/known_hosts"`, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(server.HostKey())))))
	const clone = `git clone -q ssh://git@git.test/seed "$HOME/checkout"`
	const fetch = `curl -fsS --max-time 10 --proxy "${http_proxy:-http://127.0.0.1:3128}" http://git.test:25/status`
	sshOnly, httpOnly := "git.test:22", "git.test:25"
	both := sshOnly + "," + httpOnly
	update := func(dest *string) error {
		return owner.update(owner.admin, hostsettings.Patch{AllowedDestinations: &map[string]string{"sandbox": *dest}})
	}
	denied := func(command, diagnostic, reason string) {
		fail(command, diagnostic)
		Expect(owner.last.Load()).To(Equal(policy.Verdict{Action: policy.Block, Reason: reason}))
	}
	sshDenied := func(reason string) { denied(clone, "HTTP 403", reason) }
	httpDenied := func(reason string) { denied(fetch, "403", reason) }
	granted := policy.Verdict{Action: policy.Allow, Reason: policy.ReasonAllowedDestination}
	cloneOK := func() {
		Expect(ok(clone + ` && git -C "$HOME/checkout" rev-parse HEAD && rm -rf "$HOME/checkout"`)).To(Equal(string(revision)))
		Expect(owner.last.Load()).To(Equal(granted))
	}
	httpOK := func() { Expect(ok(fetch)).To(Equal(body)); Expect(owner.last.Load()).To(Equal(granted)) }
	// Migrated owner, ordinary allowed host, and no exact grant. Neither
	// restricted port can be added to the global port list even by the admin.
	for _, port := range []string{"22", "25"} {
		Expect(owner.update(owner.admin, hostsettings.Patch{Ports: &port})).To(MatchError(hostsettings.ErrInvalid))
	}
	for _, bad := range []string{"*.test:25", "git.test", "git.test:22-25"} {
		Expect(update(&bad)).To(MatchError(hostsettings.ErrInvalid))
	}
	Expect(owner.update(contract.Actor{UserID: "reader"}, hostsettings.Patch{AllowedDestinations: &map[string]string{"sandbox": both}})).To(MatchError(gateway.ErrForbidden))
	sshDenied(policy.ReasonPort)
	httpDenied(policy.ReasonPort)
	Expect(update(&both)).To(Succeed())
	for _, preset := range []policy.Preset{policy.PresetAll, policy.PresetRegistries} {
		owner.chat.Store(policy.Chat{Preset: preset})
		cloneOK()
		httpOK()
	}
	denied(strings.Replace(clone, "git.test", "alias.test", 1), "HTTP 403", policy.ReasonPort)
	// 23 is neither globally allowed nor one of the grants on git.test.
	denied(strings.Replace(fetch, ":25/status", ":23/status", 1), "403", policy.ReasonPort)
	owner.caller.Store("another-addon")
	sshDenied(policy.ReasonPort)
	httpDenied(policy.ReasonPort)
	owner.caller.Store("sandbox")
	owner.chat.Store(policy.Chat{Preset: policy.PresetAll, Rules: []policy.Rule{{Host: "git.test", Port: 25, Allow: false}}})
	httpDenied(policy.ReasonDenied)
	cloneOK()
	owner.chat.Store(policy.Chat{Preset: policy.PresetOff, ExplicitOff: true})
	sshDenied(policy.ReasonOff)
	httpDenied(policy.ReasonOff)
	// A chat with no preset of its own (an agent run, a new chat) still uses what the administrator granted.
	owner.chat.Store(policy.Chat{Preset: policy.PresetOff})
	cloneOK()
	httpOK()
	owner.chat.Store(policy.Chat{Preset: policy.PresetAll})
	off, all := "off", "all"
	Expect(owner.update(owner.admin, hostsettings.Patch{Ceiling: &off})).To(Succeed())
	sshDenied(policy.ReasonCeiling)
	httpDenied(policy.ReasonCeiling)
	Expect(owner.update(owner.admin, hostsettings.Patch{Ceiling: &all})).To(Succeed())
	Expect(update(&httpOnly)).To(Succeed())
	sshDenied(policy.ReasonPort)
	httpOK()
	Expect(update(&sshOnly)).To(Succeed())
	httpDenied(policy.ReasonPort)
	cloneOK()
	ok(`mv "$HOME/.ssh/id_ed25519" "$HOME/.ssh/held"`)
	fail(clone, "Permission denied (publickey)")
	ok(`mv "$HOME/.ssh/held" "$HOME/.ssh/id_ed25519"`)
	server.RotateHostKey()
	fail(clone, "Host key verification failed")
	Expect(server.Commands()).To(HaveEach(Equal("git-upload-pack '/seed'")))
	// Independent HTTPS regression: trust just this test certificate, keep SNI
	// and chain verification enabled, and fetch the same commit using dumb HTTP.
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: https.Certificate().Raw})
	ok(fmt.Sprintf(`printf '%%s' '%s' > "$HOME/test-ca"`, cert))
	Expect(ok(fmt.Sprintf(`GIT_SSL_CAINFO="$HOME/test-ca" git clone -q https://https.example.com:%d/ "$HOME/https" && git -C "$HOME/https" rev-parse HEAD`, tlsPort))).To(Equal(string(revision)))
}

var _ = Describe("offline Git transports", func() {
	It("clones with the guest SSH client config through the egress proxy", func() { gitOverSSH(localGitClient) })
	for _, tc := range []struct {
		name    string
		backend func() sandbox.Backend
	}{{"gVisor", gvisorBackend}, {"KVM", kvmBackend}} {
		It("clones inside a "+tc.name+" guest", func() {
			b := tc.backend()
			gitOverSSH(func(p map[int]sandbox.PortHandler) gitClient { return newGuest(b, p).run })
		})
	}
})
