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

// Link opens the settings page that shows the state of the cache.
const Link = "/app/settings"

// Debounce is how long a state must last before it is told.
const Debounce = 10 * time.Minute

// LocalNode is the name that the node of the server itself carries in a
// report. The text says "this server" for it.
const LocalNode = "local"

// Node is what the emitter needs of one node: its name and the status of its
// last sweep.
type Node struct {
	Name   string
	Status pc.Status
}

// Emitter writes the items for every administrator.
type Emitter struct {
	// Inbox returns the inbox, or nil when there is none.
	Inbox func() *notify.Service
	// Admins returns who is told: the active administrators, or the anonymous
	// principal when authentication is off.
	Admins func(ctx context.Context) ([]string, error)
	// Now is the clock; time.Now when nil.
	Now func() time.Time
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
	where := "This server"
	if n.Name != "" && n.Name != LocalNode {
		where = "Node " + n.Name
	}
	params := map[string]any{
		"node": n.Name, "state": string(st.State),
		"freeBytes": st.FreeBytes, "lowBytes": st.LowWatermarkBytes, "criticalBytes": st.CriticalWatermarkBytes,
	}
	reclaimed := reclaimedText(st.Reclaimed)
	if st.Reclaimed != nil && !st.Reclaimed.DryRun {
		params["reclaimedBytes"], params["reclaimedFiles"] = st.Reclaimed.Bytes, st.Reclaimed.Files
	}
	key := func(state string) string { return fmt.Sprintf("promptcache.disk.%s.%s.%d", n.Name, state, st.Since) }
	switch st.State {
	case pc.StatePaused:
		return notify.Notification{
			Key: key("paused"), Kind: notify.KindNeedsAttention, Status: notify.StatusFailed, Source: notify.SourceSystem,
			Link: Link, Code: CodePaused, Params: params,
			Title: "Disk prompt cache paused: low disk space",
			Body: fmt.Sprintf("%s has %s free, under the mark of %s. The cache writes nothing new and deletes its oldest entries, so a model restart starts cold. %s Free disk space on the node, or lower the low free space setting.",
				where, size(st.FreeBytes), size(st.LowWatermarkBytes), reclaimed),
		}, true
	case pc.StateDisabled:
		return notify.Notification{
			Key: key("disabled"), Kind: notify.KindNeedsAttention, Status: notify.StatusFailed, Source: notify.SourceSystem,
			Link: Link, Code: CodeDisabled, Params: params,
			Title: "Disk prompt cache off: disk almost full",
			Body: fmt.Sprintf("%s has %s free, under the critical mark of %s. The disk prompt cache is off until more than %s is free. %s Free disk space on the node now.",
				where, size(st.FreeBytes), size(st.CriticalWatermarkBytes), size(st.LowWatermarkBytes), reclaimed),
		}, true
	case pc.StateOn:
		// Only a return after a bad period that was long enough to be told.
		if st.PreviousBadSeconds < int64(Debounce/time.Second) {
			return notify.Notification{}, false
		}
		return notify.Notification{
			Key: key("on"), Kind: notify.KindRunEnded, Status: notify.StatusOK, Source: notify.SourceSystem,
			Link: Link, Code: CodeRecovered, Params: params,
			Title: "Disk prompt cache is back on",
			Body: fmt.Sprintf("%s has %s free again, above the mark of %s. The cache works as before.",
				where, size(st.FreeBytes), size(st.LowWatermarkBytes)),
		}, true
	}
	return notify.Notification{}, false
}

func reclaimedText(r *pc.Reclaimed) string {
	switch {
	case r == nil:
		return "The node has not freed any of its own files."
	case r.DryRun:
		return "The reclaimer is in dry-run mode and deleted nothing."
	case r.Files == 0:
		return "The reclaimer found nothing of its own to free."
	}
	return fmt.Sprintf("The reclaimer freed %s in %d %s, which was not enough.", size(uint64(max(r.Bytes, 0))), r.Files, plural(r.Files, "file", "files"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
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
