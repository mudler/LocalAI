package promptcachesvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// WireSettings turns the settings of the frontends into what a worker
// applies. authOn and users feed the automatic per-user quota, which the
// worker computes from its own cap. optOut are the models (model16) kept out
// of the cluster copy. Version is a hash of the values, so every
// frontend gives the same version for the same settings without a counter.
func WireSettings(c config.PromptCacheConfig, authOn bool, users int, optOut ...string) workerctl.PromptCacheSettings {
	s := workerctl.PromptCacheSettings{
		Disabled:        c.DiskDisabled,
		MaxSizeMiB:      c.MaxSizeMiB,
		TTLSeconds:      int64(c.TTL / time.Second),
		UserQuotaMiB:    c.UserQuotaMiB,
		MinTokens:       c.MinTokens,
		Shared:          c.Shared,
		LowFreeMiB:      c.LowFreeMiB,
		CriticalFreeMiB: c.CriticalFreeMiB,
		ReclaimOff:      c.ReclaimDisabled,
		ReclaimDryRun:   c.ReclaimDryRun,
		AuthOn:          authOn,
		Users:           users,
	}
	if c.Cluster && !c.DiskDisabled {
		sorted := slices.Clone(optOut)
		slices.Sort(sorted)
		s.Cluster = &workerctl.PromptCacheCluster{UploadMbps: c.ClusterUploadMbps, OptOut: slices.Compact(sorted)}
	}
	return versioned(s)
}

// ForNode is the cluster settings as one worker gets them: lowFreeMiB, when
// above 0, is the low mark an administrator set for that worker. The version
// covers it, so a change reaches the worker like any change of settings, and
// a worker of an older version applies it with no change.
func ForNode(s workerctl.PromptCacheSettings, lowFreeMiB int) workerctl.PromptCacheSettings {
	if lowFreeMiB <= 0 {
		return s
	}
	s.LowFreeMiB = lowFreeMiB
	return versioned(s)
}

func versioned(s workerctl.PromptCacheSettings) workerctl.PromptCacheSettings {
	s.Version = ""
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	s.Version = hex.EncodeToString(sum[:8])
	return s
}

// ConfigOf is the configuration a worker runs from the settings it was sent.
// A value the frontends left at zero takes its default.
func ConfigOf(s workerctl.PromptCacheSettings) config.PromptCacheConfig {
	c := config.DefaultPromptCacheConfig()
	c.DiskDisabled = s.Disabled
	c.MaxSizeMiB = s.MaxSizeMiB
	if s.TTLSeconds > 0 {
		c.TTL = time.Duration(s.TTLSeconds) * time.Second
	}
	c.UserQuotaMiB = s.UserQuotaMiB
	if s.MinTokens > 0 {
		c.MinTokens = s.MinTokens
	}
	c.Shared = s.Shared
	c.LowFreeMiB = s.LowFreeMiB
	c.CriticalFreeMiB = s.CriticalFreeMiB
	c.ReclaimDisabled = s.ReclaimOff
	c.ReclaimDryRun = s.ReclaimDryRun
	if s.Cluster != nil {
		c.Cluster = true
		c.ClusterUploadMbps = s.Cluster.UploadMbps
	}
	return c
}
