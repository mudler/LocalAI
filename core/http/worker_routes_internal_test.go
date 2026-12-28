package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The routes of the workers of an instance that runs the worker pool in auto
// mode: mounted at start, the pool built at the first call that needs it.
var _ = Describe("Worker routes in auto mode", func() {
	var (
		app  *application.Application
		e    *echo.Echo
		data string
	)

	dbFile := func() string { return filepath.Join(data, "workers.db") }
	secretFile := func() string { return filepath.Join(data, "worker-pool-secret") }

	// request is a call made on the machine of the server.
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
	remote := func(r *http.Request) { r.RemoteAddr = "192.168.1.20:40000" }

	BeforeEach(func() {
		dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		data = filepath.Join(dir, "data")
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0o750)).To(Succeed())
		Expect(os.Mkdir(backends, 0o750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		app, err = application.New(config.WithContext(ctx), config.WithSystemState(state),
			config.WithDataPath(data), config.WithAcceptWorkersAuto)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })
		Expect(app.Workers()).To(BeNil())

		e = echo.New()
		registerLazyWorkerRoutes(e, app, auth.NoopMiddleware(), nil)
	})

	It("answers the reads of the UI with no pool and makes no file", func() {
		list := request(http.MethodGet, "/api/nodes", "", nil)
		Expect(list.Code).To(Equal(http.StatusOK), list.Body.String())
		var nodes []map[string]any
		Expect(json.Unmarshal(list.Body.Bytes(), &nodes)).To(Succeed())
		Expect(nodes).To(BeEmpty())

		for _, path := range []string{"/api/nodes/summary", "/api/nodes/models", "/api/nodes/scheduling"} {
			Expect(request(http.MethodGet, path, "", nil).Code).To(Equal(http.StatusOK), path)
		}
		Expect(request(http.MethodGet, "/api/nodes/unknown", "", nil).Code).To(Equal(http.StatusNotFound))
		// The join scripts answer for a token, and no token exists.
		Expect(request(http.MethodGet, "/join.sh?t=ljt_x", "", nil).Code).To(Equal(http.StatusNotFound))
		// A pool has no cluster settings.
		Expect(request(http.MethodGet, "/api/cluster/settings", "", nil).Code).To(Equal(http.StatusServiceUnavailable))

		Expect(app.Workers()).To(BeNil())
		Expect(dbFile()).ToNot(BeAnExistingFile())
		Expect(secretFile()).ToNot(BeAnExistingFile())
	})

	It("builds the pool at the first join token, and the token works", func() {
		rec := request(http.MethodPost, "/api/cluster/join-tokens", `{"routes":["websocket"]}`, nil)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		Expect(app.Workers()).ToNot(BeNil())
		Expect(dbFile()).To(BeAnExistingFile())
		Expect(secretFile()).To(BeAnExistingFile())

		list := request(http.MethodGet, "/api/cluster/join-tokens", "", nil)
		Expect(list.Code).To(Equal(http.StatusOK), list.Body.String())
		var rows []map[string]any
		Expect(json.Unmarshal(list.Body.Bytes(), &rows)).To(Succeed())
		Expect(rows).To(HaveLen(1))

		// From here the list of workers is the real one, and the join script
		// of the token is served by the pool.
		Expect(request(http.MethodGet, "/api/nodes", "", nil).Code).To(Equal(http.StatusOK))
		var minted struct {
			Token string `json:"token"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &minted)).To(Succeed())
		script := request(http.MethodGet, "/join.sh?t="+minted.Token, "", nil)
		Expect(script.Code).To(Equal(http.StatusOK), script.Body.String())
	})

	It("keeps the rule that a join token is made on the machine of the server, and builds nothing for a refused call", func() {
		rec := request(http.MethodPost, "/api/cluster/join-tokens", `{"routes":["websocket"]}`, remote)
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		rec = request(http.MethodPost, "/api/nodes/some-id/approve", "", remote)
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(app.Workers()).To(BeNil())
		Expect(dbFile()).ToNot(BeAnExistingFile())

		// The rule holds once the pool exists.
		Expect(request(http.MethodPost, "/api/cluster/join-tokens", `{"routes":["websocket"]}`, nil).Code).To(Equal(http.StatusCreated))
		rec = request(http.MethodPost, "/api/cluster/join-tokens", `{"routes":["websocket"]}`, remote)
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
	})

	It("builds the pool when a worker connects", func() {
		rec := request(http.MethodGet, tunnel.ConnectPath, "", nil)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized), rec.Body.String())
		Expect(app.Workers()).ToNot(BeNil())
		Expect(dbFile()).To(BeAnExistingFile())
	})

	It("builds the pool when a worker registers", func() {
		rec := request(http.MethodPost, "/api/node/register", `{"name":"w1"}`, remote)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized), rec.Body.String())
		Expect(app.Workers()).ToNot(BeNil())
	})

	It("builds one pool when the first calls come together", func() {
		const callers = 12
		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			codes = make([]int, callers)
		)
		for i := range callers {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				<-start
				codes[i] = request(http.MethodPost, "/api/cluster/join-tokens", `{"routes":["websocket"]}`, nil).Code
			}()
		}
		close(start)
		wg.Wait()
		for _, code := range codes {
			Expect(code).To(Equal(http.StatusCreated))
		}
		list := request(http.MethodGet, "/api/cluster/join-tokens", "", nil)
		var rows []map[string]any
		Expect(json.Unmarshal(list.Body.Bytes(), &rows)).To(Succeed())
		// Every token is in the one registry: two pools would have split them.
		Expect(rows).To(HaveLen(callers))
	})
})
