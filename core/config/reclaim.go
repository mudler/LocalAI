package config

import (
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/xlog"
)

// ReclaimConfig is the storage reclaim settings: per category, the limits
// over which LocalAI deletes the least recently used items. Everything is off
// until a category is enabled. See docs/content/administration/storage-reclaim.md.
//
// It is read by the enforcer while a settings POST may rewrite it, so read
// it with ApplicationConfig.ReclaimSnapshot and write it with
// ApplicationConfig.SetReclaim.
type ReclaimConfig struct {
	// Interval is how often the enforcer checks the categories. 0 is
	// reclaim.DefaultInterval.
	Interval time.Duration
	Models   reclaim.Settings
	Outputs  reclaim.Settings
	Staging  reclaim.Settings
}

// For returns the settings of category c.
func (r ReclaimConfig) For(c reclaim.Category) reclaim.Settings {
	switch c {
	case reclaim.CategoryModels:
		return r.Models
	case reclaim.CategoryOutputs:
		return r.Outputs
	case reclaim.CategoryStaging:
		return r.Staging
	}
	return reclaim.Settings{}
}

// With returns r with the settings of category c replaced.
func (r ReclaimConfig) With(c reclaim.Category, s reclaim.Settings) ReclaimConfig {
	switch c {
	case reclaim.CategoryModels:
		r.Models = s
	case reclaim.CategoryOutputs:
		r.Outputs = s
	case reclaim.CategoryStaging:
		r.Staging = s
	}
	return r
}

// EffectiveInterval is the check interval, with the default applied.
func (r ReclaimConfig) EffectiveInterval() time.Duration {
	if r.Interval <= 0 {
		return reclaim.DefaultInterval
	}
	return r.Interval
}

// Validate checks the interval and every category.
func (r ReclaimConfig) Validate() error {
	if r.Interval != 0 {
		if err := reclaim.ValidateInterval(r.Interval); err != nil {
			return err
		}
	}
	for _, c := range reclaim.Categories {
		if err := r.For(c).Validate(c); err != nil {
			return err
		}
	}
	return nil
}

// ReclaimSnapshot returns a copy of the reclaim settings.
func (o *ApplicationConfig) ReclaimSnapshot() ReclaimConfig {
	o.reclaimMu.RLock()
	defer o.reclaimMu.RUnlock()
	return o.Reclaim
}

// SetReclaim changes the reclaim settings under the lock.
func (o *ApplicationConfig) SetReclaim(f func(*ReclaimConfig)) {
	o.reclaimMu.Lock()
	defer o.reclaimMu.Unlock()
	f(&o.Reclaim)
}

// WithReclaim sets the reclaim settings. A bad value is a start-up error in
// the CLI; ReclaimConfig.Validate reports it.
func WithReclaim(r ReclaimConfig) AppOption {
	return func(o *ApplicationConfig) { o.Reclaim = r }
}

// ValidateReclaimSettings checks the reclaim settings of s the way POST
// /api/settings does, so a value the server would ignore is refused with a
// message that says what is accepted.
func ValidateReclaimSettings(s RuntimeSettings) error {
	if s.ReclaimInterval != nil {
		d, err := time.ParseDuration(*s.ReclaimInterval)
		if err != nil {
			return fmt.Errorf("invalid reclaim_interval %q: use a duration such as 10m", *s.ReclaimInterval)
		}
		if err := reclaim.ValidateInterval(d); err != nil {
			return err
		}
	}
	for _, c := range reclaim.Categories {
		var cur reclaim.Settings
		sel := reclaimSelectors[c]
		if v := *sel.maxSize(&s); v != nil {
			cur.MaxSize = *v
		}
		if v := *sel.minFree(&s); v != nil {
			cur.MinFree = *v
		}
		if v := *sel.ttl(&s); v != nil {
			cur.TTL = *v
		}
		if v := *sel.policy(&s); v != nil {
			cur.Policy = *v
		}
		if err := cur.Validate(c); err != nil {
			return err
		}
	}
	return nil
}

// reclaimSel picks the fields of one category out of RuntimeSettings.
type reclaimSel struct {
	enabled                       func(*RuntimeSettings) **bool
	maxSize, minFree, ttl, policy func(*RuntimeSettings) **string
}

var reclaimSelectors = map[reclaim.Category]reclaimSel{
	reclaim.CategoryModels: {
		enabled: func(s *RuntimeSettings) **bool { return &s.ReclaimModelsEnabled },
		maxSize: func(s *RuntimeSettings) **string { return &s.ReclaimModelsMaxSize },
		minFree: func(s *RuntimeSettings) **string { return &s.ReclaimModelsMinFree },
		ttl:     func(s *RuntimeSettings) **string { return &s.ReclaimModelsTTL },
		policy:  func(s *RuntimeSettings) **string { return &s.ReclaimModelsPolicy },
	},
	reclaim.CategoryOutputs: {
		enabled: func(s *RuntimeSettings) **bool { return &s.ReclaimOutputsEnabled },
		maxSize: func(s *RuntimeSettings) **string { return &s.ReclaimOutputsMaxSize },
		minFree: func(s *RuntimeSettings) **string { return &s.ReclaimOutputsMinFree },
		ttl:     func(s *RuntimeSettings) **string { return &s.ReclaimOutputsTTL },
		policy:  func(s *RuntimeSettings) **string { return &s.ReclaimOutputsPolicy },
	},
	reclaim.CategoryStaging: {
		enabled: func(s *RuntimeSettings) **bool { return &s.ReclaimStagingEnabled },
		maxSize: func(s *RuntimeSettings) **string { return &s.ReclaimStagingMaxSize },
		minFree: func(s *RuntimeSettings) **string { return &s.ReclaimStagingMinFree },
		ttl:     func(s *RuntimeSettings) **string { return &s.ReclaimStagingTTL },
		policy:  func(s *RuntimeSettings) **string { return &s.ReclaimStagingPolicy },
	},
}

// reclaimFieldSpecs are the registry rows of the reclaim settings. They read
// and write through the lock of the config and take effect at the next check
// of the enforcer, so none needs a restart. The snapshot shows the effective
// value (the default when the user set none) so that a settings page shows
// what is in force, and an unset value is not mistaken for an env override.
func reclaimFieldSpecs() []fieldSpec {
	rows := []fieldSpec{
		withApply(field("reclaim_interval",
			func(s *RuntimeSettings) **string { return &s.ReclaimInterval },
			func(o *ApplicationConfig) string { return o.ReclaimSnapshot().EffectiveInterval().String() },
			func(o *ApplicationConfig, v string) {}),
			func(o *ApplicationConfig, s *RuntimeSettings) bool {
				d, err := time.ParseDuration(*s.ReclaimInterval)
				if err == nil {
					err = reclaim.ValidateInterval(d)
				}
				if err != nil {
					xlog.Warn("invalid reclaim_interval in runtime settings", "value", *s.ReclaimInterval, "error", err)
					return false
				}
				o.SetReclaim(func(r *ReclaimConfig) { r.Interval = d })
				return true
			}),
	}
	for _, c := range reclaim.Categories {
		rows = append(rows, reclaimCategoryRows(c, reclaimSelectors[c])...)
	}
	return rows
}

func reclaimCategoryRows(c reclaim.Category, sel reclaimSel) []fieldSpec {
	name := "reclaim_" + string(c) + "_"
	update := func(o *ApplicationConfig, f func(*reclaim.Settings)) {
		o.SetReclaim(func(r *ReclaimConfig) {
			s := r.For(c)
			f(&s)
			*r = r.With(c, s)
		})
	}
	// text builds a string row. get reads one string of the effective
	// settings, set writes the raw one, and check validates it.
	text := func(key string, pick func(*RuntimeSettings) **string, get func(reclaim.Settings) string, set func(*reclaim.Settings, string), check func(reclaim.Settings) error) fieldSpec {
		return withApply(field(name+key,
			pick,
			func(o *ApplicationConfig) string { return get(o.ReclaimSnapshot().For(c).Effective(c)) },
			func(o *ApplicationConfig, v string) { update(o, func(s *reclaim.Settings) { set(s, v) }) }),
			func(o *ApplicationConfig, s *RuntimeSettings) bool {
				v := **pick(s)
				var probe reclaim.Settings
				set(&probe, v)
				if err := check(probe); err != nil {
					xlog.Warn("invalid "+name+key+" in runtime settings", "error", err)
					return false
				}
				update(o, func(cur *reclaim.Settings) { set(cur, v) })
				return true
			})
	}
	return []fieldSpec{
		field(name+"enabled", sel.enabled,
			func(o *ApplicationConfig) bool { return o.ReclaimSnapshot().For(c).Enabled },
			func(o *ApplicationConfig, v bool) { update(o, func(s *reclaim.Settings) { s.Enabled = v }) }),
		text("max_size", sel.maxSize,
			func(s reclaim.Settings) string { return s.MaxSize },
			func(s *reclaim.Settings, v string) { s.MaxSize = v },
			func(s reclaim.Settings) error { return s.Validate(c) }),
		text("min_free", sel.minFree,
			func(s reclaim.Settings) string { return s.MinFree },
			func(s *reclaim.Settings, v string) { s.MinFree = v },
			func(s reclaim.Settings) error { return s.Validate(c) }),
		text("ttl", sel.ttl,
			func(s reclaim.Settings) string { return s.TTL },
			func(s *reclaim.Settings, v string) { s.TTL = v },
			func(s reclaim.Settings) error { return s.Validate(c) }),
		text("policy", sel.policy,
			func(s reclaim.Settings) string { return s.Policy },
			func(s *reclaim.Settings, v string) { s.Policy = v },
			func(s reclaim.Settings) error { return s.Validate(c) }),
	}
}

// The reclaim rows come in groups of five per category, so reclaim.go builds
// them with a loop and adds them to the registry.
func init() {
	runtimeSettingsFields = append(runtimeSettingsFields, reclaimFieldSpecs()...)
	// Each frontend reclaims the disk it runs on, so the settings are per instance.
	const reason = "reclaims the storage of this host's own disk"
	instanceSettingReasons["reclaim_interval"] = reason
	for _, c := range reclaim.Categories {
		for _, k := range []string{"enabled", "max_size", "min_free", "ttl", "policy"} {
			instanceSettingReasons["reclaim_"+string(c)+"_"+k] = reason
		}
	}
}

// reclaimSource lets the enforcer read the live settings: every call takes a
// fresh snapshot, so a change in Settings applies at the next check.
type reclaimSource struct{ o *ApplicationConfig }

func (s reclaimSource) Interval() time.Duration { return s.o.ReclaimSnapshot().EffectiveInterval() }

func (s reclaimSource) Settings(c reclaim.Category) reclaim.Settings {
	return s.o.ReclaimSnapshot().For(c)
}

// ReclaimSettingsSource returns the live reclaim settings for the enforcer.
func (o *ApplicationConfig) ReclaimSettingsSource() reclaim.SettingsSource {
	return reclaimSource{o}
}
