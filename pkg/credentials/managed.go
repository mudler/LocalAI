package credentials

import (
	"errors"
	"slices"
)

// ManagedRule is a basic auth rule that LocalAI keeps for a host, beside the
// operator's credentials file. It is sent over https only.
type ManagedRule struct {
	// Host is a normalised host or host:port name.
	Host, Username, Password string
	// AllowedHosts are the other hosts the same add-on may use now, such as
	// the token server of its registry.
	AllowedHosts []string
}

// NewManaged builds a store of managed rules. Its errors name no value.
func NewManaged(rules []ManagedRule) (*Store, error) {
	s := &Store{}
	for _, r := range rules {
		c, err := newCredential(fileEntry{Match: "https://" + r.Host, Username: r.Username, Password: r.Password}, nil)
		if err != nil {
			return nil, errors.New("invalid managed credential rule")
		}
		c.managed, c.allowed = true, slices.Clone(r.AllowedHosts)
		s.creds = append(s.creds, c)
	}
	return s, nil
}

// Merge returns the operator's rules followed by the managed ones. Of two
// rules with the same path the first wins, so the operator's own rule for a
// host is never replaced. Managed rules already in operator are dropped.
func Merge(operator, managed *Store) *Store {
	out := &Store{}
	if operator != nil {
		for _, c := range operator.creds {
			if !c.managed {
				out.creds = append(out.creds, c)
			}
		}
	}
	if managed != nil {
		out.creds = append(out.creds, managed.creds...)
	}
	return out
}
