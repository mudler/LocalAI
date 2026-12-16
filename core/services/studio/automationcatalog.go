package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// CatalogSource is an installed add-on as the automations catalog lists it:
// the events that can start an automation and the tools a step may call.
// Everything the catalog says about an add-on comes from here: the host has
// no code for any add-on.
type CatalogSource struct {
	ID     string
	Title  contract.Localized
	Events []contract.EventDeclaration
	Tools  []contract.ToolDefinition
}

// AutomationCatalog is what the wizard, the editor and the pickers of
// automations are built from: the add-on sources and the owner's agents.
type AutomationCatalog struct {
	Sources []CatalogSource
	Agents  []agents.Agent
}

// ErrDescribeUnavailable is the refusal of a describe the host cannot make
// now: the event needs a connection and none that works was chosen.
var ErrDescribeUnavailable = errors.New("studio: this event cannot be described yet")

// ErrAddonUnavailable is the refusal of a call the add-on did not answer
// within the contract: it is not running, it failed, or its answer broke the
// contract.
var ErrAddonUnavailable = errors.New("studio: the add-on did not answer")

// AutomationCatalog lists the sources of the add-ons and the agents of user.
func (h *Triggers) AutomationCatalog(ctx context.Context, user string) (AutomationCatalog, error) {
	var out AutomationCatalog
	if h.o.Catalog != nil {
		srcs, err := h.catalogFor(ctx, user)
		if err != nil {
			return out, err
		}
		for _, s := range srcs {
			switch err := h.addonAccess(ctx, user, s.ID); {
			case err == nil:
				out.Sources = append(out.Sources, h.withResources(ctx, user, h.withConnections(ctx, user, s)))
			case !errors.Is(err, connectors.ErrForbidden):
				return AutomationCatalog{}, err
			}
		}
	}
	list, err := h.svc.Agents(ctx, user)
	if err != nil && !errors.Is(err, ErrAgentsOff) {
		return out, err
	}
	out.Agents = list
	return out, nil
}

// The scheduler needs the complete declaration set to group polls and retain
// cursors. Only principal-scoped consumers intersect declarations with access.
func (h *Triggers) catalogFor(ctx context.Context, user string) ([]CatalogSource, error) {
	sources, err := h.o.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	return permittedSources(ctx, user, h.o.AddonAccess, sources, func(s CatalogSource) string { return s.ID })
}

func permittedSources[T any](ctx context.Context, user string, access func(context.Context, string) (map[string]bool, error), sources []T, id func(T) string) ([]T, error) {
	if len(sources) == 0 || access == nil {
		return sources, nil
	}
	allowed, err := access(ctx, user)
	if err != nil {
		return nil, err
	}
	var out []T
	for _, s := range sources {
		if allowed[id(s)] {
			out = append(out, s)
		}
	}
	return out, nil
}

// withConnections lists the person's connections of the add-on as the values
// of each setup item that takes one.
func (h *Triggers) withConnections(ctx context.Context, user string, s CatalogSource) CatalogSource {
	c := h.svc.connectors
	if c == nil || !slices.ContainsFunc(s.Events, func(d contract.EventDeclaration) bool { return connectionSetup(d) != "" }) {
		return s
	}
	list, err := c.Connections(ctx, user, s.ID)
	if err != nil {
		h.log.Warn("studio: connections unavailable", "addon", s.ID, "error", err)
		return s
	}
	var choices []contract.EventChoice
	for _, x := range list {
		choices = append(choices, contract.EventChoice{ID: x.ID, Label: contract.Localized{Text: x.Name}})
	}
	return withChoices(s, contract.SetupConnection, choices)
}

// withResources lists the resources of the add-on that the person may use as
// the values of each setup item that takes one. The add-on never lists them:
// it does not know whose they are.
func (h *Triggers) withResources(ctx context.Context, user string, s CatalogSource) CatalogSource {
	if !slices.ContainsFunc(s.Events, func(d contract.EventDeclaration) bool { return resourceSetup(d) }) {
		return s
	}
	choices, err := h.resourceChoices(ctx, user, s.ID)
	if err != nil {
		h.log.Warn("studio: resources unavailable", "addon", s.ID, "error", err)
		return s
	}
	return withChoices(s, contract.SetupResource, choices)
}

// withChoices gives s with choices as the values of each setup item of the
// type. It copies what it changes, as s shares the catalog's slices.
func withChoices(s CatalogSource, setupType string, choices []contract.EventChoice) CatalogSource {
	s.Events = slices.Clone(s.Events)
	for i := range s.Events {
		s.Events[i].Setup = slices.Clone(s.Events[i].Setup)
		for j := range s.Events[i].Setup {
			if s.Events[i].Setup[j].Type == setupType {
				s.Events[i].Setup[j].Choices = choices
			}
		}
	}
	return s
}

// resourceSetup reports whether a setup item of d takes a resource.
func resourceSetup(d contract.EventDeclaration) bool {
	return slices.ContainsFunc(d.Setup, func(s contract.EventSetup) bool { return s.Type == contract.SetupResource })
}

// resourceChoices lists the resources of the add-on that the person may use,
// at most contract.MaxEventChoices of them.
func (h *Triggers) resourceChoices(ctx context.Context, user, addonID string) ([]contract.EventChoice, error) {
	if h.svc == nil {
		return nil, ErrNotScoped
	}
	list, err := h.svc.AgentResourceChoices(ctx, user, addonID)
	if err != nil {
		return nil, err
	}
	out := make([]contract.EventChoice, 0, min(len(list.Items), contract.MaxEventChoices))
	for _, r := range list.Items {
		if len(out) == contract.MaxEventChoices {
			break
		}
		name := r.Name
		if name == "" {
			name = r.ID
		}
		out = append(out, contract.EventChoice{ID: r.ID, Label: contract.Localized{Text: name}})
	}
	return out, nil
}

// checkResources refuses a setup whose resource is not one the person may
// use now: the add-on would describe it, and the start would get its events.
func (h *Triggers) checkResources(ctx context.Context, user, addonID string, d contract.EventDeclaration, setup map[string]string) error {
	var list []ResourceChoice
	listed := false
	for _, s := range d.Setup {
		v := setup[s.Name]
		if s.Type != contract.SetupResource || v == "" {
			continue
		}
		if !listed {
			if h.svc == nil {
				return bad("the %s cannot be checked now", s.Label.Default())
			}
			got, err := h.svc.AgentResourceChoices(ctx, user, addonID)
			if err != nil {
				return bad("the %s cannot be checked now", s.Label.Default())
			}
			list, listed = got.Items, true
		}
		if !slices.ContainsFunc(list, func(c ResourceChoice) bool { return c.ID == v }) {
			return bad("that %s is not one of yours", s.Label.Default())
		}
	}
	return nil
}

// connectionSetup is the name of the setup item of d that takes a connection,
// or "".
func connectionSetup(d contract.EventDeclaration) string {
	for _, s := range d.Setup {
		if s.Type == contract.SetupConnection {
			return s.Name
		}
	}
	return ""
}

// splitSetup parts the choices of a start into the connection and the values
// the add-on reads. Empty values are left out.
func splitSetup(d contract.EventDeclaration, setup map[string]string) (binding string, rest map[string]string) {
	conn := connectionSetup(d)
	for k, v := range setup {
		switch {
		case v == "":
		case k == conn:
			binding = v
		default:
			if rest == nil {
				rest = map[string]string{}
			}
			rest[k] = v
		}
	}
	return binding, rest
}

// catalogEvent is the declaration of an event of an add-on the user may use.
func (h *Triggers) catalogEvent(ctx context.Context, user, addonID, typ string) (contract.EventDeclaration, bool, bool, error) {
	var none contract.EventDeclaration
	if h.o.Catalog == nil {
		return none, false, false, nil
	}
	srcs, err := h.catalogFor(ctx, user)
	if err != nil {
		return none, false, false, err
	}
	i := slices.IndexFunc(srcs, func(s CatalogSource) bool { return s.ID == addonID })
	if i < 0 {
		return none, false, false, nil
	}
	// A refused add-on is answered as one that is not installed.
	switch err := h.addonAccess(ctx, user, addonID); {
	case errors.Is(err, connectors.ErrForbidden):
		return none, false, false, nil
	case err != nil:
		return none, false, false, err
	}
	d, ok := contract.Capabilities{Events: srcs[i].Events}.FindEvent(typ)
	return d, true, ok, nil
}

// checkSetup checks the setup choices of a start of an add-on event. Only a
// watched event needs them to run, so only for one are they required.
func (h *Triggers) checkSetup(ctx context.Context, t triggers.Trigger) error {
	if t.Kind != triggers.KindEvent || t.EventType == "" {
		return nil
	}
	d, _, ok, err := h.catalogEvent(ctx, t.Owner, t.Source, t.EventType)
	if err != nil {
		return err
	}
	if !ok {
		return nil // a webhook, or an add-on that is not there now
	}
	for name := range t.Setup {
		if !slices.ContainsFunc(d.Setup, func(s contract.EventSetup) bool { return s.Name == name }) {
			return bad("%q has no setup %q", t.EventType, name)
		}
	}
	if err := h.checkResources(ctx, t.Owner, t.Source, d, t.Setup); err != nil {
		return err
	}
	if d.Detection() != contract.DetectWatch {
		return nil
	}
	for _, s := range d.Setup {
		v := t.Setup[s.Name]
		if v == "" {
			if !s.Optional {
				return bad("choose %q for this start", s.Label.Default())
			}
			continue
		}
		if len(s.Choices) > 0 && !slices.ContainsFunc(s.Choices, func(c contract.EventChoice) bool { return c.ID == v }) {
			return bad("%q is not one of the choices of %q", v, s.Name)
		}
		if s.Type == contract.SetupConnection {
			c := h.svc.connectors
			if c == nil {
				return bad("this server runs no connections")
			}
			if _, err := c.bindingFor(ctx, t.Owner, v); err != nil {
				return bad("that connection is not one of yours")
			}
		}
	}
	return nil
}

// eventCredential opens the connection of a request for a watched or
// described event, and sets its secret and resource list on the request.
func (h *Triggers) eventCredential(ctx context.Context, user, addonID string, req *contract.EventsRequest) error {
	if req.Binding == "" {
		return nil
	}
	c := h.svc.connectors
	if c == nil {
		return connectors.ErrNoCredential
	}
	g, resources, err := c.EventsCredential(ctx, user, addonID, req.Binding)
	if err != nil {
		return err
	}
	req.Credential, req.Resources = g, resources
	return nil
}

// describeTTL is how long the answer of a describe is kept.
const describeTTL = time.Minute

// maxDescribeCache bounds the answers kept.
const maxDescribeCache = 256

// describeCache keeps describe answers for a short time. State mode:
// per instance; each frontend asks the add-on for itself.
type describeCache struct {
	mu sync.Mutex
	m  map[string]describeEntry
}

type describeEntry struct {
	at  time.Time
	out contract.EventsResponse
}

func (c *describeCache) get(key string, now time.Time) (contract.EventsResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || now.Sub(e.at) >= describeTTL {
		return contract.EventsResponse{}, false
	}
	return e.out, true
}

func (c *describeCache) put(key string, now time.Time, out contract.EventsResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= maxDescribeCache {
		c.m = map[string]describeEntry{}
	}
	c.m[key] = describeEntry{now, out}
}

// DescribeEvent asks the add-on for the dynamic fields and the setup choices
// of one of its events, with the credential of the connection the person
// chose. The request carries only what the person chose; the host sets the
// type, the op and the credential.
func (h *Triggers) DescribeEvent(ctx context.Context, user, addonID, typ string, setup map[string]string, lang string) (contract.EventsResponse, error) {
	var none contract.EventsResponse
	if h.o.Catalog == nil || h.o.Describe == nil {
		return none, fmt.Errorf("%w: no add-ons", ErrBadTrigger)
	}
	d, addonOK, ok, err := h.catalogEvent(ctx, user, addonID, typ)
	if err != nil {
		return none, err
	}
	if !addonOK {
		return none, bad("no installed add-on called %q", addonID)
	}
	if !ok {
		return none, bad("%s does not report %q", addonID, typ)
	}
	if !d.Describes() {
		return none, bad("%q has nothing to describe", typ)
	}
	binding, rest := splitSetup(d, setup)
	if binding == "" && connectionSetup(d) != "" {
		return none, ErrDescribeUnavailable
	}
	if err := h.checkResources(ctx, user, addonID, d, rest); err != nil {
		return none, err
	}
	req := contract.EventsRequest{Op: contract.EventsDescribeOp, Type: typ, Binding: binding, Setup: rest, Language: lang}
	if err := req.Validate(d); err != nil {
		return none, bad("%v", err)
	}
	// The credential is opened before the cache is read: a connection that is
	// no longer the person's answers nothing from it.
	if err := h.eventCredential(ctx, user, addonID, &req); err != nil {
		h.log.Info("studio: no credential to describe an event", "addon", addonID, "type", typ, "error", err)
		return none, ErrDescribeUnavailable
	}
	key := sourceKey(user, addonID, typ, binding, rest) + "\x00" + lang + "\x00" + strings.Join(req.Resources, ",")
	if out, ok := h.described.get(key, h.o.Clock()); ok {
		return out, nil
	}
	out, err := h.o.Describe(ctx, addonID, req)
	if err != nil {
		h.log.Warn("studio: an add-on did not describe its event", "addon", addonID, "type", typ, "error", err)
		return none, ErrAddonUnavailable
	}
	h.described.put(key, h.o.Clock(), out)
	return out, nil
}
