package config

import (
	"fmt"
	"math"
	"strings"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/vrambudget"
)

// VRAMRequirementConfig declares the minimum free GPU memory required before
// loading this model when vram_requirement_eviction is enabled.
type VRAMRequirementConfig struct {
	// PerGPU is the minimum free memory each required GPU must have (for
	// example "11GiB" or "12GB"). Explicit size units are required.
	PerGPU string `yaml:"per_gpu,omitempty" json:"per_gpu,omitempty"`
	// Total is the minimum combined free memory across the top-k eligible
	// GPUs (for example "24GiB"). Explicit size units are required.
	Total string `yaml:"total,omitempty" json:"total,omitempty"`
	// GPUs is the number of eligible GPUs required. When 0, defaults are
	// derived from tensor_parallel_size and which size fields are set.
	GPUs int `yaml:"gpus,omitempty" json:"gpus,omitempty"`
}

// Known size unit suffixes accepted by vrambudget.ParseSize. Checking these
// explicitly prevents bare numbers such as "11" from being silently treated
// as 11 bytes.
var vramSizeUnits = []string{"KIB", "MIB", "GIB", "TIB", "KB", "MB", "GB", "TB", "B"}

func hasVRAMSizeUnit(s string) bool {
	upper := strings.ToUpper(s)
	for _, unit := range vramSizeUnits {
		if strings.HasSuffix(upper, unit) {
			return true
		}
	}
	return false
}

func parseVRAMRequirementSize(field, raw string) (uint64, error) {
	if raw == "" {
		return 0, nil
	}
	s := strings.TrimSpace(raw)
	if !hasVRAMSizeUnit(s) {
		return 0, fmt.Errorf("%s: %q must include a size unit such as GiB, GB, MiB, or MB", field, raw)
	}
	bytes, err := vrambudget.ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", field, err)
	}
	if bytes == 0 {
		return 0, fmt.Errorf("%s: %q must be greater than zero", field, raw)
	}
	return bytes, nil
}

// ResolveVRAMRequirement parses and validates c.VRAMRequirement and applies
// default GPU-count rules from c.TensorParallelSize.
func (c *ModelConfig) ResolveVRAMRequirement() (model.VRAMRequirement, error) {
	if c == nil || c.VRAMRequirement == nil {
		return model.VRAMRequirement{}, nil
	}
	r := c.VRAMRequirement
	if r.GPUs < 0 {
		return model.VRAMRequirement{}, fmt.Errorf("vram_requirement.gpus: %d must not be negative", r.GPUs)
	}
	perGPU, err := parseVRAMRequirementSize("vram_requirement.per_gpu", r.PerGPU)
	if err != nil {
		return model.VRAMRequirement{}, err
	}
	total, err := parseVRAMRequirementSize("vram_requirement.total", r.Total)
	if err != nil {
		return model.VRAMRequirement{}, err
	}
	if r.GPUs > 0 && perGPU == 0 && total == 0 {
		return model.VRAMRequirement{}, fmt.Errorf("vram_requirement.gpus: requires per_gpu or total to be set")
	}
	if perGPU == 0 && total == 0 {
		return model.VRAMRequirement{}, nil
	}

	gpus := r.GPUs
	if gpus == 0 {
		if total > 0 {
			if c.TensorParallelSize > 1 {
				gpus = c.TensorParallelSize
			} else {
				// 0 means all eligible GPUs, resolved by the watchdog.
				gpus = 0
			}
		} else {
			if c.TensorParallelSize > 1 {
				gpus = c.TensorParallelSize
			} else {
				gpus = 1
			}
		}
	}

	if perGPU > 0 && total > 0 {
		if gpus == 1 && total != perGPU {
			return model.VRAMRequirement{}, fmt.Errorf("vram_requirement: when gpus is 1, total (%s) must equal per_gpu (%s)", r.Total, r.PerGPU)
		}
		if gpus > 1 && (uint64(gpus) > math.MaxUint64/perGPU || total < uint64(gpus)*perGPU) {
			return model.VRAMRequirement{}, fmt.Errorf("vram_requirement: total (%s) must be at least gpus (%d) * per_gpu (%s)", r.Total, gpus, r.PerGPU)
		}
	}

	return model.VRAMRequirement{
		PerGPU: perGPU,
		Total:  total,
		GPUs:   gpus,
	}, nil
}

func (c *ModelConfig) validateVRAMRequirement() error {
	_, err := c.ResolveVRAMRequirement()
	return err
}
