package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/LocalAI/pkg/enginesettings"
)

// fakeLocalAI is a minimal HTTP server that mimics the relevant LocalAI
// admin endpoints. Only the routes the httpapi.Client touches need to exist.
func fakeLocalAI() *httptest.Server {
	mux := http.NewServeMux()

	mux.HandleFunc("/models/available", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"name":        "qwen2.5-7b-instruct",
				"description": "Qwen 2.5 chat",
				"license":     "apache-2.0",
				"tags":        []string{"chat", "tools"},
				"gallery":     map[string]any{"name": "official", "url": "http://gallery"},
				"installed":   false,
			},
			{
				"name":    "stable-diffusion-3.5",
				"tags":    []string{"image"},
				"gallery": map[string]any{"name": "official", "url": "http://gallery"},
			},
		})
	})

	mux.HandleFunc("/models/galleries", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "official", "url": "http://gallery"},
		})
	})

	mux.HandleFunc("/models/apply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uuid":   "job-123",
			"status": r.Host + "/models/jobs/job-123",
		})
	})

	mux.HandleFunc("/models/jobs/job-123", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"processed": true, "progress": 100.0, "message": "done",
		})
	})

	mux.HandleFunc("/models/jobs/missing", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "could not find any status for ID", http.StatusInternalServerError)
	})

	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "v0.0.0-test"})
	})

	mux.HandleFunc("/api/models/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "qwen2.5-7b-instruct", "backend": "llama-cpp",
					"capabilities": []string{"FLAG_CHAT", "FLAG_COMPLETION"},
					"disabled":     false, "pinned": false},
				{"id": "whisper-large", "backend": "whisper",
					"capabilities": []string{"FLAG_TRANSCRIPT"},
					"disabled":     false, "pinned": false},
			},
		})
	})

	mux.HandleFunc("/system", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"backends":      []string{"llama-cpp", "whisper"},
			"loaded_models": []map[string]any{{"id": "qwen2.5-7b-instruct"}},
		})
	})

	mux.HandleFunc("/backends", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "llama-cpp", "installed": true, "tags": []string{"chat"}},
			{"name": "whisper", "installed": true, "tags": []string{"transcript"}},
		})
	})

	mux.HandleFunc("/api/nodes/scheduling", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":                  "sched-1",
				"model_name":          "qwen",
				"min_replicas":        1,
				"max_replicas":        2,
				"unsatisfiable_ticks": 1,
				"unsatisfiable_until": "2026-01-01T00:00:00Z",
				"created_at":          "2026-01-01T00:00:00Z",
				"updated_at":          "2026-01-01T00:00:00Z",
			}})
		case http.MethodPost:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			body["id"] = "sched-1"
			_ = json.NewEncoder(w).Encode(body)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/nodes/scheduling/qwen", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"model_name": "qwen", "spread_all": true})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})

	return httptest.NewServer(mux)
}

var _ = Describe("httpapi.Client against the LocalAI admin REST surface", func() {
	var (
		srv *httptest.Server
		c   *Client
		ctx context.Context
	)

	BeforeEach(func() {
		srv = fakeLocalAI()
		c = New(srv.URL, "")
		ctx = context.Background()
	})

	AfterEach(func() {
		srv.Close()
	})

	Describe("GallerySearch", func() {
		It("filters by tag, applies limit, and preserves tags on the result", func() {
			hits, err := c.GallerySearch(ctx, localaitools.GallerySearchQuery{Query: "qwen", Tag: "chat", Limit: 5})
			Expect(err).ToNot(HaveOccurred())
			Expect(hits).To(HaveLen(1))
			Expect(hits[0].Name).To(Equal("qwen2.5-7b-instruct"))
			Expect(containsTagExact(hits[0].Tags, "chat")).To(BeTrue())
		})
	})

	Describe("a single upgrade that an upgrade run did not start in time", func() {
		It("answers with the run, never a job, for a backend and a model", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"code":"pending","message":"waits","run_id":"run-7","run":{"id":"run-7"}}`))
			}))
			defer srv.Close()
			cl := New(srv.URL, "")
			job, err := cl.UpgradeBackend(ctx, "kokoro")
			Expect(job).To(BeEmpty())
			var pending *upgraderun.PendingError
			Expect(errors.As(err, &pending)).To(BeTrue(), "%v", err)
			Expect(pending.RunID).To(Equal("run-7"))
			job, err = cl.UpgradeModel(ctx, "tiny", false, nil)
			Expect(job).To(BeEmpty())
			Expect(errors.As(err, &pending)).To(BeTrue(), "%v", err)
		})
	})

	Describe("engine settings", func() {
		It("posts the command and decodes the parse result", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.URL.Path).To(Equal("/api/engines/llama-cpp/parse-command"))
				var body map[string]string
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body["command"]).To(Equal("llama-server -c 4096"))
				_, _ = w.Write([]byte(`{"fields":{"context_size":4096},"options":[],"unmapped":[],"warnings":[],"placements":[]}`))
			}))
			defer srv.Close()
			out, err := New(srv.URL, "").ParseEngineCommand(ctx, "llama-cpp", "llama-server -c 4096")
			Expect(err).ToNot(HaveOccurred())
			Expect(out.Fields["context_size"]).To(BeEquivalentTo(4096))
		})

		It("posts the config and decodes the command", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.URL.Path).To(Equal("/api/engines/llama-cpp/command-preview"))
				var body map[string]map[string]any
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body["config"]["context_size"]).To(BeEquivalentTo(4096))
				_, _ = w.Write([]byte(`{"command":"llama-server -c 4096","warnings":[]}`))
			}))
			defer srv.Close()
			out, err := New(srv.URL, "").PreviewEngineCommand(ctx, "llama-cpp", enginesettings.Config{"context_size": 4096})
			Expect(err).ToNot(HaveOccurred())
			Expect(out.Command).To(Equal("llama-server -c 4096"))
		})
	})

	Describe("VRAMEstimate", func() {
		It("sends the KV cache types and batch sizes, keeping a 0 batch, and decodes the runtime part", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.URL.Path).To(Equal("/api/models/vram-estimate"))
				var body map[string]any
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body).To(HaveKeyWithValue("cache_type_k", "q8_0"))
				Expect(body).To(HaveKeyWithValue("cache_type_v", "q4_0"))
				Expect(body).To(HaveKeyWithValue("batch", BeEquivalentTo(0)))
				Expect(body).To(HaveKeyWithValue("ubatch", BeEquivalentTo(2048)))
				_, _ = w.Write([]byte(`{"size_bytes":5,"vram_bytes":9,"runtime":{"kv_cache_bytes":7,"compute_bytes":3,"cache_type_k":"q8_0"}}`))
			}))
			defer srv.Close()
			zero, ub := 0, 2048
			out, err := New(srv.URL, "").VRAMEstimate(ctx, localaitools.VRAMEstimateRequest{
				ModelName: "m", CacheTypeK: "q8_0", CacheTypeV: "q4_0", Batch: &zero, UBatch: &ub,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(out.Runtime).ToNot(BeNil())
			Expect(out.Runtime.KVCacheBytes).To(Equal(uint64(7)))
		})
	})

	Describe("InstallModelFile", func() {
		It("posts the request to /api/models/files and decodes the result", func() {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(r.URL.Path).To(Equal("/api/models/files"))
				Expect(json.NewDecoder(r.Body).Decode(&got)).To(Succeed())
				_, _ = w.Write([]byte(`{"path":"loras/a.safetensors","bytes":42,"sha256":"ff"}`))
			}))
			defer srv.Close()
			out, err := New(srv.URL, "").InstallModelFile(ctx, localaitools.InstallModelFileRequest{
				URI: "https://huggingface.co/o/r/resolve/main/a.safetensors", Path: "loras/a.safetensors", Overwrite: true,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(got["uri"]).To(Equal("https://huggingface.co/o/r/resolve/main/a.safetensors"))
			Expect(got["path"]).To(Equal("loras/a.safetensors"))
			Expect(got["overwrite"]).To(BeTrue())
			Expect(out.Bytes).To(Equal(int64(42)))
			Expect(out.Path).To(Equal("loras/a.safetensors"))
		})

		It("returns the server error", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, `{"error":{"message":"model file already exists"}}`, http.StatusConflict)
			}))
			defer srv.Close()
			_, err := New(srv.URL, "").InstallModelFile(ctx, localaitools.InstallModelFileRequest{URI: "https://x/a.safetensors", Path: "a.safetensors"})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("already exists"))
		})
	})

	Describe("SearchModels", func() {
		It("sends the query and parses the response", func() {
			var got url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.URL.Path).To(Equal("/api/models/search"))
				got = r.URL.Query()
				_, _ = w.Write([]byte(`{"results":[{"provider":"pirateface","id":"o/r","title":"o/r","uri":"magnet:?xt=urn:btih:aa","seeders":3}],"providers":[{"name":"pirateface","ok":true,"count":1}]}`))
			}))
			defer srv.Close()
			out, err := New(srv.URL, "").SearchModels(ctx, localaitools.ModelSearchRequest{Query: "a b", Providers: "pirateface", Limit: 5, Format: "any", Sort: "likes"})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.Get("q")).To(Equal("a b"))
			Expect(got.Get("providers")).To(Equal("pirateface"))
			Expect(got.Get("limit")).To(Equal("5"))
			Expect(got.Get("format")).To(Equal("any"))
			Expect(got.Get("sort")).To(Equal("likes"))
			Expect(out.Results).To(HaveLen(1))
			Expect(out.Results[0].Seeders).To(Equal(int64(3)))
			Expect(out.Providers[0].OK).To(BeTrue())
		})
	})

	Describe("model-split workers and split servers", func() {
		It("reads the relay admission of the node of a worker, and declares a split server", func() {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/p2p/split-workers":
					_, _ = w.Write([]byte(`{"workers":[{"id":"w1","label":"attic","engine":"llama","state":"offline","path":{"kind":"none"},"node_id":"n1","node_name":"gpu-1","node_offline":true,"node_relay":{"state":"refused","reason":"the relay is full"}},{"id":"w2","node_note":"gpu-2 is no longer a split server","path":{"kind":"none"}}]}`))
				case "/api/nodes/n1/split-server":
					Expect(r.Method).To(Equal(http.MethodPut))
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					_, _ = w.Write([]byte(`{"split_server":false,"detached":2}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := New(srv.URL, "")
			ws, err := c.ListP2PSplitWorkers(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(ws).To(HaveLen(2))
			Expect(ws[0].NodeRelay).To(Equal("refused"))
			Expect(ws[0].NodeRelayReason).To(Equal("the relay is full"))
			Expect(ws[0].NodeOffline).To(BeTrue())
			Expect(ws[1].NodeNote).To(ContainSubstring("no longer a split server"))

			r, err := c.SetNodeSplitServer(ctx, "n1", false)
			Expect(err).ToNot(HaveOccurred())
			Expect(body).To(HaveKeyWithValue("split_server", false))
			Expect(r.Detached).To(Equal(2))
			Expect(r.NodeID).To(Equal("n1"))
		})
	})

	Describe("DrainNode", func() {
		It("posts drain with force and timeout, and resume", func() {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodPost))
				paths = append(paths, r.URL.RequestURI())
				switch r.URL.Path {
				case "/api/nodes/n1/drain":
					_, _ = w.Write([]byte(`{"status":"draining","immediate":false,"drain_deadline":"2030-01-01T00:00:00Z","leaving_replicas":2}`))
				case "/api/nodes/n1/resume":
					_, _ = w.Write([]byte(`{"message":"node resumed"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := New(srv.URL, "")

			r, err := c.DrainNode(ctx, localaitools.DrainNodeRequest{NodeID: "n1", Action: "drain", Force: true, Timeout: "5m"})
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Status).To(Equal("draining"))
			Expect(r.LeavingReplicas).To(Equal(2))
			Expect(r.DrainDeadline).To(Equal("2030-01-01T00:00:00Z"))

			r, err = c.DrainNode(ctx, localaitools.DrainNodeRequest{NodeID: "n1", Action: "resume"})
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Status).To(Equal("healthy"))
			Expect(paths).To(Equal([]string{"/api/nodes/n1/drain?force=true&timeout=5m", "/api/nodes/n1/resume"}))

			_, err = c.DrainNode(ctx, localaitools.DrainNodeRequest{NodeID: "n1", Action: "stop"})
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetWorkerHistory", func() {
		It("reads this machine when the server has no node routes", func() {
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.RequestURI())
				if r.URL.Path != "/api/resources/history/daily" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(`{"stored":true,"days":[{"date":"2026-03-09","partial":false,"summary":null},{"date":"2026-03-10","partial":true,"summary":{"tokens":12}}],"last_7_days":{"days_with_data":1,"summary":{"tokens":12}},"previous_7_days":{"days_with_data":0,"summary":null}}`))
			}))
			DeferCleanup(srv.Close)
			got, err := New(srv.URL, "").GetWorkerHistory(ctx, localaitools.WorkerHistoryQuery{Days: 14})
			Expect(err).ToNot(HaveOccurred())
			Expect(asked).To(Equal([]string{"/api/nodes/history/daily?days=14", "/api/resources/history/daily?days=14"}))
			Expect(got.Days).To(HaveLen(1))
			Expect(got.Days[0].Tokens).To(Equal(new(12.0)))
			Expect(got.Last7Days.DaysWithData).To(Equal(1))
		})
	})

	Describe("ListNodes", func() {
		It("carries the live state of each route of a node", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.URL.Path).To(Equal("/api/nodes"))
				_, _ = w.Write([]byte(`[{"id":"n1","status":"healthy","attached":"tunnel","route_state":[{"route":"heartbeat","state":"live"},{"route":"nats","state":"down","reason":"connecting"},{"route":"tunnel","transport":"websocket","state":"live"}]}]`))
			}))
			defer srv.Close()
			list, err := New(srv.URL, "").ListNodes(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(list).To(HaveLen(1))
			Expect(list[0].Healthy).To(BeTrue())
			Expect(list[0].Route).To(Equal("websocket"))
			Expect(list[0].Routes).To(Equal([]localaitools.NodeRouteState{
				{Route: "heartbeat", State: "live"},
				{Route: "nats", State: "down", Reason: "connecting"},
				{Route: "tunnel", Transport: "websocket", State: "live"},
			}))
		})
	})

	Describe("upgrade runs", func() {
		It("starts, reads and cancels runs on the run routes", func() {
			var seen []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.Method+" "+r.URL.EscapedPath())
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/updates/runs":
					var body map[string]any
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					Expect(body).To(HaveKeyWithValue("source", "manual"))
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(`{"id":"r1","source":"manual","state":"running","created_at":"2026-11-23T10:00:00Z","items":[{"key":"gallery:kokoro","kind":"gallery","name":"kokoro","phase":"queued","progress":0,"retryable":false,"cancellable":false}]}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/updates/runs":
					_, _ = w.Write([]byte(`{"runs":[{"id":"r1","state":"running","items":[]}]}`))
				default:
					_, _ = w.Write([]byte(`{"id":"r1","state":"cancelled","items":[]}`))
				}
			}))
			defer srv.Close()
			c := New(srv.URL, "")
			run, err := c.StartUpgradeRun(ctx, localaitools.UpgradeRunStartRequest{Items: []localaitools.UpgradeRunItemRef{{Kind: "gallery", Name: "kokoro"}}})
			Expect(err).ToNot(HaveOccurred())
			Expect(run.ID).To(Equal("r1"))
			Expect(run.CreatedAt).To(Equal("2026-11-23T10:00:00Z"))
			Expect(run.Items[0].Key).To(Equal("gallery:kokoro"))
			runs, err := c.UpgradeRuns(ctx, "")
			Expect(err).ToNot(HaveOccurred())
			Expect(runs).To(HaveLen(1))
			_, err = c.UpgradeRuns(ctx, "r1")
			Expect(err).ToNot(HaveOccurred())
			_, err = c.CancelUpgradeRun(ctx, "r1", "")
			Expect(err).ToNot(HaveOccurred())
			_, err = c.CancelUpgradeRun(ctx, "r1", "model:a/b")
			Expect(err).ToNot(HaveOccurred())
			Expect(seen).To(Equal([]string{
				"POST /api/updates/runs",
				"GET /api/updates/runs",
				"GET /api/updates/runs/r1",
				"POST /api/updates/runs/r1/cancel",
				"POST /api/updates/runs/r1/items/model:a%2Fb/cancel",
			}))
		})

		It("refuses an add-on item before it calls the server", func() {
			c := New("http://127.0.0.1:1", "")
			_, err := c.StartUpgradeRun(ctx, localaitools.UpgradeRunStartRequest{Items: []localaitools.UpgradeRunItemRef{{Kind: "addon", Name: "notes"}}})
			Expect(err).To(MatchError(ContainSubstring("add-ons are not updated by the assistant")))
		})
	})

	Describe("SearchModels with no query", func() {
		It("sends sort=latest and an empty q", func() {
			var got url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Query()
				_, _ = w.Write([]byte(`{"results":[],"providers":[{"name":"pirateface","ok":true,"count":0,"unsupported":true}]}`))
			}))
			defer srv.Close()
			out, err := New(srv.URL, "").SearchModels(ctx, localaitools.ModelSearchRequest{Sort: "latest"})
			Expect(err).ToNot(HaveOccurred())
			Expect(got.Get("sort")).To(Equal("latest"))
			Expect(got.Get("q")).To(BeEmpty())
			Expect(out.Providers[0].Unsupported).To(BeTrue())
		})
	})

	Describe("InspectRemoteModel", func() {
		It("reads the files and, when asked, the estimate", func() {
			var paths []string
			var est url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/api/models/remote/files":
					Expect(r.URL.Query().Get("uri")).To(Equal("huggingface://o/r"))
					_, _ = w.Write([]byte(`{"provider":"huggingface","id":"o/r","uri":"huggingface://o/r","files":[],"variants":[{"quantization":"Q4_K_M","file":"a.gguf","files":["a.gguf"],"size_bytes":5}],"backend":"llama-cpp","size_known":true}`))
				case "/api/models/remote/estimate":
					est = r.URL.Query()
					_, _ = w.Write([]byte(`{"sizeBytes":5,"estimates":{"4096":{"contextLength":4096,"vramBytes":9}},"approximate":true,"source":"file-size"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := New(srv.URL, "")

			out, err := c.InspectRemoteModel(ctx, localaitools.RemoteModelRequest{URI: "huggingface://o/r"})
			Expect(err).ToNot(HaveOccurred())
			Expect(out.Variants).To(HaveLen(1))
			Expect(out.Backend).To(Equal("llama-cpp"))
			Expect(out.Estimate).To(BeNil())
			Expect(paths).To(Equal([]string{"/api/models/remote/files"}))

			out, err = c.InspectRemoteModel(ctx, localaitools.RemoteModelRequest{URI: "huggingface://o/r", Estimate: true, File: "a.gguf", Contexts: "4096"})
			Expect(err).ToNot(HaveOccurred())
			Expect(out.Estimate).ToNot(BeNil())
			Expect(out.Estimate.Approximate).To(BeTrue())
			Expect(est.Get("file")).To(Equal("a.gguf"))
			Expect(est.Get("contexts")).To(Equal("4096"))
		})
	})

	Describe("ListGalleries", func() {
		It("returns the configured galleries", func() {
			out, err := c.ListGalleries(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(1))
			Expect(out[0].Name).To(Equal("official"))
		})
	})

	Describe("InstallModel", func() {
		It("returns the job id parsed from the apply response", func() {
			id, err := c.InstallModel(ctx, localaitools.InstallModelRequest{ModelName: "qwen2.5-7b-instruct"})
			Expect(err).ToNot(HaveOccurred())
			Expect(id).To(Equal("job-123"))
		})

		It("forwards a chosen variant to the apply endpoint", func() {
			// The assistant's whole ability to honor "install the Q8 one"
			// rests on this field surviving the hop to REST.
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "job-123"})
			}))
			DeferCleanup(srv.Close)

			_, err := New(srv.URL, "").InstallModel(context.Background(), localaitools.InstallModelRequest{
				ModelName: "qwen2.5-7b-instruct",
				Variant:   "qwen2.5-7b-instruct-q8",
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(body).To(HaveKeyWithValue("variant", "qwen2.5-7b-instruct-q8"))
		})

		It("omits the variant when none was chosen, so the server auto-selects", func() {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "job-123"})
			}))
			DeferCleanup(srv.Close)

			_, err := New(srv.URL, "").InstallModel(context.Background(), localaitools.InstallModelRequest{
				ModelName: "qwen2.5-7b-instruct",
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(body).ToNot(HaveKey("variant"))
		})
	})

	Describe("GetJobStatus", func() {
		It("decodes the happy-path response", func() {
			st, err := c.GetJobStatus(ctx, "job-123")
			Expect(err).ToNot(HaveOccurred())
			Expect(st.Processed).To(BeTrue())
			Expect(st.Progress).To(Equal(100.0))
		})

		It("translates the legacy 500-with-could-not-find as nil status, nil err", func() {
			st, err := c.GetJobStatus(ctx, "missing")
			Expect(err).ToNot(HaveOccurred(), "legacy 500 should not surface as a real error")
			Expect(st).To(BeNil())
		})
	})

	Describe("SystemInfo", func() {
		It("composes version, installed backends and loaded models from live routes", func() {
			info, err := c.SystemInfo(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(info.Version).To(Equal("v0.0.0-test"))
			// The installed backends come from /backends.
			Expect(info.InstalledBackends).To(ContainElement("llama-cpp"))
			Expect(info.InstalledBackends).To(ContainElement("whisper"))
			// loaded_models comes from /system
			Expect(info.LoadedModels).To(ConsistOf("qwen2.5-7b-instruct"))
		})
	})

	Describe("ListInstalledModels", func() {
		It("returns every installed model with backend and capabilities", func() {
			out, err := c.ListInstalledModels(ctx, localaitools.CapabilityAny)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(2))
			Expect(out[0].Name).To(Equal("qwen2.5-7b-instruct"))
			Expect(out[0].Backend).To(Equal("llama-cpp"))
			Expect(out[0].Capabilities).To(ConsistOf("CHAT", "COMPLETION"))
		})

		It("filters by capability", func() {
			out, err := c.ListInstalledModels(ctx, localaitools.CapabilityTranscript)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(1))
			Expect(out[0].Name).To(Equal("whisper-large"))
		})

		It("returns an empty slice when no model matches the capability", func() {
			out, err := c.ListInstalledModels(ctx, localaitools.CapabilityImage)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(BeEmpty())
		})
	})

	Describe("ListBackends", func() {
		It("returns each installed backend with its installed flag", func() {
			bs, err := c.ListBackends(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(bs).To(HaveLen(2))
			Expect(bs[0].Name).To(Equal("llama-cpp"))
			Expect(bs[0].Installed).To(BeTrue())
			Expect(bs[1].Name).To(Equal("whisper"))
			Expect(bs[1].Installed).To(BeTrue())
		})
	})

	Describe("Scheduling", func() {
		It("lists scheduling configs", func() {
			out, err := c.ListScheduling(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(1))
			Expect(out[0].ModelName).To(Equal("qwen"))
			Expect(out[0].MinReplicas).To(Equal(1))
			Expect(schedulingJSONKeys(&out[0])).ToNot(Or(
				HaveKey("id"),
				HaveKey("unsatisfiable_until"),
				HaveKey("unsatisfiable_ticks"),
				HaveKey("created_at"),
				HaveKey("updated_at"),
			))
		})

		It("gets one scheduling config", func() {
			out, err := c.GetScheduling(ctx, "qwen")
			Expect(err).ToNot(HaveOccurred())
			Expect(out.ModelName).To(Equal("qwen"))
			Expect(out.SpreadAll).To(BeTrue())
		})

		It("sets a scheduling config", func() {
			out, err := c.SetScheduling(ctx, localaitools.SetSchedulingRequest{ModelName: "qwen", MinReplicas: 1, MaxReplicas: 2})
			Expect(err).ToNot(HaveOccurred())
			Expect(out.ModelName).To(Equal("qwen"))
			Expect(out.MaxReplicas).To(Equal(2))
		})

		It("deletes a scheduling config", func() {
			Expect(c.DeleteScheduling(ctx, "qwen")).To(Succeed())
		})
	})
})

func schedulingJSONKeys(config *localaitools.ModelSchedulingConfig) map[string]any {
	var out map[string]any
	b, err := json.Marshal(config)
	Expect(err).ToNot(HaveOccurred())
	Expect(json.Unmarshal(b, &out)).To(Succeed())
	return out
}

var _ = Describe("Model aliases", func() {
	Describe("ListAliases", func() {
		It("passes the GET /api/aliases payload through unchanged", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodGet))
				Expect(r.URL.Path).To(Equal("/api/aliases"))
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"name": "gpt-4", "target": "qwen"},
				})
			}))
			DeferCleanup(srv.Close)

			out, err := New(srv.URL, "").ListAliases(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(1))
			Expect(out[0].Name).To(Equal("gpt-4"))
			Expect(out[0].Target).To(Equal("qwen"))
		})
	})

	Describe("SetAlias", func() {
		It("swaps an existing alias via PATCH without falling back to import", func() {
			var patched, imported bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPatch && r.URL.Path == "/api/models/config-json/gpt-4":
					patched = true
					var body map[string]any
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					Expect(body).To(HaveKeyWithValue("alias", "qwen"))
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
				case r.URL.Path == "/models/import":
					imported = true
					w.WriteHeader(http.StatusOK)
				default:
					http.Error(w, "unexpected", http.StatusTeapot)
				}
			}))
			DeferCleanup(srv.Close)

			Expect(New(srv.URL, "").SetAlias(context.Background(), "gpt-4", "qwen")).To(Succeed())
			Expect(patched).To(BeTrue(), "PATCH should be attempted first")
			Expect(imported).To(BeFalse(), "import must not run when PATCH succeeds")
		})

		It("creates a fresh alias via import when PATCH reports the model is missing", func() {
			var imported bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPatch:
					http.Error(w, "model configuration not found", http.StatusNotFound)
				case r.Method == http.MethodPost && r.URL.Path == "/models/import":
					imported = true
					var body map[string]any
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					Expect(body).To(HaveKeyWithValue("name", "gpt-4"))
					Expect(body).To(HaveKeyWithValue("alias", "qwen"))
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
				default:
					http.Error(w, "unexpected", http.StatusTeapot)
				}
			}))
			DeferCleanup(srv.Close)

			Expect(New(srv.URL, "").SetAlias(context.Background(), "gpt-4", "qwen")).To(Succeed())
			Expect(imported).To(BeTrue(), "import should create the alias on a 404")
		})

		It("surfaces a non-404 PATCH error without attempting import", func() {
			var imported bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models/import" {
					imported = true
				}
				http.Error(w, "target is an alias", http.StatusBadRequest)
			}))
			DeferCleanup(srv.Close)

			err := New(srv.URL, "").SetAlias(context.Background(), "gpt-4", "bad")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("target is an alias"))
			Expect(imported).To(BeFalse(), "a 400 swap error must not trigger create")
		})
	})
})

var _ = Describe("Failover chains", func() {
	Describe("ListFailoverChains", func() {
		It("issues GET /api/failover and unwraps the chains array", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodGet))
				Expect(r.URL.Path).To(Equal("/api/failover"))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"chains": []map[string]any{
						{
							"name":   "chain",
							"state":  "primary",
							"active": "a",
							"pinned": nil,
							"targets": []map[string]any{
								{"model": "a", "kind": "local", "warm": false, "state": "healthy"},
							},
						},
					},
				})
			}))
			DeferCleanup(srv.Close)

			out, err := New(srv.URL, "").ListFailoverChains(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(HaveLen(1))
			Expect(out[0].Name).To(Equal("chain"))
			Expect(out[0].Active).To(Equal("a"))
			Expect(out[0].Pinned).To(BeEmpty())
			Expect(out[0].Targets).To(ConsistOf(localaitools.FailoverTargetInfo{Model: "a", Kind: "local", State: "healthy"}))
		})
	})

	Describe("PinFailoverTarget", func() {
		It("issues POST /api/failover/:chain/pin with the target in the body", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(r.URL.Path).To(Equal("/api/failover/chain/pin"))
				var body map[string]string
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body).To(HaveKeyWithValue("target", "b"))
				w.WriteHeader(http.StatusOK)
			}))
			DeferCleanup(srv.Close)

			Expect(New(srv.URL, "").PinFailoverTarget(context.Background(), "chain", "b")).To(Succeed())
		})
	})

	Describe("UnpinFailoverTarget", func() {
		It("issues DELETE /api/failover/:chain/pin", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodDelete))
				Expect(r.URL.Path).To(Equal("/api/failover/chain/pin"))
				w.WriteHeader(http.StatusOK)
			}))
			DeferCleanup(srv.Close)

			Expect(New(srv.URL, "").UnpinFailoverTarget(context.Background(), "chain")).To(Succeed())
		})
	})
})

var _ = Describe("ErrHTTPNotFound", func() {
	Context("on a clean 404 status", func() {
		var (
			srv *httptest.Server
			c   *Client
		)
		BeforeEach(func() {
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "nope", http.StatusNotFound)
			}))
			c = New(srv.URL, "")
		})
		AfterEach(func() { srv.Close() })

		It("translates a 404 on /models/jobs/:id into nil status, nil err", func() {
			st, err := c.GetJobStatus(context.Background(), "missing")
			Expect(err).ToNot(HaveOccurred())
			Expect(st).To(BeNil())
		})

		It("is detectable via errors.Is when callers don't translate", func() {
			_, err := c.ListGalleries(context.Background())
			Expect(errors.Is(err, ErrHTTPNotFound)).To(BeTrue(), "got: %v", err)
		})
	})

	Context("on the legacy 500-with-could-not-find body", func() {
		It("treats it as not-found until LocalAI returns a proper 404", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "could not find any status for ID", http.StatusInternalServerError)
			}))
			DeferCleanup(srv.Close)
			c := New(srv.URL, "")
			st, err := c.GetJobStatus(context.Background(), "missing")
			Expect(err).ToNot(HaveOccurred())
			Expect(st).To(BeNil())
		})
	})
})

var _ = Describe("Bearer token", func() {
	It("forwards the configured API key on every request", func() {
		var sawAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		}))
		DeferCleanup(srv.Close)

		c := New(srv.URL, "secret-key")
		_, err := c.ListGalleries(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(sawAuth).To(Equal("Bearer secret-key"))
	})
})

var _ = Describe("InstallLibraryBackend", func() {
	It("posts the library entry to the backend library route", func() {
		var path string
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.Method + " " + r.URL.Path
			Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "installed", "name": "demo", "sourceId": "official"})
		}))
		DeferCleanup(srv.Close)

		res, err := New(srv.URL, "").InstallLibraryBackend(context.Background(), localaitools.InstallLibraryBackendRequest{SourceID: "official", Name: "demo", Version: "1.0.0"})
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal("POST /backends/library/install"))
		Expect(body).To(Equal(map[string]any{"sourceId": "official", "name": "demo", "version": "1.0.0"}))
		Expect(res.Status).To(Equal("installed"))
	})
})

var _ = Describe("ListBackendLibraryUpdates", func() {
	It("reads the backend library updates route", func() {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.Method + " " + r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{"updates": []map[string]any{
				{"name": "demo", "sourceId": "official", "installedVersion": "1.0.0", "version": "1.1.0", "digest": "sha256:aa", "signed": true},
			}})
		}))
		DeferCleanup(srv.Close)

		res, err := New(srv.URL, "").ListBackendLibraryUpdates(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal("GET /backends/library/updates"))
		Expect(res).To(HaveLen(1))
		Expect(res[0].SourceID).To(Equal("official"))
		Expect(res[0].Version).To(Equal("1.1.0"))
	})
})

var _ = Describe("Shared folders", func() {
	// serve answers one request and checks its method, path and body.
	serve := func(method, path string, wantBody map[string]any, reply any) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Method).To(Equal(method))
			Expect(r.URL.EscapedPath()).To(Equal(path))
			if wantBody != nil {
				var body map[string]any
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body).To(Equal(wantBody))
			}
			w.Header().Set("Content-Type", "application/json")
			Expect(json.NewEncoder(w).Encode(reply)).To(Succeed())
		}))
		DeferCleanup(srv.Close)
		return srv
	}
	folder := localaitools.SharedFolder{ID: 3, Name: "Team", Path: "/shared/Team", Members: []schema.SharedFolderMember{{Principal: "@everyone", Name: "@everyone", Everyone: true, Mode: "read"}}}
	ctx := context.Background()

	It("lists the folders and the audit", func() {
		srv := serve(http.MethodGet, "/api/chats/admin/shared-folders", nil, map[string]any{"folders": []any{folder}})
		out, err := New(srv.URL, "").ListSharedFolders(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal([]localaitools.SharedFolder{folder}))

		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.URL.Path).To(Equal("/api/chats/admin/shared-folders/events"))
			Expect(r.URL.Query().Get("limit")).To(Equal("7"))
			_, _ = w.Write([]byte(`{"events":[{"actor":"root","action":"create","folder_id":3,"folder":"/shared/Team","at":"2026-10-30T09:00:00Z"}]}`))
		}))
		DeferCleanup(srv.Close)
		evs, err := New(srv.URL, "").ListSharedFolderEvents(ctx, 7)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(1))
		Expect(evs[0].Action).To(Equal("create"))
	})

	It("lists the built-in chat tools and the audit of the commands on this machine", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			switch r.URL.Path {
			case "/api/chats/admin/tools":
				_, _ = w.Write([]byte(`{"tools":[{"id":"bash","label":"Commands (bash)","setting":"chats_host_exec","enabled":true,"provider":"builtin","candidates":[],"mode":"ask"}],"skills":[{"id":"xlsx","provider":"office","candidates":["office"]}]}`))
			case "/api/chats/admin/host-exec/events":
				Expect(r.URL.Query().Get("limit")).To(Equal("3"))
				_, _ = w.Write([]byte(`{"events":[{"user":"alice","chat":"c1","command":"ls","exit":0,"duration_ms":4,"at":"2026-10-30T09:00:00Z"}]}`))
			default:
				Fail("unexpected path " + r.URL.Path)
			}
		}))
		DeferCleanup(srv.Close)
		list, err := New(srv.URL, "").ListChatTools(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(list.Tools).To(HaveLen(1))
		Expect(list.Tools[0].Mode).To(Equal("ask"))
		Expect(list.Skills).To(HaveLen(1))
		Expect(list.Skills[0].Provider).To(Equal("office"))
		evs, err := New(srv.URL, "").ListHostExecEvents(ctx, 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(1))
		Expect(evs[0].Command).To(Equal("ls"))
	})

	It("reads the Sandbox network settings and audit, and sets the ceiling through the settings", func() {
		var posted map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			switch r.URL.Path {
			case "/api/chats/admin/egress":
				_, _ = w.Write([]byte(`{"ceiling":"registries","default":"off","ports":[80,443],"extra_registries":[],"audit_days":30,"registries":[],"allowed_24h":2,"blocked_24h":1}`))
			case "/api/chats/admin/egress/events":
				Expect(r.URL.Query().Get("limit")).To(Equal("5"))
				Expect(r.URL.Query().Get("verdict")).To(Equal("block"))
				_, _ = w.Write([]byte(`{"events":[{"user":"alice","chat":"c1","host":"evil.example","port":443,"kind":"connect","verdict":"block","reason":"off","at":"2026-10-30T09:00:00Z"}]}`))
			case "/api/settings":
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(json.NewDecoder(r.Body).Decode(&posted)).To(Succeed())
				_, _ = w.Write([]byte(`{"success":true}`))
			default:
				Fail("unexpected path " + r.URL.Path)
			}
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")
		v, err := c.GetChatEgress(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Ceiling).To(Equal("registries"))
		Expect(v.Blocked).To(Equal(int64(1)))
		evs, err := c.ListEgressEvents(ctx, localaitools.EgressEventsQuery{Limit: 5, Verdict: "block"})
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(1))
		Expect(evs[0].Host).To(Equal("evil.example"))
		_, err = c.SetChatEgressCeiling(ctx, "registries")
		Expect(err).NotTo(HaveOccurred())
		Expect(posted).To(Equal(map[string]any{"chats_egress_ceiling": "registries"}))
	})

	It("creates, renames, removes and restores a folder", func() {
		out, err := New(serve(http.MethodPost, "/api/chats/admin/shared-folders", map[string]any{"name": "Team"}, folder).URL, "").CreateSharedFolder(ctx, "Team")
		Expect(err).NotTo(HaveOccurred())
		Expect(out.ID).To(Equal(int64(3)))
		_, err = New(serve(http.MethodPatch, "/api/chats/admin/shared-folders/3", map[string]any{"name": "Crew"}, folder).URL, "").RenameSharedFolder(ctx, 3, "Crew")
		Expect(err).NotTo(HaveOccurred())
		removed, err := New(serve(http.MethodDelete, "/api/chats/admin/shared-folders/3", nil, localaitools.SharedFolderRemoved{Folder: folder, UndoRev: 42}).URL, "").DeleteSharedFolder(ctx, 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(removed.UndoRev).To(Equal(int64(42)))
		_, err = New(serve(http.MethodPost, "/api/chats/admin/shared-folders/restore", map[string]any{"rev": float64(42)}, folder).URL, "").RestoreSharedFolder(ctx, 42)
		Expect(err).NotTo(HaveOccurred())
	})

	It("sets and removes a member, escaping the principal", func() {
		_, err := New(serve(http.MethodPut, "/api/chats/admin/shared-folders/3/members/marta@example.com", map[string]any{"mode": "write"}, folder).URL, "").
			SetSharedFolderMember(ctx, 3, "marta@example.com", "write")
		Expect(err).NotTo(HaveOccurred())
		_, err = New(serve(http.MethodDelete, "/api/chats/admin/shared-folders/3/members/Marta%20Rossi", nil, folder).URL, "").RemoveSharedFolderMember(ctx, 3, "Marta Rossi")
		Expect(err).NotTo(HaveOccurred())
	})
})

var _ = Describe("Backend updates", func() {
	It("reads the read model and checks now through the REST routes", func() {
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"checkedAt":  "2026-11-08T10:41:00Z",
				"sources":    map[string]any{"gallery": map[string]any{"state": "ok"}, "library": map[string]any{"state": "failed", "error": "library not reachable"}},
				"autoUpdate": map[string]any{"backends": true},
				"items":      []map[string]any{{"id": "gallery:llama-cpp", "kind": "gallery", "name": "llama-cpp", "state": "update", "installedVersion": "1", "availableVersion": "2"}},
			})
		}))
		DeferCleanup(srv.Close)

		c := New(srv.URL, "")
		got, err := c.BackendUpdates(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Items).To(HaveLen(1))
		Expect(got.Sources["library"].Error).To(Equal("library not reachable"))
		Expect(got.AutoUpdate.Backends).To(BeTrue())

		got, err = c.CheckBackendUpdates(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Items[0].Name).To(Equal("llama-cpp"))
		Expect(seen).To(Equal([]string{"GET /backends/updates", "POST /backends/updates/check"}))
	})
})

var _ = Describe("Carrier weights", func() {
	It("reads the weights from GET /api/cluster/settings and writes them with PUT", func() {
		var put map[string]map[string]int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/api/cluster/settings"))
			view := map[string]any{
				"carrier_weights":         map[string]int{"nats": 100, "websocket": 7, "p2p": 25},
				"carrier_weights_default": map[string]int{"nats": 100, "websocket": 50, "p2p": 25},
			}
			if r.Method == http.MethodPut {
				Expect(json.NewDecoder(r.Body).Decode(&put)).To(Succeed())
				_ = json.NewEncoder(w).Encode(map[string]any{"saved": true, "settings": view})
				return
			}
			_ = json.NewEncoder(w).Encode(view)
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")

		got, err := c.GetCarrierWeights(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Distributed).To(BeTrue())
		Expect(got.Weights.WebSocket).To(Equal(7))
		Expect(got.Defaults.WebSocket).To(Equal(50))

		ws := 7
		set, err := c.SetCarrierWeights(context.Background(), localaitools.SetCarrierWeightsRequest{WebSocket: &ws})
		Expect(err).ToNot(HaveOccurred())
		Expect(put).To(Equal(map[string]map[string]int{"carrier_weights": {"websocket": 7}}))
		Expect(set.Weights.WebSocket).To(Equal(7))

		_, err = c.SetCarrierWeights(context.Background(), localaitools.SetCarrierWeightsRequest{})
		Expect(err).To(HaveOccurred())
	})

	It("reports distributed=false when the server answers 503", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"distributed mode is not enabled on this frontend"}`))
		}))
		DeferCleanup(srv.Close)
		out, err := New(srv.URL, "").GetCarrierWeights(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Distributed).To(BeFalse())
	})
})

var _ = Describe("P2P", func() {
	It("reads the status, devices, invites and relays from the REST routes", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodGet))
			switch r.URL.Path {
			case "/api/p2p/status":
				_ = json.NewEncoder(w).Encode(map[string]any{"mode": "share", "running": true, "devices": 2, "relay_service": map[string]any{"running": true}})
			case "/api/p2p/devices":
				_ = json.NewEncoder(w).Encode(map[string]any{"devices": []map[string]any{
					{"id": "d1", "label": "laptop", "status": "active", "online": true, "all_models": true, "path": map[string]any{"kind": "relayed", "relay_label": "home"}},
				}})
			case "/api/p2p/invites":
				_ = json.NewEncoder(w).Encode(map[string]any{"invites": []map[string]any{
					{"id": "i1", "status": "pending", "relay_pass": "home", "models": []string{"a", "b"}},
					{"id": "i2", "status": "used", "phrase": "amber canal dune echo", "all_models": true},
				}})
			case "/api/p2p/relays":
				_ = json.NewEncoder(w).Encode(map[string]any{"relays": []map[string]any{{"id": "r1", "state": "in_sync"}}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")
		ctx := context.Background()

		st, err := c.GetP2PStatus(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Mode).To(Equal("share"))
		Expect(st.Devices).To(Equal(2))
		Expect(st.RelayService).To(BeTrue())

		devs, err := c.ListP2PDevices(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(devs).To(ConsistOf(localaitools.P2PDeviceInfo{ID: "d1", Label: "laptop", Status: "active", Online: true, AllModels: true, Path: "relayed", RelayLabel: "home"}))

		invs, err := c.ListP2PInvites(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(invs[0].Status).To(Equal("pending"))
		Expect(invs[0].RelayPass).To(Equal("home"))
		Expect(invs[0].Models).To(Equal([]string{"a", "b"}))
		Expect(invs[0].AllModels).To(BeFalse())
		Expect(invs[1].AllModels).To(BeTrue())
		Expect(invs[1].Phrase).To(Equal("amber canal dune echo"))

		rs, err := c.ListP2PRelays(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(rs[0].State).To(Equal("in_sync"))
	})

	It("reads and changes the limits of a relay", func() {
		var put map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/api/p2p/relays/r 1/limits"))
			if r.Method == http.MethodPut {
				Expect(json.NewDecoder(r.Body).Decode(&put)).To(Succeed())
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"limits": map[string]any{"circuit_bytes": 1 << 30, "circuit_seconds": 1800, "rate_bps": 65536}, "ceiling": map[string]any{"circuit_bytes": 8 << 30, "circuit_seconds": 86400, "rate_bps": 0}, "can_change": true, "restarted": r.Method == http.MethodPut,
			})
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")

		info, err := c.GetP2PRelayLimits(context.Background(), "r 1")
		Expect(err).ToNot(HaveOccurred())
		Expect(info).To(Equal(&localaitools.P2PRelayLimitsInfo{CircuitBytes: 1 << 30, CircuitSeconds: 1800, RateBPS: 65536, Ceiling: localaitools.P2PRelayCeiling{CircuitBytes: 8 << 30, CircuitSeconds: 86400}, CanChange: true}))

		rate := int64(65536)
		info, err = c.SetP2PRelayLimits(context.Background(), "r 1", localaitools.SetP2PRelayLimitsRequest{ID: "r 1", RateBPS: &rate})
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Restarted).To(BeTrue())
		Expect(put).To(Equal(map[string]any{"rate_bps": float64(65536)}))
	})

	It("revokes a device and cancels an invite with DELETE", func() {
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodDelete))
			paths = append(paths, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")
		Expect(c.RevokeP2PDevice(context.Background(), "d 1")).To(Succeed())
		Expect(c.CancelP2PInvite(context.Background(), "i1")).To(Succeed())
		Expect(paths).To(Equal([]string{"/api/p2p/devices/d 1", "/api/p2p/invites/i1"}))
	})

	It("reads and changes the user pairing setting with GET and PUT /api/p2p/user-pairing", func() {
		var sent map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/api/p2p/user-pairing"))
			if r.Method == http.MethodPut {
				Expect(json.NewDecoder(r.Body).Decode(&sent)).To(Succeed())
			} else {
				Expect(r.Method).To(Equal(http.MethodGet))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"relays": "none", "allow_open_relay": false, "omit_lan_addrs": true, "max_devices": 3, "max_pending": 2, "max_ttl_seconds": 600})
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")
		want := &localaitools.P2PUserPairingInfo{Relays: "none", OmitLANAddrs: true, MaxDevices: 3, MaxPending: 2, MaxTTLSeconds: 600}
		info, err := c.GetP2PUserPairing(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(info).To(Equal(want))
		n := 3
		info, err = c.SetP2PUserPairing(context.Background(), localaitools.SetP2PUserPairingRequest{MaxDevices: &n})
		Expect(err).ToNot(HaveOccurred())
		Expect(info).To(Equal(want))
		Expect(sent).To(Equal(map[string]any{"max_devices": float64(3)}), "a field left out is not sent")
	})
})

var _ = Describe("Federation", func() {
	It("reads GET /api/federation into the DTOs", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodGet))
			Expect(r.URL.Path).To(Equal("/api/federation"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instances": []map[string]any{{"id": "r1", "name": "Branch", "transport": "p2p", "in_flight": 1,
					"p2p":    map[string]any{"peer_id": "12D3KooW", "state": "up", "path": "relayed", "limited": true, "local_port": 4100},
					"models": []map[string]any{{"model": "branch-qwen", "upstream_id": "qwen"}}}},
				"groups": []map[string]any{{"name": "g", "policy": "least_busy", "members": []map[string]any{{"model": "branch-qwen", "instance": "r1", "drained": true, "in_flight": 1}}}},
			})
		}))
		DeferCleanup(srv.Close)
		out, err := New(srv.URL, "").GetFederation(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Instances[0].P2P).To(Equal(&localaitools.FederationP2PInfo{PeerID: "12D3KooW", State: "up", Path: "relayed", Limited: true}))
		Expect(out.Instances[0].Models).To(Equal([]localaitools.FederationModelInfo{{Model: "branch-qwen", UpstreamID: "qwen"}}))
		Expect(out.Groups[0].Members[0].Drained).To(BeTrue())
	})

	DescribeTable("sends each action of manage_federation_group to its route",
		func(req localaitools.FederationGroupAction, method, path string, body map[string]any) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(method))
				Expect(r.URL.Path).To(Equal(path))
				if body != nil {
					var got map[string]any
					Expect(json.NewDecoder(r.Body).Decode(&got)).To(Succeed())
					Expect(got).To(Equal(body))
				}
				if method == http.MethodDelete {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "g", "policy": "round_robin", "members": []any{}})
			}))
			DeferCleanup(srv.Close)
			g, err := New(srv.URL, "").ManageFederationGroup(context.Background(), req)
			Expect(err).ToNot(HaveOccurred())
			if method == http.MethodDelete {
				Expect(g).To(BeNil())
			} else {
				Expect(g.Name).To(Equal("g"))
			}
		},
		Entry("create", localaitools.FederationGroupAction{Action: "create", Name: "g", Members: []string{"a", "b"}},
			http.MethodPost, "/api/federation/groups", map[string]any{"name": "g", "policy": "", "members": []any{"a", "b"}}),
		Entry("update", localaitools.FederationGroupAction{Action: "update", Name: "g", Policy: "round_robin"},
			http.MethodPatch, "/api/federation/groups/g", map[string]any{"policy": "round_robin"}),
		Entry("drain", localaitools.FederationGroupAction{Action: "drain", Name: "g", Model: "a"},
			http.MethodPost, "/api/federation/groups/g/drain", map[string]any{"model": "a", "drain": true}),
		Entry("undrain", localaitools.FederationGroupAction{Action: "undrain", Name: "g", Model: "a"},
			http.MethodPost, "/api/federation/groups/g/drain", map[string]any{"model": "a", "drain": false}),
		Entry("delete", localaitools.FederationGroupAction{Action: "delete", Name: "g"},
			http.MethodDelete, "/api/federation/groups/g", nil),
	)
})
var _ = Describe("Model updates", func() {
	It("reads, checks and changes model upgrades through the REST routes", func() {
		var seen []string
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies = append(bodies, body)
			switch {
			case strings.HasPrefix(r.URL.Path, "/api/models/updates"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sources": map[string]any{"gallery": map[string]any{"state": "ok"}},
					"items":   []map[string]any{{"id": "model:tiny", "kind": "model", "name": "tiny", "state": "update-available"}},
				})
			case strings.HasSuffix(r.URL.Path, "/remove-old"):
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "tiny", "removed": []string{"tiny.gguf.prev-1"}})
			case strings.HasSuffix(r.URL.Path, "/hold"):
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "tiny", "hold": body["hold"]})
			case strings.HasSuffix(r.URL.Path, "/adopt"):
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "tiny", "gallery": body["gallery"], "entry": "tiny", "filesMatch": true})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "op-1", "jobID": "op-1", "status_url": "/models/jobs/op-1"})
			}
		}))
		DeferCleanup(srv.Close)

		ctx := context.Background()
		c := New(srv.URL, "")
		snap, err := c.ModelUpdates(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(snap.Items).To(HaveLen(1))
		_, err = c.CheckModelUpdates(ctx)
		Expect(err).ToNot(HaveOccurred())

		job, err := c.UpgradeModel(ctx, "tiny", true, map[string]string{"context_size": "gallery"})
		Expect(err).ToNot(HaveOccurred())
		Expect(job).To(Equal("op-1"))
		job, err = c.RetryModelUpgrade(ctx, "tiny")
		Expect(err).ToNot(HaveOccurred())
		Expect(job).To(Equal("op-1"))
		removed, err := c.RemoveOldModelVersion(ctx, "tiny")
		Expect(err).ToNot(HaveOccurred())
		Expect(removed.Removed).To(ConsistOf("tiny.gguf.prev-1"))
		held, err := c.SetModelHold(ctx, "tiny", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(held.Hold).To(BeTrue())
		adopted, err := c.AdoptModel(ctx, "tiny", "localai", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(*adopted).To(Equal(localaitools.ModelAdoptResult{Name: "tiny", Gallery: "localai", Entry: "tiny", FilesMatch: true}))

		Expect(seen).To(Equal([]string{
			"GET /api/models/updates", "POST /api/models/updates/check",
			"POST /api/models/upgrade/tiny", "POST /api/models/tiny/upgrade/retry",
			"POST /api/models/tiny/remove-old", "PUT /api/models/tiny/hold",
			"POST /api/models/tiny/adopt",
		}))
		Expect(bodies[6]).To(Equal(map[string]any{"gallery": "localai"}))
		Expect(bodies[2]).To(Equal(map[string]any{"config_only": true, "choices": map[string]any{"context_size": "gallery"}}))
		Expect(bodies[5]).To(Equal(map[string]any{"hold": true}))
	})

	It("reaches the previous versions through their routes", func() {
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.EscapedPath())
			_ = json.NewEncoder(w).Encode(map[string]any{"jobID": "op-1", "total_size": 7, "items": []any{map[string]any{"kind": "model", "name": "tiny", "available": true}}})
		}))
		DeferCleanup(srv.Close)
		ctx := context.Background()
		c := New(srv.URL, "")
		list, err := c.ListPreviousVersions(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(list.TotalSize).To(BeEquivalentTo(7))
		Expect(list.Items).To(HaveLen(1))
		Expect(list.Items[0].Available).To(BeTrue())
		job, err := c.RollBack(ctx, "model", "a/b")
		Expect(err).ToNot(HaveOccurred())
		Expect(job).To(Equal("op-1"))
		Expect(c.DeletePreviousVersion(ctx, "backend", "tiny")).To(Succeed())
		Expect(c.ReleaseBackendHold(ctx, "tiny")).To(Succeed())
		Expect(seen).To(Equal([]string{
			"GET /api/previous-versions", "POST /api/previous-versions/model/a%2Fb/rollback",
			"DELETE /api/previous-versions/backend/tiny", "POST /api/backends/release-hold/tiny",
		}))
	})

	It("surfaces the edited keys of a refused upgrade", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "the update changes keys that were edited", "keys": []string{"context_size"}})
		}))
		DeferCleanup(srv.Close)
		_, err := New(srv.URL, "").UpgradeModel(context.Background(), "tiny", false, nil)
		Expect(err).To(MatchError(ContainSubstring("context_size")))
	})
})

var _ = Describe("Memory settings", func() {
	It("sets and resets the limits of a node on /api/nodes/:id/limits", func() {
		var method string
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/api/nodes/n1/limits"))
			method = r.Method
			body = nil
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write([]byte(`{"max_active_backends":1,"model_swap":false,"sources":{"max_active_backends":"override"}}`))
		}))
		DeferCleanup(srv.Close)
		c := New(srv.URL, "")
		one, off := 1, false

		got, err := c.SetNodeLimits(context.Background(), localaitools.SetNodeLimitsRequest{NodeID: "n1", MaxActiveBackends: &one, ModelSwap: &off})
		Expect(err).ToNot(HaveOccurred())
		Expect(method).To(Equal(http.MethodPut))
		Expect(body).To(Equal(map[string]any{"max_active_backends": float64(1), "model_swap": false}))
		Expect(got.NodeID).To(Equal("n1"))
		Expect(got.Sources).To(HaveKeyWithValue("max_active_backends", "override"))

		_, err = c.SetNodeLimits(context.Background(), localaitools.SetNodeLimitsRequest{NodeID: "n1", Reset: true})
		Expect(err).ToNot(HaveOccurred())
		Expect(method).To(Equal(http.MethodDelete))
	})

	It("sends the memory policy to /api/settings with the setting names", func() {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Method).To(Equal(http.MethodPost))
			Expect(r.URL.Path).To(Equal("/api/settings"))
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write([]byte(`{"success":true}`))
		}))
		DeferCleanup(srv.Close)
		off, two := false, 2

		Expect(New(srv.URL, "").SetModelMemoryPolicy(context.Background(), localaitools.ModelMemoryPolicy{ModelSwap: &off, MaxActiveBackends: &two})).To(Succeed())
		Expect(body).To(Equal(map[string]any{"model_swap": false, "max_active_backends": float64(2)}))
	})
})

var _ = Describe("user add-on access over REST", func() {
	ctx := context.Background()

	It("reads the users and the installed add-ons", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Method).To(Equal(http.MethodGet))
			switch r.URL.Path {
			case "/api/auth/admin/users":
				_, _ = w.Write([]byte(`{"users":[{"id":"u1","name":"Ada","email":"ada@example.com","role":"user","status":"active","apiKeyCount":2,"allowed_addons":{"enabled":true,"addons":["sample"]}}]}`))
			case "/api/auth/admin/features":
				_, _ = w.Write([]byte(`{"addons":[{"id":"sample","title":"Sample","description":"d"}]}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		DeferCleanup(srv.Close)
		out, err := New(srv.URL, "").ListUserAddons(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Users).To(Equal([]localaitools.UserAddonAccess{{ID: "u1", Name: "Ada", Role: "user", Status: "active", AllowedAddons: auth.AddonAllowlist{Enabled: true, Addons: []string{"sample"}}}}))
		Expect(out.Addons).To(Equal([]auth.AddonMeta{{ID: "sample", Title: "Sample", Description: "d"}}))
		Expect(json.Marshal(out)).NotTo(ContainSubstring("ada@example.com"))
	})

	It("gives the ID instead of a name that is an address", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/auth/admin/features" {
				_, _ = w.Write([]byte(`{"addons":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"users":[` +
				`{"id":"same","name":"ada@example.com","email":"ada@example.com"},` +
				`{"id":"cased","name":"  Bob@Example.com ","email":"bob@example.com"},` +
				`{"id":"other","name":"carol@elsewhere.org","email":"carol@example.com"},` +
				`{"id":"plain","name":"Dan","email":"dan@example.com"}]}`))
		}))
		DeferCleanup(srv.Close)
		out, err := New(srv.URL, "").ListUserAddons(ctx)
		Expect(err).NotTo(HaveOccurred())
		names := map[string]string{}
		for _, u := range out.Users {
			names[u.ID] = u.Name
		}
		Expect(names).To(Equal(map[string]string{"same": "same", "cased": "cased", "other": "other", "plain": "Dan"}))
	})

	It("sends nothing without enabled", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			defer GinkgoRecover()
			Fail("no request expected")
		}))
		DeferCleanup(srv.Close)
		_, err := New(srv.URL, "").SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u1"})
		Expect(err).To(MatchError(ContainSubstring("enabled is required")))
	})

	It("saves the access of one user", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Method).To(Equal(http.MethodPut))
			Expect(r.URL.EscapedPath()).To(Equal("/api/auth/admin/users/u%2F1/addons"))
			body, err := io.ReadAll(r.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(MatchJSON(`{"enabled":true}`))
			_, _ = w.Write([]byte(`{"user_id":"u/1","allowed_addons":{"enabled":true}}`))
		}))
		DeferCleanup(srv.Close)
		out, err := New(srv.URL, "").SetUserAddons(ctx, localaitools.SetUserAddonsRequest{UserID: "u/1", Enabled: new(true)})
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(&localaitools.SetUserAddonsResult{UserID: "u/1", AllowedAddons: auth.AddonAllowlist{Enabled: true}}))
	})
})

var _ = Describe("Storage reclaim", func() {
	It("reads GET /api/storage and posts the category and the dry run flag", func() {
		var seen []string
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"categories":    []map[string]any{{"category": "models", "available": true, "enabled": true, "used_bytes": 7}},
					"recent_events": []any{},
				})
				return
			}
			Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"category": "models", "dry_run": body["dry_run"], "sufficient": true, "bytes_freed": 5,
				"evict": []map[string]any{{"id": "old", "size_bytes": 5, "reason": "size_cap"}},
			})
		}))
		DeferCleanup(srv.Close)

		c := New(srv.URL, "")
		st, err := c.StorageStatus(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Categories).To(HaveLen(1))
		Expect(st.Categories[0].UsedBytes).To(Equal(int64(7)))

		plan, err := c.StorageReclaim(context.Background(), "models", true, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(plan.Evict).To(HaveLen(1))
		Expect(body).To(Equal(map[string]any{"category": "models", "dry_run": true}))

		_, err = c.StorageReclaim(context.Background(), "models", false, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(body["dry_run"]).To(BeFalse())
		Expect(seen).To(Equal([]string{"GET /api/storage", "POST /api/storage/reclaim", "POST /api/storage/reclaim"}))
	})

	It("surfaces a 507 as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInsufficientStorage)
			_, _ = w.Write([]byte(`{"error":{"type":"storage_limit","category":"models","needed":0,"limit":100}}`))
		}))
		DeferCleanup(srv.Close)
		_, err := New(srv.URL, "").StorageReclaim(context.Background(), "models", false, 0)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("storage_limit"))
	})
})

var _ = Describe("Replication administration", func() {
	It("requests the catalog, scoped history and verification", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.RequestURI() {
			case "GET /api/replication":
				_, _ = w.Write([]byte(`{"configured":true,"settings":{"enabled":true,"protect_writes":true,"grace_seconds":35},"error":"cannot publish recovery set","datasets":[{"id":"core.models","policy":{"required":true,"mode":"selected","paths":["private-model.gguf"]},"running":true}]}`))
			case "GET /api/replication/history?dataset=core.state":
				_, _ = w.Write([]byte(`[{"dataset":"core.state","id":"point"}]`))
			case "POST /api/replication/run":
				b, _ := io.ReadAll(r.Body)
				if string(b) != `{"action":"verify"}` {
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(202)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		client := New(server.URL, "")
		status, err := client.ReplicationStatus(context.Background(), "")
		Expect(err).NotTo(HaveOccurred())
		Expect(status.Error).To(Equal("cannot publish recovery set"))
		Expect(status.GraceSeconds).To(Equal(35))
		Expect(status.ProtectWrites).To(BeTrue())
		Expect(status.Entries).To(ConsistOf(And(HaveField("Running", true), HaveField("Required", true))))
		out, err := json.Marshal(status)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).NotTo(ContainSubstring("private-model"))
		report, err := client.ReplicationStatus(context.Background(), "core.state")
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Entries).To(ConsistOf(HaveField("Receipt", "point")))
		Expect(client.RunReplication(context.Background(), "verify")).To(Succeed())
	})
})
