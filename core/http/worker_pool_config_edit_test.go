package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/nodes"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A single machine with a worker pool sends every request through the router
// of the pool, which compares the config revision of the request with the one
// in the registry of the pool. That holds with no worker joined too.
var _ = Describe("Model config changes on a single machine with a worker pool", func() {
	var (
		ctx            context.Context
		models, data   string
		backends, dyn  string
		app            *application.Application
		e              *echo.Echo
		originalConfig = "name: chat\nbackend: llama-cpp\ncontext_size: 4096\nparameters:\n  model: chat.gguf\n"
	)

	start := func() {
		GinkgoHelper()
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())
		// The auto mode is the default of the command.
		app, err = application.New(config.WithContext(ctx), config.WithSystemState(state),
			config.WithDataPath(data), config.WithDynamicConfigDir(dyn), config.WithAcceptWorkersAuto)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)
		e, err = API(app)
		Expect(err).ToNot(HaveOccurred())
	}

	call := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.RemoteAddr = "127.0.0.1:51234"
		req.Host = "127.0.0.1:8080"
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// route sends the revision of the next request of a chat to the router. No
	// worker is there to serve it, and that is the only error it may give.
	route := func() error {
		GinkgoHelper()
		revision, err := app.ModelConfigLoader().RevisionFor("chat", app.ApplicationConfig())
		Expect(err).ToNot(HaveOccurred())
		_, err = app.Workers().Router.Route(ctx, "chat", "chat.gguf", "llama-cpp", revision, &pb.ModelOptions{}, false)
		return err
	}

	contextSize := func() *int {
		cfg, ok := app.ModelConfigLoader().GetModelConfig("chat")
		Expect(ok).To(BeTrue())
		return cfg.ContextSize
	}

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		models, backends, dyn = GinkgoT().TempDir(), GinkgoT().TempDir(), GinkgoT().TempDir()
		data = filepath.Join(GinkgoT().TempDir(), "data")
		Expect(os.WriteFile(filepath.Join(models, "chat.yaml"), []byte(originalConfig), 0o600)).To(Succeed())
		start()

		// The routes are mounted before the pool exists. A join token builds it.
		Expect(app.Workers()).To(BeNil())
		rec := call(http.MethodPost, "/api/cluster/join-tokens", "application/json", `{"routes":["websocket"]}`)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		Expect(app.Workers()).ToNot(BeNil())
		Expect(route()).To(MatchError(nodes.ErrNoAvailableNodes), "precondition: the chat reached the router before the change")
	})

	DescribeTable("the next request of a chat is not stale",
		func(method, path, contentType, body string, wantContext int) {
			rec := call(method, path, contentType, body)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

			chat := call(http.MethodPost, "/v1/chat/completions", "application/json",
				`{"model":"chat","messages":[{"role":"user","content":"hello"}]}`)
			Expect(chat.Body.String()).ToNot(ContainSubstring("stale model config revision"))
			Expect(route()).To(MatchError(nodes.ErrNoAvailableNodes))
			Expect(contextSize()).To(HaveValue(Equal(wantContext)))
		},
		Entry("after a save in the YAML tab of the editor", http.MethodPost, "/models/edit/chat", "application/x-yaml",
			"name: chat\nbackend: llama-cpp\ncontext_size: 8192\nparameters:\n  model: chat.gguf\n", 8192),
		Entry("after a save in the YAML tab that pins the model", http.MethodPost, "/models/edit/chat", "application/x-yaml",
			"name: chat\nbackend: llama-cpp\ncontext_size: 4096\npinned: true\nparameters:\n  model: chat.gguf\n", 4096),
		Entry("after a save in the interactive tab, which is the API patch", http.MethodPatch, "/api/models/config-json/chat", "application/json",
			`{"context_size":8192}`, 8192),
	)

	It("recovers at the next start when an earlier version left the old revision in the registry", func() {
		// The state that an edit left before the edit published its revision:
		// the new config on disk, the old revision in workers.db.
		Expect(app.Shutdown()).To(Succeed())
		Expect(os.WriteFile(filepath.Join(models, "chat.yaml"), []byte(strings.Replace(originalConfig, "4096", "8192", 1)), 0o600)).To(Succeed())

		start()
		Expect(app.Workers()).ToNot(BeNil(), "the pool of the earlier run is built at start")
		Expect(route()).To(MatchError(nodes.ErrNoAvailableNodes))
	})
})
