package studio

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// AutomationCatalog lists what an automation can be built from.
// @Summary List what an automation can be built from.
// @Description The starts (on a schedule, a webhook call, a file, and the events of every installed add-on with their typed fields, setup and labels), the tools of the add-ons a step may call with their inputs, and your agents with what they take and give. The screens that build automations render from this list alone. lang (or Accept-Language) chooses the language of the labels.
// @Tags chats
// @Param lang query string false "language of the labels"
// @Success 200 {object} schema.ChatsAutomationCatalog "The catalog"
// @Failure 409 {object} schema.ErrorResponse "Triggers are off on this server"
// @Router /api/chats/automations/catalog [get]
func (h *Handlers) AutomationCatalog(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	cat, err := host.AutomationCatalog(c.Request().Context(), userID(c))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, catalogOut(cat, requestLanguage(c)))
}

// DescribeAutomationEvent asks an add-on for the dynamic fields and the setup
// values of one of its events.
// @Summary Ask an add-on for the fields and choices of one of its events.
// @Description For an event whose catalog entry says describes: the fields you defined in the add-on (such as the columns of a table) and the values of its setup choices (such as folders). setup holds the choices made so far. lang (or Accept-Language) chooses the language of the labels.
// @Tags chats
// @Param lang query string false "language of the labels"
// @Param request body schema.ChatsEventDescribeRequest true "the event and the choices made so far"
// @Success 200 {object} schema.ChatsEventDescribe "The fields and the choices"
// @Failure 400 {object} schema.ErrorResponse "No such add-on or event, or nothing to describe"
// @Failure 409 {object} schema.ErrorResponse "The event needs a connection that works, or triggers are off"
// @Failure 503 {object} schema.ErrorResponse "The add-on did not answer"
// @Router /api/chats/automations/catalog/describe [post]
func (h *Handlers) DescribeAutomationEvent(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsEventDescribeRequest
	if err := c.Bind(&req); err != nil || req.Addon == "" || req.Type == "" {
		return failTrigger(c, studiosvc.ErrBadTrigger)
	}
	lang := requestLanguage(c)
	r, err := host.DescribeEvent(c.Request().Context(), userID(c), req.Addon, req.Type, req.Setup, lang)
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsEventDescribe{Fields: fieldsOut(r.Fields, lang)}
	if len(r.Choices) > 0 {
		out.Choices = map[string][]schema.ChatsCatalogChoice{}
		for name, cs := range r.Choices {
			out.Choices[name] = choicesOut(cs, lang)
		}
	}
	return c.JSON(http.StatusOK, out)
}

// The built-in starts. Each delivers one JSON object; these are its fields.
// A webhook's fields are the person's own, set on the start.
var builtinStarts = []schema.ChatsCatalogStart{
	{Kind: string(triggers.KindSchedule), Builtin: true, Fields: []schema.ChatsCatalogField{{Path: "time", Type: contract.FieldTime}, {Path: "schedule", Type: contract.FieldText}}},
	{Kind: "webhook", Builtin: true, Fields: []schema.ChatsCatalogField{}},
	{Kind: string(triggers.KindFile), Builtin: true, Fields: []schema.ChatsCatalogField{{Path: "path", Type: contract.FieldText}, {Path: "name", Type: contract.FieldText},
		{Path: "size", Type: contract.FieldNumber}, {Path: "modified", Type: contract.FieldTime}}},
}

// catalogOut turns the catalog into its answer in the language lang. Every
// add-on entry is read from the add-on's declarations; none is named here.
func catalogOut(cat studiosvc.AutomationCatalog, lang string) schema.ChatsAutomationCatalog {
	out := schema.ChatsAutomationCatalog{Starts: slices.Clone(builtinStarts), Actions: []schema.ChatsCatalogAction{}, Agents: []schema.ChatsCatalogAgent{},
		Limits: schema.ChatsAutomationLimits{MaxRetries: engine.MaxRetries, EachCap: engine.EachCap}}
	for _, s := range cat.Sources {
		title := s.Title.For(lang)
		for _, d := range s.Events {
			out.Starts = append(out.Starts, schema.ChatsCatalogStart{Kind: "event", Addon: s.ID, AddonTitle: title, Type: d.Type, Lifecycle: d.Lifecycle,
				Label: d.Label.For(lang), Icon: d.Icon, Detect: d.Detection(), Watchable: d.Watchable(), FieldsVersion: d.FieldsVersion,
				MinIntervalSeconds: d.MinIntervalSeconds, Describes: d.Describes(), Fields: fieldsOut(contract.EffectiveFields(d), lang), Setup: setupOut(d.Setup, lang)})
		}
		for _, t := range s.Tools {
			out.Actions = append(out.Actions, schema.ChatsCatalogAction{Addon: s.ID, AddonTitle: title, Name: t.Name, Description: t.Description,
				Kind: t.Kind, Approval: t.Approval, Inputs: schemaFields(t.InputSchema, 1),
				Effects: slices.Clone(t.Effects), Idempotent: t.Idempotent, Output: outputFields(t.Output, lang)})
		}
	}
	for _, a := range cat.Agents {
		out.Agents = append(out.Agents, catalogAgent(a, lang))
	}
	return out
}

// catalogAgent is an agent with what it takes and gives. An agent that
// declares no outputs gives its answer as text.
func catalogAgent(a agents.Agent, lang string) schema.ChatsCatalogAgent {
	gives := portFields(a.Outputs, lang)
	if len(gives) == 0 {
		gives = []schema.ChatsCatalogField{{Path: "answer", Type: contract.FieldText}}
	}
	addons := slices.Clone(a.Addons)
	if addons == nil {
		addons = []string{}
	}
	return schema.ChatsCatalogAgent{ID: a.ID, Name: a.Name, Description: a.Description, Takes: portFields(a.Inputs, lang), Gives: gives, Addons: addons}
}

// portFields writes declared fields in the language of the request, or in
// English when they have none in it; never nil.
func portFields(fs []fields.Field, lang string) []schema.ChatsCatalogField {
	pick := func(m map[string]string) string {
		if v, ok := m[lang]; ok {
			return v
		}
		return m["en"]
	}
	out := make([]schema.ChatsCatalogField, 0, len(fs))
	for _, f := range fs {
		cf := schema.ChatsCatalogField{Path: f.Path, Type: string(f.Type), Items: string(f.Items), Label: pick(f.Label), Description: pick(f.Description)}
		if f.Example != nil {
			if raw, err := json.Marshal(f.Example); err == nil {
				cf.Example = raw
			}
		}
		if len(f.Fields) > 0 {
			cf.Fields = portFields(f.Fields, lang)
		}
		out = append(out, cf)
	}
	return out
}

func localized(l *contract.Localized, lang string) string {
	if l == nil {
		return ""
	}
	return l.For(lang)
}

func fieldsOut(fs []contract.EventField, lang string) []schema.ChatsCatalogField {
	out := make([]schema.ChatsCatalogField, 0, len(fs))
	for _, f := range fs {
		var sub []schema.ChatsCatalogField
		if len(f.Fields) > 0 {
			sub = fieldsOut(f.Fields, lang)
		}
		out = append(out, schema.ChatsCatalogField{Path: f.Path, Type: f.Type, Items: f.Items, Label: f.Label.For(lang),
			Description: localized(f.Description, lang), Example: f.Example, Fields: sub})
	}
	return out
}

func setupOut(ss []contract.EventSetup, lang string) []schema.ChatsCatalogSetup {
	var out []schema.ChatsCatalogSetup
	for _, s := range ss {
		out = append(out, schema.ChatsCatalogSetup{Name: s.Name, Type: s.Type, Label: s.Label.For(lang), Description: localized(s.Description, lang),
			From: s.From, Optional: s.Optional, Choices: choicesOut(s.Choices, lang)})
	}
	return out
}

func choicesOut(cs []contract.EventChoice, lang string) []schema.ChatsCatalogChoice {
	if len(cs) == 0 {
		return nil
	}
	out := make([]schema.ChatsCatalogChoice, 0, len(cs))
	for _, ch := range cs {
		out = append(out, schema.ChatsCatalogChoice{ID: ch.ID, Label: ch.Label.For(lang)})
	}
	return out
}

// schemaFields reads the properties of a tool's input schema as fields, in
// the order the schema lists them. A tool schema is the add-on's text for the
// model: the name is the label and the description stays English.
func schemaFields(raw json.RawMessage, depth int) []schema.ChatsCatalogField {
	out := []schema.ChatsCatalogField{}
	// The catalog lists what it can of a property that cannot be read.
	props, required, _ := fields.ParseSchema(raw)
	for _, p := range props {
		if strings.TrimSpace(p.Path) == "" {
			continue
		}
		f := schema.ChatsCatalogField{Path: p.Path, Type: string(p.Type), Label: p.Path, Description: p.Description["en"], Required: slices.Contains(required, p.Path)}
		switch p.Type {
		case fields.List:
			f.Items = string(p.Items)
			if p.Items == "" || p.Items == fields.List {
				f.Items = contract.FieldText
			}
			if f.Items == contract.FieldRecord && depth < contract.MaxEventFieldDepth {
				f.Fields = schemaFields(p.ItemsSchema, depth+1)
			}
		case fields.Record:
			if depth < contract.MaxEventFieldDepth {
				f.Fields = schemaFields(p.Schema, depth+1)
			}
		}
		out = append(out, f)
	}
	return out
}

// outputFields are the declared output fields of a tool, or nil when it
// declares none.
func outputFields(fs []contract.EventField, lang string) []schema.ChatsCatalogField {
	if len(fs) == 0 {
		return nil
	}
	return fieldsOut(fs, lang)
}
