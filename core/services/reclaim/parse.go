package reclaim

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/vrambudget"
)

// ParseSize parses the maximum size of a category: "200GB", "500GiB",
// "1TB" or a whole number of bytes. Empty means no cap and gives 0.
func ParseSize(s string) (int64, error) {
	n, err := vrambudget.ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: use an amount such as 200GB, 500GiB or a number of bytes", s)
	}
	if n > math.MaxInt64 {
		return 0, fmt.Errorf("invalid size %q: too large", s)
	}
	return int64(n), nil
}

// MinFreeAuto is the value of a floor that follows the low watermark of the
// disk prompt cache.
const MinFreeAuto = "auto"

// ParseMinFree parses a free-space floor: a percentage of the disk ("10%"),
// an amount ("50GB") or "auto", the low watermark of the disk prompt cache
// (15% of the disk, between 10 GiB and 50 GiB). Empty, "0" and "0%" mean no
// floor. A percentage above 100 is an error.
func ParseMinFree(s string) (MinFree, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, MinFreeAuto) {
		return MinFree{Auto: true}, nil
	}
	if p, ok := strings.CutSuffix(s, "%"); ok {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 100 {
			return MinFree{}, fmt.Errorf("invalid min_free %q: a percentage must be from 0%% to 100%%", s)
		}
		return MinFree{Percent: v}, nil
	}
	n, err := ParseSize(s)
	if err != nil {
		return MinFree{}, fmt.Errorf("invalid min_free %q: use a percentage such as 10%% or an amount such as 50GB, or auto", s)
	}
	return MinFree{Bytes: n}, nil
}

// ParseTTL parses a time to live. It takes the durations of time.ParseDuration
// and also days: "7d", "36h", "90m". Empty and "0" mean none and give 0.
func ParseTTL(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		v, err := strconv.ParseFloat(days, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v*24 > float64(math.MaxInt64/int64(time.Hour)) {
			return 0, fmt.Errorf("invalid ttl %q: use a duration such as 7d, 36h or 90m", s)
		}
		d = time.Duration(v * float64(24*time.Hour))
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("invalid ttl %q: use a duration such as 7d, 36h or 90m", s)
		}
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid ttl %q: must not be negative", s)
	}
	return d, nil
}
