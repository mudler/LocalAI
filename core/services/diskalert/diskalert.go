// Package diskalert tells the administrators when the disk prompt cache of a
// node pauses or switches off because the disk is full, and when it recovers.
//
// It writes one item of the inbox for each change, never one for each check.
// The item is keyed by the node, the new state and the time of the change that
// the node reports, so every frontend of a cluster derives the same key and
// the same change is written once, also after a restart of a frontend. A
// change must last for Debounce before it is told, so a disk that flips around
// the mark does not fill the inbox.
package diskalert

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// Codes of the items. The UI words them from the params; Title and Body are
// the fallback in English.
const (
	CodePaused    = "promptCache.disk.paused"
	CodeDisabled  = "promptCache.disk.disabled"
	CodeRecovered = "promptCache.disk.recovered"
)

// SettingsLink opens the settings that hold the watermarks and the reclaim
// switches of the disk prompt cache.
const SettingsLink = "/app/settings?group=memory#settings-field-prompt_cache_disk_reclaim"

// NodeStorageLink opens the disk prompt cache block in the Storage tab of the
// page of a worker.
func NodeStorageLink(id string) string {
	return "/app/nodes/" + url.PathEscape(id) + "?tab=storage#node-prompt-cache"
}

// linkOf is where an item about a node opens when it is clicked: the Storage
// tab of a worker, else the settings of this server.
func linkOf(n Node) string {
	if !n.CanReclaim && n.ID != "" {
		return NodeStorageLink(n.ID)
	}
	return SettingsLink
}

// ReclaimSetting is the setting that switches the automatic reclaim on. The
// "turn on" action of an item sets it.
const ReclaimSetting = "prompt_cache_disk_reclaim"

// Kinds of action that an item carries in its params. The UI runs only these,
// and only for the codes of this package:
//
//	link     open a page of the app (To)
//	reclaim  run the reclaimer once through POST /api/prompt-cache/reclaim,
//	         with a dry run and a confirmation that lists what it deletes
//	setting  save one setting (Key, Value), only ReclaimSetting
const (
	ActionLink    = "link"
	ActionReclaim = "reclaim"
	ActionSetting = "setting"
)

// Debounce is how long a state must last before it is told.
const Debounce = 10 * time.Minute

// LocalNode is the name that the node of the server itself carries in a
// report. The text says "this server" for it.
const LocalNode = "local"

// Node is what the emitter needs of one node: its name and the status of its
// last sweep.
type Node struct {
	Name string
	// ID is the id of the node in the cluster, empty for this server. It
	// names the node page.
	ID     string
	Status pc.Status
	// CanReclaim is true when an administrator can run the reclaimer of the
	// node from this server (single mode). A worker runs its own.
	CanReclaim bool
}

// Settings are the switches of the reclaimer and the marks, as the items
// show them. 0 for a mark is automatic.
type Settings struct {
	ReclaimOn       bool
	DryRun          bool
	LowFreeMiB      int
	CriticalFreeMiB int
}

// Emitter writes the items for every administrator.
type Emitter struct {
	// Inbox returns the inbox, or nil when there is none.
	Inbox func() *notify.Service
	// Admins returns who is told: the active administrators, or the anonymous
	// principal when authentication is off.
	Admins func(ctx context.Context) ([]string, error)
	// Settings gives the live switches for the text and the actions of an
	// item. Nil: the defaults (reclaim on, automatic marks).
	Settings func() Settings
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

func (e *Emitter) settings() Settings {
	if e.Settings != nil {
		return e.Settings()
	}
	return Settings{ReclaimOn: true}
}

func (e *Emitter) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Observe looks at the status of each node and writes an item for each change
// of state that lasted long enough and was not told yet.
func (e *Emitter) Observe(ctx context.Context, nodes []Node) error {
	if e == nil || e.Inbox == nil || e.Admins == nil {
		return nil
	}
	svc := e.Inbox()
	if svc == nil {
		return nil
	}
	var todo []notify.Notification
	for _, n := range nodes {
		if it, ok := e.item(n); ok {
			todo = append(todo, it)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	admins, err := e.Admins(ctx)
	if err != nil {
		return fmt.Errorf("list the administrators: %w", err)
	}
	var errs []error
	for _, it := range todo {
		for _, p := range admins {
			it.Principal = p
			if _, _, err := svc.Upsert(ctx, it, notify.ModeOnce); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p, err))
			}
		}
	}
	return errors.Join(errs...)
}

// item builds the notification for the state of a node, or says there is none
// to write.
func (e *Emitter) item(n Node) (notify.Notification, bool) {
	st := n.Status
	if st.Since <= 0 || e.now().Sub(time.Unix(st.Since, 0)) < Debounce {
		return notify.Notification{}, false
	}
	where, on := "This server", "this server"
	if n.Name != "" && n.Name != LocalNode {
		where, on = n.Name, n.Name
	}
	params := map[string]any{
		"node": n.Name, "state": string(st.State),
		"freeBytes": st.FreeBytes, "lowBytes": st.LowWatermarkBytes, "criticalBytes": st.CriticalWatermarkBytes,
		"shortBytes": st.ShortBytes(),
	}
	set := e.settings()
	params["reclaim"], params["dryRun"] = set.ReclaimOn, set.DryRun
	params["lowFreeMiB"], params["criticalFreeMiB"] = set.LowFreeMiB, set.CriticalFreeMiB
	if st.Reclaimed != nil && !st.Reclaimed.DryRun {
		params["reclaimedBytes"], params["reclaimedFiles"] = st.Reclaimed.Bytes, st.Reclaimed.Files
	}
	key := func(state string) string { return fmt.Sprintf("promptcache.disk.%s.%s.%d", n.Name, state, st.Since) }
	switch st.State {
	case pc.StatePaused, pc.StateDisabled:
		short := st.ShortBytes()
		if short == 0 {
			// The space is there already: the next sweep turns the cache on,
			// and there is nothing to ask for.
			return notify.Notification{}, false
		}
		lower := "lower the low mark in Settings"
		if !n.CanReclaim && n.ID != "" {
			lower = "lower the low mark of this node in its Storage tab"
		}
		need := sizeUp(st.LowWatermarkBytes)
		item := notify.Notification{
			Key: key("paused"), Kind: notify.KindNeedsAttention, Status: notify.StatusFailed, Source: notify.SourceSystem,
			Link: linkOf(n), Code: CodePaused, Params: withActions(params, e.actions(n, set)),
			Title: fmt.Sprintf("Free %s on %s: disk prompt cache paused", sizeUp(short), on),
			Body: fmt.Sprintf("%s has %s free, the cache needs %s. %s Delete files on that disk, or %s.",
				where, size(st.FreeBytes), need, causeText(st.Reclaimed, set), lower),
		}
		if st.State == pc.StateDisabled {
			item.Key, item.Code = key("disabled"), CodeDisabled
			item.Title = fmt.Sprintf("Free %s on %s: disk prompt cache off", sizeUp(short), on)
		}
		return item, true
	case pc.StateOn:
		// Only a return after a bad period that was long enough to be told.
		if st.PreviousBadSeconds < int64(Debounce/time.Second) {
			return notify.Notification{}, false
		}
		return notify.Notification{
			Key: key("on"), Kind: notify.KindRunEnded, Status: notify.StatusOK, Source: notify.SourceSystem,
			Link: linkOf(n), Code: CodeRecovered, Params: params,
			Title: "Disk prompt cache is back on",
			Body: fmt.Sprintf("%s has %s free again, above the mark of %s. The cache works as before.",
				where, size(st.FreeBytes), size(st.LowWatermarkBytes)),
		}, true
	}
	return notify.Notification{}, false
}

// causeText says why LocalAI did not free the space itself. The UI words the
// same causes (utils/promptCache.js, reclaimCause).
func causeText(r *pc.Reclaimed, set Settings) string {
	switch {
	case !set.ReclaimOn:
		return "Automatic reclaim is off."
	case set.DryRun || (r != nil && r.DryRun):
		return "Automatic reclaim only logs (dry run)."
	case r == nil:
		return "No reclaim run is reported yet."
	case r.Failed > 0:
		return "LocalAI could not delete some of its files; see the node log."
	case r.Files == 0:
		return "LocalAI found nothing of its own that it may delete."
	}
	return fmt.Sprintf("LocalAI freed %s of its own, which was not enough.", size(uint64(max(r.Bytes, 0))))
}

// action is one button of an item. The UI runs only the kinds of this
// package, and for a link only a path of the app.
type action struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	To    string `json:"to,omitempty"`
	Key   string `json:"key,omitempty"`
	Value any    `json:"value,omitempty"`
}

// actions are the buttons of an item about a node that needs disk space.
//
//   - "Free space now" runs the reclaimer once, through the admin reclaim
//     endpoint, after a dry run that lists what it would delete. Only the
//     node of this server has it. A worker runs its own reclaimer, and no
//     frontend can start it, so the item links to the Storage tab of the node.
//   - "Turn automatic reclaim on" is offered only while the setting is off,
//     because it is on by default and there is nothing to turn on otherwise.
//   - "Edit reclaim settings" opens the section with the marks and the
//     switches.
func (e *Emitter) actions(n Node, set Settings) []action {
	var out []action
	switch {
	case n.CanReclaim && set.ReclaimOn:
		out = append(out, action{ID: "free_space", Kind: ActionReclaim, Label: "Free space now"})
	case !n.CanReclaim && n.ID != "":
		out = append(out, action{ID: "open_node", Kind: ActionLink, Label: "Open the Storage tab", To: NodeStorageLink(n.ID)})
	}
	if !set.ReclaimOn {
		out = append(out, action{ID: "reclaim_on", Kind: ActionSetting, Label: "Turn automatic reclaim on", Key: ReclaimSetting, Value: true})
	}
	return append(out, action{ID: "edit_settings", Kind: ActionLink, Label: "Edit reclaim settings", To: SettingsLink})
}

func withActions(params map[string]any, acts []action) map[string]any {
	params["actions"] = acts
	return params
}

// size writes a number of bytes the way the UI does, in binary units.
func size(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	s := fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
	return strings.Replace(s, ".0 ", " ", 1)
}

// sizeUp is size rounded up to the digit it shows, so that freeing the stated
// amount is always enough.
func sizeUp(b uint64) string {
	const unit = 1024
	if b < unit {
		return size(b)
	}
	div := uint64(unit)
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
	}
	// size rounds to a tenth of the unit: step up to the next tenth first.
	tenth := (b/div)*10 + (b%div*10+div-1)/div
	return size((tenth*div + 9) / 10)
}
