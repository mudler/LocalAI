package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/plugins/store"
)

// MyState is the caller's own state of one install (spec 12).
type MyState struct {
	InstallID     string `json:"install"`
	Enabled       bool   `json:"enabled"`
	NeedsReenable bool   `json:"needsReenable"`
	// Config holds the plain settings. It never holds a secret.
	Config json.RawMessage `json:"config,omitempty" swaggertype:"object"`
	// SecretsSet names the sensitive options that have a value. The values
	// are never returned.
	SecretsSet []string `json:"secretsSet"`
	// NeedsSetup is set while a required setting has no value, or a server
	// waits for a value or for the confirmation of its address.
	NeedsSetup bool `json:"needsSetup"`
	// Missing names the required settings without a value.
	Missing []string `json:"missing,omitempty"`
	// Servers are the MCP servers that use settings, with the address each
	// one connects to.
	Servers []ServerSetup `json:"servers,omitempty"`
}

// SetMyStateRequest changes the caller's state of an install. Nil fields
// stay as they are.
type SetMyStateRequest struct {
	Enabled *bool
	// Reenable confirms turning on an install that gained code.
	Reenable bool
	// Config replaces the non-sensitive userConfig values.
	Config json.RawMessage
	// Secrets sets sensitive userConfig values; "" clears one, and a key
	// left out keeps its value.
	Secrets map[string]string
	// Addresses repeats, by server name, the address the caller was shown. It
	// is required for a server whose scheme or host is new.
	Addresses map[string]string
	// DryRun stores nothing and returns the state the values would give.
	DryRun bool
}

// MyState returns the caller's state of an install. An install the caller
// never chose anything for is off.
func (s *Service) MyState(ctx context.Context, a Actor, id string) (MyState, error) {
	in, err := s.visibleInstall(ctx, a, id)
	if err != nil {
		return MyState{}, err
	}
	us, err := s.userState(ctx, a.ID, id)
	if err != nil {
		return MyState{}, err
	}
	m, err := s.modelFor(ctx, in.Digest)
	if err != nil {
		return MyState{}, err
	}
	set, err := s.settings(ctx, m, us)
	if err != nil {
		return MyState{}, err
	}
	return s.myState(in, m, us, set), nil
}

// userState reads the record of a person, or an empty one.
func (s *Service) userState(ctx context.Context, principal, id string) (store.UserState, error) {
	us, err := s.st.UserState(ctx, principal, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.UserState{Principal: principal, InstallID: id}, nil
	}
	return us, err
}

// modelFor returns the model of a package, or an empty one for a package that
// is gone.
func (s *Service) modelFor(ctx context.Context, digest string) (Model, error) {
	pkg, err := s.st.Package(ctx, digest)
	if errors.Is(err, store.ErrNotFound) {
		return Model{}, nil
	}
	if err != nil {
		return Model{}, err
	}
	return modelOf(pkg)
}

func (s *Service) myState(in store.Install, m Model, us store.UserState, set Settings) MyState {
	out := MyState{InstallID: in.ID, Enabled: us.Enabled, NeedsReenable: us.NeedsReenable,
		Config: shownConfig(m, us.Config), SecretsSet: []string{}}
	for k := range set.secrets {
		out.SecretsSet = append(out.SecretsSet, k)
	}
	slices.Sort(out.SecretsSet)
	out.Servers, out.Missing, out.NeedsSetup = s.setupOf(m, in.Digest, set)
	return out
}

// shownConfig keeps the values of the options that are plain now: a value
// stored before an update made its option sensitive is not returned.
func shownConfig(m Model, raw json.RawMessage) json.RawMessage {
	var values map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &values) != nil {
		return nil
	}
	opts := options(m)
	for k := range values {
		if o, ok := opts[k]; !ok || o.Sensitive {
			delete(values, k)
		}
	}
	out, err := json.Marshal(values)
	if err != nil {
		return nil
	}
	return out
}

// SetMyState changes the caller's state of an install (spec 12.1): the
// settings, and the switch through SetEnabled or, with Reenable, through
// Reenable. Turning off keeps the settings. An administrator keeps state
// only for the installs visible to them as a user: the instance installs
// and their own.
func (s *Service) SetMyState(ctx context.Context, a Actor, id string, req SetMyStateRequest) (MyState, error) {
	in, err := s.visibleInstall(ctx, a, id)
	if err != nil {
		return MyState{}, err
	}
	values := req.Config != nil || len(req.Secrets) > 0 || len(req.Addresses) > 0
	if values || req.DryRun {
		m, err := s.modelFor(ctx, in.Digest)
		if err != nil {
			return MyState{}, err
		}
		us, err := s.userState(ctx, a.ID, id)
		if err != nil {
			return MyState{}, err
		}
		c, err := s.planSettings(ctx, m, in.Digest, us, req)
		if err != nil {
			return MyState{}, err
		}
		us.Config = c.config
		if req.DryRun {
			return s.myState(in, m, us, c.preview), nil
		}
		// The values are stored before the switch, so that turning on makes
		// the connectors with them.
		us.Secrets, us.UpdatedAt = c.sealed, s.now()
		if err := s.st.SaveUserState(ctx, us); err != nil {
			return MyState{}, err
		}
	}
	switch {
	case req.Enabled != nil && *req.Enabled && req.Reenable:
		err = s.Reenable(ctx, a, id)
	case req.Enabled != nil:
		err = s.SetEnabled(ctx, a, id, *req.Enabled)
	case values:
		us, uerr := s.userState(ctx, a.ID, id)
		if uerr != nil {
			return MyState{}, uerr
		}
		if us.Enabled && !us.NeedsReenable {
			s.syncConnectors(ctx, a.ID, id, true)
		}
	}
	if err != nil {
		return MyState{}, err
	}
	return s.MyState(ctx, a, id)
}
