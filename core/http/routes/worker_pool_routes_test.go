package routes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/natsauth"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The routes of a worker pool: a single-machine instance with a SQLite
// registry, no NATS and no accounts. The stores are the real ones on a SQLite
// file, as the pool opens them.
var _ = Describe("Worker pool routes on SQLite", func() {
	const poolSecret = "the-secret-of-the-pool-0123456789abcdef0123456789abcdef"

	var (
		e        *echo.Echo
		registry *nodes.NodeRegistry
		tokens   *cluster.JoinTokenStore
		settings *cluster.SettingsStore
	)

	// request builds a request as the server sees one from this machine,
	// with no proxy. change edits it.
	request := func(method, path, body string, change func(*http.Request)) *httptest.ResponseRecorder {
		GinkgoHelper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:51234"
		req.Host = "127.0.0.1:8080"
		if change != nil {
			change(req)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	mint := func(change func(*http.Request)) *httptest.ResponseRecorder {
		GinkgoHelper()
		return request(http.MethodPost, ClusterJoinTokensPath, `{"routes":["websocket"]}`, change)
	}
	listed := func() []map[string]any {
		GinkgoHelper()
		rec := request(http.MethodGet, ClusterJoinTokensPath, "", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var out []map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		return out
	}
	// With authentication off the admin middleware lets every caller through.
	noAuth := func(next echo.HandlerFunc) echo.HandlerFunc { return next }

	BeforeEach(func() {
		db, err := auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "workers.db"))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		tokens, err = cluster.NewJoinTokenStore(db)
		Expect(err).ToNot(HaveOccurred())
		settings, err = cluster.NewSettingsStore(db)
		Expect(err).ToNot(HaveOccurred())

		e = echo.New()
		RegisterClusterAdminRoutes(e, noAuth, ClusterAdmin{
			Settings:   settings,
			JoinTokens: tokens,
			MintGuard:  middleware.RequireLocalOperator(LocalOperatorJoinTokenMessage("0.0.0.0:8080")),
		})
		RegisterNodeSelfServiceRoutes(e, registry, poolSecret, false, nil, "", natsauth.Config{},
			localai.WithJoinTokens(tokens, cluster.NewJoinFailureLimiter(10, 0)),
			localai.WithRegistrationSecret(),
		)
		// A worker pool with authentication off, as the server configures it.
		poolConfig := &config.ApplicationConfig{DataPath: GinkgoT().TempDir(), APIAddress: "0.0.0.0:8080"}
		config.WithAcceptWorkers(poolConfig)
		RegisterNodeAdminRoutes(e, registry, nil, nil, nil, poolConfig, noAuth, nil, "", poolSecret, natsauth.Config{}, nil, nil)
	})

	// pendingNode joins a worker with a join token and returns its id.
	pendingNode := func(name string) string {
		GinkgoHelper()
		rec := mint(nil)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		var minted struct {
			Token string `json:"token"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &minted)).To(Succeed())
		reg := request(http.MethodPost, "/api/node/register", `{"name":"`+name+`","join_token":"`+minted.Token+`"}`,
			func(r *http.Request) { r.RemoteAddr = "192.168.1.30:40000" })
		Expect(reg.Code).To(Equal(http.StatusCreated), reg.Body.String())
		node, err := registry.GetByName(GinkgoT().Context(), name)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Status).To(Equal(nodes.StatusPending))
		return node.ID
	}
	statusOf := func(id string) string {
		GinkgoHelper()
		node, err := registry.Get(GinkgoT().Context(), id)
		Expect(err).ToNot(HaveOccurred())
		return node.Status
	}

	Describe("approving a worker that waits, with authentication off", func() {
		It("is allowed to the operator on this machine", func() {
			id := pendingNode("w-local")
			rec := request(http.MethodPost, "/api/nodes/"+id+"/approve", "", nil)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(statusOf(id)).To(Equal(nodes.StatusHealthy))
		})

		DescribeTable("is refused, and the worker keeps waiting",
			func(change func(*http.Request)) {
				id := pendingNode("w-remote")
				rec := request(http.MethodPost, "/api/nodes/"+id+"/approve", "", change)
				Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
				Expect(rec.Body.String()).To(ContainSubstring("http://127.0.0.1:8080/api/nodes/"))
				Expect(statusOf(id)).To(Equal(nodes.StatusPending))
			},
			Entry("to another machine", func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" }),
			Entry("to the worker itself", func(r *http.Request) { r.RemoteAddr = "192.168.1.30:40000" }),
			Entry("to another machine that claims to be this one", func(r *http.Request) {
				r.RemoteAddr = "192.168.1.20:40000"
				r.Header.Set("X-Forwarded-For", "127.0.0.1")
			}),
			Entry("through a proxy on this machine (X-Forwarded-For)", func(r *http.Request) {
				r.Header.Set("X-Forwarded-For", "203.0.113.9")
			}),
			Entry("through a proxy on this machine (Forwarded)", func(r *http.Request) {
				r.Header.Set("Forwarded", "for=203.0.113.9;proto=https")
			}),
			Entry("through a proxy that sets only the public name", func(r *http.Request) {
				r.Host = "localai.example.com"
			}),
			Entry("to a page of another site in a browser on this machine", func(r *http.Request) {
				r.Header.Set("Origin", "https://evil.example")
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			}),
			Entry("to a name that was rebound to this machine", func(r *http.Request) {
				r.Host = "evil.example:8080"
				r.Header.Set("Origin", "http://evil.example:8080")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			}),
		)

		It("has no other admin route that ends the wait", func() {
			id := pendingNode("w-wait")
			remote := func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" }
			for _, path := range []string{"/resume", "/drain"} {
				rec := request(http.MethodPost, "/api/nodes/"+id+path, "", remote)
				Expect(rec.Code).To(BeNumerically(">=", 400), path+": "+rec.Body.String())
				Expect(statusOf(id)).To(Equal(nodes.StatusPending), path)
			}
			// The rest of the admin API of the nodes follows the normal rule.
			Expect(request(http.MethodGet, "/api/nodes", "", remote).Code).To(Equal(http.StatusOK))
		})
	})

	Describe("approving a worker outside a pool with authentication off", func() {
		// Distributed mode, and a pool with accounts: the admin middleware
		// decides, from any machine.
		DescribeTable("is not bound to this machine",
			func(configure func(*config.ApplicationConfig)) {
				cfg := &config.ApplicationConfig{DataPath: GinkgoT().TempDir()}
				configure(cfg)
				e = echo.New()
				RegisterNodeAdminRoutes(e, registry, nil, nil, nil, cfg, noAuth, nil, "", poolSecret, natsauth.Config{}, nil, nil)
				node := &nodes.BackendNode{Name: "w-far", NodeType: nodes.NodeTypeBackend, Address: "192.168.1.30:50051"}
				Expect(registry.Register(GinkgoT().Context(), node, false)).To(Succeed())
				rec := request(http.MethodPost, "/api/nodes/"+node.ID+"/approve", "", func(r *http.Request) {
					r.RemoteAddr = "192.168.1.20:40000"
					r.Host = "localai.example.com"
					r.Header.Set("X-Forwarded-For", "203.0.113.9")
				})
				Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
				Expect(statusOf(node.ID)).To(Equal(nodes.StatusHealthy))
			},
			Entry("distributed mode", func(c *config.ApplicationConfig) {
				c.Distributed.Enabled = true
				c.Auth.Enabled = true
			}),
			Entry("a pool with authentication on", func(c *config.ApplicationConfig) {
				config.WithAcceptWorkers(c)
				c.Auth.Enabled = true
			}),
			Entry("no pool at all", func(*config.ApplicationConfig) {}),
		)

		It("takes a nil configuration, as some callers pass", func() {
			e = echo.New()
			RegisterNodeAdminRoutes(e, registry, nil, nil, nil, nil, noAuth, nil, "", poolSecret, natsauth.Config{}, nil, nil)
			node := &nodes.BackendNode{Name: "w-nil", NodeType: nodes.NodeTypeBackend, Address: "192.168.1.30:50051"}
			Expect(registry.Register(GinkgoT().Context(), node, false)).To(Succeed())
			rec := request(http.MethodPost, "/api/nodes/"+node.ID+"/approve", "", func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" })
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		})
	})

	Describe("making a join token with authentication off", func() {
		It("is allowed to the operator on this machine", func() {
			rec := mint(nil)
			Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
			Expect(rec.Body.String()).To(ContainSubstring(`"token":"ljt_`))
			Expect(listed()).To(HaveLen(1))
		})

		DescribeTable("is refused, and no token is made",
			func(change func(*http.Request)) {
				rec := mint(change)
				Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
				Expect(rec.Body.String()).ToNot(ContainSubstring("ljt_"))
				Expect(rec.Body.String()).To(ContainSubstring("http://127.0.0.1:8080" + ClusterJoinTokensPath))
				Expect(listed()).To(BeEmpty())
			},
			Entry("to another machine", func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" }),
			Entry("to another machine that claims to be this one", func(r *http.Request) {
				r.RemoteAddr = "192.168.1.20:40000"
				r.Header.Set("X-Forwarded-For", "127.0.0.1")
			}),
			Entry("through a proxy on this machine (X-Forwarded-For)", func(r *http.Request) {
				r.Header.Set("X-Forwarded-For", "203.0.113.9")
			}),
			Entry("through a proxy on this machine (Forwarded)", func(r *http.Request) {
				r.Header.Set("Forwarded", "for=203.0.113.9;proto=https")
			}),
			Entry("through a proxy on this machine (X-Real-IP)", func(r *http.Request) {
				r.Header.Set("X-Real-IP", "203.0.113.9")
			}),
			Entry("through a proxy that sets only the public name", func(r *http.Request) {
				r.Host = "localai.example.com"
			}),
			Entry("to a page of another site in a browser on this machine", func(r *http.Request) {
				r.Header.Set("Origin", "https://evil.example")
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			}),
			Entry("to a page of another site in a browser that sends no fetch metadata", func(r *http.Request) {
				r.Header.Set("Origin", "https://evil.example")
			}),
			Entry("to a name that was rebound to this machine", func(r *http.Request) {
				r.Host = "evil.example:8080"
				r.Header.Set("Origin", "http://evil.example:8080")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			}),
		)

		It("does not guard the list and the revocation: they give no access to a new machine", func() {
			Expect(mint(nil).Code).To(Equal(http.StatusCreated))
			remote := func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" }
			rec := request(http.MethodGet, ClusterJoinTokensPath, "", remote)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Body.String()).ToNot(ContainSubstring("ljt_"))
			id := listed()[0]["id"].(string)
			Expect(request(http.MethodDelete, ClusterJoinTokensPath+"/"+id, "", remote).Code).To(Equal(http.StatusOK))
		})
	})

	It("has no cluster settings API: a pool has no NATS and no other frontend", func() {
		Expect(request(http.MethodGet, ClusterSettingsPath, "", nil).Code).To(Equal(http.StatusServiceUnavailable))
		Expect(request(http.MethodPut, ClusterSettingsPath, `{}`, nil).Code).To(Equal(http.StatusServiceUnavailable))
	})

	Describe("registering a worker", func() {
		register := func(body, bearer string) *httptest.ResponseRecorder {
			GinkgoHelper()
			return request(http.MethodPost, "/api/node/register", body, func(r *http.Request) {
				// A worker is on another machine.
				r.RemoteAddr = "192.168.1.30:40000"
				if bearer != "" {
					r.Header.Set("Authorization", "Bearer "+bearer)
				}
			})
		}
		names := func() []string {
			GinkgoHelper()
			all, err := registry.List(GinkgoT().Context())
			Expect(err).ToNot(HaveOccurred())
			out := make([]string, 0, len(all))
			for _, n := range all {
				out = append(out, n.Name+"/"+n.Status)
			}
			return out
		}

		It("is refused with no secret, a wrong secret and a join token that does not exist", func() {
			Expect(register(`{"name":"w","address":"192.168.1.30:50051"}`, "").Code).To(Equal(http.StatusUnauthorized))
			Expect(register(`{"name":"w","address":"192.168.1.30:50051"}`, "guess").Code).To(Equal(http.StatusUnauthorized))
			Expect(register(`{"name":"w","join_token":"ljt_0000000000000000.nope"}`, "").Code).To(Equal(http.StatusUnauthorized))
			Expect(names()).To(BeEmpty())
		})

		It("takes a join token once, and the worker waits for the operator", func() {
			rec := mint(nil)
			Expect(rec.Code).To(Equal(http.StatusCreated))
			var minted struct {
				Token string `json:"token"`
			}
			Expect(json.Unmarshal(rec.Body.Bytes(), &minted)).To(Succeed())

			body := `{"name":"w1","join_token":"` + minted.Token + `"}`
			first := register(body, "")
			Expect(first.Code).To(Equal(http.StatusCreated), first.Body.String())
			Expect(names()).To(ConsistOf("w1/" + nodes.StatusPending))

			second := register(`{"name":"w2","join_token":"`+minted.Token+`"}`, "")
			Expect(second.Code).To(Equal(http.StatusUnauthorized), second.Body.String())
			Expect(names()).To(ConsistOf("w1/" + nodes.StatusPending))
		})
	})
})

var _ = Describe("Cluster admin routes outside a cluster", func() {
	It("answer 503 for the join tokens and the settings", func() {
		e := echo.New()
		RegisterClusterAdminRoutes(e, func(next echo.HandlerFunc) echo.HandlerFunc { return next }, ClusterAdmin{})
		for _, r := range [][2]string{
			{http.MethodPost, ClusterJoinTokensPath},
			{http.MethodGet, ClusterJoinTokensPath},
			{http.MethodDelete, ClusterJoinTokensPath + "/x"},
			{http.MethodGet, ClusterSettingsPath},
			{http.MethodPut, ClusterSettingsPath},
		} {
			req := httptest.NewRequest(r[0], r[1], strings.NewReader(`{}`))
			req.RemoteAddr = "127.0.0.1:51234"
			req.Host = "127.0.0.1:8080"
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusServiceUnavailable), r[0]+" "+r[1])
		}
	})
})
