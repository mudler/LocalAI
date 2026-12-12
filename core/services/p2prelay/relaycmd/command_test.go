package relaycmd_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/mudler/LocalAI/core/services/p2prelay"
	"github.com/mudler/LocalAI/core/services/p2prelay/relaycmd"
	"github.com/mudler/LocalAI/pkg/logsetup"
)

// fixtureAdmin returns a valid peer ID to name as the operator.
func fixtureAdmin() string {
	GinkgoHelper()
	priv, _, err := crypto.GenerateEd25519Key(rand.Reader)
	Expect(err).ToNot(HaveOccurred())
	id, err := peer.IDFromPrivateKey(priv)
	Expect(err).ToNot(HaveOccurred())
	return id.String()
}

// fixtureKeys writes a key file with one fixture issuer key.
func fixtureKeys(dir string) string {
	GinkgoHelper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).ToNot(HaveOccurred())
	path := filepath.Join(dir, "issuer.keys")
	Expect(os.WriteFile(path, []byte("# fixture\nk1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)).To(Succeed())
	return path
}

func TestRelayCmd(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "relaycmd suite")
}

func parse(args ...string) *relaycmd.Command {
	GinkgoHelper()
	var c relaycmd.Command
	k, err := kong.New(&c)
	Expect(err).ToNot(HaveOccurred())
	_, err = k.Parse(append([]string{"--data-dir", GinkgoT().TempDir()}, args...))
	Expect(err).ToNot(HaveOccurred())
	return &c
}

// The specs that swap os.Stdout and os.Stderr run alone: another spec
// writing there at the same time would end up in their capture.
var _ = Describe("relay command", Serial, func() {
	It("has the defaults of a gated relay", func() {
		cfg, err := parse().Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Open).To(BeFalse())
		Expect(cfg.RateLimit).To(BeZero())
		Expect(cfg.Port).To(Equal(p2prelay.DefaultPort))
	})

	It("keeps the connection rate defaults of the package and reads the flags", func() {
		cfg, err := parse().Config()
		Expect(err).ToNot(HaveOccurred())
		def := p2prelay.DefaultConfig(false)
		Expect(cfg.ConnRatePerIP).To(Equal(def.ConnRatePerIP))
		Expect(cfg.ConnBurstPerIP).To(Equal(def.ConnBurstPerIP))
		Expect(cfg.ConnRateTotal).To(Equal(def.ConnRateTotal))
		Expect(cfg.ConnBurstTotal).To(Equal(def.ConnBurstTotal))
		cfg, err = parse("--conn-rate-per-ip=0", "--conn-burst-per-ip=7", "--conn-rate-total=3.5", "--conn-burst-total=9").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.ConnRatePerIP).To(BeZero())
		Expect(cfg.ConnBurstPerIP).To(Equal(7))
		Expect(cfg.ConnRateTotal).To(Equal(3.5))
		Expect(cfg.ConnBurstTotal).To(Equal(9))
	})

	It("limits an open relay unless --rate-limit=0", func() {
		cfg, err := parse("--open").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RateLimit).To(Equal(p2prelay.DefaultOpenRateLimit))
		cfg, err = parse("--open", "--rate-limit=0").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RateLimit).To(BeZero())
	})

	It("sets the ceiling of the limits an admin may set from the flags", func() {
		cfg, err := parse().Config()
		Expect(err).ToNot(HaveOccurred())
		def := p2prelay.DefaultConfig(false)
		Expect(cfg.Ceiling).To(Equal(def.Ceiling))
		cfg, err = parse("--max-circuit-bytes=4194304", "--max-circuit-duration=1h", "--max-rate-limit=1048576").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Ceiling).To(Equal(p2prelay.Ceiling{CircuitMaxBytes: 4 << 20, CircuitMaxDuration: time.Hour, RateLimit: 1 << 20}))
	})

	It("refuses a limit flag above the ceiling flag when the relay starts", func() {
		cfg, err := parse("--max-circuit-bytes=1048576").Config()
		Expect(err).ToNot(HaveOccurred())
		cfg.DataDir = GinkgoT().TempDir()
		_, err = p2prelay.New(cfg.Config)
		Expect(err).To(MatchError(ContainSubstring("ceiling")))
	})

	It("health check succeeds only while something listens on the port", func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		c := parse("--healthcheck", "--port", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
		Expect(c.Execute(context.Background())).To(Succeed())
		Expect(ln.Close()).To(Succeed())
		Expect(c.Execute(context.Background())).ToNot(Succeed())
	})

	It("prints only the JSON banner on standard output with --json", func() {
		c := parse("--json", "--listen", "/ip4/127.0.0.1/tcp/0")

		stdout, stdoutDone, outSoFar := capture(&os.Stdout)
		stderr, stderrDone, errSoFar := capture(&os.Stderr)
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		// The entry point sends the logs to standard error when --json is set.
		logsetup.SetLogger(logsetup.LogSettings{}, true)
		go func() { errc <- c.Execute(ctx) }()
		// The banner is written once the relay runs, after its start log.
		Eventually(errSoFar).WithTimeout(15 * time.Second).Should(ContainSubstring("relay: started"))
		Eventually(outSoFar).WithTimeout(15 * time.Second).Should(ContainSubstring("\n"))
		cancel()
		var err error
		Eventually(errc).WithTimeout(15 * time.Second).Should(Receive(&err))
		out, errOut := stdout(), stderr()
		stdoutDone()
		stderrDone()
		logsetup.SetLogger(logsetup.LogSettings{}, false)

		Expect(err).ToNot(HaveOccurred())
		lines := strings.Split(strings.TrimSpace(out), "\n")
		Expect(lines).To(HaveLen(1), "stdout was: %q", out)
		var banner p2prelay.Banner
		Expect(json.Unmarshal([]byte(lines[0]), &banner)).To(Succeed())
		Expect(banner.PeerID).ToNot(BeEmpty())
		Expect(errOut).To(ContainSubstring("relay: started"))
		Expect(errOut).ToNot(ContainSubstring("caller"))
	})
})

var _ = Describe("token mode flags", Serial, func() {
	It("reads the three flags into the relay configuration", func() {
		dir := GinkgoT().TempDir()
		deny := filepath.Join(dir, "deny.txt")
		Expect(os.WriteFile(deny, []byte("# revoked\nacme\n\nbeta\n"), 0o600)).To(Succeed())
		cfg, err := parse("--admin", fixtureAdmin(), "--issuer-keys", fixtureKeys(dir),
			"--deny-tenants", deny, "--token-skew", "5m").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.IssuerKeys).To(HaveKey("k1"))
		Expect(cfg.Skew).To(Equal(5 * time.Minute))
		Expect(cfg.DenyTenants()).To(Equal(map[string]bool{"acme": true, "beta": true}))
	})

	It("keeps the package defaults when the flags are absent", func() {
		cfg, err := parse().Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.IssuerKeys).To(BeEmpty())
		Expect(cfg.DenyTenants).To(BeNil())
		Expect(cfg.Skew).To(Equal(p2prelay.DefaultSkew))
		Expect(cfg.MaxTokenLife).To(Equal(p2prelay.DefaultMaxTokenLife))
	})

	It("reads the maximum token lifetime and refuses one that is not positive", func() {
		dir := GinkgoT().TempDir()
		cfg, err := parse("--admin", fixtureAdmin(), "--issuer-keys", fixtureKeys(dir), "--max-token-life", "48h").Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.MaxTokenLife).To(Equal(48 * time.Hour))
		_, err = parse("--admin", fixtureAdmin(), "--issuer-keys", fixtureKeys(dir), "--max-token-life", "0s").Config()
		Expect(err).To(MatchError(ContainSubstring("--max-token-life")))
	})

	It("refuses --issuer-keys with --open", func() {
		_, err := parse("--open", "--issuer-keys", fixtureKeys(GinkgoT().TempDir())).Config()
		Expect(err).To(MatchError(ContainSubstring("--issuer-keys")))
		Expect(err).To(MatchError(ContainSubstring("--open")))
	})

	It("refuses --issuer-keys without --admin", func() {
		_, err := parse("--issuer-keys", fixtureKeys(GinkgoT().TempDir())).Config()
		Expect(err).To(MatchError(ContainSubstring("--admin")))
	})

	It("refuses a missing key file, a bad key file and a missing deny file that was asked for", func() {
		dir := GinkgoT().TempDir()
		admin := fixtureAdmin()
		_, err := parse("--admin", admin, "--issuer-keys", filepath.Join(dir, "none")).Config()
		Expect(err).To(HaveOccurred())
		bad := filepath.Join(dir, "bad.keys")
		Expect(os.WriteFile(bad, []byte("k1 not-a-key\n"), 0o600)).To(Succeed())
		_, err = parse("--admin", admin, "--issuer-keys", bad).Config()
		Expect(err).To(HaveOccurred())
		_, err = parse("--admin", admin, "--issuer-keys", fixtureKeys(dir), "--deny-tenants", filepath.Join(dir, "none")).Config()
		Expect(err).To(MatchError(ContainSubstring("--deny-tenants")))
	})

	It("refuses --deny-tenants without --issuer-keys", func() {
		deny := filepath.Join(GinkgoT().TempDir(), "deny.txt")
		Expect(os.WriteFile(deny, []byte("acme\n"), 0o600)).To(Succeed())
		_, err := parse("--admin", fixtureAdmin(), "--deny-tenants", deny).Config()
		Expect(err).To(MatchError(ContainSubstring("--deny-tenants needs --issuer-keys")))
	})

	It("refuses an empty key file", func() {
		dir := GinkgoT().TempDir()
		empty := filepath.Join(dir, "empty.keys")
		Expect(os.WriteFile(empty, []byte("# nothing\n"), 0o600)).To(Succeed())
		_, err := parse("--admin", fixtureAdmin(), "--issuer-keys", empty).Config()
		Expect(err).To(MatchError(ContainSubstring("no key")))
	})

	It("reads the flags from the environment", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Setenv("LOCALAI_RELAY_ISSUER_KEYS", fixtureKeys(dir))
		GinkgoT().Setenv("LOCALAI_RELAY_TOKEN_SKEW", "7m")
		cfg, err := parse("--admin", fixtureAdmin()).Config()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.IssuerKeys).To(HaveKey("k1"))
		Expect(cfg.Skew).To(Equal(7 * time.Minute))
	})

	It("shows token mode in the banner and prints no claim code", func() {
		b := p2prelay.Banner{Version: "1", Mode: "gated", Tokens: true, PeerID: "x"}
		Expect(b.Text()).To(ContainSubstring("token mode"))
		Expect(b.Text()).ToNot(ContainSubstring("CLAIM_CODE"))
		line, err := json.Marshal(b)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(line)).To(ContainSubstring(`"tokens":true`))
		Expect(string(line)).ToNot(ContainSubstring("claim_code"))
	})

	It("starts in token mode with a JSON banner on standard output", func() {
		dir := GinkgoT().TempDir()
		c := parse("--json", "--listen", "/ip4/127.0.0.1/tcp/0", "--admin", fixtureAdmin(), "--issuer-keys", fixtureKeys(dir))
		stdout, stdoutDone, outSoFar := capture(&os.Stdout)
		stderr, stderrDone, _ := capture(&os.Stderr)
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		logsetup.SetLogger(logsetup.LogSettings{}, true)
		go func() { errc <- c.Execute(ctx) }()
		Eventually(outSoFar).WithTimeout(15 * time.Second).Should(ContainSubstring("\n"))
		cancel()
		var err error
		Eventually(errc).WithTimeout(15 * time.Second).Should(Receive(&err))
		out := stdout()
		_ = stderr()
		stdoutDone()
		stderrDone()
		logsetup.SetLogger(logsetup.LogSettings{}, false)
		Expect(err).ToNot(HaveOccurred())
		var raw map[string]any
		Expect(json.Unmarshal([]byte(strings.TrimSpace(out)), &raw)).To(Succeed())
		Expect(raw).To(HaveKeyWithValue("tokens", true))
		Expect(raw).ToNot(HaveKey("claim_code"))
		Expect(raw["admin_command"]).To(BeElementOf("", nil))
	})
})

var _ = Describe("deny file", func() {
	write := func(path, body string, mtime time.Time) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(body), 0o600)).To(Succeed())
		Expect(os.Chtimes(path, mtime, mtime)).To(Succeed())
	}

	// watch runs the reload loop of d until the spec ends and checks that it
	// stops.
	watch := func(d *relaycmd.DenyFile) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.Watch(ctx, 10*time.Millisecond)
		}()
		DeferCleanup(func() {
			cancel()
			Eventually(done).Should(BeClosed(), "the reload loop stops with its context")
		})
	}

	It("reloads in the background when the mtime changes", func() {
		path := filepath.Join(GinkgoT().TempDir(), "deny.txt")
		t0 := time.Now().Add(-time.Hour)
		write(path, "acme\n", t0)
		d, err := relaycmd.NewDenyFile(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(d.Tenants()).To(Equal(map[string]bool{"acme": true}))
		watch(d)
		write(path, "acme\nbeta\n", t0.Add(time.Minute))
		Eventually(d.Tenants).Should(Equal(map[string]bool{"acme": true, "beta": true}))
	})

	It("does not touch the file when the gate asks for the list", func() {
		path := filepath.Join(GinkgoT().TempDir(), "deny.txt")
		t0 := time.Now().Add(-time.Hour)
		write(path, "acme\n", t0)
		d, err := relaycmd.NewDenyFile(path)
		Expect(err).ToNot(HaveOccurred())
		// Without the loop, a change is never read by Tenants itself.
		write(path, "acme\nbeta\n", t0.Add(time.Minute))
		Consistently(d.Tenants).WithTimeout(100 * time.Millisecond).Should(HaveLen(1))
	})

	It("keeps the last good list when the file vanishes or cannot be read", func() {
		path := filepath.Join(GinkgoT().TempDir(), "deny.txt")
		write(path, "acme\n", time.Now().Add(-time.Hour))
		d, err := relaycmd.NewDenyFile(path)
		Expect(err).ToNot(HaveOccurred())
		watch(d)
		Expect(os.Remove(path)).To(Succeed())
		Consistently(d.Tenants).WithTimeout(100 * time.Millisecond).Should(Equal(map[string]bool{"acme": true}))
	})

	It("fails at start when the file is missing", func() {
		_, err := relaycmd.NewDenyFile(filepath.Join(GinkgoT().TempDir(), "none"))
		Expect(err).To(HaveOccurred())
	})
})

// capture redirects *f to a pipe. The first function returns what was
// written and closes the writer; the second restores *f; the third returns
// what was written so far, for Eventually.
func capture(f **os.File) (func() string, func(), func() string) {
	old := *f
	r, w, err := os.Pipe()
	Expect(err).ToNot(HaveOccurred())
	*f = w
	var mu sync.Mutex
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 4096)
		for {
			n, err := r.Read(b)
			mu.Lock()
			buf.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	soFar := func() string {
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}
	read := func() string {
		_ = w.Close()
		<-done
		return soFar()
	}
	return read, func() { *f = old }, soFar
}
