package studio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The add-on of these tests is the made-up one of addons/internal/eventdemo,
// read from its manifest only. The host has no code for it: every start,
// field, label and setup item below comes from the manifest. When these pass,
// a new add-on with events needs no host change.
func demoSource() studiosvc.CatalogSource {
	raw, err := os.ReadFile("../../../../addons/internal/eventdemo/manifest.json")
	Expect(err).NotTo(HaveOccurred())
	m, err := contract.ParseManifest(raw)
	Expect(err).NotTo(HaveOccurred())
	title := contract.Localized{ByLanguage: map[string]string{"en": "Demo", "it": "Prova"}}
	return studiosvc.CatalogSource{ID: m.ID, Title: title, Events: m.Capabilities.Events, Tools: m.Capabilities.ToolDefinitions}
}

var _ = Describe("automations catalog API", func() {
	ctx := context.Background()
	const alice = "alice"

	type rig struct {
		svc       *studiosvc.Service
		e         *echo.Echo
		described []contract.EventsRequest
	}
	newRig := func(withTriggers bool, describe func(context.Context, string, contract.EventsRequest) (contract.EventsResponse, error)) *rig {
		deps := studiosvc.Deps{Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: studiotest.NewGateHarness()}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		deps.Store = st
		ag, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		deps.Agents = ag
		svc, err := studiosvc.New(deps)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(ctx) })
		r := &rig{svc: svc, e: echo.New()}
		if withTriggers {
			ts, err := triggers.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			host, err := studiosvc.NewTriggers(svc, studiosvc.TriggerOptions{Store: ts,
				Catalog: func(context.Context) ([]studiosvc.CatalogSource, error) {
					return []studiosvc.CatalogSource{demoSource()}, nil
				},
				Describe: func(ctx context.Context, addon string, req contract.EventsRequest) (contract.EventsResponse, error) {
					r.described = append(r.described, req)
					return describe(ctx, addon, req)
				}})
			Expect(err).NotTo(HaveOccurred())
			svc.SetTriggers(host)
		}
		h := New(svc, nil)
		r.e.GET("/api/chats/automations/catalog", h.AutomationCatalog)
		r.e.POST("/api/chats/automations/catalog/describe", h.DescribeAutomationEvent)
		return r
	}
	do := func(r *rig, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c := r.e.NewContext(req, w)
		c.Set("auth_user", &auth.User{ID: alice, Role: auth.RoleUser})
		r.e.Router().Find(method, strings.SplitN(path, "?", 2)[0], c)
		Expect(c.Handler()(c)).To(Succeed())
		return w
	}
	catalog := func(r *rig, lang string) schema.ChatsAutomationCatalog {
		w := do(r, http.MethodGet, "/api/chats/automations/catalog?lang="+lang, "")
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var out schema.ChatsAutomationCatalog
		Expect(json.Unmarshal(w.Body.Bytes(), &out)).To(Succeed())
		return out
	}
	start := func(cat schema.ChatsAutomationCatalog, typ string) schema.ChatsCatalogStart {
		for _, s := range cat.Starts {
			if s.Type == typ {
				return s
			}
		}
		Fail("no start " + typ)
		return schema.ChatsCatalogStart{}
	}
	pingType := func() string { return demoSource().Events[1].Type }
	taskType := func() string { return demoSource().Events[0].Type }

	It("lists the built-in starts and every declared event with its typed fields, labels and setup", func() {
		r := newRig(true, nil)
		cat := catalog(r, "it")
		Expect(cat.Starts[0].Kind).To(Equal("schedule"))
		Expect(cat.Starts[1].Kind).To(Equal("webhook"))
		Expect(cat.Starts[2].Kind).To(Equal("file"))
		Expect(cat.Limits.MaxRetries).To(Equal(engine.MaxRetries), "the editor offers the retries the server accepts")
		Expect(cat.Limits.EachCap).To(Equal(engine.EachCap))

		task := start(cat, taskType())
		Expect(task.Kind).To(Equal("event"))
		Expect(task.Addon).To(Equal(demoSource().ID))
		Expect(task.AddonTitle).To(Equal("Prova"))
		Expect(task.Label).To(Equal("Si aggiunge un compito"))
		Expect(task.Detect).To(Equal(contract.DetectEmit))
		Expect(task.Watchable).To(BeTrue())
		types := map[string]string{}
		for _, f := range task.Fields {
			types[f.Path] = f.Type + "/" + f.Items
		}
		Expect(types).To(HaveKeyWithValue("task.title", "text/"))
		Expect(types).To(HaveKeyWithValue("task.points", "number/"))
		Expect(types).To(HaveKeyWithValue("task.done", "yesno/"))
		Expect(types).To(HaveKeyWithValue("task.due", "time/"))
		Expect(types).To(HaveKeyWithValue("task.tags", "list/text"))
		Expect(types).To(HaveKeyWithValue("task.people", "list/record"))
		people := task.Fields[len(task.Fields)-1]
		Expect(people.Fields).To(HaveLen(2))
		Expect(people.Fields[0].Label).To(Equal("Nome"))
		Expect(string(people.Example)).To(MatchJSON(`[{"name":"Sam","email":"sam@example.com"}]`))

		ping := start(cat, pingType())
		Expect(ping.Lifecycle).To(Equal(contract.EventOccurred))
		Expect(ping.Watchable).To(BeFalse())
		Expect(ping.Detect).To(Equal(contract.DetectWatch))
		Expect(ping.MinIntervalSeconds).To(Equal(60))
		Expect(ping.Describes).To(BeTrue())
		Expect(ping.Icon).To(Equal("bell"))
		Expect(ping.Setup).To(HaveLen(2))
		Expect(ping.Setup[0].From).To(Equal(contract.SetupFromDescribe))
		Expect(ping.Setup[1].Choices[1].Label).To(Equal("Solo urgenti"))
	})

	It("lists the add-on's tools with their inputs in schema order, and the owner's agents", func() {
		r := newRig(true, nil)
		_, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Helper", Instructions: "Help.", Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
		cat := catalog(r, "en")
		Expect(cat.Actions).To(HaveLen(1))
		a := cat.Actions[0]
		Expect(a.Kind).To(Equal("action"))
		Expect(a.AddonTitle).To(Equal("Demo"))
		Expect(a.Inputs).To(HaveLen(2))
		Expect(a.Inputs[0]).To(MatchFields(IgnoreExtras, Fields{"Path": Equal("title"), "Type": Equal("text"), "Required": BeTrue()}))
		Expect(a.Inputs[1]).To(MatchFields(IgnoreExtras, Fields{"Path": Equal("points"), "Type": Equal("number"), "Required": BeFalse()}))
		Expect(a.Effects).To(Equal([]string{"changes"}), "what the tool declares it does")
		Expect(a.Idempotent).To(BeTrue())
		Expect(a.Output).To(HaveLen(2))
		Expect(a.Output[0]).To(MatchFields(IgnoreExtras, Fields{"Path": Equal("task.id"), "Type": Equal("text"), "Label": Equal("Task")}))
		Expect(cat.Agents).To(HaveLen(1))
		Expect(cat.Agents[0].Name).To(Equal("Helper"))
		Expect(cat.Agents[0].Gives).To(Equal([]schema.ChatsCatalogField{{Path: "answer", Type: "text"}}))
		Expect(cat.Agents[0].Addons).To(Equal([]string{"office"}), "the add-ons whose tools it may use")
	})

	It("asks the add-on to describe an event, with the person's setup only, and localizes the answer", func() {
		r := newRig(true, func(context.Context, string, contract.EventsRequest) (contract.EventsResponse, error) {
			l := contract.Localized{ByLanguage: map[string]string{"en": "General", "it": "Generale"}}
			return contract.EventsResponse{Fields: []contract.EventField{{Path: "ping.mood", Type: contract.FieldText, Label: l}},
				Choices: map[string][]contract.EventChoice{"channel": {{ID: "general", Label: l}}}}, nil
		})
		body := `{"addon":"` + demoSource().ID + `","type":"` + pingType() + `","setup":{"importance":"urgent"}}`
		w := do(r, http.MethodPost, "/api/chats/automations/catalog/describe?lang=it", body)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var out schema.ChatsEventDescribe
		Expect(json.Unmarshal(w.Body.Bytes(), &out)).To(Succeed())
		Expect(out.Fields[0].Label).To(Equal("Generale"))
		Expect(out.Choices["channel"][0].ID).To(Equal("general"))
		Expect(r.described).To(HaveLen(1))
		Expect(r.described[0]).To(Equal(contract.EventsRequest{Op: contract.EventsDescribeOp, Type: pingType(), Setup: map[string]string{"importance": "urgent"}, Language: "it"}))
	})

	It("refuses to describe what the add-on does not declare, and hides why an add-on failed", func() {
		r := newRig(true, func(context.Context, string, contract.EventsRequest) (contract.EventsResponse, error) {
			return contract.EventsResponse{}, errors.New("secret internal detail")
		})
		id := demoSource().ID
		for _, body := range []string{
			`{"addon":"nope","type":"` + pingType() + `"}`,
			`{"addon":"` + id + `","type":"` + id + `.other.thing"}`,
			`{"addon":"` + id + `","type":"` + taskType() + `"}`,
			`{"addon":"` + id + `","type":"` + pingType() + `","setup":{"unknown":"x"}}`,
			`{"addon":"` + id + `"}`,
		} {
			Expect(do(r, http.MethodPost, "/api/chats/automations/catalog/describe", body).Code).To(Equal(http.StatusBadRequest), body)
		}
		Expect(r.described).To(BeEmpty())
		w := do(r, http.MethodPost, "/api/chats/automations/catalog/describe", `{"addon":"`+id+`","type":"`+pingType()+`"}`)
		Expect(w.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(w.Body.String()).NotTo(ContainSubstring("secret internal detail"))
	})

	It("answers 409 when triggers are off", func() {
		r := newRig(false, nil)
		Expect(do(r, http.MethodGet, "/api/chats/automations/catalog", "").Code).To(Equal(http.StatusConflict))
		Expect(do(r, http.MethodPost, "/api/chats/automations/catalog/describe", `{}`).Code).To(Equal(http.StatusConflict))
	})
})
