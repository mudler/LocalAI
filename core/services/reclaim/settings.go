package reclaim

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultInterval is how often the enforcer checks the categories.
	DefaultInterval = 10 * time.Minute
	// MinInterval is the shortest interval a setting may have.
	MinInterval = 10 * time.Second
	// DefaultGracePeriod protects an item that was written or asked for this
	// short ago.
	DefaultGracePeriod = 10 * time.Minute
	// MinTTL is the shortest time to live a setting may have. A shorter one
	// would delete a file that a request is still about to serve, and a
	// generation that runs longer than the time to live can lose its output.
	MinTTL = time.Hour
)

// Settings are the settings of one category, as the user wrote them. The
// strings keep the user's spelling so that a settings page can show it back.
// An empty string is "not set": Effective fills in the default.
type Settings struct {
	// Enabled switches the category on. Off by default: nothing is deleted.
	Enabled bool
	// MaxSize is the cap of the category, such as "200GB". Empty: no cap.
	MaxSize string
	// MinFree is the free-space floor of the disk: "10%", "50GB" or "auto". Empty:
	// the default of the category. "0" switches the floor off.
	MinFree string
	// TTL is how long an item may stay unused, such as "7d" or "6h". Empty:
	// the default of the category. "0" switches it off.
	TTL string
	// Policy is the deletion order. Empty: "lru".
	Policy string
}

// DefaultMinFree is the free-space floor of a category when none is set:
// "auto" for models, the low watermark of the disk prompt cache (15% of the
// disk, between 10 GiB and 50 GiB), and none for the others.
func DefaultMinFree(c Category) string {
	if c == CategoryModels {
		return MinFreeAuto
	}
	return ""
}

// DefaultTTL is the time to live of a category when none is set: 7 days for
// outputs, 6 hours for staged files, none for models.
func DefaultTTL(c Category) string {
	switch c {
	case CategoryOutputs:
		return "7d"
	case CategoryStaging:
		return "6h"
	}
	return ""
}

// Effective returns s with the defaults of category c filled in for every
// field that is empty. The result is what the enforcer uses.
func (s Settings) Effective(c Category) Settings {
	if s.MinFree == "" {
		s.MinFree = DefaultMinFree(c)
	}
	if s.TTL == "" {
		s.TTL = DefaultTTL(c)
	}
	if s.Policy == "" {
		s.Policy = string(DefaultPolicy)
	}
	return s
}

// Validate checks every field. The error names the field and says what is
// accepted.
func (s Settings) Validate(c Category) error {
	if _, err := ParseCategory(string(c)); err != nil {
		return err
	}
	if _, err := ParseSize(s.MaxSize); err != nil {
		return fmt.Errorf("%s max_size: %w", c, err)
	}
	if _, err := ParseMinFree(s.MinFree); err != nil {
		return fmt.Errorf("%s min_free: %w", c, err)
	}
	ttl, err := ParseTTL(s.TTL)
	if err != nil {
		return fmt.Errorf("%s ttl: %w", c, err)
	}
	// "0" switches the time to live off. Any other value must reach the
	// floor, also one that is so small that it rounds down to 0.
	if t := strings.TrimSpace(s.TTL); t != "" && t != "0" && ttl < MinTTL {
		return fmt.Errorf("%s ttl %q is too short: it must be at least %s, or 0 to switch it off", c, t, MinTTL)
	}
	if _, err := ParsePolicy(s.Policy); err != nil {
		return fmt.Errorf("%s policy: %w", c, err)
	}
	return nil
}

// Resolve returns the policy and the limits of category c, with defaults
// applied. It does not look at Enabled: a caller that finds the category
// disabled must not call BuildPlan at all.
func (s Settings) Resolve(c Category) (Policy, Limits, error) {
	if err := s.Validate(c); err != nil {
		return "", Limits{}, err
	}
	e := s.Effective(c)
	var l Limits
	l.MaxSize, _ = ParseSize(e.MaxSize)
	l.MinFree, _ = ParseMinFree(e.MinFree)
	l.TTL, _ = ParseTTL(e.TTL)
	p, _ := ParsePolicy(e.Policy)
	return p, l, nil
}

// ValidateInterval checks the check interval of the enforcer.
func ValidateInterval(d time.Duration) error {
	if d < MinInterval {
		return fmt.Errorf("reclaim_interval must be at least %s", MinInterval)
	}
	return nil
}
