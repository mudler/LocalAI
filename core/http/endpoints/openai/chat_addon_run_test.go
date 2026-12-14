package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The turns of an agent run that an add-on started go through the real chat
// route with the real studio model client. On a model with mcp.auto the route
// would add the model's MCP servers behind the tools the person allowed; it
// must not contact them at all, for an add-on run as for any studio chat.
var _ = Describe("ChatEndpoint for the turns of an add-on's agent run", func() {
	const owner = "alice"
	const dlg = "dlg_aaaaaaaaaaaaaaaaaaaa"

	type rig struct {
		svc      *studio.Service
		agentID  string
		calls    atomic.Int32
		toolsOff atomic.Int32
	}
	newRig := func(fx *mcpAutoFixture) *rig {
		r := &rig{}
		modelName := "addon-run-" + uuid.NewString()
		DeferCleanup(func() { mcpTools.CloseMCPSessions(modelName) })
		cfg := &config.ModelConfig{Name: modelName}
		cfg.MCP.Servers = `{"mcpServers": {"fixture": {"url": "` + fx.url + `"}}}`
		cfg.MCP.Auto = true
		cfg.Compression.Enabled = true
		route := ChatEndpoint(nil, nil, nil, &config.ApplicationConfig{}, nil, nil, nil, stopCompressor{})

		p := provider.New()
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			r.calls.Add(1)
			if auth.ServerToolsOff(req.Context()) {
				r.toolsOff.Add(1)
			}
			raw, _ := io.ReadAll(req.Body)
			input := &schema.OpenAIRequest{}
			if err := json.Unmarshal(raw, input); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			input.Model = modelName
			c := echo.New().NewContext(req, httptest.NewRecorder())
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
			// The fixture stops the route after the tools were added: the
			// turn fails, which is fine, only the MCP contacts count.
			_ = route(c)
			http.Error(w, "stopped after the tools", http.StatusBadRequest)
		}))
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ag, err := agents.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		r.svc, err = studio.New(studio.Deps{Store: st, Agents: ag, Provider: p, StateDir: GinkgoT().TempDir(),
			AddonRunPolicy: func(_ context.Context, o, id, _ string) (studio.AddonRunPolicy, bool, error) {
				if o != owner || id != dlg {
					return studio.AddonRunPolicy{}, false, nil
				}
				return studio.AddonRunPolicy{AddonID: "notes", AgentID: r.agentID}, true, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = r.svc.Close(context.Background()) })
		saved, err := r.svc.SaveAgent(context.Background(), owner, agents.Agent{Name: "Researcher", Model: modelName})
		Expect(err).NotTo(HaveOccurred())
		r.agentID = saved.ID
		return r
	}
	ended := func(r *rig, id string) {
		Eventually(func() bool {
			t, err := r.svc.Turn(context.Background(), owner, id)
			Expect(err).NotTo(HaveOccurred())
			return !t.Running && !t.WillResume && t.Last != ""
		}, 30*time.Second, 50*time.Millisecond).Should(BeTrue())
	}

	It("contacts no MCP server of an mcp.auto model in any request of the run", func() {
		fx := newMCPAutoFixture()
		r := newRig(fx)
		id, err := r.svc.StartAddonRun(context.Background(), owner, studio.AddonRunInput{Delegation: dlg, AddonID: "notes", AgentID: r.agentID, Input: "hello"})
		Expect(err).NotTo(HaveOccurred())
		ended(r, id)
		Expect(r.calls.Load()).To(BeNumerically(">", 0), "the run called the model")
		Expect(r.toolsOff.Load()).To(Equal(r.calls.Load()), "every request of the run is a plain model call")
		Expect(fx.requests.Load()).To(BeZero(), "no MCP server may be contacted")
	})

	It("contacts no MCP server for a chat of the person on the same model either", func() {
		fx := newMCPAutoFixture()
		r := newRig(fx)
		rec, err := r.svc.CreateAs(context.Background(), owner, studio.CreateInput{AgentID: r.agentID}, studio.Origin{})
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.Send(context.Background(), owner, rec.ID, "hello")
		Expect(err).NotTo(HaveOccurred())
		ended(r, rec.ID)
		Expect(r.calls.Load()).To(BeNumerically(">", 0))
		Expect(r.toolsOff.Load()).To(Equal(r.calls.Load()))
		Expect(fx.requests.Load()).To(BeZero())
	})
})
