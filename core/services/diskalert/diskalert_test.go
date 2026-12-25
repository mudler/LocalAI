package diskalert

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/notify"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

const gib = uint64(1) << 30

type rig struct {
	svc *notify.Service
	em  *Emitter
	now time.Time
	t   *testing.T
}

func newRig(t *testing.T, admins ...string) *rig {
	st, err := notify.NewJSON("")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{svc: notify.NewService(notify.Options{Store: st}), now: time.Unix(1_000_000, 0), t: t}
	r.em = &Emitter{
		Inbox:  func() *notify.Service { return r.svc },
		Admins: func(context.Context) ([]string, error) { return admins, nil },
		Now:    func() time.Time { return r.now },
	}
	return r
}

func (r *rig) list(who string) []notify.Notification {
	got, err := r.svc.List(context.Background(), who, false, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *rig) observe(n Node) {
	if err := r.em.Observe(context.Background(), []Node{n}); err != nil {
		r.t.Fatal(err)
	}
}

func paused(since time.Time) pc.Status {
	return pc.Status{State: pc.StatePaused, Since: since.Unix(), FreeBytes: 40 * gib, LowWatermarkBytes: 50 * gib, CriticalWatermarkBytes: 10 * gib}
}

func TestWritesOneItemForOnePausePerAdministratorNotOnePerCheck(t *testing.T) {
	r := newRig(t, "a", "b")
	since := r.now
	r.now = r.now.Add(Debounce + time.Minute)
	for range 5 { // five checks of the same state
		r.observe(Node{Name: "w1", Status: paused(since)})
	}
	for _, who := range []string{"a", "b"} {
		got := r.list(who)
		if len(got) != 1 {
			t.Fatalf("%s: want one item, got %d", who, len(got))
		}
		n := got[0]
		if n.Code != CodePaused || n.Kind != notify.KindNeedsAttention || n.Status != notify.StatusFailed {
			t.Fatalf("unexpected item %+v", n)
		}
		for _, want := range []string{"Node w1", "40 GiB", "50 GiB"} {
			if !strings.Contains(n.Body, want) {
				t.Fatalf("the text must say %q: %s", want, n.Body)
			}
		}
		if utf8.RuneCountInString(n.Body) > notify.MaxBodyRunes {
			t.Fatalf("the text is cut by the inbox: %d runes", utf8.RuneCountInString(n.Body))
		}
	}
}

func TestTwoFrontendsWriteTheSameChangeOnce(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(time.Hour)
	// Another frontend sees the same status and the same key.
	r.observe(Node{Name: "w1", Status: paused(since)})
	other := *r.em
	if err := other.Observe(context.Background(), []Node{{Name: "w1", Status: paused(since)}}); err != nil {
		t.Fatal(err)
	}
	if got := r.list("a"); len(got) != 1 {
		t.Fatalf("want one item, got %d", len(got))
	}
}

func TestWaitsForTheStateToLast(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(Debounce - time.Second)
	r.observe(Node{Name: "w1", Status: paused(since)})
	if got := r.list("a"); len(got) != 0 {
		t.Fatalf("a short pause is not told: %+v", got)
	}
}

func TestEscalationToDisabledIsAnotherItem(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: "w1", Status: paused(since)})
	dis := paused(r.now)
	dis.State, dis.FreeBytes = pc.StateDisabled, 5*gib
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: "w1", Status: dis})
	got := r.list("a")
	if len(got) != 2 || got[0].Code != CodeDisabled {
		t.Fatalf("want a second item for the disabled state, newest first: %+v", got)
	}
}

func TestTellsTheRecoveryOnceAfterALongBadPeriodOnly(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(time.Hour)
	on := pc.Status{State: pc.StateOn, Since: since.Unix(), PreviousBadSeconds: int64(Debounce/time.Second) - 1, FreeBytes: 80 * gib, LowWatermarkBytes: 50 * gib}
	r.observe(Node{Name: "w1", Status: on})
	if got := r.list("a"); len(got) != 0 {
		t.Fatal("a short bad period that nobody was told about has no recovery item")
	}
	on.PreviousBadSeconds = 3600
	r.observe(Node{Name: "w1", Status: on})
	r.observe(Node{Name: "w1", Status: on})
	got := r.list("a")
	if len(got) != 1 || got[0].Code != CodeRecovered || got[0].Status != notify.StatusOK {
		t.Fatalf("want one recovery item: %+v", got)
	}
}

func TestSaysWhatTheReclaimerFreed(t *testing.T) {
	r := newRig(t, "a")
	st := paused(r.now)
	st.Reclaimed = &pc.Reclaimed{Files: 3, Bytes: int64(2 * gib)}
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: LocalNode, Status: st})
	got := r.list("a")
	if len(got) != 1 || !strings.Contains(got[0].Body, "freed 2 GiB in 3 files") || !strings.Contains(got[0].Body, "This server") {
		t.Fatalf("%+v", got)
	}
	if got[0].Params["reclaimedBytes"] != int64(2*gib) {
		t.Fatalf("params %+v", got[0].Params)
	}
}

func TestNodesWithNoChangeWriteNothing(t *testing.T) {
	r := newRig(t, "a")
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: "w1", Status: pc.Status{State: pc.StateOn, FreeBytes: 100 * gib}})
	r.observe(Node{Name: "w2", Status: pc.Status{}})
	if got := r.list("a"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	// No inbox: nothing happens and nothing panics.
	r.em.Inbox = func() *notify.Service { return nil }
	r.observe(Node{Name: "w1", Status: paused(time.Unix(1, 0))})
}

func TestSize(t *testing.T) {
	for in, want := range map[uint64]string{0: "0 B", 1536: "1.5 KiB", 40 * gib: "40 GiB", 1900 * gib: "1.9 TiB"} {
		if got := size(in); got != want {
			t.Errorf("size(%d) = %q, want %q", in, got, want)
		}
	}
}

// actionsOf reads the actions an item carries, as the inbox store returns
// them: after a round trip they are plain maps.
func actionsOf(t *testing.T, n notify.Notification) map[string]map[string]any {
	t.Helper()
	raw, ok := n.Params["actions"]
	if !ok {
		t.Fatalf("the item has no actions: %+v", n.Params)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, a := range list {
		out[a["id"].(string)] = a
	}
	return out
}

func TestSingleModeItemOffersFreeSpaceNowAndTheSettings(t *testing.T) {
	r := newRig(t, "a")
	r.em.Settings = func() Settings { return Settings{ReclaimOn: true, LowFreeMiB: 0} }
	since := r.now
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: LocalNode, Status: paused(since), CanReclaim: true})
	n := r.list("a")[0]
	acts := actionsOf(t, n)
	if acts["free_space"]["kind"] != ActionReclaim || acts["free_space"]["label"] != "Free space now" {
		t.Fatalf("want Free space now, got %v", acts)
	}
	if acts["edit_settings"]["kind"] != ActionLink || acts["edit_settings"]["to"] != SettingsLink {
		t.Fatalf("want the link to the reclaim settings, got %v", acts["edit_settings"])
	}
	if _, offered := acts["reclaim_on"]; offered {
		t.Fatal("automatic reclaim is on, so there is nothing to turn on")
	}
	if n.Link != SettingsLink || !strings.Contains(n.Body, "Automatic reclaim is on") {
		t.Fatalf("the item must show the current switch and open the settings: %q %q", n.Link, n.Body)
	}
}

func TestClusterItemLinksToTheNodePageAndSaysSo(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: "w1", ID: "node 1", Status: paused(since)})
	n := r.list("a")[0]
	acts := actionsOf(t, n)
	if _, offered := acts["free_space"]; offered {
		t.Fatal("a frontend cannot start the reclaimer of a worker")
	}
	if acts["open_node"]["to"] != "/app/nodes/node%201" {
		t.Fatalf("want the node page, got %v", acts["open_node"])
	}
	if !strings.Contains(n.Body, "runs its own reclaimer") {
		t.Fatalf("the text must say why: %s", n.Body)
	}
	if utf8.RuneCountInString(n.Body) > notify.MaxBodyRunes {
		t.Fatalf("the text is cut by the inbox: %d runes", utf8.RuneCountInString(n.Body))
	}
}

func TestTurnOnIsOfferedOnlyWhileAutomaticReclaimIsOff(t *testing.T) {
	r := newRig(t, "a")
	r.em.Settings = func() Settings { return Settings{ReclaimOn: false} }
	since := r.now
	r.now = r.now.Add(time.Hour)
	r.observe(Node{Name: LocalNode, Status: paused(since), CanReclaim: true})
	n := r.list("a")[0]
	acts := actionsOf(t, n)
	on := acts["reclaim_on"]
	if on["kind"] != ActionSetting || on["key"] != ReclaimSetting || on["value"] != true || on["label"] != "Turn automatic reclaim on" {
		t.Fatalf("want the turn-on action, got %v", on)
	}
	if _, offered := acts["free_space"]; offered {
		t.Fatal("the endpoint refuses a run while the reclaimer is off, so the button must not be offered")
	}
	if !strings.Contains(n.Body, "Automatic reclaim is off") {
		t.Fatalf("the text must show the switch: %s", n.Body)
	}
}

func TestRecoveredItemHasNoActions(t *testing.T) {
	r := newRig(t, "a")
	since := r.now
	r.now = r.now.Add(time.Hour)
	st := pc.Status{State: pc.StateOn, Since: since.Unix(), FreeBytes: 80 * gib, LowWatermarkBytes: 50 * gib, PreviousBadSeconds: 3600}
	r.observe(Node{Name: LocalNode, Status: st, CanReclaim: true})
	if got := r.list("a"); len(got) != 1 || got[0].Params["actions"] != nil {
		t.Fatalf("a recovery has nothing to act on: %+v", got)
	}
}
