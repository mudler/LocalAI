// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// inbox.post: an add-on adds a notification to the inbox of the person who
// allowed it, and updates or withdraws it by a key of its own. The host names
// the add-on and builds the link; the add-on supplies plain words and a status.

// InboxPostsPerHour is how many notifications one delegation may add or change
// in an hour. A withdraw is not counted.
const InboxPostsPerHour = 30

// inboxCode marks the rows of add-ons for clients.
const inboxCode = "addon.notice"

// AddonFacts is what the host's record of an installed add-on says: the name
// to show and the pages its manifest declares.
type AddonFacts struct {
	Name  string
	Pages []string
	// Purposes and Roles are the notifyPurposes and agentRoles the manifest
	// declares (capabilities.delegation).
	Purposes []string
	Roles    []string
	// FeatureLevel is the level the manifest declares (1 when it sets none).
	FeatureLevel uint64
	// RunTools says that runs may follow the agent's tools
	// (capabilities.delegation.runTools).
	RunTools bool
	// RunToolsSince is apps.App.RunToolsSince.
	RunToolsSince uint64
}

// Inbox is the notification center as the operation needs it.
type Inbox interface {
	Add(ctx context.Context, n notify.Notification) (notify.Notification, error)
	Upsert(ctx context.Context, n notify.Notification, mode notify.UpsertMode) (notify.Notification, notify.UpsertResult, error)
}

// inboxKinds maps a status of the contract to the kind and status of a row.
var inboxKinds = map[string][2]string{
	contract.InboxStatusOK:        {notify.KindRunEnded, notify.StatusOK},
	contract.InboxStatusFailed:    {notify.KindRunFailed, notify.StatusFailed},
	contract.InboxStatusAttention: {notify.KindNeedsAttention, notify.StatusOK},
}

var inboxOutcomes = map[notify.UpsertResult]string{
	notify.ResultCreated:   contract.InboxCreated,
	notify.ResultRevived:   contract.InboxRenewed,
	notify.ResultUpdated:   contract.InboxUpdated,
	notify.ResultUnchanged: contract.InboxUnchanged,
	notify.ResultRemoved:   contract.InboxWithdrawn,
}

// inboxRowKey is the key of a row. It holds the delegation, so a delegation
// made again, or another package under the same ID, cannot touch older rows.
func inboxRowKey(delegation, key string) string {
	sum := sha256.Sum256([]byte(delegation + "\x00" + key))
	return "addon:" + hex.EncodeToString(sum[:24])
}

// InboxLink builds the address of a page of the add-on. The shape of page was
// checked; its page must be one the manifest declares.
func InboxLink(addonID, page string, pages []string) (string, error) {
	if page == "" {
		return "", nil
	}
	path, _, _ := strings.Cut(page, "?")
	first, _, _ := strings.Cut(path, "/")
	if !slices.Contains(pages, first) {
		return "", fmt.Errorf("%w: page is not one of the add-on's pages", ErrBadRequest)
	}
	link := "/app/addons/" + url.PathEscape(addonID) + "/" + page
	if len(link) > notify.MaxLinkBytes {
		return "", fmt.Errorf("%w: page is too long", ErrBadRequest)
	}
	return link, nil
}

func (h *DelegatedHost) inboxPost(ctx context.Context, c Call) (json.RawMessage, error) {
	if h.Inbox == nil {
		return nil, &refusal{"this server keeps no notifications"}
	}
	var req contract.InboxPostRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if !d.InboxAllowed() {
		return nil, fmt.Errorf("%w: the person did not allow this add-on to add notifications", errNotAllowed)
	}
	// An account that is off, or that lost the add-on, gets nothing.
	if h.MayUse == nil || h.MayUse(ctx, d.UserID, c.AddonID) != nil {
		return nil, errNoDelegation
	}
	done := func(outcome string) (json.RawMessage, error) {
		xlog.Info("add-on notification in the inbox", "addon", c.AddonID, "outcome", outcome)
		return json.Marshal(contract.InboxPostResult{Delegation: d.ID, Outcome: outcome})
	}
	if req.Withdraw {
		_, res, err := h.Inbox.Upsert(ctx, notify.Notification{Principal: d.UserID, Key: inboxRowKey(d.ID, req.Key)}, notify.ModeRemove)
		if err != nil {
			return nil, err
		}
		return done(inboxOutcomes[res])
	}
	// A row is kept, so an incognito conversation writes none.
	if c.Privacy.Incognito() {
		return nil, &refusal{"the conversation keeps nothing, so no notification is stored"}
	}
	if h.Addon == nil {
		return nil, errNoDelegation
	}
	facts, ok, err := h.Addon(ctx, c.AddonID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNoDelegation
	}
	link, err := InboxLink(c.AddonID, req.Page, facts.Pages)
	if err != nil {
		return nil, err
	}
	if !h.posts.allow(d.ID, h.now(), InboxPostsPerHour) {
		return nil, &refusal{fmt.Sprintf("at most %d notifications an hour", InboxPostsPerHour)}
	}
	name := facts.Name
	if name == "" {
		name = c.AddonID
	}
	kind := inboxKinds[req.Status]
	n := notify.Notification{Principal: d.UserID, Origin: c.AddonID, Source: notify.SourceAddon,
		Kind: kind[0], Status: kind[1], Title: req.Title, Body: req.Body, Link: link,
		Code: inboxCode, Params: map[string]any{"addon": c.AddonID, "name": name}}
	if req.Key == "" {
		if _, err := h.Inbox.Add(ctx, n); err != nil {
			return nil, err
		}
		return done(contract.InboxCreated)
	}
	n.Key = inboxRowKey(d.ID, req.Key)
	mode := notify.ModeKeyed
	if req.Announce {
		mode = notify.ModeKeyedRenew
	}
	_, res, err := h.Inbox.Upsert(ctx, n, mode)
	if err != nil {
		return nil, err
	}
	return done(inboxOutcomes[res])
}

// hourly counts events per delegation in the last hour, on this process: only
// the process that runs the add-on gets its calls.
type hourly struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

func (w *hourly) allow(id string, now time.Time, most int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[string][]time.Time{}
	}
	kept := slices.DeleteFunc(w.seen[id], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(kept) >= most {
		w.seen[id] = kept
		return false
	}
	w.seen[id] = append(kept, now)
	return true
}
