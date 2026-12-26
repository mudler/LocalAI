package diskalert

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/notify"
	pc "github.com/mudler/LocalAI/pkg/promptcache"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const gib = uint64(1) << 30

type rig struct {
	svc *notify.Service
	em  *Emitter
	now time.Time
}

func newRig(admins ...string) *rig {
	GinkgoHelper()
	st, err := notify.NewJSON("")
	Expect(err).ToNot(HaveOccurred())
	r := &rig{svc: notify.NewService(notify.Options{Store: st}), now: time.Unix(1_000_000, 0)}
	r.em = &Emitter{
		Inbox:  func() *notify.Service { return r.svc },
		Admins: func(context.Context) ([]string, error) { return admins, nil },
		Now:    func() time.Time { return r.now },
	}
	return r
}

func (r *rig) list(who string) []notify.Notification {
	GinkgoHelper()
	got, err := r.svc.List(context.Background(), who, false, 0)
	Expect(err).ToNot(HaveOccurred())
	return got
}

func (r *rig) observe(n Node) {
	GinkgoHelper()
	Expect(r.em.Observe(context.Background(), []Node{n})).To(Succeed())
}

// told observes a node an hour after its state changed and gives the one item
// of administrator "a".
func (r *rig) told(n Node) notify.Notification {
	GinkgoHelper()
	r.now = r.now.Add(time.Hour)
	r.observe(n)
	got := r.list("a")
	Expect(got).To(HaveLen(1))
	return got[0]
}

func paused(since time.Time) pc.Status {
	return pc.Status{State: pc.StatePaused, Since: since.Unix(), FreeBytes: 40 * gib, LowWatermarkBytes: 50 * gib, CriticalWatermarkBytes: 10 * gib}
}

// actionsOf reads the actions an item carries, as the inbox store returns
// them: after a round trip they are plain maps.
func actionsOf(n notify.Notification) map[string]map[string]any {
	GinkgoHelper()
	raw, ok := n.Params["actions"]
	Expect(ok).To(BeTrue(), "the item has no actions: %+v", n.Params)
	b, err := json.Marshal(raw)
	Expect(err).ToNot(HaveOccurred())
	var list []map[string]any
	Expect(json.Unmarshal(b, &list)).To(Succeed())
	out := map[string]map[string]any{}
	for _, a := range list {
		out[a["id"].(string)] = a
	}
	return out
}

var _ = Describe("the disk alerts", func() {
	It("writes one item for one pause per administrator, not one per check", func() {
		r := newRig("a", "b")
		since := r.now
		r.now = r.now.Add(Debounce + time.Minute)
		for range 5 { // five checks of the same state
			r.observe(Node{Name: "w1", Status: paused(since)})
		}
		for _, who := range []string{"a", "b"} {
			got := r.list(who)
			Expect(got).To(HaveLen(1))
			n := got[0]
			Expect(n.Code).To(Equal(CodePaused))
			Expect(n.Kind).To(Equal(notify.KindNeedsAttention))
			Expect(n.Status).To(Equal(notify.StatusFailed))
			Expect(n.Body).To(And(ContainSubstring("w1 has 40 GiB free"), ContainSubstring("needs 50 GiB")))
			Expect(utf8.RuneCountInString(n.Body)).To(BeNumerically("<=", notify.MaxBodyRunes))
		}
	})

	It("writes the same change once for two frontends", func() {
		r := newRig("a")
		since := r.now
		r.now = r.now.Add(time.Hour)
		r.observe(Node{Name: "w1", Status: paused(since)})
		// Another frontend sees the same status and the same key.
		other := *r.em
		Expect(other.Observe(context.Background(), []Node{{Name: "w1", Status: paused(since)}})).To(Succeed())
		Expect(r.list("a")).To(HaveLen(1))
	})

	It("waits for the state to last", func() {
		r := newRig("a")
		since := r.now
		r.now = r.now.Add(Debounce - time.Second)
		r.observe(Node{Name: "w1", Status: paused(since)})
		Expect(r.list("a")).To(BeEmpty())
	})

	It("writes another item for the escalation to disabled", func() {
		r := newRig("a")
		since := r.now
		r.now = r.now.Add(time.Hour)
		r.observe(Node{Name: "w1", Status: paused(since)})
		dis := paused(r.now)
		dis.State, dis.FreeBytes = pc.StateDisabled, 5*gib
		r.now = r.now.Add(time.Hour)
		r.observe(Node{Name: "w1", Status: dis})
		got := r.list("a")
		Expect(got).To(HaveLen(2))
		Expect(got[0].Code).To(Equal(CodeDisabled))
		Expect(got[0].Title).To(Equal("Free 45 GiB on w1: disk prompt cache off"))
	})

	It("tells the recovery once, after a long bad period only", func() {
		r := newRig("a")
		since := r.now
		r.now = r.now.Add(time.Hour)
		on := pc.Status{State: pc.StateOn, Since: since.Unix(), PreviousBadSeconds: int64(Debounce/time.Second) - 1, FreeBytes: 80 * gib, LowWatermarkBytes: 50 * gib}
		r.observe(Node{Name: "w1", Status: on})
		Expect(r.list("a")).To(BeEmpty())
		on.PreviousBadSeconds = 3600
		r.observe(Node{Name: "w1", Status: on})
		r.observe(Node{Name: "w1", Status: on})
		got := r.list("a")
		Expect(got).To(HaveLen(1))
		Expect(got[0].Code).To(Equal(CodeRecovered))
		Expect(got[0].Status).To(Equal(notify.StatusOK))
		Expect(got[0].Params["actions"]).To(BeNil(), "a recovery has nothing to act on")
	})

	It("says what the reclaimer freed", func() {
		r := newRig("a")
		st := paused(r.now)
		st.Reclaimed = &pc.Reclaimed{Files: 3, Bytes: int64(2 * gib)}
		n := r.told(Node{Name: LocalNode, Status: st})
		Expect(n.Body).To(And(ContainSubstring("This server"), ContainSubstring("freed 2 GiB of its own, which was not enough")))
		Expect(n.Params["reclaimedBytes"]).To(Equal(int64(2 * gib)))
	})

	// Every cause has its own words, and the longest body with a long node
	// name is not cut by the inbox.
	DescribeTable("says why it could not free the space",
		func(set Settings, reclaimed *pc.Reclaimed, want string) {
			r := newRig("a")
			r.em.Settings = func() Settings { return set }
			st := paused(r.now)
			st.Reclaimed = reclaimed
			n := r.told(Node{Name: strings.Repeat("w", 64), ID: "1", Status: st})
			Expect(n.Body).To(ContainSubstring(want))
			Expect(n.Body).To(HaveSuffix("in its Storage tab."))
		},
		Entry("switched off", Settings{}, nil, "Automatic reclaim is off"),
		Entry("dry run", Settings{ReclaimOn: true, DryRun: true}, nil, "only logs (dry run)"),
		Entry("no report", Settings{ReclaimOn: true}, nil, "No reclaim run is reported yet"),
		Entry("nothing found", Settings{ReclaimOn: true}, &pc.Reclaimed{Short: true}, "found nothing of its own"),
		Entry("failures", Settings{ReclaimOn: true}, &pc.Reclaimed{Failed: 2}, "could not delete some of its files"),
		Entry("not enough", Settings{ReclaimOn: true}, &pc.Reclaimed{Files: 1, Bytes: int64(2 * gib)}, "freed 2 GiB of its own"),
	)

	It("asks for the shortfall rounded up", func() {
		r := newRig("a")
		st := paused(r.now)
		st.FreeBytes = 50*gib - (gib*13/10 + 1)
		Expect(r.told(Node{Name: "w1", Status: st}).Title).To(Equal("Free 1.4 GiB on w1: disk prompt cache paused"))
	})

	It("writes nothing when the space is there already", func() {
		r := newRig("a")
		st := paused(r.now)
		st.FreeBytes = st.LowWatermarkBytes
		r.now = r.now.Add(time.Hour)
		r.observe(Node{Name: "w1", Status: st})
		Expect(r.list("a")).To(BeEmpty())
	})

	It("writes nothing for a node with no change, and does nothing without an inbox", func() {
		r := newRig("a")
		r.now = r.now.Add(time.Hour)
		r.observe(Node{Name: "w1", Status: pc.Status{State: pc.StateOn, FreeBytes: 100 * gib}})
		r.observe(Node{Name: "w2", Status: pc.Status{}})
		Expect(r.list("a")).To(BeEmpty())
		r.em.Inbox = func() *notify.Service { return nil }
		r.observe(Node{Name: "w1", Status: paused(time.Unix(1, 0))})
	})

	It("offers Free space now and the settings in single mode", func() {
		r := newRig("a")
		r.em.Settings = func() Settings { return Settings{ReclaimOn: true} }
		n := r.told(Node{Name: LocalNode, Status: paused(r.now), CanReclaim: true})
		acts := actionsOf(n)
		Expect(acts["free_space"]).To(And(HaveKeyWithValue("kind", ActionReclaim), HaveKeyWithValue("label", "Free space now")))
		Expect(acts["edit_settings"]).To(And(HaveKeyWithValue("kind", ActionLink), HaveKeyWithValue("to", SettingsLink)))
		Expect(acts).ToNot(HaveKey("reclaim_on"))
		Expect(n.Link).To(Equal(SettingsLink))
		Expect(n.Title).To(Equal("Free 10 GiB on this server: disk prompt cache paused"))
	})

	It("opens the Storage tab of a worker", func() {
		r := newRig("a")
		n := r.told(Node{Name: "w1", ID: "node 1", Status: paused(r.now)})
		acts := actionsOf(n)
		Expect(acts).ToNot(HaveKey("free_space"), "a frontend cannot start the reclaimer of a worker")
		link := "/app/nodes/node%201?tab=storage#node-prompt-cache"
		Expect(acts["open_node"]).To(HaveKeyWithValue("to", link))
		Expect(n.Link).To(Equal(link))
		Expect(n.Body).To(ContainSubstring("in its Storage tab"))
	})

	It("offers to turn automatic reclaim on only while it is off", func() {
		r := newRig("a")
		r.em.Settings = func() Settings { return Settings{ReclaimOn: false} }
		n := r.told(Node{Name: LocalNode, Status: paused(r.now), CanReclaim: true})
		acts := actionsOf(n)
		Expect(acts["reclaim_on"]).To(And(HaveKeyWithValue("kind", ActionSetting), HaveKeyWithValue("key", ReclaimSetting),
			HaveKeyWithValue("value", true), HaveKeyWithValue("label", "Turn automatic reclaim on")))
		Expect(acts).ToNot(HaveKey("free_space"), "the endpoint refuses a run while the reclaimer is off")
		Expect(n.Body).To(ContainSubstring("Automatic reclaim is off"))
	})

	It("writes sizes in binary units", func() {
		for in, want := range map[uint64]string{0: "0 B", 1536: "1.5 KiB", 40 * gib: "40 GiB", 1900 * gib: "1.9 TiB"} {
			Expect(size(in)).To(Equal(want))
		}
	})
})
