// SPDX-License-Identifier: MIT

// Package managedcreds keeps the registry credentials that add-ons set, in a
// file LocalAI owns, and merges them with the operator's credential rules.
// No error, log line or listing of this package holds a username or password.
package managedcreds

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/mudler/xlog"
	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/credentials"
)

var (
	// ErrInvalid is a host, username or password that cannot be stored.
	ErrInvalid = errors.New("invalid registry credential")
	// ErrConflict is a host that another add-on already holds.
	ErrConflict = errors.New("another add-on holds the credential of this host")
	// ErrForbidden is a set by an add-on that may not write this host now.
	ErrForbidden = errors.New("this add-on may not set the credential of this host")
	// ErrUnavailable is a managed file that cannot be read or written.
	ErrUnavailable = errors.New("the managed credential file cannot be used")
)

const (
	maxUsername = 256
	maxPassword = 4096
	maxRules    = 256
	maxFile     = 2 << 20
	// KindRelay marks the rule of a relay enrolment token.
	KindRelay = "relay"
)

// rule is one stored credential. It is comparable, so a change of the active
// set is found with ==.
type rule struct {
	AddonID string `yaml:"addon"`
	// Key is the grant key of the package that set it.
	Key string `yaml:"key,omitempty"`
	// Kind is "" for a registry credential and KindRelay for the enrolment
	// token of a relay. A relay rule is never a registry credential: its
	// username is the relay peer ID and its password the token.
	Kind      string `yaml:"kind,omitempty"`
	Host      string `yaml:"host"`
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
	ChangedAt string `yaml:"changedAt"`
}

// String and GoString keep a rule that reaches a format call from printing
// its secret.
func (r rule) String() string   { return fmt.Sprintf("rule(%s, %s)", r.AddonID, r.Host) }
func (r rule) GoString() string { return r.String() }

// activeRule is a rule in use and the other hosts it may be sent to.
type activeRule struct {
	rule
	others string
}

type document struct {
	Version int    `yaml:"version"`
	Rules   []rule `yaml:"rules"`
}

// HostStatus is what may be said about a stored credential.
type HostStatus struct {
	Host      string `json:"host"`
	Present   bool   `json:"present"`
	ChangedAt string `json:"changedAt,omitempty"`
}

// Installed is what the add-on journal says of an installed add-on.
type Installed struct {
	Key     string
	Enabled bool
}

// Option configures Open.
type Option func(*Manager)

// WithAllowed sets the question asked before a rule is stored and before it
// is used: the hosts the add-on may use now with this package. A rule of a host
// that is not among them stays in the file and is sent nowhere. The others are
// the hosts a rule may also be sent to, such as the token server of its
// registry. Without the option every rule applies to its own host.
func WithAllowed(allowed func(addonID, key string) []string) Option {
	return func(m *Manager) { m.allowed = allowed }
}

// WithOnChange sets what runs after the rules in use changed. It must not
// block and must not call the Manager.
func WithOnChange(f func()) Option { return func(m *Manager) { m.onChange = f } }

// Manager owns the managed credential file of one process.
type Manager struct {
	path     string
	operator *credentials.Store
	allowed  func(addonID, key string) []string
	onChange func()

	mu    sync.Mutex
	rules []rule
	// active are the rules the default store holds now.
	active []activeRule
	// broken is set for a file that cannot be read. It is then left as it is,
	// so the operator can repair it.
	broken bool
}

// NormalizeHost returns the one spelling of a host or host:port name.
func NormalizeHost(s string) (string, error) {
	h, ok := contract.NormalizeCredentialHost(s)
	if !ok {
		// The value is not echoed: a pasted URL may hold a password.
		return "", fmt.Errorf("%w: a host is a host or host:port name, without scheme, path, wildcard, user or spaces", ErrInvalid)
	}
	return h, nil
}

// Open reads the file, if there is one, and installs the merge of the
// operator's rules and the managed ones as the default credential store. The
// Manager is returned and usable also when the error is not nil: a damaged
// file only means that no managed rule applies.
func Open(path string, operator *credentials.Store, opts ...Option) (*Manager, error) {
	m := &Manager{path: path, operator: operator}
	for _, o := range opts {
		o(m)
	}
	err := m.load()
	m.broken = err != nil
	m.Refresh()
	return m, err
}

func (m *Manager) load() error {
	info, err := os.Lstat(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return fmt.Errorf("%w: not a readable regular file", ErrUnavailable)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(m.path, 0o600); err != nil {
			return fmt.Errorf("%w: others can read it and its mode cannot be changed", ErrUnavailable)
		}
	}
	// #nosec G304 -- the path is under the data directory of this host.
	data, err := os.ReadFile(m.path)
	if err != nil {
		return fmt.Errorf("%w: read failed", ErrUnavailable)
	}
	var d document
	// The decoder quotes values, which here are secrets: its text is dropped.
	if yaml.Unmarshal(data, &d) != nil || d.Version != 1 || len(d.Rules) > maxRules {
		return fmt.Errorf("%w: it is not a valid document", ErrUnavailable)
	}
	for _, r := range d.Rules {
		if h, err := NormalizeHost(r.Host); err != nil || h != r.Host || r.AddonID == "" || !validSecret(r.Username, r.Password) || (r.Kind != "" && r.Kind != KindRelay) {
			return fmt.Errorf("%w: it holds an invalid rule", ErrUnavailable)
		}
	}
	m.rules = d.Rules
	return nil
}

func validSecret(username, password string) bool {
	// A colon ends the user name of basic auth.
	return username != "" && password != "" && len(username) <= maxUsername && len(password) <= maxPassword &&
		!strings.Contains(username, ":") && !strings.ContainsFunc(username, unicode.IsControl) && !strings.ContainsFunc(password, unicode.IsControl)
}

// write replaces the file. The temporary file is created with mode 0600, so
// the content is at no moment readable by others.
func (m *Manager) write(rules []rule) (err error) {
	if m.broken {
		return ErrUnavailable
	}
	data, err := yaml.Marshal(document{Version: 1, Rules: rules})
	if err != nil {
		return ErrUnavailable
	}
	dir := filepath.Dir(m.path)
	if err = os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	f, err := os.CreateTemp(dir, ".addon-credentials-*")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			err = fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), m.path)
}

// Set stores the credential of a host for an add-on. The caller has checked
// that the add-on may set it.
func (m *Manager) Set(addonID, host, username, password string) error {
	return m.SetFor(addonID, "", host, username, password)
}

// SetFor is Set for the package with this grant key. The rule is removed when
// a package of another key takes the place of that one.
func (m *Manager) SetFor(addonID, key, host, username, password string) error {
	host, err := NormalizeHost(host)
	if err != nil {
		return err
	}
	if addonID == "" || !validSecret(username, password) {
		return fmt.Errorf("%w: username and password are required, without control characters, and a username holds no colon", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Asked again under the lock that Sync takes: what the caller was allowed
	// when its call arrived may be gone with an uninstall or a revoke since.
	if m.allowed != nil && !slices.Contains(m.allowed(addonID, key), host) {
		return ErrForbidden
	}
	next := slices.DeleteFunc(slices.Clone(m.rules), func(r rule) bool { return r.Kind == "" && r.AddonID == addonID && r.Host == host })
	if slices.ContainsFunc(next, func(r rule) bool { return r.Kind == "" && r.Host == host }) {
		return ErrConflict
	}
	if len(next) >= maxRules {
		return ErrConflict
	}
	next = append(next, rule{AddonID: addonID, Key: key, Host: host, Username: username, Password: password, ChangedAt: time.Now().UTC().Format(time.RFC3339Nano)})
	if err := m.write(next); err != nil {
		return err
	}
	m.rules = next
	m.apply()
	return nil
}

// Delete removes the credential an add-on set for a host. Deleting what is not
// there succeeds.
func (m *Manager) Delete(addonID, host string) error {
	host, err := NormalizeHost(host)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return ErrUnavailable
	}
	next := slices.DeleteFunc(slices.Clone(m.rules), func(r rule) bool { return r.Kind == "" && r.AddonID == addonID && r.Host == host })
	if len(next) == len(m.rules) {
		return nil
	}
	if err := m.write(next); err != nil {
		return err
	}
	m.rules = next
	m.apply()
	return nil
}

// Status lists the stored credentials of an add-on.
func (m *Manager) Status(addonID string) []HostStatus {
	return m.status(func(r rule) bool { return r.AddonID == addonID })
}

// StatusFor lists those that the package with this grant key set.
func (m *Manager) StatusFor(addonID, key string) []HostStatus {
	return m.status(func(r rule) bool { return r.AddonID == addonID && r.Key == key })
}

func (m *Manager) status(match func(rule) bool) []HostStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []HostStatus
	for _, r := range m.rules {
		if r.Kind == "" && match(r) {
			out = append(out, HostStatus{Host: r.Host, Present: Sendable(r.Host), ChangedAt: r.ChangedAt})
		}
	}
	slices.SortFunc(out, func(a, b HostStatus) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// Sendable reports whether registry pulls can carry the credential of host.
// The registry clients reach a loopback or private-network name over plain
// HTTP, which never carries a managed credential.
func Sendable(host string) bool {
	r, err := name.NewRegistry(host)
	return err != nil || r.Scheme() != "http"
}

// Remove deletes every rule of an add-on.
func (m *Manager) Remove(addonID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drop(func(r rule) bool { return r.AddonID == addonID })
}

// Sync follows the add-on journal: the rules of an add-on that is not
// installed or is disabled, and those a package of another grant key set, are
// deleted. It then applies the permit again.
func (m *Manager) Sync(installed map[string]Installed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drop(func(r rule) bool {
		in, ok := installed[r.AddonID]
		return !ok || !in.Enabled || in.Key != r.Key
	})
}

// drop removes rules. They stop applying also when the file cannot be
// written; Sync removes them again at the next start.
func (m *Manager) drop(match func(rule) bool) {
	next := slices.DeleteFunc(slices.Clone(m.rules), match)
	if len(next) != len(m.rules) {
		m.rules = next
		if err := m.write(next); err != nil {
			xlog.Warn("Could not remove registry credentials from the managed file", "error", err)
		}
	}
	m.apply()
}

// Refresh asks the permit again and installs the result.
func (m *Manager) Refresh() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apply()
}

// apply installs the default store when the rules in use changed. The caller
// holds mu.
func (m *Manager) apply() {
	var active []activeRule
	for _, r := range m.rules {
		if r.Kind != "" {
			// Not a registry rule: RelayToken reads it.
			continue
		}
		a := activeRule{rule: r}
		if m.allowed != nil {
			hosts := m.allowed(r.AddonID, r.Key)
			if !slices.Contains(hosts, r.Host) {
				continue
			}
			a.others = strings.Join(hosts, " ")
		}
		active = append(active, a)
	}
	if slices.Equal(active, m.active) {
		return
	}
	managed := make([]credentials.ManagedRule, len(active))
	for i, a := range active {
		managed[i] = credentials.ManagedRule{Host: a.Host, Username: a.Username, Password: a.Password, AllowedHosts: strings.Fields(a.others)}
	}
	store, err := credentials.NewManaged(managed)
	if err != nil {
		xlog.Warn("Could not apply the managed registry credentials", "error", err)
		return
	}
	credentials.SetDefault(credentials.Merge(m.operator, store))
	m.active = active
	if m.onChange != nil {
		m.onChange()
	}
}

// String keeps the Manager from printing its rules.
func (m *Manager) String() string { return "managedcreds.Manager" }

// GoString does the same for %#v.
func (m *Manager) GoString() string { return m.String() }

// RequiresReauthorization reports registry or relay credentials without
// exposing the hosts or credentials to a recovery preview.
func (m *Manager) RequiresReauthorization(addonID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.rules, func(r rule) bool { return r.AddonID == addonID })
}
