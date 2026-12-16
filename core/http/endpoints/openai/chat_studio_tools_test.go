package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The turns of studio go through the real chat route with the real studio model
// client. On a model with mcp.auto the route must add nothing of its own: the
// tools of a turn are the ones studio chose. This studio service has no MCP
// tools of its own, so any contact with the fixture comes from the route.
var _ = Describe("ChatEndpoint for the turns of studio", func() {
	const owner = "alice"

	type rig struct {
		svc   *studio.Service
		model string
		calls atomic.Int32
		mu    sync.Mutex
		tools []string
	}
	newRig := func(fx *mcpAutoFixture) *rig {
		r := &rig{model: "studio-tools-" + uuid.NewString()}
		DeferCleanup(func() { mcpTools.CloseMCPSessions(r.model) })
		cfg := &config.ModelConfig{Name: r.model}
		cfg.MCP.Servers = `{"mcpServers": {"fixture": {"url": "` + fx.url + `"}}}`
		cfg.MCP.Auto = true
		cfg.Compression.Enabled = true
		route := ChatEndpoint(nil, nil, nil, &config.ApplicationConfig{}, nil, nil, nil, stopCompressor{})

		p := provider.New()
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			raw, _ := io.ReadAll(req.Body)
			input := &schema.OpenAIRequest{}
			if err := json.Unmarshal(raw, input); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			input.Model = r.model
			c := echo.New().NewContext(req, httptest.NewRecorder())
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
			// The compressor stops the route after the tools were added.
			_ = route(c)
			r.mu.Lock()
			for _, t := range input.Tools {
				r.tools = append(r.tools, t.Function.Name)
			}
			r.mu.Unlock()
			r.calls.Add(1)
			http.Error(w, "stopped after the tools", http.StatusBadRequest)
		}))
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ag, err := agents.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		r.svc, err = studio.New(studio.Deps{Store: st, Agents: ag, Provider: p, StateDir: GinkgoT().TempDir()})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = r.svc.Close(context.Background()) })
		return r
	}
	check := func(fx *mcpAutoFixture, r *rig) {
		r.mu.Lock()
		defer r.mu.Unlock()
		Expect(r.tools).NotTo(ContainElement("lookup"))
		Expect(fx.requests.Load()).To(BeZero(), "the route may contact no MCP server")
	}

	It("adds no server tool to a person's chat", func() {
		fx := newMCPAutoFixture()
		r := newRig(fx)
		rec, err := r.svc.CreateAs(context.Background(), owner, studio.CreateInput{Model: r.model}, studio.Origin{})
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.Send(context.Background(), owner, rec.ID, "hello")
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool {
			t, err := r.svc.Turn(context.Background(), owner, rec.ID)
			Expect(err).NotTo(HaveOccurred())
			return !t.Running && !t.WillResume && t.Last != ""
		}, 30*time.Second, 50*time.Millisecond).Should(BeTrue())
		Expect(r.calls.Load()).To(BeNumerically(">", 0))
		check(fx, r)
	})

	It("adds no server tool to a trigger run", func() {
		fx := newMCPAutoFixture()
		r := newRig(fx)
		ts, err := triggers.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		var now atomic.Int64
		now.Store(time.Date(2026, 10, 27, 7, 0, 0, 0, time.UTC).Unix())
		host, err := studio.NewTriggers(r.svc, studio.TriggerOptions{Store: ts, Tick: time.Hour,
			Clock: func() time.Time { return time.Unix(now.Load(), 0).UTC() }})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetTriggers(host)
		DeferCleanup(host.Close)
		tr, err := host.CreateTrigger(context.Background(), owner, studio.TriggerInput{
			Name: "Nightly", Kind: triggers.KindSchedule, Schedule: "daily 08:00", TZ: "UTC",
			Prompt: "Review.", Model: r.model, Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		now.Add(int64((61 * time.Minute).Seconds()))
		Expect(host.Pass(context.Background())).To(Succeed())
		Eventually(func() bool {
			runs, err := host.TriggerRuns(context.Background(), owner, tr.ID, 1)
			Expect(err).NotTo(HaveOccurred())
			return len(runs) == 1 && runs[0].Status.Final()
		}, 30*time.Second, 50*time.Millisecond).Should(BeTrue())
		Expect(r.calls.Load()).To(BeNumerically(">", 0))
		check(fx, r)
	})
})
