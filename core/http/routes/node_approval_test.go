package routes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The approval of a node is a record of its own. The status of a node says
// whether it is reachable now, and changes with restarts, drains and missed
// heartbeats; none of those may change whether an admin approved the node.
// These specs drive the node routes as a worker does, on a SQLite registry.
var _ = Describe("The approval state of a node over the node routes", func() {
	const regToken = "shared-registration-token"

	var (
		e        *echo.Echo
		registry *nodes.NodeRegistry
		tokens   *cluster.JoinTokenStore
	)

	type answer struct {
		code int
		body map[string]any
		raw  string
	}
	call := func(method, path, body, bearer string) answer {
		GinkgoHelper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		out := answer{code: rec.Code, raw: rec.Body.String()}
		_ = json.Unmarshal(rec.Body.Bytes(), &out.body)
		return out
	}
	// join registers a new worker with the registration token, for the tunnel
	// route, and returns the answer.
	join := func(name string) answer {
		GinkgoHelper()
		a := call(http.MethodPost, "/api/node/register",
			`{"name":"`+name+`","token":"`+regToken+`","routes":["tunnel"],"routable":false}`, "")
		Expect(a.code).To(Equal(http.StatusCreated), a.raw)
		return a
	}
	// again registers a worker that restarted: with its own credential.
	again := func(name, credential, extra string) answer {
		GinkgoHelper()
		a := call(http.MethodPost, "/api/node/register",
			`{"name":"`+name+`","routes":["tunnel"],"routable":false`+extra+`}`, credential)
		Expect(a.code).To(Equal(http.StatusCreated), a.raw)
		return a
	}
	str := func(a answer, key string) string {
		GinkgoHelper()
		v, _ := a.body[key].(string)
		return v
	}
	statusOf := func(id string) string {
		GinkgoHelper()
		n, err := registry.Get(GinkgoT().Context(), id)
		Expect(err).ToNot(HaveOccurred())
		return n.Status
	}
	// tunnel dials the connect route with the tunnel credential of a node and
	// returns the status. The dial is no websocket, so a node that is admitted
	// gets 400 from the upgrade, and a node that waits for approval gets 403.
	tunnelDial := func(id, tunnelToken string) int {
		GinkgoHelper()
		return call(http.MethodGet, tunnel.ConnectPath+"?id="+id, "", tunnelToken).code
	}
	approve := func(id string) {
		GinkgoHelper()
		a := call(http.MethodPost, "/api/nodes/"+id+"/approve", "", "")
		Expect(a.code).To(Equal(http.StatusOK), a.raw)
	}
	mintJoinToken := func(autoApprove bool) string {
		GinkgoHelper()
		token, _, err := tokens.Mint(GinkgoT().Context(), cluster.JoinTokenRequest{AutoApprove: autoApprove, CreatedBy: "spec"})
		Expect(err).ToNot(HaveOccurred())
		return token
	}

	setup := func(autoApprove bool) {
		GinkgoHelper()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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

		e = echo.New()
		noAuth := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
		RegisterNodeSelfServiceRoutes(e, registry, regToken, autoApprove, nil, "", natsauth.Config{},
			localai.WithJoinTokens(tokens, cluster.NewJoinFailureLimiter(100, 0)))
		RegisterNodeAdminRoutes(e, registry, nil, nil, nil, nil, noAuth, nil, "", regToken, natsauth.Config{}, nil, nil)
		RegisterClusterRoutes(e, registry, tunnel.NewRegistry(nil, "spec"), nil, nil)
	}

	Context("when an admin must approve a node", func() {
		BeforeEach(func() { setup(false) })

		It("holds a new node, and refuses its tunnel", func() {
			a := join("w1")
			Expect(str(a, "status")).To(Equal(nodes.StatusPending))
			Expect(a.body).ToNot(HaveKey("nats_jwt"))
			Expect(tunnelDial(str(a, "id"), str(a, "tunnel_token"))).To(Equal(http.StatusForbidden))
		})

		DescribeTable("keeps a node that was never approved waiting when it leaves and registers again",
			func(method, suffix string) {
				a := join("w1")
				id, credential := str(a, "id"), str(a, "node_token")
				Expect(str(a, "status")).To(Equal(nodes.StatusPending))

				Expect(call(method, "/api/node/"+id+suffix, "", credential).code).To(Equal(http.StatusOK))
				Expect(statusOf(id)).To(Equal(nodes.StatusPending))
				// The tunnel credential of the first registration opens nothing.
				Expect(tunnelDial(id, str(a, "tunnel_token"))).To(Equal(http.StatusForbidden))

				b := again("w1", credential, "")
				Expect(str(b, "id")).To(Equal(id))
				Expect(str(b, "status")).To(Equal(nodes.StatusPending))
				Expect(statusOf(id)).To(Equal(nodes.StatusPending))
				Expect(b.body).ToNot(HaveKey("nats_jwt"))
				Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusForbidden))
			},
			Entry("with POST /api/node/:id/deregister", http.MethodPost, "/deregister"),
			Entry("with DELETE /api/node/:id", http.MethodDelete, ""),
		)

		It("keeps a node that was never approved waiting through its own drain and resume", func() {
			a := join("w1")
			id, credential := str(a, "id"), str(a, "node_token")
			Expect(call(http.MethodPost, "/api/node/"+id+"/deregister", "", credential).code).To(Equal(http.StatusOK))
			for _, step := range []string{"/drain", "/drain?force=true", "/resume", "/heartbeat"} {
				call(http.MethodPost, "/api/node/"+id+step, `{}`, credential)
				Expect(statusOf(id)).To(Equal(nodes.StatusPending), step)
			}
			Expect(tunnelDial(id, str(a, "tunnel_token"))).To(Equal(http.StatusForbidden))
		})

		It("keeps the approval of a node that leaves and registers again with its own credential", func() {
			a := join("w1")
			id, credential := str(a, "id"), str(a, "node_token")
			approve(id)
			Expect(statusOf(id)).To(Equal(nodes.StatusHealthy))
			Expect(tunnelDial(id, str(a, "tunnel_token"))).To(Equal(http.StatusBadRequest))

			Expect(call(http.MethodPost, "/api/node/"+id+"/deregister", "", credential).code).To(Equal(http.StatusOK))
			Expect(statusOf(id)).To(Equal(nodes.StatusOffline))

			b := again("w1", credential, "")
			Expect(str(b, "status")).To(Equal(nodes.StatusHealthy))
			Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusBadRequest))
		})

		It("approves a node once: a second approval is refused, and the first one holds", func() {
			a := join("w1")
			id := str(a, "id")
			approve(id)
			Expect(call(http.MethodPost, "/api/nodes/"+id+"/approve", "", "").code).To(Equal(http.StatusBadRequest))
			Expect(statusOf(id)).To(Equal(nodes.StatusHealthy))
		})

		It("approves at once a node that joins with a join token that says so, and keeps that approval", func() {
			a := call(http.MethodPost, "/api/node/register",
				`{"name":"w-auto","join_token":"`+mintJoinToken(true)+`","routes":["tunnel"],"routable":false}`, "")
			Expect(a.code).To(Equal(http.StatusCreated), a.raw)
			Expect(str(a, "status")).To(Equal(nodes.StatusHealthy))
			id, credential := str(a, "id"), str(a, "node_token")
			Expect(call(http.MethodPost, "/api/node/"+id+"/deregister", "", credential).code).To(Equal(http.StatusOK))
			Expect(str(again("w-auto", credential, ""), "status")).To(Equal(nodes.StatusHealthy))
		})
	})

	Context("when nodes are approved at once", func() {
		BeforeEach(func() { setup(true) })

		It("serves a node from its first registration and after every restart", func() {
			a := join("w1")
			id, credential := str(a, "id"), str(a, "node_token")
			Expect(str(a, "status")).To(Equal(nodes.StatusHealthy))
			Expect(tunnelDial(id, str(a, "tunnel_token"))).To(Equal(http.StatusBadRequest))

			Expect(call(http.MethodPost, "/api/node/"+id+"/deregister", "", credential).code).To(Equal(http.StatusOK))
			Expect(statusOf(id)).To(Equal(nodes.StatusOffline))
			Expect(str(again("w1", credential, ""), "status")).To(Equal(nodes.StatusHealthy))
			// A worker that lost its credential registers with the token again.
			Expect(str(join("w1"), "status")).To(Equal(nodes.StatusHealthy))
		})
	})
})
