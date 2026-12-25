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
	"github.com/mudler/LocalAI/core/services/workerctl"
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
	const sharedToken = "shared-registration-token"

	var (
		e        *echo.Echo
		db       *gorm.DB
		registry *nodes.NodeRegistry
		tokens   *cluster.JoinTokenStore
		// regToken is the registration token of the frontend, and empty for
		// a frontend with open registration.
		regToken string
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

	setup := func(autoApprove bool, registrationToken string) {
		GinkgoHelper()
		regToken = registrationToken
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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
			localai.WithJoinTokens(tokens, cluster.NewJoinFailureLimiter(100, 0)),
			localai.WithWorkerToken(workerctl.WorkerAuthToken(sharedToken)))
		RegisterNodeAdminRoutes(e, registry, nil, nil, nil, nil, noAuth, nil, "", regToken, natsauth.Config{}, nil, nil)
		RegisterClusterRoutes(e, registry, tunnel.NewRegistry(nil, "spec"), nil, nil)
	}

	Context("when an admin must approve a node", func() {
		BeforeEach(func() { setup(false, sharedToken) })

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

	// The approval belongs to the node that holds the credential. A
	// registration that does not present it is a new holder of the name: it
	// gets a credential of its own, and it waits for approval as a new node
	// does.
	Context("when a registration takes the name of an approved node", func() {
		var id, credential, tunnelToken string

		BeforeEach(func() {
			setup(false, sharedToken)
			a := join("w1")
			id, credential, tunnelToken = str(a, "id"), str(a, "node_token"), str(a, "tunnel_token")
			approve(id)
			Expect(tunnelDial(id, tunnelToken)).To(Equal(http.StatusBadRequest))
		})

		waits := func(b answer) {
			GinkgoHelper()
			Expect(str(b, "id")).To(Equal(id))
			Expect(str(b, "status")).To(Equal(nodes.StatusPending))
			Expect(statusOf(id)).To(Equal(nodes.StatusPending))
			Expect(b.body).ToNot(HaveKey("nats_jwt"))
			// Neither the credentials of the node before nor the new ones
			// open a tunnel.
			Expect(tunnelDial(id, tunnelToken)).ToNot(Equal(http.StatusBadRequest))
			Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusForbidden))
		}

		It("makes it wait for approval when it comes with the registration token", func() {
			b := join("w1")
			waits(b)
			// The credential of the node before stopped working, as it always did.
			Expect(call(http.MethodPost, "/api/node/"+id+"/heartbeat", `{}`, credential).code).To(Equal(http.StatusUnauthorized))
			c := again("w1", str(b, "node_token"), "")
			Expect(str(c, "status")).To(Equal(nodes.StatusPending))

			approve(id)
			Expect(statusOf(id)).To(Equal(nodes.StatusHealthy))
			Expect(tunnelDial(id, str(c, "tunnel_token"))).To(Equal(http.StatusBadRequest))
		})

		It("makes it wait for approval when it comes with a join token", func() {
			b := call(http.MethodPost, "/api/node/register",
				`{"name":"w1","join_token":"`+mintJoinToken(false)+`","routes":["tunnel"],"routable":false}`, "")
			Expect(b.code).To(Equal(http.StatusCreated), b.raw)
			waits(b)
		})

		It("approves it at once when its join token says so", func() {
			b := call(http.MethodPost, "/api/node/register",
				`{"name":"w1","join_token":"`+mintJoinToken(true)+`","routes":["tunnel"],"routable":false}`, "")
			Expect(b.code).To(Equal(http.StatusCreated), b.raw)
			Expect(str(b, "status")).To(Equal(nodes.StatusHealthy))
			Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusBadRequest))
		})

		It("makes a node that changes its type wait for approval, also with its own credential", func() {
			b := again("w1", credential, `,"node_type":"agent"`)
			Expect(str(b, "status")).To(Equal(nodes.StatusPending))
			Expect(statusOf(id)).To(Equal(nodes.StatusPending))
			Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusForbidden))
		})
	})

	Context("when registration is open and an admin must approve a node", func() {
		BeforeEach(func() { setup(false, "") })

		open := func(name string) answer {
			GinkgoHelper()
			return call(http.MethodPost, "/api/node/register", `{"name":"`+name+`","routes":["tunnel"],"routable":false}`, "")
		}

		It("refuses the name of a node that holds a credential", func() {
			a := open("w1")
			Expect(a.code).To(Equal(http.StatusCreated), a.raw)
			approve(str(a, "id"))
			Expect(open("w1").code).To(Equal(http.StatusConflict))
			Expect(statusOf(str(a, "id"))).To(Equal(nodes.StatusHealthy))
		})

		It("makes the new holder of the name of an approved node with no credential wait for approval", func() {
			a := open("w1")
			id := str(a, "id")
			approve(id)
			// A node of a version before the credentials has none.
			Expect(db.Model(&nodes.BackendNode{}).Where("id = ?", id).Update("node_token_hash", "").Error).To(Succeed())

			b := open("w1")
			Expect(b.code).To(Equal(http.StatusCreated), b.raw)
			Expect(str(b, "status")).To(Equal(nodes.StatusPending))
			Expect(tunnelDial(id, str(b, "tunnel_token"))).To(Equal(http.StatusForbidden))
		})
	})

	// The data plane token is the one bearer token between the frontends and
	// every worker. A node gets it when it is approved, and not before. A
	// node that waits gets a value of its own in its place, with
	// worker_token_held: a worker of an earlier version starts its servers
	// with what it is given, and must not start them with nothing.
	Context("the data plane token of a node that waits for approval", func() {
		dataToken := workerctl.WorkerAuthToken(sharedToken)

		BeforeEach(func() { setup(false, sharedToken) })

		joinWith := func(name string, autoApprove bool) answer {
			GinkgoHelper()
			a := call(http.MethodPost, "/api/node/register",
				`{"name":"`+name+`","join_token":"`+mintJoinToken(autoApprove)+`","routes":["tunnel"],"routable":false}`, "")
			Expect(a.code).To(Equal(http.StatusCreated), a.raw)
			return a
		}
		held := func(a answer) string {
			GinkgoHelper()
			Expect(a.body).To(HaveKeyWithValue("worker_token_held", true), a.raw)
			placeholder := str(a, "worker_token")
			Expect(placeholder).ToNot(BeEmpty(), "a worker of an earlier version must not get an empty token")
			Expect(placeholder).ToNot(Equal(dataToken))
			Expect(a.raw).ToNot(ContainSubstring(dataToken))
			return placeholder
		}
		given := func(a answer) {
			GinkgoHelper()
			Expect(str(a, "worker_token")).To(Equal(dataToken), a.raw)
			Expect(a.body).ToNot(HaveKey("worker_token_held"))
		}

		It("is held until the node is approved, and given at the next registration", func() {
			a := joinWith("w1", false)
			id, credential := str(a, "id"), str(a, "node_token")
			first := held(a)
			// Every answer carries another value: it is not a token of anything.
			Expect(held(again("w1", credential, ""))).ToNot(Equal(first))
			Expect(held(call(http.MethodPost, "/api/node/register", `{"name":"w1"}`, credential))).ToNot(BeEmpty())

			approve(id)
			given(again("w1", credential, ""))
			// An approved worker that stops and starts again gets it as before.
			Expect(call(http.MethodPost, "/api/node/"+id+"/deregister", "", credential).code).To(Equal(http.StatusOK))
			given(again("w1", credential, ""))
		})

		It("does not come with the approval answer", func() {
			a := joinWith("w1", false)
			b := call(http.MethodPost, "/api/nodes/"+str(a, "id")+"/approve", "", "")
			Expect(b.code).To(Equal(http.StatusOK))
			Expect(b.raw).ToNot(ContainSubstring(dataToken))
		})

		It("is given at once to a node that its join token approves", func() {
			given(joinWith("w1", true))
		})

		It("is held for an agent node that waits", func() {
			a := call(http.MethodPost, "/api/node/register",
				`{"name":"agent-1","node_type":"agent","join_token":"`+mintJoinToken(false)+`","routes":["tunnel"]}`, "")
			Expect(a.code).To(Equal(http.StatusCreated), a.raw)
			held(a)
			approve(str(a, "id"))
			given(call(http.MethodPost, "/api/node/register", `{"name":"agent-1","node_type":"agent"}`, str(a, "node_token")))
		})

		It("is held again for a new holder of the name of an approved node", func() {
			a := joinWith("w1", false)
			approve(str(a, "id"))
			given(again("w1", str(a, "node_token"), ""))
			held(joinWith("w1", false))
		})

		It("is given to a node that holds the registration token, which the token derives from", func() {
			a := join("w1")
			Expect(str(a, "status")).To(Equal(nodes.StatusPending))
			given(a)
			// Also when it registers again with its own credential.
			given(again("w1", str(a, "node_token"), ""))
		})

		It("is held for a node that took the name of such a node with a join token", func() {
			a := join("w1")
			approve(str(a, "id"))
			b := joinWith("w1", false)
			held(b)
			held(again("w1", str(b, "node_token"), ""))
		})
	})

	Context("the data plane token when nodes are approved at once", func() {
		BeforeEach(func() { setup(true, sharedToken) })

		It("is given at the first registration, as before", func() {
			a := call(http.MethodPost, "/api/node/register",
				`{"name":"w1","join_token":"`+mintJoinToken(false)+`","routes":["tunnel"],"routable":false}`, "")
			Expect(a.code).To(Equal(http.StatusCreated), a.raw)
			Expect(str(a, "worker_token")).To(Equal(workerctl.WorkerAuthToken(sharedToken)))
			Expect(a.body).ToNot(HaveKey("worker_token_held"))
		})
	})

	Context("when nodes are approved at once", func() {
		BeforeEach(func() { setup(true, sharedToken) })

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
