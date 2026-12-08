package plugins

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mudler/nib/plugin/claudeplugin"

	"github.com/mudler/LocalAI/core/services/plugins/store"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
)

// The userConfig values of one person for one install.
//
// Plain values are in UserState.Config. Sensitive values are in
// UserState.Secrets, sealed with the key of the connectors and tied to the
// install and the person. Next to them the sealed record keeps, for each MCP
// server that uses a setting, what the person confirmed: the origin and the
// secrets sent there. A server gets its values only while its address has that
// origin and it asks for no other secret, and a saved secret goes anywhere new
// only after the person types it again. So neither a changed value nor an
// update of the plugin can move a secret to a place the person did not see.
//
// Distributed mode: stateless. The values are rows that every frontend reads.

var (
	// ErrConfirmAddress is the refusal of a save that does not repeat the
	// address a server will connect to.
	ErrConfirmAddress = errors.New("plugins: confirm the address the plugin connects to")
	// ErrSecretAgain is the refusal to send a saved secret to a new address.
	ErrSecretAgain = errors.New("plugins: type the secret again for the new address")
)

// States of a server that uses settings.
const (
	SetupReady   = "ready"
	SetupNeeded  = "needs_setup"
	SetupRefused = "refused"
)

// maxSetting bounds one value, as a header value is bounded.
const maxSetting = mcpconns.MaxValueBytes

// Settings are the values of one person for one install. The secrets are not
// reachable from outside the package, and every format of the type is
// redacted, so a log line of a turn cannot carry one.
type Settings struct {
	values    map[string]string
	secrets   map[string]string
	confirmed map[string]string // server -> confirmation
	revision  string
	unread    bool
}

// Unread reports that the values could not be read now. A caller must then
// leave the connectors as they are instead of removing the ones that use
// settings.
func (s Settings) Unread() bool { return s.unread }

// Values returns the plain values, defaults included: the ones that may be
// shown and put into skill content.
func (s Settings) Values() map[string]string { return maps.Clone(s.values) }

// Format redacts the type in every fmt verb.
func (Settings) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "plugins.Settings{redacted}") }

// sealedSettings is what is sealed in UserState.Secrets.
type sealedSettings struct {
	Secrets   map[string]string `json:"s,omitempty"`
	Confirmed map[string]string `json:"c,omitempty"`
	Revision  string            `json:"r,omitempty"`
}

// ServerSetup is one MCP server that uses settings, as the person sees it.
type ServerSetup struct {
	Name string `json:"name"`
	// Address is the address the server connects to with the values given. A
	// setting without a value stays as ${user_config.KEY}. It never holds a
	// secret.
	Address string `json:"address"`
	// State is ready, needs_setup or refused.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Secrets names the secret settings the server receives.
	Secrets []string `json:"secrets,omitempty"`
	// Reenter names the secrets to type again, because they were not given for
	// this scheme and host, or for this server.
	Reenter []string `json:"reenter,omitempty"`
}

var userConfigToken = regexp.MustCompile(`\$\{user_config\.([A-Za-z0-9_.]+)(?::-[^}]*)?\}`)

func configRefs(s string) []string {
	var out []string
	for _, m := range userConfigToken.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func options(m Model) map[string]OptionRef {
	out := make(map[string]OptionRef, len(m.UserConfig))
	for _, o := range m.UserConfig {
		out[o.Key] = o
	}
	return out
}

// valueString is a setting as it is substituted. A list is joined with ','.
func valueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, it := range x {
			parts[i] = valueString(it)
		}
		return strings.Join(parts, ",")
	}
	return fmt.Sprint(v)
}

// value returns the value of an option: the person's, else the default.
func (s Settings) value(o OptionRef) string {
	if o.Sensitive {
		if v := s.secrets[o.Key]; v != "" {
			return v
		}
		return valueString(o.Default)
	}
	return s.values[o.Key]
}

// settingsFrom reads the values of a record for the package m. A secret is
// read only for an option that is sensitive now, and a plain value only for
// one that is not, so an update that changes the flag moves nothing across.
func settingsFrom(m Model, config json.RawMessage, sealed sealedSettings) Settings {
	var plain map[string]any
	if len(config) > 0 {
		_ = json.Unmarshal(config, &plain)
	}
	out := Settings{values: map[string]string{}, secrets: map[string]string{}, confirmed: sealed.Confirmed, revision: sealed.Revision}
	for _, o := range m.UserConfig {
		if o.Sensitive {
			if v := sealed.Secrets[o.Key]; v != "" {
				out.secrets[o.Key] = v
			}
			continue
		}
		v, ok := plain[o.Key]
		if !ok || v == nil || v == "" {
			v = o.Default
		}
		if s := valueString(v); s != "" {
			out.values[o.Key] = s
		}
	}
	return out
}

// origin is the scheme and the host of an address, or "" when it has none.
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// confirmation is what a person accepts for a server: the origin of its
// address and the secret settings sent there, separated by spaces, which
// neither an origin nor a key holds.
func confirmation(address string, secrets []string) string {
	return strings.Join(append([]string{origin(address)}, secrets...), " ")
}

// unconfirmed reports whether the confirmation c covers the origin of address,
// and returns the secrets among secrets that it does not cover. An address
// without an origin is never covered, nor are its secrets.
func unconfirmed(c, address string, secrets []string) (covered bool, fresh []string) {
	at, parts := origin(address), strings.Fields(c)
	if at == "" || len(parts) == 0 || parts[0] != at {
		return false, secrets
	}
	for _, k := range secrets {
		if !slices.Contains(parts[1:], k) {
			fresh = append(fresh, k)
		}
	}
	return len(fresh) == 0, fresh
}

// serverPlan is one remote server of a plugin with the values of a person.
type serverPlan struct {
	server  RemoteServer
	secrets []string // secret settings it receives
	reason  string   // why it gets no connector, or ""
	uses    bool     // it uses a setting
}

// planServer expands one http or sse server. ${CLAUDE_PLUGIN_ROOT} and the
// other plugin variables expand; ${VAR} never reads the server's environment.
// ${user_config.KEY} expands in the address and in header values, the places
// the format defines for a remote server. Confirmation is not checked here.
func planServer(ref MCPRef, digest string, opts map[string]OptionRef, set Settings) serverPlan {
	vars := claudeplugin.Vars{
		PluginRoot: PluginRoot(digest),
		// The process environment never reaches a plugin's configuration.
		Env: func(string) (string, bool) { return "", false },
		// A value is put in once: ExpandConfig does not expand it again.
		UserConfig: map[string]string{},
	}
	p := serverPlan{server: RemoteServer{Name: ref.Name, URL: ref.URL}}
	urlRefs := configRefs(ref.URL)
	refs := slices.Clone(urlRefs)
	headerRefs := map[string][]string{}
	for k, v := range ref.Headers {
		headerRefs[k] = configRefs(v)
		refs = append(refs, headerRefs[k]...)
	}
	slices.Sort(refs)
	refs = slices.Compact(refs)
	p.uses = len(refs) > 0
	// A token that is not a key LocalAI can read would reach the server as it
	// is written.
	for _, t := range append(slices.Collect(maps.Values(ref.Headers)), ref.URL) {
		if strings.Count(t, "${user_config.") > len(configRefs(t)) {
			p.reason, p.uses = ServerUnknownSetting, true
		}
	}

	unset := map[string]bool{}
	for _, key := range refs {
		o, declared := opts[key]
		if !declared {
			p.reason = ServerUnknownSetting
			continue
		}
		if o.Sensitive {
			p.secrets = append(p.secrets, key)
		}
		v := set.value(o)
		switch {
		case v != "":
			vars.UserConfig[key] = v
		case o.Required || slices.Contains(urlRefs, key):
			unset[key] = true
		default:
			unset[key] = false
			vars.UserConfig[key] = ""
		}
	}
	// A connector's address is stored and shown as it is, so it takes no
	// secret.
	for _, key := range urlRefs {
		if opts[key].Sensitive {
			p.reason = ServerSecretInURL
			return p
		}
	}
	var missing []string
	// The connector trims the address, so what is shown, confirmed and
	// compared is the trimmed one.
	p.server.URL = strings.TrimSpace(claudeplugin.ExpandConfig(ref.URL, vars, &missing))
	for k, v := range ref.Headers {
		if strings.Contains(k, "${") {
			p.reason = ServerNeedsEnv
			continue
		}
		// An optional setting left empty takes its header with it: half a
		// header, such as "Bearer ", is worse than none.
		if slices.ContainsFunc(headerRefs[k], func(key string) bool { required, ok := unset[key]; return ok && !required }) {
			continue
		}
		if p.server.Headers == nil {
			p.server.Headers = map[string]string{}
		}
		p.server.Headers[k] = claudeplugin.ExpandConfig(v, vars, &missing)
	}
	for _, key := range p.secrets {
		if v := vars.UserConfig[key]; v != "" {
			p.server.Redact = append(p.server.Redact, v)
		}
	}
	switch {
	case p.reason != "":
	case len(missing) > 0:
		p.reason = ServerNeedsEnv
	case slices.Contains(slices.Collect(maps.Values(unset)), true):
		p.reason = ServerNeedsSettings
	}
	if p.uses {
		p.server.Revision = set.revision
	}
	return p
}

// setupOf returns the setup of the servers that use settings, and the
// options a person still has to give.
func (s *Service) setupOf(m Model, digest string, set Settings) (servers []ServerSetup, missing []string, needs bool) {
	opts := options(m)
	for _, o := range m.UserConfig {
		if o.Required && set.value(o) == "" {
			missing = append(missing, o.Key)
		}
	}
	needs = len(missing) > 0
	for _, ref := range m.MCPServers {
		if ref.Type != "http" && ref.Type != "sse" {
			continue
		}
		p := planServer(ref, digest, opts, set)
		if !p.uses {
			continue
		}
		v := ServerSetup{Name: ref.Name, Address: p.server.URL, State: SetupReady, Secrets: p.secrets}
		switch p.reason {
		case "":
			if err := mcpconns.CheckURL(p.server.URL, !s.allowPrivate()); err != nil {
				v.State, v.Reason = SetupRefused, strings.TrimPrefix(err.Error(), mcpconns.ErrInvalid.Error()+": ")
			} else if covered, fresh := unconfirmed(set.confirmed[ref.Name], p.server.URL, p.secrets); !covered {
				v.State, v.Reason, v.Reenter = SetupNeeded, ServerConfirmAddress, setSecrets(fresh, set)
				needs = true
			}
		case ServerNeedsSettings:
			v.State, v.Reason = SetupNeeded, p.reason
			needs = true
		default:
			v.State, v.Reason = SetupRefused, p.reason
		}
		servers = append(servers, v)
	}
	return servers, missing, needs
}

// setSecrets returns the keys among keys that have a saved secret.
func setSecrets(keys []string, set Settings) []string {
	var out []string
	for _, k := range keys {
		if set.secrets[k] != "" {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) sealer(ctx context.Context) (*connectors.Sealer, error) {
	if s.sealKey == nil {
		return nil, fmt.Errorf("%w: this server cannot keep secrets", ErrUnsupported)
	}
	key, err := s.sealKey(ctx)
	if err != nil {
		return nil, err
	}
	return connectors.NewSealer(key)
}

func settingsAAD(principal, installID string) string {
	return "pluginconfig|" + installID + "|" + principal
}

// openSettings opens the sealed part of a record. A record that does not open
// (the sealing key changed) reads as empty: the person gives the values
// again. A failure to get the key is an error, so that nothing is dropped.
func (s *Service) openSettings(ctx context.Context, us store.UserState) (sealedSettings, error) {
	var out sealedSettings
	if len(us.Secrets) == 0 || s.sealKey == nil {
		return out, nil
	}
	sl, err := s.sealer(ctx)
	if err != nil {
		return out, err
	}
	raw, err := sl.Open(settingsAAD(us.Principal, us.InstallID), us.Secrets)
	if err != nil {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return sealedSettings{}, nil
	}
	return out, nil
}

// settings reads the values of a record for the package m.
func (s *Service) settings(ctx context.Context, m Model, us store.UserState) (Settings, error) {
	if len(m.UserConfig) == 0 {
		return Settings{}, nil
	}
	sealed, err := s.openSettings(ctx, us)
	if err != nil {
		return Settings{}, err
	}
	return settingsFrom(m, us.Config, sealed), nil
}

// checkValue refuses a value the option does not take. The message never
// holds the value of a secret.
func checkValue(o OptionRef, v any) error {
	if v == nil || v == "" {
		return nil
	}
	str := valueString(v)
	if len(str) > maxSetting || strings.ContainsFunc(str, unicode.IsControl) {
		return fmt.Errorf("%w: the value of %q is too long or has control characters", ErrInvalid, o.Key)
	}
	c := claudeplugin.UserConfigOption{Key: o.Key, Type: o.Type, Options: o.Options, Multiple: o.Multiple, Min: o.Min, Max: o.Max}
	if o.Sensitive {
		// A secret arrives as text whatever its type.
		return nil
	}
	if err := c.Validate(v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// plainConfig accepts a JSON object whose keys are non-sensitive userConfig
// options of the plugin. null clears the values.
func plainConfig(m Model, raw json.RawMessage) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, fmt.Errorf("%w: config must be a JSON object", ErrInvalid)
	}
	opts := options(m)
	for k, v := range values {
		o, ok := opts[k]
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: the plugin has no setting %q", ErrInvalid, k)
		case o.Sensitive:
			return nil, fmt.Errorf("%w: %q is a secret setting; send it in secrets", ErrInvalid, k)
		}
		if err := checkValue(o, v); err != nil {
			return nil, err
		}
	}
	return json.Marshal(values)
}

// change is a checked settings change, ready to store.
type change struct {
	config  json.RawMessage
	sealed  []byte
	preview Settings
}

// planSettings checks the new values of a person and returns what to store.
// With dryRun nothing is refused for a missing confirmation: the caller only
// wants to see the addresses.
func (s *Service) planSettings(ctx context.Context, m Model, digest string, us store.UserState, req SetMyStateRequest) (change, error) {
	out := change{config: us.Config}
	if req.Config != nil {
		cfg, err := plainConfig(m, req.Config)
		if err != nil {
			return change{}, err
		}
		out.config = cfg
	}
	old, err := s.openSettings(ctx, us)
	if err != nil {
		return change{}, err
	}
	opts := options(m)
	next := sealedSettings{Secrets: map[string]string{}, Confirmed: old.Confirmed}
	for k, v := range old.Secrets {
		if opts[k].Sensitive { // a setting the plugin dropped goes
			next.Secrets[k] = v
		}
	}
	for k, v := range req.Secrets {
		o, ok := opts[k]
		if !ok || !o.Sensitive {
			return change{}, fmt.Errorf("%w: the plugin has no secret setting %q", ErrInvalid, k)
		}
		if err := checkValue(o, v); err != nil {
			return change{}, err
		}
		if v == "" {
			delete(next.Secrets, k)
		} else {
			next.Secrets[k] = v
		}
	}
	out.preview = settingsFrom(m, out.config, next)
	if req.DryRun {
		return out, nil
	}

	confirmed := map[string]string{}
	for _, ref := range m.MCPServers {
		if ref.Type != "http" && ref.Type != "sse" {
			continue
		}
		p := planServer(ref, digest, opts, out.preview)
		if !p.uses || p.reason != "" {
			continue
		}
		if err := mcpconns.CheckURL(p.server.URL, !s.allowPrivate()); err != nil {
			return change{}, fmt.Errorf("%w: %s: %s", ErrInvalid, ref.Name, strings.TrimPrefix(err.Error(), mcpconns.ErrInvalid.Error()+": "))
		}
		if err := mcpconns.ValidateSecrets(mcpconns.Secrets{Headers: p.server.Headers}); err != nil {
			return change{}, fmt.Errorf("%w: %s: %s", ErrInvalid, ref.Name, strings.TrimPrefix(err.Error(), mcpconns.ErrInvalid.Error()+": "))
		}
		if covered, fresh := unconfirmed(old.Confirmed[ref.Name], p.server.URL, p.secrets); !covered {
			if req.Addresses[ref.Name] != p.server.URL {
				return change{}, fmt.Errorf("%w: %s connects to %s", ErrConfirmAddress, ref.Name, p.server.URL)
			}
			for _, key := range fresh {
				if next.Secrets[key] != "" && req.Secrets[key] == "" {
					return change{}, fmt.Errorf("%w: %q for %s", ErrSecretAgain, key, origin(p.server.URL))
				}
			}
		}
		confirmed[ref.Name] = confirmation(p.server.URL, p.secrets)
	}
	next.Confirmed = confirmed
	var b [8]byte
	_, _ = rand.Read(b[:])
	next.Revision = hex.EncodeToString(b[:])
	out.preview = settingsFrom(m, out.config, next)

	if len(next.Secrets) == 0 && len(next.Confirmed) == 0 {
		return out, nil
	}
	sl, err := s.sealer(ctx)
	if err != nil {
		return change{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return change{}, err
	}
	out.sealed, err = sl.Seal(settingsAAD(us.Principal, us.InstallID), raw)
	return out, err
}

// serversFor returns the connectors' servers of a package for one person.
func (s *Service) serversFor(ctx context.Context, principal, installID, digest string, m Model) ([]RemoteServer, error) {
	us, err := s.st.UserState(ctx, principal, installID)
	if errors.Is(err, store.ErrNotFound) {
		us, err = store.UserState{Principal: principal, InstallID: installID}, nil
	}
	if err != nil {
		return nil, err
	}
	set, err := s.settings(ctx, m, us)
	if err != nil {
		return nil, err
	}
	servers, _ := RemoteServers(m, digest, set)
	return servers, nil
}
