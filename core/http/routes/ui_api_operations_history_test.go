package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/system"
)

// The Changes page reads finished operations from /api/operations/history.
// The live /api/operations payload must stay exactly as it was: it is polled
// once a second by every open tab.
var _ = Describe("/api/operations/history", func() {
	noopMw := func(next echo.HandlerFunc) echo.HandlerFunc { return next }

	var (
		e       *echo.Echo
		svc     *galleryop.GalleryService
		opcache *galleryop.OpCache
		appCfg  *config.ApplicationConfig
		tmpDir  string
	)

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "ops-history-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			Expect(os.RemoveAll(tmpDir)).To(Succeed())
		})

		// /api/operations resolves a live op's name against the backend gallery,
		// which dereferences SystemState. A bare config would panic there.
		appCfg = &config.ApplicationConfig{
			SystemState: system.NewCapabilityState("default",
				system.WithBackendPath(tmpDir), system.WithBackendSystemPath(tmpDir), system.WithModelPath(filepath.Join(tmpDir, "models"))),
		}
		svc = galleryop.NewGalleryService(appCfg, nil)
		opcache = galleryop.NewOpCache(svc)
		e = echo.New()
		routes.RegisterUIAPIRoutes(e, nil, nil, appCfg, svc, opcache, &application.Application{}, noopMw)
	})

	finish := func(key, jobID string) {
		opcache.Set(key, jobID)
		svc.UpdateStatus(jobID, &galleryop.OpStatus{Processed: true, Progress: 100, Message: "completed"})
		opcache.DeleteUUID(jobID)
	}

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	It("returns an empty list before anything has run", func() {
		rec := get("/api/operations/history")
		Expect(rec.Code).To(Equal(http.StatusOK))

		var envelope struct {
			Operations []galleryop.OpRecord `json:"operations"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &envelope)).To(Succeed())
		Expect(envelope.Operations).To(BeEmpty())
	})

	It("returns finished operations newest first", func() {
		finish("model-one", "job-1")
		finish("model-two", "job-2")

		rec := get("/api/operations/history")
		Expect(rec.Code).To(Equal(http.StatusOK))

		var envelope struct {
			Operations []galleryop.OpRecord `json:"operations"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &envelope)).To(Succeed())
		Expect(envelope.Operations).To(HaveLen(2))
		Expect(envelope.Operations[0].Name).To(Equal("model-two"))
		Expect(envelope.Operations[0].Outcome).To(Equal("completed"))
	})

	It("empties the record on DELETE", func() {
		finish("model-one", "job-1")

		req := httptest.NewRequest(http.MethodDelete, "/api/operations/history", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))

		Expect(opcache.History()).To(BeEmpty())
	})

	// Answering 200 on a clear that did not happen makes the record vanish from
	// the page and come straight back on the next fetch, with nothing said
	// about why.
	It("reports a failed clear as a 500 rather than claiming success", func() {
		db := operationsDB()
		store, err := distributed.NewGalleryStore(db)
		Expect(err).ToNot(HaveOccurred())
		opcache.SetGalleryStore(store)
		finish("model-one", "job-1")

		// What a database outage looks like from the handler's side.
		Expect(db.Migrator().DropTable(&distributed.GalleryOperationRecord{})).To(Succeed())

		req := httptest.NewRequest(http.MethodDelete, "/api/operations/history", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))

		var body map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body).To(HaveKey("error"))
		Expect(body).ToNot(HaveKey("success"))
	})

	It("leaves the live operations payload unchanged", func() {
		// Regression guard: the 1s poll must not grow a history key.
		opcache.Set("model-live", "job-live")
		svc.UpdateStatus("job-live", &galleryop.OpStatus{Progress: 42, Cancellable: true})

		rec := get("/api/operations")
		Expect(rec.Code).To(Equal(http.StatusOK))

		var envelope map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &envelope)).To(Succeed())
		Expect(envelope).To(HaveLen(1))
		Expect(envelope).To(HaveKey("operations"))
	})

	Describe("with a change log", func() {
		post := func(path string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
			return rec
		}
		type operations struct {
			Operations []struct {
				JobID    string `json:"jobID"`
				Pausable bool   `json:"pausable"`
			} `json:"operations"`
			Paused []galleryop.PausedOperation `json:"paused"`
		}
		list := func() operations {
			GinkgoHelper()
			var o operations
			Expect(json.Unmarshal(get("/api/operations").Body.Bytes(), &o)).To(Succeed())
			return o
		}

		BeforeEach(func() {
			store, err := distributed.NewChangeLogStore(operationsDB())
			Expect(err).NotTo(HaveOccurred())
			svc.SetChangeLog(store)
			// An install by name needs a gallery that lists the model.
			index := filepath.Join(tmpDir, "models", "index.yaml")
			Expect(os.MkdirAll(filepath.Dir(index), 0o750)).To(Succeed())
			Expect(os.WriteFile(index, []byte("- name: qwen\n"), 0o600)).To(Succeed())
			appCfg.Galleries = []config.Gallery{{Name: "g", URL: "file://" + index}}
			// Nothing reads the queue: the install waits.
			rec := post("/api/models/install/g@qwen")
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		})

		It("keeps a paused install listed until it is resumed under a new job", func() {
			job := list().Operations[0].JobID
			Expect(list().Operations[0].Pausable).To(BeTrue())
			Expect(post("/api/operations/" + job + "/pause").Code).To(Equal(http.StatusOK))
			Expect(list().Operations).To(BeEmpty())
			Expect(list().Paused).To(HaveLen(1))
			Expect(list().Paused[0].Name).To(Equal("qwen"))

			rec := post("/api/operations/" + job + "/resume")
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(list().Paused).To(BeEmpty())
			Expect(list().Operations).To(HaveLen(1))
			Expect(list().Operations[0].JobID).NotTo(Equal(job))
			Expect(post("/api/operations/" + job + "/resume").Code).To(Equal(http.StatusConflict))
		})

		It("cancels a paused install and records who asked for it", func() {
			job := list().Operations[0].JobID
			Expect(post("/api/operations/" + job + "/pause").Code).To(Equal(http.StatusOK))
			Expect(post("/api/operations/" + job + "/cancel").Code).To(Equal(http.StatusOK))
			Expect(list().Paused).To(BeEmpty())
			recs := opcache.History()
			Expect(recs).To(HaveLen(1))
			Expect(recs[0].Outcome).To(Equal("cancelled"))
			Expect(recs[0].Source).To(Equal(galleryop.SourcePerson))
			Expect(recs[0].UserID).To(BeEmpty(), "this server has no accounts")
		})

		It("refuses to pause a removal", func() {
			svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "gone", GalleryElementName: "m", Delete: true})
			rec := post("/api/operations/gone/pause")
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
			Expect(rec.Body.String()).To(ContainSubstring("only the download of a model can be paused"))
		})
	})
})
