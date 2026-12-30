// Package gate decides whether a request waits for the pull of a prompt cache
// entry. A wait is only worth it when the transfer is clearly shorter than
// computing the prompt again, and the estimates of both can be wrong, so the
// wait is bounded and a running transfer is checked against the estimate.
package gate

import (
	"cmp"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

const (
	// margin is the share of the recompute time a transfer must stay under
	// for a request to wait for it.
	margin = 0.8
	// maxGrowth bounds how much longer than the prompt an entry may be and
	// still be waited for: a much longer one is from a conversation this
	// request does not continue, such as the first turn of a new one.
	maxGrowth = 1.5
)

// The outcomes of a decision, as in workerctl.PromptCachePullReply.
const (
	outcomePulled     = "pulled"
	outcomeBackground = "background"
	outcomeSlower     = "slower"
	outcomeNoMatch    = "no_match"
)

// Input is what the decision needs.
type Input struct {
	Entries      []workerctl.PromptCacheEntryRef // compat already checked, newest first
	PromptTokens int64                           // 0 = unknown
	LocalTPS     float64                         // prefill speed of this node, 0 = not measured
	LinkBps      float64                         // bytes per second, 0 = not measured
	MaxWait      time.Duration
}

// Plan says which entries of Input to take, in order, and how long the request
// may wait for them; 0 is a pull in the background. Wait is not the estimate of
// the transfer but the bound at which waiting stops paying off, so a transfer
// a little slower than estimated still completes.
type Plan struct {
	Take    []int
	Wait    time.Duration
	Outcome string
}

// Decide plans a pull. The request waits when the entries it takes arrive
// together within the margin and the cap; it cannot tell which entry is the
// one of its conversation, so the newest ones come first.
func Decide(in Input) Plan {
	var usable, waited []int
	var total, wait time.Duration
	slower := false
	for i, e := range in.Entries {
		transfer, again := estimate(in, e)
		if again > 0 && transfer > again {
			slower = true
			continue
		}
		usable = append(usable, i)
		if again > 0 && total+transfer < time.Duration(margin*float64(again)) && total+transfer <= in.MaxWait {
			if len(waited) == 0 {
				wait = min(again, in.MaxWait)
			}
			waited, total = append(waited, i), total+transfer
		}
	}
	switch {
	case len(waited) > 0:
		return Plan{Take: waited, Wait: wait, Outcome: outcomePulled}
	case len(usable) > 0:
		return Plan{Take: usable, Outcome: outcomeBackground}
	case slower:
		return Plan{Outcome: outcomeSlower}
	}
	return Plan{Outcome: outcomeNoMatch}
}

// estimate gives the time to transfer e and the time to compute again what it
// saves. Both are 0 when they cannot be compared.
func estimate(in Input, e workerctl.PromptCacheEntryRef) (transfer, again time.Duration) {
	tps := cmp.Or(in.LocalTPS, e.PrefillTPS)
	if in.PromptTokens <= 0 || e.NTokens <= 0 || tps <= 0 || in.LinkBps <= 0 ||
		float64(e.NTokens) > maxGrowth*float64(in.PromptTokens) {
		return 0, 0
	}
	return seconds(float64(e.Size) / in.LinkBps), seconds(float64(min(in.PromptTokens, e.NTokens)) / tps)
}

func seconds(s float64) time.Duration {
	return time.Duration(s * float64(time.Second))
}

// Overrun says that a transfer which moved done of total bytes in elapsed will
// take longer than computing the prompt again.
func Overrun(elapsed time.Duration, done, total int64, recompute time.Duration) bool {
	if done <= 0 || recompute <= 0 {
		return false
	}
	return float64(elapsed)*float64(total)/float64(done) > float64(recompute)
}
