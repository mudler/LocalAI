package localai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/testutil"
	"gorm.io/gorm"
)

var _ = Describe("ModelLoadStatusEndpoint", func() {
	var loader *config.ModelConfigLoader

	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		for name, body := range map[string]string{
			"big-model":      "name: big-model\nbackend: llama-cpp\n",
			"big-alias":      "name: big-alias\nalias: big-model\n",
			"dangling-alias": "name: dangling-alias\nalias: gone-model\n",
			"small-model":    "name: small-model\nbackend: llama-cpp\n",
			"chain":          "name: chain\nfailover:\n  targets:\n    - model: small-model\n    - model: big-alias\n",
			"chain-alias":    "name: chain-alias\nalias: chain\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600)).To(Succeed())
		}
		loader = config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())
	})

	get := func(store func() nodes.LoadJobStore, modelID string) *httptest.ResponseRecorder {
		e := echo.New()
		e.GET("/api/models/:id/load-status", localai.ModelLoadStatusEndpoint(loader, nil, store, nil))
		req := httptest.NewRequest(http.MethodGet, "/api/models/"+modelID+"/load-status", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	It("404s when the server is not running distributed", func() {
		rec := get(nil, "some-model")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	Context("with a registry", func() {
		var registry *nodes.NodeRegistry

		BeforeEach(func() {
			db := testutil.SetupTestDB()
			var err error
			registry, err = nodes.NewNodeRegistry(db)
			Expect(err).ToNot(HaveOccurred())
		})

		store := func(r *nodes.NodeRegistry) func() nodes.LoadJobStore {
			return func() nodes.LoadJobStore { return r }
		}

		It("404s when no load is running for the model", func() {
			rec := get(store(registry), "idle-model")
			Expect(rec.Code).To(Equal(http.StatusNotFound))
		})

		It("reports the live progress of a running load", func() {
			ctx := context.Background()
			job, claimed, err := registry.ClaimLoadJobOn(ctx, "big-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())
			Expect(registry.UpdateLoadJob(ctx, job.Ref(), nodes.LoadJobUpdate{
				State: nodes.LoadJobStateStaging, NodeID: "n1", NodeName: "nvidia-thor",
				BytesSent: 1000, TotalBytes: 4000, FileIndex: 1, TotalFiles: 1,
			})).To(Succeed())

			rec := get(store(registry), "big-model")
			Expect(rec.Code).To(Equal(http.StatusOK))

			var status schema.ModelLoadingStatus
			Expect(json.Unmarshal(rec.Body.Bytes(), &status)).To(Succeed())
			Expect(status.Model).To(Equal("big-model"))
			Expect(status.State).To(Equal(nodes.LoadJobStateStaging))
			Expect(status.Node).To(Equal("nvidia-thor"))
			Expect(status.Progress).To(BeNumerically("~", 25, 0.01))
			Expect(status.TotalBytes).To(Equal(int64(4000)))
		})

		It("reports the load of the target when asked by an alias", func() {
			_, claimed, err := registry.ClaimLoadJobOn(context.Background(), "big-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())

			rec := get(store(registry), "big-alias")
			Expect(rec.Code).To(Equal(http.StatusOK))

			var status schema.ModelLoadingStatus
			Expect(json.Unmarshal(rec.Body.Bytes(), &status)).To(Succeed())
			Expect(status.Model).To(Equal("big-model"))
		})

		// Inference strips ":latest" before it looks the model up.
		It("reports the load when the name carries the :latest tag", func() {
			_, claimed, err := registry.ClaimLoadJobOn(context.Background(), "big-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())

			for _, name := range []string{"big-model:latest", "big-alias:latest"} {
				rec := get(store(registry), name)
				Expect(rec.Code).To(Equal(http.StatusOK), name)
			}
		})

		// A chain request is served, and loaded, under one of its targets.
		It("reports the load of a failover chain's target", func() {
			_, claimed, err := registry.ClaimLoadJobOn(context.Background(), "big-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())

			for _, name := range []string{"chain", "chain-alias"} {
				rec := get(store(registry), name)
				Expect(rec.Code).To(Equal(http.StatusOK), name)
				var status schema.ModelLoadingStatus
				Expect(json.Unmarshal(rec.Body.Bytes(), &status)).To(Succeed())
				Expect(status.Model).To(Equal("big-model"), name)
			}
		})

		It("reports only the pinned target of a pinned chain", func() {
			_, claimed, err := registry.ClaimLoadJobOn(context.Background(), "big-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())
			fm := failover.New(loader)
			Expect(fm.Pin("chain", "small-model")).To(Succeed())
			e := echo.New()
			e.GET("/api/models/:id/load-status", localai.ModelLoadStatusEndpoint(loader, fm, store(registry), nil))
			serve := func() int {
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/models/chain/load-status", nil))
				return rec.Code
			}

			Expect(serve()).To(Equal(http.StatusNotFound))
			Expect(fm.Pin("chain", "big-alias")).To(Succeed())
			Expect(serve()).To(Equal(http.StatusOK))
		})

		It("404s for an alias whose target does not exist", func() {
			rec := get(store(registry), "dangling-alias")
			Expect(rec.Code).To(Equal(http.StatusNotFound))
		})

		It("reports the phase, when it started and its budget", func() {
			ctx := context.Background()
			job, claimed, err := registry.ClaimLoadJobOn(ctx, "spin-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())
			started := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
			Expect(registry.UpdateLoadJob(ctx, job.Ref(), nodes.LoadJobUpdate{
				State: nodes.LoadJobStateLoading, NodeID: "n1", NodeName: "worker-1",
				PhaseStartedAt: started, PhaseBudget: 28 * time.Minute,
			})).To(Succeed())

			rec := get(store(registry), "spin-model")
			Expect(rec.Code).To(Equal(http.StatusOK))

			var raw map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &raw)).To(Succeed())
			Expect(raw).To(HaveKeyWithValue("state", "loading"))
			Expect(raw).To(HaveKeyWithValue("phase_budget_seconds", BeNumerically("==", 28*60)))
			Expect(raw).To(HaveKey("phase_started_at"))

			var status schema.ModelLoadingStatus
			Expect(json.Unmarshal(rec.Body.Bytes(), &status)).To(Succeed())
			Expect(status.PhaseStartedAt).ToNot(BeNil())
			Expect(status.PhaseStartedAt.Equal(started)).To(BeTrue())
		})

		Context("with users and a model allowlist", func() {
			var authDB *gorm.DB

			BeforeEach(func() {
				var err error
				authDB, err = auth.InitDB(":memory:")
				Expect(err).ToNot(HaveOccurred())
				sqlDB, err := authDB.DB()
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(sqlDB.Close)

				ctx := context.Background()
				job, claimed, err := registry.ClaimLoadJobOn(ctx, "big-model", "", "replica-a")
				Expect(err).ToNot(HaveOccurred())
				Expect(claimed).To(BeTrue())
				Expect(registry.UpdateLoadJob(ctx, job.Ref(), nodes.LoadJobUpdate{
					State: nodes.LoadJobStateStaging, NodeID: "n1", NodeName: "worker-1",
				})).To(Succeed())
			})

			getAs := func(user *auth.User, modelID string) *httptest.ResponseRecorder {
				e := echo.New()
				e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
					return func(c echo.Context) error { c.Set("auth_user", user); return next(c) }
				})
				e.GET("/api/models/:id/load-status", localai.ModelLoadStatusEndpoint(loader, nil, store(registry), func() *gorm.DB { return authDB }))
				req := httptest.NewRequest(http.MethodGet, "/api/models/"+modelID+"/load-status", nil)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				return rec
			}

			newUser := func(id string, models ...string) *auth.User {
				u := &auth.User{ID: id, Email: id + "@example.test", Role: auth.RoleUser, Status: auth.StatusActive}
				Expect(authDB.Create(u).Error).To(Succeed())
				Expect(auth.UpdateModelAllowlist(authDB, u.ID, auth.ModelAllowlist{Enabled: true, Models: models})).To(Succeed())
				return u
			}

			It("reports the load to a user allowed to use the model", func() {
				rec := getAs(newUser("allowed", "big-model"), "big-model")
				Expect(rec.Code).To(Equal(http.StatusOK))
			})

			// The inference path checks the allowlist against the requested
			// name, before alias resolution; load-status must agree with it.
			It("reports the target's load to a user allowed to use the alias", func() {
				rec := getAs(newUser("alias-allowed", "big-alias"), "big-alias")
				Expect(rec.Code).To(Equal(http.StatusOK))
			})

			It("hides the load behind an alias the user is not allowed to use", func() {
				rec := getAs(newUser("target-only", "big-model"), "big-alias")
				Expect(rec.Code).To(Equal(http.StatusNotFound))
				Expect(rec.Body.String()).ToNot(ContainSubstring("big-model"))
			})

			// The inference path checks the allowlist against the name as
			// sent, tag included.
			It("checks the allowlist against the name with its tag", func() {
				rec := getAs(newUser("untagged-only", "big-model"), "big-model:latest")
				Expect(rec.Code).To(Equal(http.StatusNotFound))
			})

			// As on the inference path: the allowlist names the chain, not
			// its targets.
			It("applies the allowlist to the chain name", func() {
				Expect(getAs(newUser("chain-allowed", "chain"), "chain").Code).To(Equal(http.StatusOK))
				rec := getAs(newUser("member-only", "big-model"), "chain")
				Expect(rec.Code).To(Equal(http.StatusNotFound))
				Expect(rec.Body.String()).ToNot(ContainSubstring("big-model"))
			})

			It("answers a user not allowed to use the model as for an unknown model", func() {
				rec := getAs(newUser("denied", "other-model"), "big-model")
				Expect(rec.Code).To(Equal(http.StatusNotFound))
				unknown := getAs(newUser("denied-too", "other-model"), "no-such-model")
				Expect(rec.Body.String()).To(Equal(strings.ReplaceAll(unknown.Body.String(), "no-such-model", "big-model")))
			})
		})

		It("reports the backend's load progress, and omits it when the backend reports none", func() {
			ctx := context.Background()
			job, claimed, err := registry.ClaimLoadJobOn(ctx, "spin-model", "", "replica-a")
			Expect(err).ToNot(HaveOccurred())
			Expect(claimed).To(BeTrue())
			Expect(registry.UpdateLoadJob(ctx, job.Ref(), nodes.LoadJobUpdate{
				State: nodes.LoadJobStateLoading, NodeID: "n1", NodeName: "worker-1",
			})).To(Succeed())

			rec := get(store(registry), "spin-model")
			var raw map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &raw)).To(Succeed())
			Expect(raw).ToNot(HaveKey("load_progress"))

			pct := 42.5
			Expect(registry.UpdateLoadJob(ctx, job.Ref(), nodes.LoadJobUpdate{
				State: nodes.LoadJobStateLoading, NodeID: "n1", NodeName: "worker-1", LoadProgress: &pct,
			})).To(Succeed())
			rec = get(store(registry), "spin-model")
			raw = map[string]any{}
			Expect(json.Unmarshal(rec.Body.Bytes(), &raw)).To(Succeed())
			Expect(raw).To(HaveKeyWithValue("load_progress", BeNumerically("~", 42.5, 0.001)))
		})
	})
})
