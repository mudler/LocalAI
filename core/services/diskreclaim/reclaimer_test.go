package diskreclaim

import (
	"context"
	"errors"
	"testing"
	"time"
)

const gib = int64(1) << 30

// fakeSource lists fixed candidates and records what was deleted. Deleting
// frees disk through the shared fake disk.
type fakeSource struct {
	tier    Tier
	cands   []Candidate
	skip    map[string]bool
	deleted []string
	disk    *fakeDisk
}

func (f *fakeSource) Tier() Tier { return f.tier }
func (f *fakeSource) Candidates(context.Context) ([]Candidate, error) {
	return f.cands, nil
}
func (f *fakeSource) Delete(_ context.Context, c Candidate) error {
	if f.skip[c.ID] {
		return ErrSkipped
	}
	f.deleted = append(f.deleted, c.ID)
	f.disk.free += c.Size
	return nil
}

type fakeDisk struct{ free, low int64 }

func (d *fakeDisk) read() (Disk, bool) { return Disk{Free: uint64(d.free), Low: uint64(d.low)}, true }

func cand(id string, gibs int64) Candidate {
	return Candidate{ID: id, Size: gibs * gib, LastUsed: time.Unix(1, 0)}
}

func newRig(free, low int64, set Settings) (*Reclaimer, *fakeDisk, map[Tier]*fakeSource) {
	d := &fakeDisk{free: free * gib, low: low * gib}
	src := map[Tier]*fakeSource{}
	var all []Source
	for _, t := range Tiers {
		s := &fakeSource{tier: t, disk: d, skip: map[string]bool{}}
		src[t] = s
		all = append(all, s)
	}
	// Run sorts by tier, so give them in reverse order.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return &Reclaimer{Sources: all, Settings: func() Settings { return set }, Disk: d.read}, d, src
}

func TestDoesNothingAboveTheLowWatermark(t *testing.T) {
	r, _, src := newRig(60, 50, Settings{Enabled: true})
	src[TierStaging].cands = []Candidate{cand("a", 5)}
	rep, err := r.Run(context.Background(), RunOptions{})
	if err != nil || !rep.Met || len(rep.Items) != 0 || len(src[TierStaging].deleted) != 0 {
		t.Fatalf("expected an empty run, got %+v, %v", rep, err)
	}
}

func TestRunsTiersInOrderAndStopsAtTheTargetWithMargin(t *testing.T) {
	// Low 50 GiB, margin max(5, 1) = 5 GiB: the target is 55 GiB.
	r, _, src := newRig(40, 50, Settings{Enabled: true, Models: true})
	src[TierStaging].cands = []Candidate{cand("s1", 4)}
	src[TierPromptCache].cands = []Candidate{cand("p1", 6), cand("p2", 6), cand("p3", 6)}
	src[TierBackends].cands = []Candidate{cand("b1", 20)}
	src[TierModels].cands = []Candidate{cand("m1", 50)}
	rep, err := r.Run(context.Background(), RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := src[TierStaging].deleted; len(got) != 1 {
		t.Fatalf("staging goes first: %v", got)
	}
	// 40 + 4 = 44; p1 -> 50; p2 -> 56 >= 55. p3 stays.
	if got := src[TierPromptCache].deleted; len(got) != 2 || got[0] != "p1" || got[1] != "p2" {
		t.Fatalf("prompt cache entries in order, only as many as needed: %v", got)
	}
	if len(src[TierBackends].deleted) != 0 || len(src[TierModels].deleted) != 0 {
		t.Fatal("later tiers must not run once the target is met")
	}
	if !rep.Met || rep.FreeAfter != uint64(56*gib) || rep.Freed != 16*gib {
		t.Fatalf("unexpected report %+v", rep)
	}
	if rep.Target != uint64(55*gib) {
		t.Fatalf("target is low plus margin, got %d", rep.Target)
	}
}

func TestModelsTierIsOffByDefaultAndNeverRuns(t *testing.T) {
	r, _, src := newRig(10, 50, Settings{Enabled: true})
	src[TierModels].cands = []Candidate{cand("m1", 100)}
	rep, err := r.Run(context.Background(), RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(src[TierModels].deleted) != 0 || rep.Met {
		t.Fatalf("a model must not be deleted unless the setting is on: %+v", rep)
	}
	var skipped bool
	for _, ts := range rep.Tiers {
		if ts.Tier == TierModels && ts.Skipped == "disabled" {
			skipped = true
		}
	}
	if !skipped {
		t.Fatal("the report must say the models tier is off")
	}
}

func TestModelsTierRunsLastWhenSwitchedOn(t *testing.T) {
	r, _, src := newRig(10, 50, Settings{Enabled: true, Models: true})
	src[TierPromptCache].cands = []Candidate{cand("p1", 5)}
	src[TierModels].cands = []Candidate{cand("m1", 100)}
	if _, err := r.Run(context.Background(), RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(src[TierPromptCache].deleted) != 1 || len(src[TierModels].deleted) != 1 {
		t.Fatal("cheaper tiers first, then models")
	}
}

func TestDryRunDeletesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		set Settings
		o   RunOptions
	}{
		"setting":        {Settings{Enabled: true, DryRun: true}, RunOptions{}},
		"manual dry run": {Settings{Enabled: true}, RunOptions{Manual: true, DryRun: true}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, src := newRig(40, 50, tc.set)
			src[TierPromptCache].cands = []Candidate{cand("p1", 20)}
			rep, err := r.Run(context.Background(), tc.o)
			if err != nil {
				t.Fatal(err)
			}
			if len(src[TierPromptCache].deleted) != 0 {
				t.Fatal("nothing may be deleted")
			}
			if !rep.DryRun || len(rep.Items) != 1 || rep.Items[0].Deleted || !rep.Met {
				t.Fatalf("the report lists what would go: %+v", rep)
			}
		})
	}
}

func TestManualRunIgnoresTheDryRunSetting(t *testing.T) {
	r, _, src := newRig(40, 50, Settings{Enabled: true, DryRun: true})
	src[TierPromptCache].cands = []Candidate{cand("p1", 20)}
	if _, err := r.Run(context.Background(), RunOptions{Manual: true}); err != nil {
		t.Fatal(err)
	}
	if len(src[TierPromptCache].deleted) != 1 {
		t.Fatal("an administrator who asks for a real run gets one")
	}
}

func TestSwitchedOffDoesNothingAtAll(t *testing.T) {
	r, _, src := newRig(10, 50, Settings{})
	src[TierStaging].cands = []Candidate{cand("s1", 100)}
	for _, o := range []RunOptions{{}, {Manual: true}} {
		if _, err := r.Run(context.Background(), o); !errors.Is(err, ErrDisabled) {
			t.Fatalf("want ErrDisabled, got %v", err)
		}
	}
	if len(src[TierStaging].deleted) != 0 {
		t.Fatal("nothing may be deleted")
	}
}

func TestAnItemInUseIsLeftAloneAndNotCounted(t *testing.T) {
	r, _, src := newRig(40, 50, Settings{Enabled: true})
	src[TierPromptCache].skip["p1"] = true
	src[TierPromptCache].cands = []Candidate{cand("p1", 20), cand("p2", 20)}
	rep, err := r.Run(context.Background(), RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := src[TierPromptCache].deleted; len(got) != 1 || got[0] != "p2" {
		t.Fatalf("only the free item goes: %v", got)
	}
	if len(rep.Items) != 1 {
		t.Fatalf("a skipped item is not in the report: %+v", rep.Items)
	}
}

func TestAnUnreadableDiskDoesNothing(t *testing.T) {
	r, _, _ := newRig(10, 50, Settings{Enabled: true})
	r.Disk = func() (Disk, bool) { return Disk{}, false }
	rep, err := r.Run(context.Background(), RunOptions{})
	if err != nil || len(rep.Items) != 0 {
		t.Fatalf("got %+v, %v", rep, err)
	}
}

func TestAnotherRunInProgressIsRefused(t *testing.T) {
	r, _, _ := newRig(10, 50, Settings{Enabled: true})
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.Run(context.Background(), RunOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
}

func TestMargin(t *testing.T) {
	if Margin(50<<30) != 5<<30 || Margin(10<<30) != 1<<30 || Margin(1<<30) != 1<<30 {
		t.Fatal("margin is a tenth of the low watermark, at least 1 GiB")
	}
}
