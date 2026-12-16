package oci_test

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/LocalAI/pkg/oci"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A registry names its token server in the 401 it answers. A credential an
// add-on set must not follow that name to a host nobody listed.
var _ = Describe("a managed registry credential", func() {
	const password = "managed-secret"
	var (
		mu       sync.Mutex
		received map[string][]string
		realm    string
		redirect string
	)

	BeforeEach(func() {
		received, realm, redirect = map[string][]string{}, "token.example", ""
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := strings.TrimSuffix(r.Host, ":443")
			mu.Lock()
			if h := r.Header.Get("Authorization"); h != "" {
				received[host] = append(received[host], h)
			}
			mu.Unlock()
			switch {
			case r.URL.Path == "/token":
				if redirect != "" && host == realm {
					http.Redirect(w, r, "https://"+redirect+"/token", http.StatusTemporaryRedirect)
					return
				}
				_, _ = w.Write([]byte(`{"token":"issued","access_token":"issued"}`))
			case r.Header.Get("Authorization") != "Bearer issued":
				w.Header().Set("WWW-Authenticate", `Bearer realm="https://`+realm+`/token",service="registry"`)
				w.WriteHeader(http.StatusUnauthorized)
			default:
				w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
				w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
				w.Header().Set("Content-Length", "2")
				if r.Method != http.MethodHead {
					_, _ = w.Write([]byte("{}"))
				}
			}
		}))
		DeferCleanup(server.Close)
		original := http.DefaultTransport
		transport := original.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- test server
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
		http.DefaultTransport = transport
		DeferCleanup(func() { http.DefaultTransport = original })

		empty := GinkgoT().TempDir()
		GinkgoT().Setenv("DOCKER_CONFIG", empty)
		previous := credentials.Default()
		DeferCleanup(func() { credentials.SetDefault(previous) })
	})

	managed := func(allowed ...string) {
		s, err := credentials.NewManaged([]credentials.ManagedRule{{Host: "registry.example", Username: "box", Password: password, AllowedHosts: allowed}})
		Expect(err).NotTo(HaveOccurred())
		credentials.SetDefault(credentials.Merge(nil, s))
	}
	got := func(host string) []string {
		mu.Lock()
		defer mu.Unlock()
		return received[host]
	}
	paths := map[string]func() error{
		"go-containerregistry": func() error {
			_, err := oci.GetImageDigest("registry.example/lib:latest", "linux/amd64", nil, nil)
			return err
		},
		"ORAS": func() error {
			_, err := oci.ResolveArtifactDigestRef(context.Background(), "registry.example/lib:latest")
			return err
		},
	}

	for client, pull := range paths {
		Context("with "+client, func() {
			It("reaches a token server the add-on lists", func() {
				managed("registry.example", "token.example")
				Expect(pull()).To(Succeed())
				Expect(got("token.example")).NotTo(BeEmpty())
			})

			It("never reaches a token server it does not list, and says which", func() {
				managed("registry.example")
				err := pull()
				Expect(err).To(MatchError(ContainSubstring("token.example")))
				Expect(err.Error()).NotTo(ContainSubstring(password))
				Expect(got("token.example")).To(BeEmpty())
			})

			It("does not follow a redirect of a listed token server", func() {
				redirect = "sub.token.example"
				managed("registry.example", "token.example")
				_ = pull()
				Expect(got("token.example")).NotTo(BeEmpty())
				Expect(got("sub.token.example")).To(BeEmpty())
			})

			It("leaves the operator's credential as it was", func() {
				file := filepath.Join(GinkgoT().TempDir(), "credentials.yaml")
				Expect(os.WriteFile(file, []byte("- match: registry.example\n  username: op\n  password: operator-secret\n"), 0600)).To(Succeed())
				s, err := credentials.Load(file, os.LookupEnv)
				Expect(err).NotTo(HaveOccurred())
				credentials.SetDefault(s)
				Expect(pull()).To(Succeed())
				Expect(got("token.example")).NotTo(BeEmpty())
			})

			// A login the operator made beats what an add-on stored.
			It("yields to the docker login of the operator", func() {
				dir := GinkgoT().TempDir()
				GinkgoT().Setenv("DOCKER_CONFIG", dir)
				// b3A6ZG9ja2VyLXNlY3JldA== is op:docker-secret
				Expect(os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"auths":{"registry.example":{"auth":"b3A6ZG9ja2VyLXNlY3JldA=="}}}`), 0600)).To(Succeed())
				managed("registry.example", "token.example")
				Expect(pull()).To(Succeed())
				Expect(got("token.example")).To(ContainElement("Basic b3A6ZG9ja2VyLXNlY3JldA=="))
			})
		})
	}
})
