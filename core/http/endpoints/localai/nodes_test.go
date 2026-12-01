package localai

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/nats-io/nkeys"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("token validation",
	func(expectedToken, providedToken string, wantMatch bool) {
		if expectedToken == "" {
			// No auth required — always matches
			Expect(wantMatch).To(BeTrue(), "no-auth should always pass")
			return
		}

		if providedToken == "" {
			Expect(wantMatch).To(BeFalse(), "empty token should be rejected")
			return
		}

		expectedHash := sha256.Sum256([]byte(expectedToken))
		providedHash := sha256.Sum256([]byte(providedToken))
		match := subtle.ConstantTimeCompare(expectedHash[:], providedHash[:]) == 1

		Expect(match).To(Equal(wantMatch))
	},
	Entry("matching tokens", "my-secret-token", "my-secret-token", true),
	Entry("mismatched tokens", "my-secret-token", "wrong-token", false),
	Entry("empty expected (no auth)", "", "any-token", true),
	Entry("empty provided when expected set", "my-secret-token", "", false),
)

var _ = Describe("Node HTTP handlers", func() {
	var (
		registry *nodes.NodeRegistry
	)

	BeforeEach(func() {
		db := testutil.SetupTestDB()
		var err error
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	Describe("RegisterNodeEndpoint", func() {
		It("binds, persists, and lists CPU telemetry", func() {
			e := echo.New()
			body := `{"name":"cpu-worker","address":"10.0.0.9:50051","cpu_logical_cores":12,"cpu_usage_percent":145,"cpu_load_1":2.5,"default_threads":6,"distributed_memory_eviction":"never"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()

			Expect(RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})(e.NewContext(req, rec))).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusCreated))

			node, err := registry.GetByName(context.Background(), "cpu-worker")
			Expect(err).ToNot(HaveOccurred())
			Expect(node.CPULogicalCores).To(Equal(uint64(12)))
			Expect(node.CPUUsagePercent).To(Equal(float64(100)))
			Expect(node.CPULoad1).To(Equal(2.5))
			Expect(node.DefaultThreads).To(Equal(6))
			Expect(node.WorkerLimits().DistributedMemoryEviction).To(HaveValue(Equal("never")))

			listRecorder := httptest.NewRecorder()
			listContext := e.NewContext(httptest.NewRequest(http.MethodGet, "/api/nodes", nil), listRecorder)
			Expect(ListNodesEndpoint(registry)(listContext)).To(Succeed())
			var listed []map[string]any
			Expect(json.Unmarshal(listRecorder.Body.Bytes(), &listed)).To(Succeed())
			Expect(listed).To(HaveLen(1))
			Expect(listed[0]).To(SatisfyAll(
				HaveKeyWithValue("cpu_logical_cores", float64(12)),
				HaveKeyWithValue("cpu_usage_percent", float64(100)),
				HaveKeyWithValue("cpu_load_1", 2.5),
				// One value in force per node, and where it comes from.
				HaveKeyWithValue("distributed_memory_eviction", map[string]any{"allowed": false, "source": "worker"}),
			))
		})

		It("registers a backend node and returns 201", func() {
			e := echo.New()
			body := `{"name":"worker-1","address":"10.0.0.1:50051"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusCreated))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp["name"]).To(Equal("worker-1"))
			Expect(resp["id"]).ToNot(BeEmpty())
			Expect(resp["status"]).To(Equal(nodes.StatusHealthy))
		})

		It("returns nats_jwt for the NATS route when account seed is configured", func() {
			akp, err := nkeys.CreateAccount()
			Expect(err).ToNot(HaveOccurred())
			seed, err := akp.Seed()
			Expect(err).ToNot(HaveOccurred())

			e := echo.New()
			body := `{"name":"worker-nats","address":"10.0.0.2:50051","routes":["nats"]}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			natsCfg := natsauth.Config{AccountSeed: string(seed)}
			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsCfg)
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusCreated))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp["nats_jwt"]).ToNot(BeEmpty())
		})

		It("returns 400 when name is missing", func() {
			e := echo.New()
			body := `{"address":"10.0.0.1:50051"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusBadRequest))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("name is required"))
		})

		It("returns 400 when name exceeds 255 characters", func() {
			e := echo.New()
			longName := strings.Repeat("x", 256)
			body := `{"name":"` + longName + `","address":"10.0.0.1:50051"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusBadRequest))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("exceeds 255 characters"))
		})

		It("returns 400 when address is missing for a backend worker on the NATS route", func() {
			e := echo.New()
			body := `{"name":"worker-no-addr","routes":["nats"]}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusBadRequest))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("address is required"))
		})

		It("returns 400 when node_type is invalid", func() {
			e := echo.New()
			body := `{"name":"bad-type","address":"10.0.0.1:50051","node_type":"invalid"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusBadRequest))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("invalid node_type"))
		})

		It("returns 401 when registration token is wrong", func() {
			e := echo.New()
			body := `{"name":"worker-1","address":"10.0.0.1:50051","token":"wrong-token"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "correct-token", true, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		})

		It("sets status to pending when autoApprove is false", func() {
			e := echo.New()
			body := `{"name":"pending-worker","address":"10.0.0.1:50051"}`
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := RegisterNodeEndpoint(registry, "", false, nil, "", natsauth.Config{})
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusCreated))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp["status"]).To(Equal(nodes.StatusPending))
		})

		// Regression: a worker re-register used to wipe every UI-added label
		// because the endpoint called SetNodeLabels (replace-all) with only
		// what the worker sent. Operators reported "labels assigned to node
		// do not persist" — the labels survived until the next worker
		// restart, then disappeared.
		It("preserves UI-added labels across worker re-register", func() {
			ctx := context.Background()
			e := echo.New()

			// 1. Worker first-registers with one label.
			body1 := `{"name":"worker-merge","address":"10.0.0.50:50051","labels":{"tier":"a","gpu":"a100"}}`
			req1 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body1))
			req1.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec1 := httptest.NewRecorder()
			handler := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{})
			Expect(handler(e.NewContext(req1, rec1))).To(Succeed())
			Expect(rec1.Code).To(Equal(http.StatusCreated))
			var first map[string]any
			Expect(json.Unmarshal(rec1.Body.Bytes(), &first)).To(Succeed())

			node, err := registry.GetByName(ctx, "worker-merge")
			Expect(err).ToNot(HaveOccurred())
			Expect(node).ToNot(BeNil())

			// 2. Operator adds a label via the UI.
			Expect(registry.SetNodeLabel(ctx, node.ID, "owner", "ettore")).To(Succeed())

			// 3. Worker restarts and re-registers, sending its own labels
			//    (different from the UI-added one).
			body2 := `{"name":"worker-merge","address":"10.0.0.50:50051","labels":{"tier":"b","gpu":"a100"}}`
			req2 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body2))
			req2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			// The worker registers again with the own credential of its node.
			req2.Header.Set("Authorization", "Bearer "+first["node_token"].(string))
			rec2 := httptest.NewRecorder()
			Expect(handler(e.NewContext(req2, rec2))).To(Succeed())
			Expect(rec2.Code).To(Equal(http.StatusCreated))

			// 4. Assert the UI-added label survived AND the worker labels updated.
			labels, err := registry.GetNodeLabels(ctx, node.ID)
			Expect(err).ToNot(HaveOccurred())
			byKey := map[string]string{}
			for _, l := range labels {
				byKey[l.Key] = l.Value
			}
			Expect(byKey).To(HaveKeyWithValue("owner", "ettore"),
				"UI-added label must survive a worker re-register")
			Expect(byKey).To(HaveKeyWithValue("tier", "b"),
				"worker label updates must apply on re-register")
			Expect(byKey).To(HaveKeyWithValue("gpu", "a100"))
		})
	})

	Describe("SetSchedulingEndpoint", func() {
		postScheduling := func(body string) *httptest.ResponseRecorder {
			e := echo.New()
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			handler := SetSchedulingEndpoint(registry)
			Expect(handler(c)).To(Succeed())
			return rec
		}

		It("persists prefix-cache fields and round-trips them via GET", func() {
			ctx := context.Background()
			rec := postScheduling(`{"model_name":"pc-model","route_policy":"prefix_cache","balance_abs_threshold":3,"min_prefix_match":0.4}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			cfg, err := registry.GetModelScheduling(ctx, "pc-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg).ToNot(BeNil())
			Expect(cfg.RoutePolicy).To(Equal("prefix_cache"))
			Expect(cfg.BalanceAbsThreshold).To(Equal(3))
			Expect(cfg.MinPrefixMatch).To(BeNumerically("~", 0.4, 1e-9))

			e := echo.New()
			getReq := httptest.NewRequest(http.MethodGet, "/", nil)
			getRec := httptest.NewRecorder()
			gc := e.NewContext(getReq, getRec)
			gc.SetParamNames("model")
			gc.SetParamValues("pc-model")
			Expect(GetSchedulingEndpoint(registry)(gc)).To(Succeed())
			Expect(getRec.Code).To(Equal(http.StatusOK))

			var got nodes.ModelSchedulingConfig
			Expect(json.Unmarshal(getRec.Body.Bytes(), &got)).To(Succeed())
			Expect(got.RoutePolicy).To(Equal("prefix_cache"))
			Expect(got.BalanceAbsThreshold).To(Equal(3))
			Expect(got.MinPrefixMatch).To(BeNumerically("~", 0.4, 1e-9))
		})

		It("returns 400 for an out-of-range min_prefix_match", func() {
			rec := postScheduling(`{"model_name":"bad-mpm","min_prefix_match":2}`)
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("min_prefix_match"))
		})

		It("returns 400 for an unknown route_policy", func() {
			rec := postScheduling(`{"model_name":"bad-policy","route_policy":"bogus"}`)
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("route_policy"))
		})

		It("returns 400 for a balance_rel_threshold between 0 and 1", func() {
			rec := postScheduling(`{"model_name":"bad-rel","balance_rel_threshold":0.5}`)
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			errObj, ok := resp["error"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(errObj["message"]).To(ContainSubstring("balance_rel_threshold"))
		})

		// Regression for the partial-update footgun: a min/max-only POST used to
		// full-replace every column and silently reset the prefix-cache settings
		// to empty/zero. The pointer-merge must preserve omitted prefix fields.
		It("preserves prefix-cache settings across a min_replicas-only update", func() {
			ctx := context.Background()

			rec := postScheduling(`{"model_name":"merge-model","route_policy":"prefix_cache","min_prefix_match":0.4}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			// Update only min_replicas - omits all prefix-cache fields.
			rec = postScheduling(`{"model_name":"merge-model","min_replicas":2}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			cfg, err := registry.GetModelScheduling(ctx, "merge-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg).ToNot(BeNil())
			Expect(cfg.MinReplicas).To(Equal(2), "the provided non-prefix field must update")
			Expect(cfg.RoutePolicy).To(Equal("prefix_cache"), "omitted route_policy must be preserved")
			Expect(cfg.MinPrefixMatch).To(BeNumerically("~", 0.4, 1e-9), "omitted min_prefix_match must be preserved")
		})

		It("stores the upgrade strategy and keeps it when a later update omits it", func() {
			ctx := context.Background()

			rec := postScheduling(`{"model_name":"strategy-model","upgrade_strategy":"canary"}`)
			Expect(rec.Code).To(Equal(http.StatusOK))
			var got nodes.ModelSchedulingConfig
			Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
			Expect(got.UpgradeStrategy).To(Equal(nodes.UpgradeStrategyCanary))

			rec = postScheduling(`{"model_name":"strategy-model","min_replicas":2}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			cfg, err := registry.GetModelScheduling(ctx, "strategy-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.MinReplicas).To(Equal(2))
			Expect(cfg.UpgradeStrategy).To(Equal(nodes.UpgradeStrategyCanary), "an omitted upgrade_strategy must be preserved")

			rec = postScheduling(`{"model_name":"strategy-model","upgrade_strategy":"stop_and_start"}`)
			Expect(rec.Code).To(Equal(http.StatusOK))
			cfg, err = registry.GetModelScheduling(ctx, "strategy-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.EffectiveUpgradeStrategy()).To(Equal(nodes.UpgradeStrategyStopAndStart))
		})

		It("returns 400 for an unknown upgrade_strategy", func() {
			rec := postScheduling(`{"model_name":"bad-strategy","upgrade_strategy":"blue_green"}`)
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			Expect(rec.Body.String()).To(ContainSubstring("upgrade_strategy"))
		})

		It("updates a prefix-cache field when it is explicitly provided", func() {
			ctx := context.Background()

			rec := postScheduling(`{"model_name":"update-model","route_policy":"prefix_cache","min_prefix_match":0.4}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			rec = postScheduling(`{"model_name":"update-model","route_policy":"round_robin"}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			cfg, err := registry.GetModelScheduling(ctx, "update-model")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg).ToNot(BeNil())
			Expect(cfg.RoutePolicy).To(Equal("round_robin"), "explicitly provided route_policy must update")
			Expect(cfg.MinPrefixMatch).To(BeNumerically("~", 0.4, 1e-9), "omitted min_prefix_match must still be preserved")
		})
	})

	Describe("ListNodesEndpoint", func() {
		It("returns an empty list when no nodes are registered", func() {
			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := ListNodesEndpoint(registry)
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var list []nodes.BackendNode
			Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
			Expect(list).To(BeEmpty())
		})

		It("returns registered nodes", func() {
			// Register two nodes directly via the registry
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{
				Name:    "alpha",
				Address: "10.0.0.1:50051",
			}, true)).To(Succeed())
			Expect(registry.Register(ctx, &nodes.BackendNode{
				Name:    "beta",
				Address: "10.0.0.2:50051",
			}, true)).To(Succeed())

			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := ListNodesEndpoint(registry)
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var list []nodes.BackendNode
			Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
			Expect(list).To(HaveLen(2))
			names := []string{list[0].Name, list[1].Name}
			Expect(names).To(ConsistOf("alpha", "beta"))
		})

		It("carries the live state of each route of a node, in the list and in the detail", func() {
			ctx := context.Background()
			node := &nodes.BackendNode{Name: "gamma", Address: "10.0.0.3:50051"}
			Expect(registry.Register(ctx, node, true)).To(Succeed())
			Expect(registry.SetRouteReport(ctx, node.ID, nodes.RouteReport{
				Follow:      []string{nodes.RouteNATS, nodes.RouteTunnelID},
				Attached:    []string{nodes.RouteTunnelID},
				FollowError: "nats: connecting",
				Tunnel:      nodes.TunnelRoute{Transport: nodes.TunnelWebSocket},
			})).To(Succeed())
			judge := nodes.RouteJudge{StaleThreshold: time.Hour}

			e := echo.New()
			rec := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			Expect(ListNodesEndpoint(registry, WithRouteStates(judge))(c)).To(Succeed())
			var list []nodes.NodeWithExtras
			Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
			Expect(list).To(HaveLen(1))
			states := list[0].RouteState
			Expect(states).To(HaveLen(3))
			Expect(states[0].Route).To(Equal(nodes.RouteHeartbeat))
			Expect(states[1].Route).To(Equal(nodes.RouteNATS))
			Expect(states[1].State).To(Equal(nodes.RouteDown))
			Expect(states[1].Reason).To(Equal("connecting"))
			Expect(states[2].Transport).To(Equal(nodes.TunnelWebSocket))
			Expect(states[2].State).To(Equal(nodes.RouteLive))

			rec = httptest.NewRecorder()
			c = e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			c.SetParamNames("id")
			c.SetParamValues(node.ID)
			Expect(GetNodeEndpoint(registry, WithRouteStates(judge))(c)).To(Succeed())
			var one nodes.NodeWithExtras
			Expect(json.Unmarshal(rec.Body.Bytes(), &one)).To(Succeed())
			Expect(one.RouteState).To(HaveLen(3))

			// Without the option the list says nothing about routes.
			rec = httptest.NewRecorder()
			c = e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			Expect(ListNodesEndpoint(registry)(c)).To(Succeed())
			Expect(rec.Body.String()).ToNot(ContainSubstring("route_state"))
		})
	})

	Describe("ListAllNodeModelsEndpoint", func() {
		It("returns an empty list when no models are loaded", func() {
			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := ListAllNodeModelsEndpoint(registry)
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var list []nodes.NodeModel
			Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
			Expect(list).To(BeEmpty())
		})

		It("returns loaded models across healthy nodes", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{
				ID: "n1", Name: "alpha", Address: "10.0.0.1:50051", Status: nodes.StatusHealthy,
			}, true)).To(Succeed())
			Expect(registry.SetNodeModel(ctx, "n1", "llama-3.3", 0, "loaded", "10.0.0.1:50051", 0)).To(Succeed())

			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler := ListAllNodeModelsEndpoint(registry)
			Expect(handler(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var list []nodes.NodeModel
			Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
			Expect(list).To(HaveLen(1))
			Expect(list[0].ModelName).To(Equal("llama-3.3"))
			Expect(list[0].NodeID).To(Equal("n1"))
		})
	})

	Describe("Node lifecycle endpoints", func() {
		request := func(handler echo.HandlerFunc, id string) *httptest.ResponseRecorder {
			e := echo.New()
			req := httptest.NewRequest(http.MethodPost, "/api/nodes/"+id, nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.SetParamNames("id")
			c.SetParamValues(id)
			Expect(handler(c)).To(Succeed())
			return rec
		}

		It("accepts healthy drain followed by draining resume", func() {
			Expect(registry.Register(context.Background(), &nodes.BackendNode{
				ID: "lifecycle", Name: "lifecycle", Address: "10.0.0.10:50051",
			}, true)).To(Succeed())

			Expect(request(DrainNodeEndpoint(registry, nil), "lifecycle").Code).To(Equal(http.StatusOK))
			Expect(request(ResumeNodeEndpoint(registry), "lifecycle").Code).To(Equal(http.StatusOK))
		})

		It("returns conflict when a pending node is drained or resumed", func() {
			Expect(registry.Register(context.Background(), &nodes.BackendNode{
				ID: "pending-lifecycle", Name: "pending-lifecycle", Address: "10.0.0.11:50051",
			}, false)).To(Succeed())

			Expect(request(DrainNodeEndpoint(registry, nil), "pending-lifecycle").Code).To(Equal(http.StatusConflict))
			Expect(request(ResumeNodeEndpoint(registry), "pending-lifecycle").Code).To(Equal(http.StatusConflict))
		})

		It("returns not found for missing nodes", func() {
			Expect(request(DrainNodeEndpoint(registry, nil), "missing").Code).To(Equal(http.StatusNotFound))
			Expect(request(ResumeNodeEndpoint(registry), "missing").Code).To(Equal(http.StatusNotFound))
		})

		drainWith := func(handler echo.HandlerFunc, id, query, body string) (*httptest.ResponseRecorder, DrainNodeResponse) {
			e := echo.New()
			var req *http.Request
			if body != "" {
				req = httptest.NewRequest(http.MethodPost, "/api/nodes/"+id+"/drain"+query, strings.NewReader(body))
				req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			} else {
				req = httptest.NewRequest(http.MethodPost, "/api/nodes/"+id+"/drain"+query, nil)
			}
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.SetParamNames("id")
			c.SetParamValues(id)
			Expect(handler(c)).To(Succeed())
			var out DrainNodeResponse
			if rec.Code == http.StatusOK {
				Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			}
			return rec, out
		}

		It("keeps the replicas of a drained node and reports the drain", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{ID: "keep", Name: "keep", Address: "10.0.0.12:50051"}, true)).To(Succeed())
			Expect(registry.SetNodeModel(ctx, "keep", "m", 0, "loaded", "10.0.0.12:6000", 0)).To(Succeed())

			rec, out := drainWith(DrainNodeEndpoint(registry, nil), "keep", "?timeout=15m", "")
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(out.Status).To(Equal(nodes.StatusDraining))
			Expect(out.Immediate).To(BeFalse())
			Expect(out.LeavingReplicas).To(Equal(1))
			Expect(out.DrainDeadline).ToNot(BeNil())
			Expect(*out.DrainDeadline).To(BeTemporally("~", time.Now().Add(15*time.Minute), 10*time.Second))

			models, err := registry.GetNodeModels(ctx, "keep")
			Expect(err).ToNot(HaveOccurred())
			Expect(models).To(HaveLen(1))

			node, err := registry.GetWithExtras(ctx, "keep")
			Expect(err).ToNot(HaveOccurred())
			Expect(node.LeavingReplicas).To(Equal(1))
		})

		It("removes the replicas at once with force=true", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{ID: "forced", Name: "forced", Address: "10.0.0.13:50051"}, true)).To(Succeed())
			Expect(registry.SetNodeModel(ctx, "forced", "m", 0, "loaded", "10.0.0.13:6000", 0)).To(Succeed())

			rec, out := drainWith(DrainNodeEndpoint(registry, nil), "forced", "?force=true", "")
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(out.Immediate).To(BeTrue())
			Expect(out.LeavingReplicas).To(BeZero())
			models, err := registry.GetNodeModels(ctx, "forced")
			Expect(err).ToNot(HaveOccurred())
			Expect(models).To(BeEmpty())
		})

		It("drains an unhealthy node at once instead of refusing it", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{ID: "sick", Name: "sick", Address: "10.0.0.14:50051"}, true)).To(Succeed())
			Expect(registry.SetNodeModel(ctx, "sick", "m", 0, "loaded", "10.0.0.14:6000", 0)).To(Succeed())
			Expect(registry.MarkUnhealthy(ctx, "sick")).To(Succeed())

			rec, out := drainWith(DrainNodeEndpoint(registry, nil), "sick", "", "")
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(out.Immediate).To(BeTrue())
			models, err := registry.GetNodeModels(ctx, "sick")
			Expect(err).ToNot(HaveOccurred())
			Expect(models).To(BeEmpty())
		})

		It("rejects a timeout it cannot parse", func() {
			Expect(registry.Register(context.Background(), &nodes.BackendNode{ID: "badtimeout", Name: "badtimeout", Address: "10.0.0.15:50051"}, true)).To(Succeed())
			rec, _ := drainWith(DrainNodeEndpoint(registry, nil), "badtimeout", "?timeout=soon", "")
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
		})

		It("releases the loads of a worker that shuts down and reports them ended", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{ID: "stopping", Name: "stopping", Address: "10.0.0.16:50051"}, true)).To(Succeed())
			job, claimed, err := registry.ClaimLoadJobOn(ctx, "big-model", "stopping", "frontend-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())

			rec, _ := drainWith(SelfDrainNodeEndpoint(registry), "stopping", "", `{"shutdown":true,"loads_ended":true}`)
			Expect(rec.Code).To(Equal(http.StatusOK))

			got, err := registry.GetLoadJobByRef(ctx, job.Ref())
			Expect(err).ToNot(HaveOccurred())
			Expect(got.State).To(Equal(nodes.LoadJobStateFailed))
			Expect(got.OpConfirmed).To(BeTrue(), "the worker vouched that the load ended: no stop window")
			Expect(got.StopDeadline).ToNot(BeNil())
			Expect(*got.StopDeadline).To(BeTemporally("<", time.Now().Add(30*time.Second)))
		})

		It("keeps the stop window when a worker drains without vouching for its loads", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{ID: "selfdrain", Name: "selfdrain", Address: "10.0.0.17:50051"}, true)).To(Succeed())
			job, _, err := registry.ClaimLoadJobOn(ctx, "big-model", "selfdrain", "frontend-a")
			Expect(err).ToNot(HaveOccurred())

			rec, _ := drainWith(SelfDrainNodeEndpoint(registry), "selfdrain", "", "")
			Expect(rec.Code).To(Equal(http.StatusOK))
			got, err := registry.GetLoadJobByRef(ctx, job.Ref())
			Expect(err).ToNot(HaveOccurred())
			Expect(got.OpConfirmed).To(BeFalse())
		})
	})

	Describe("GetNodeModelsEndpoint", func() {
		It("returns revision and cleanup state without serialized model options", func() {
			ctx := context.Background()
			Expect(registry.Register(ctx, &nodes.BackendNode{
				ID: "n1", Name: "alpha", Address: "10.0.0.1:50051", Status: nodes.StatusHealthy,
			}, true)).To(Succeed())

			Expect(registry.EstablishModelConfigRevision(ctx, "current-model", "revision-current")).To(Succeed())
			Expect(registry.SetNodeModelRevision(ctx, "n1", "current-model", 0, "loaded", "10.0.0.1:50052", 0, "revision-current", "options-current")).To(Succeed())
			Expect(registry.SetNodeModelLoadInfoRevision(ctx, "n1", "current-model", 0, "llama-cpp", "revision-current", []byte("serialized-options"))).To(Succeed())

			Expect(registry.EstablishModelConfigRevision(ctx, "changed-model", "revision-old")).To(Succeed())
			Expect(registry.SetNodeModelRevision(ctx, "n1", "changed-model", 0, "loaded", "10.0.0.1:50053", 0, "revision-old", "options-old")).To(Succeed())
			quarantined, err := registry.AdvanceModelConfigRevision(ctx, "changed-model", "revision-new")
			Expect(err).ToNot(HaveOccurred())
			Expect(quarantined).To(HaveLen(1))
			retryAt := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
			Expect(registry.RecordModelCleanupFailure(ctx, "n1", "changed-model", 0, "worker unreachable", retryAt)).To(Succeed())

			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/models", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.SetPath("/api/nodes/:id/models")
			c.SetParamNames("id")
			c.SetParamValues("n1")

			Expect(GetNodeModelsEndpoint(registry)(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var modelsResponse []map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &modelsResponse)).To(Succeed())
			Expect(modelsResponse).To(HaveLen(2))
			byName := map[string]map[string]any{}
			for _, model := range modelsResponse {
				byName[model["model_name"].(string)] = model
				Expect(model).ToNot(HaveKey("model_opts_blob"))
			}

			Expect(byName["current-model"]).To(SatisfyAll(
				HaveKeyWithValue("state", "loaded"),
				HaveKeyWithValue("config_revision", "revision-current"),
				HaveKeyWithValue("effective_options_hash", "options-current"),
			))
			Expect(byName["changed-model"]).To(SatisfyAll(
				HaveKeyWithValue("state", "unloading"),
				HaveKeyWithValue("config_revision", "revision-old"),
				HaveKeyWithValue("effective_options_hash", "options-old"),
				HaveKeyWithValue("cleanup_error", "worker unreachable"),
				HaveKey("cleanup_next_retry_at"),
			))
		})
	})
})
