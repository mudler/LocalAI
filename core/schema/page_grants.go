package schema

import "time"

// PageGrantLimits bound what each viewer may use of an author grant.
type PageGrantLimits struct {
	// RatePerMinute is the most calls one viewer makes in a minute.
	RatePerMinute int `json:"rate_per_minute"`
	// DailyTokens is the most tokens one viewer uses in a day, counted from
	// the tokens that were streamed.
	DailyTokens int `json:"daily_tokens"`
}

// PageGrant is one grant that a page declares in the grants block of its
// page.json: what the page asks to call, and as whom.
type PageGrant struct {
	// Kind is model, agent or chat.
	Kind string `json:"kind"`
	// ID is the model or the saved agent; empty for chat.
	ID string `json:"id,omitempty"`
	// Mode is viewer (the call runs as the person who views the page) or
	// author (it runs as the author of the page, after the author published
	// the grant for this version of the page).
	Mode string `json:"mode"`
	// Limits are set on an author grant only.
	Limits *PageGrantLimits `json:"limits,omitempty"`
}

// PagePublishedGrant is an author grant that the author confirmed.
type PagePublishedGrant struct {
	Kind        string          `json:"kind"`
	ID          string          `json:"id,omitempty"`
	Limits      PageGrantLimits `json:"limits"`
	ConfirmedAt time.Time       `json:"confirmed_at"`
	// Stale is set when the page changed after the author confirmed the
	// grant: it does not work until the author confirms it again.
	Stale bool `json:"stale,omitempty"`
}

// PageGrantsResponse is what a page declares and what its author published.
type PageGrantsResponse struct {
	// Hash is the version of the page that a confirmation binds to.
	Hash      string               `json:"hash"`
	Declared  []PageGrant          `json:"declared"`
	Published []PagePublishedGrant `json:"published"`
}

// PagePublishGrantRequest publishes an author grant of a page for the
// current version of its code.
type PagePublishGrantRequest struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	// Limits default to the ones the page declares.
	Limits *PageGrantLimits `json:"limits,omitempty"`
	// Hash is the version of the page that the author looked at. When it is
	// not the current one the answer is 409 and nothing is published.
	Hash string `json:"hash,omitempty"`
}
