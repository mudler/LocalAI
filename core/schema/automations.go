package schema

import "encoding/json"

// ChatsAutomationCatalog is everything an automation can be built from: the
// starts (built-in kinds and the events of the installed add-ons), the tools
// of the add-ons a step may call, and the owner's agents. The screens render
// from it alone; every add-on entry comes from the add-on's manifest.
type ChatsAutomationCatalog struct {
	Starts  []ChatsCatalogStart  `json:"starts"`
	Actions []ChatsCatalogAction `json:"actions"`
	Agents  []ChatsCatalogAgent  `json:"agents"`
	// Limits are the bounds the server checks on the steps of a workflow,
	// so an editor offers no value it refuses.
	Limits ChatsAutomationLimits `json:"limits"`
}

// ChatsAutomationLimits are the bounds of the steps of a workflow.
type ChatsAutomationLimits struct {
	// MaxRetries is the most times a failed step is tried again.
	MaxRetries int `json:"max_retries"`
	// EachCap is the most items a step runs for, once for each item.
	EachCap int `json:"each_cap"`
}

// ChatsCatalogStart is one way an automation starts. Kind is schedule,
// webhook or file for a built-in start (Builtin true), or event for an event
// of an add-on. A webhook's fields are defined by the person, so it lists
// none.
type ChatsCatalogStart struct {
	Kind       string `json:"kind"`
	Builtin    bool   `json:"builtin,omitempty"`
	Addon      string `json:"addon,omitempty"`
	AddonTitle string `json:"addon_title,omitempty"`
	// Type is the event type, such as <add-on>.message.received.
	Type      string `json:"type,omitempty"`
	Lifecycle string `json:"lifecycle,omitempty"`
	// Label is the name of the event in the language of the request.
	Label string `json:"label,omitempty"`
	// Icon names an icon of the UI kit.
	Icon string `json:"icon,omitempty"`
	// Detect is emit (the add-on reports its own changes) or watch (the
	// host polls the add-on).
	Detect string `json:"detect,omitempty"`
	// Watchable says that a watch (reminders for the items) can take it.
	Watchable          bool `json:"watchable,omitempty"`
	FieldsVersion      int  `json:"fields_version,omitempty"`
	MinIntervalSeconds int  `json:"min_interval_seconds,omitempty"`
	// Describes says that more fields or setup values come from
	// POST /api/chats/automations/catalog/describe.
	Describes bool                `json:"describes,omitempty"`
	Fields    []ChatsCatalogField `json:"fields"`
	Setup     []ChatsCatalogSetup `json:"setup,omitempty"`
}

// ChatsCatalogField is one value a start gives or a step takes: a dot path,
// a type (text, number, yesno, time, list, record) and its words. A field of
// a built-in start has no label: the screen names it.
type ChatsCatalogField struct {
	Path string `json:"path"`
	Type string `json:"type"`
	// Items is the type of the values of a list.
	Items       string              `json:"items,omitempty"`
	Label       string              `json:"label,omitempty"`
	Description string              `json:"description,omitempty"`
	Example     json.RawMessage     `json:"example,omitempty" swaggertype:"object"`
	Required    bool                `json:"required,omitempty"`
	Fields      []ChatsCatalogField `json:"fields,omitempty"`
}

// ChatsCatalogSetup is one choice a start of an event needs: a connection,
// a choice (from Choices, or from describe when From is "describe") or a
// text.
type ChatsCatalogSetup struct {
	Name        string               `json:"name"`
	Type        string               `json:"type"`
	Label       string               `json:"label"`
	Description string               `json:"description,omitempty"`
	From        string               `json:"from,omitempty"`
	Optional    bool                 `json:"optional,omitempty"`
	Choices     []ChatsCatalogChoice `json:"choices,omitempty"`
}

// ChatsCatalogChoice is one value of a setup choice.
type ChatsCatalogChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// ChatsCatalogAction is a tool of an add-on that a step may call. The
// description is the tool's own text for the model, in English. Inputs come
// from its input schema.
type ChatsCatalogAction struct {
	Addon       string              `json:"addon"`
	AddonTitle  string              `json:"addon_title"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Kind        string              `json:"kind"`
	Approval    string              `json:"approval,omitempty"`
	Inputs      []ChatsCatalogField `json:"inputs"`
	// Effects are what the tool declares it does: sends, deletes, changes,
	// reads_outside or reads_own. A tool that acts and declares none counts
	// as one that may send or delete, and as one that reads outside content.
	Effects []string `json:"effects,omitempty"`
	// Idempotent says that the add-on acts once for one step, however often
	// the step is tried.
	Idempotent bool `json:"idempotent,omitempty"`
	// Output are the fields of the result of a call, when the tool declares
	// them.
	Output []ChatsCatalogField `json:"output,omitempty"`
}

// ChatsCatalogAgent is a saved agent of the owner, with what it takes and
// what it gives. An agent that declares no outputs gives one text, answer.
type ChatsCatalogAgent struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	Takes       []ChatsCatalogField `json:"takes"`
	Gives       []ChatsCatalogField `json:"gives"`
	// Addons are the add-ons whose tools the agent may use. With the tools of
	// Actions they tell what an agent step can read, such as content that
	// other people write.
	Addons []string `json:"addons"`
}

// ChatsEventDescribeRequest asks an add-on for the fields a person defined in
// it and for the values of the setup choices of one of its events.
type ChatsEventDescribeRequest struct {
	Addon string            `json:"addon"`
	Type  string            `json:"type"`
	Setup map[string]string `json:"setup,omitempty"`
}

// ChatsEventDescribe is the answer: the dynamic fields, and the values of
// each setup choice that takes them from describe, by setup name.
type ChatsEventDescribe struct {
	Fields  []ChatsCatalogField             `json:"fields"`
	Choices map[string][]ChatsCatalogChoice `json:"choices,omitempty"`
}
