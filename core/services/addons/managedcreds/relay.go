package managedcreds

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// RelayStatus is what may be said of a stored relay token: that there is one
// and when it changed, never the token.
type RelayStatus struct {
	RelayID   string `json:"relayId"`
	Host      string `json:"host"`
	Present   bool   `json:"present"`
	ChangedAt string `json:"changedAt,omitempty"`
}

// SetRelayFor stores the enrolment token of a relay for the package with this
// grant key. host is the host of the relay address; the caller has checked
// that the add-on may name it, and the permit is asked again here. A token is
// kept apart from the registry rules: it is read with RelayToken and is never
// sent to a registry.
func (m *Manager) SetRelayFor(addonID, key, host, relayID, token string) error {
	host, err := NormalizeHost(host)
	if err != nil {
		return err
	}
	if addonID == "" || !validSecret(relayID, token) {
		return fmt.Errorf("%w: a relay ID and a token are required, without control characters, and an ID holds no colon", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return ErrUnavailable
	}
	if m.allowed != nil && !slices.Contains(m.allowed(addonID, key), host) {
		return ErrForbidden
	}
	isRelay := func(r rule) bool { return r.Kind == KindRelay && r.Username == relayID }
	next := slices.DeleteFunc(slices.Clone(m.rules), func(r rule) bool { return isRelay(r) && r.AddonID == addonID })
	if slices.ContainsFunc(next, isRelay) || len(next) >= maxRules {
		return ErrConflict
	}
	next = append(next, rule{AddonID: addonID, Key: key, Kind: KindRelay, Host: host, Username: relayID, Password: token, ChangedAt: time.Now().UTC().Format(time.RFC3339Nano)})
	if err := m.write(next); err != nil {
		return err
	}
	m.rules = next
	return nil
}

// DeleteRelay removes the token an add-on set for a relay. Removing what is
// not there succeeds.
func (m *Manager) DeleteRelay(addonID, relayID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return ErrUnavailable
	}
	next := slices.DeleteFunc(slices.Clone(m.rules), func(r rule) bool {
		return r.Kind == KindRelay && r.AddonID == addonID && r.Username == relayID
	})
	if len(next) == len(m.rules) {
		return nil
	}
	if err := m.write(next); err != nil {
		return err
	}
	m.rules = next
	return nil
}

// RelayStatusFor lists the relay tokens that the package with this grant key
// set.
func (m *Manager) RelayStatusFor(addonID, key string) []RelayStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RelayStatus
	for _, r := range m.rules {
		if r.Kind == KindRelay && r.AddonID == addonID && r.Key == key {
			out = append(out, RelayStatus{RelayID: r.Username, Host: r.Host, Present: true, ChangedAt: r.ChangedAt})
		}
	}
	slices.SortFunc(out, func(a, b RelayStatus) int { return strings.Compare(a.RelayID, b.RelayID) })
	return out
}

// RelayToken returns the token held for a relay, when the add-on that set it
// may still name the host. host is the host of the relay's address as it is
// now: a token is given only for the host it was set for, so a relay that
// moved to another host is sent nothing. The caller must not store or log it.
func (m *Manager) RelayToken(relayID, host string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return "", false
	}
	for _, r := range m.rules {
		if r.Kind != KindRelay || r.Username != relayID || r.Host != host {
			continue
		}
		if m.allowed != nil && !slices.Contains(m.allowed(r.AddonID, r.Key), r.Host) {
			continue
		}
		return r.Password, true
	}
	return "", false
}

// DropRelaysWhere removes the relay tokens for which keep answers false, and
// returns how many it removed. The host calls it when the relay list changed,
// with the list as it is now.
func (m *Manager) DropRelaysWhere(keep func(relayID, host string) bool) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return 0, ErrUnavailable
	}
	next := slices.DeleteFunc(slices.Clone(m.rules), func(r rule) bool {
		return r.Kind == KindRelay && !keep(r.Username, r.Host)
	})
	n := len(m.rules) - len(next)
	if n == 0 {
		return 0, nil
	}
	if err := m.write(next); err != nil {
		return 0, err
	}
	m.rules = next
	return n, nil
}
