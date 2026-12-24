package config

// The values of the setting chats_tool_search. The chats can send the large
// LocalAI tool groups, and the tools an add-on marks deferred, to the model as
// typed tools, or hide them behind three small tools that search, describe and
// call them. Each source is decided on its own tools.
const (
	// ToolSearchAuto defers a source (the LocalAI groups, the deferred tools
	// of the add-ons) when its tool schemas take a tenth or more of the
	// model's context window.
	ToolSearchAuto = "auto"
	// ToolSearchOn always defers the groups and the deferred add-on tools, and
	// the tools of the user's MCP connectors with them.
	ToolSearchOn = "on"
	// ToolSearchOff never defers them.
	ToolSearchOff = "off"
)

// ValidToolSearch says whether v is a value of chats_tool_search. Empty is
// valid and means auto.
func ValidToolSearch(v string) bool {
	switch v {
	case "", ToolSearchAuto, ToolSearchOn, ToolSearchOff:
		return true
	}
	return false
}

// EffectiveChatsToolSearch returns the mode of the tool search: auto when the
// setting is empty or not a known value.
func (o *ApplicationConfig) EffectiveChatsToolSearch() string {
	switch o.ChatsToolSearch {
	case ToolSearchOn, ToolSearchOff:
		return o.ChatsToolSearch
	}
	return ToolSearchAuto
}

const DefaultChatsToolBudgetPercent = 60

func ValidToolBudgetPercent(v int) bool { return v >= 0 && v <= 100 }

func (o *ApplicationConfig) setChatsToolBudgetPercent(v int) {
	o.chatsLimitsMu.Lock()
	o.ChatsToolBudgetPercent = &v
	o.chatsLimitsMu.Unlock()
}

// EffectiveChatsToolBudgetPercent distinguishes an unset limit from an explicit opt-out.
func (o *ApplicationConfig) EffectiveChatsToolBudgetPercent() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	if v := o.ChatsToolBudgetPercent; v != nil && ValidToolBudgetPercent(*v) {
		return *v
	}
	return DefaultChatsToolBudgetPercent
}
