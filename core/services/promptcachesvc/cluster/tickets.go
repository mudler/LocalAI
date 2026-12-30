package cluster

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/xlog"
)

const (
	// maxOlder bounds the older entries of one reply and of one commit.
	maxOlder = 32
	// maxNodeUploads bounds the unfinished uploads of one node. A worker sends
	// one file at a time.
	maxNodeUploads = 32
	// purgeMargin widens a purge: an entry last used this shortly after it
	// counts as used before. The age of a last use grows on the way to the
	// frontend and the clocks of two frontends differ a little, and an entry
	// refused by mistake only costs a copy.
	purgeMargin = 5 * time.Second
	purgePage   = 256
)

// Ticket gives a node the permission to upload one entry, and says where to.
//
// The purge guard has two halves. A node that has not applied every purge gets
// no ticket: it may still hold files that a purge must delete. And an entry
// last used before a purge that covers it is refused, here and again in Commit,
// because the purge can land in between.
//
// A request without a sha256 is a question: it gets the same refusals, or
// Have, or an empty reply, and reserves nothing. A worker asks it before it
// reads a file of gigabytes to hash it.
//
// The name, the age and the token count are claims of the worker. The name is
// believed only for a user whose request a frontend sent to the node (Routed),
// the age only up to that request, and the token count is read from the file in
// Commit.
func (s *Service) Ticket(ctx context.Context, nodeID string, r workerctl.PromptCacheTicketRequest) (workerctl.PromptCacheTicketReply, error) {
	var reply workerctl.PromptCacheTicketReply
	if !s.enabled() {
		return reply, ErrOff
	}
	if off := s.OffReason(ctx); off != "" {
		return reply, fmt.Errorf("%w: %s", ErrOff, off)
	}
	e, err := entryOf(r.Entry)
	if err != nil {
		return reply, err
	}
	question := e.SHA256 == ""
	if e.SizeBytes <= 0 || (!question && !sha256RE.MatchString(e.SHA256)) {
		return reply, fmt.Errorf("%w: it needs a size and a sha256", ErrBadEntry)
	}
	// The size of the file bounds the tokens it can hold, 4 bytes each. Commit
	// reads the real count.
	if e.NTokens <= 0 || e.NTokens >= e.SizeBytes/4 {
		return reply, fmt.Errorf("%w: a file of %d bytes does not hold %d tokens", ErrBadEntry, e.SizeBytes, e.NTokens)
	}
	if err := s.fits(ctx, e); err != nil {
		return reply, err
	}
	if err := s.nodeSynced(ctx, nodeID, r.Incarnation); err != nil {
		return reply, err
	}
	// Before anything that tells the node what the store holds.
	route, err := s.lastRoute(ctx, nodeID, e)
	if err != nil {
		return reply, err
	}
	now := s.now()
	e.OriginNode, e.State = nodeID, StatePending
	e.newObject()
	e.LastUse, e.CreatedAt = dbTime(notAfter(lastUse(now, r.Entry.AgeMs), route)), dbTime(now)
	if purged, err := s.purged(ctx, e); err != nil {
		return reply, err
	} else if purged {
		return reply, ErrPurged
	}

	var old *Entry
	var row Entry
	switch err := s.DB.WithContext(ctx).Where("object_key = ?", e.ObjectKey).Take(&row).Error; {
	case errors.Is(err, gorm.ErrRecordNotFound):
	case err != nil:
		return reply, fmt.Errorf("reading the index of the cluster copies: %w", err)
	case row.State == StateReady:
		// The name holds the hash of the tokens: it is the same state.
		// Its id stays here: the entry can be the one of another node.
		return workerctl.PromptCacheTicketReply{Have: true}, errors.Join(s.holds(ctx, nodeID, row.ID), s.moveLastUse(ctx, row.ID, e.LastUse))
	case row.State == StatePending && row.OriginNode != nodeID && now.Sub(row.CreatedAt) < URLTTL:
		return reply, ErrBusy
	case question:
	case s.kind() == KindS3 && row.State == StatePending && row.OriginNode == nodeID && row.SizeBytes == e.SizeBytes && row.SHA256 == e.SHA256:
		// The same bytes again. The old URL can still take them, so a new object
		// for each attempt would count each of them as an upload in flight.
		if renewed, err := s.renew(ctx, row.ID, e); err != nil {
			return reply, err
		} else if !renewed {
			return reply, ErrBusy
		}
		e.ID, e.Object = row.ID, row.Object
	default:
		// An upload this node gave up, one of a node that is gone, or a purged
		// one. The new ticket has an id of its own, so the old one is void.
		old = &row
	}
	if question {
		return reply, nil
	}
	if e.ID == 0 {
		if won, err := s.insertPending(ctx, &e, old); err != nil {
			return reply, fmt.Errorf("storing a ticket: %w", err)
		} else if !won {
			return reply, ErrBusy
		}
		if old != nil {
			// Its presigned URL can still write the object, so the sweep looks again.
			if err := s.drop(ctx, *old, s.kind() == KindS3); err != nil {
				xlog.Warn("Could not delete a replaced upload; the sweep tries again", "key", old.ObjectKey, "error", err)
			}
		}
		if err := s.uploadsFit(ctx, e); err != nil {
			// Nothing was given out for it yet.
			return reply, errors.Join(err, s.DB.WithContext(ctx).Where("id = ?", e.ID).Delete(&Entry{}).Error)
		}
	}

	reply.ID, reply.URL = e.ID, objectPath(nodeID, e.ID)
	if p, ok := s.presigner(); ok {
		if reply.URL, reply.Header, err = p.PresignPut(ctx, e.Object, e.SizeBytes, e.SHA256, URLTTL); err != nil {
			return workerctl.PromptCacheTicketReply{}, err
		}
	}
	var older []Entry
	if err := siblings(s.DB.WithContext(ctx), e).Select("name", "n_tokens").Order("n_tokens DESC").Limit(maxOlder).Find(&older).Error; err != nil {
		return workerctl.PromptCacheTicketReply{}, fmt.Errorf("listing the older cluster copies: %w", err)
	}
	for _, o := range older {
		reply.Older = append(reply.Older, workerctl.PromptCacheOlder{Name: o.Name, NTokens: o.NTokens})
	}
	return reply, nil
}

// fits refuses an entry that the store cannot take, or that the next sweep
// would delete for its size alone.
func (s *Service) fits(ctx context.Context, e Entry) error {
	if s.kind() == KindS3 && e.SizeBytes > MaxS3ObjectBytes {
		return ErrTooLarge
	}
	if q := s.quotaBytes(); q > 0 && e.NSID != pc.SharedNSID && e.SizeBytes > q {
		return ErrTooLarge
	}
	used, err := s.readyBytes(ctx)
	if err != nil {
		return err
	}
	// One node may have half of the cap in flight.
	if e.SizeBytes > s.maxBytes(used)/2 {
		return ErrTooLarge
	}
	return nil
}

// uploadsFit refuses a ticket when the uploads in flight, with e, which is in
// the index already, are too many. The cap covers only the finished entries: a
// node that takes tickets and never commits would fill the disk behind it. Of
// two tickets at the same time both can be refused, and both ask again.
func (s *Service) uploadsFit(ctx context.Context, e Entry) error {
	var all, own struct{ Files, Bytes int64 }
	q := func() *gorm.DB {
		return s.DB.WithContext(ctx).Model(&Entry{}).Where("state <> ?", StateReady).
			Select("COUNT(*) AS files, COALESCE(SUM(size_bytes), 0) AS bytes")
	}
	err := errors.Join(q().Scan(&all).Error, q().Where("origin_node = ?", e.OriginNode).Scan(&own).Error)
	if err != nil {
		return fmt.Errorf("summing the uploads in flight: %w", err)
	}
	used, err := s.readyBytes(ctx)
	if err != nil {
		return err
	}
	limit := s.maxBytes(used)
	if own.Files > maxNodeUploads || own.Bytes > limit/2 || all.Bytes > limit {
		return fmt.Errorf("%w: too many uploads are in flight", ErrBusy)
	}
	if d, ok := s.Objects.(interface{ FreeBytes() (uint64, error) }); ok {
		if free, err := d.FreeBytes(); err == nil && uint64(all.Bytes) > free {
			return fmt.Errorf("%w: the disk has no room for the uploads in flight", ErrBusy)
		}
	}
	return nil
}

// renew starts the time of a pending ticket again.
func (s *Service) renew(ctx context.Context, id int64, e Entry) (bool, error) {
	res := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND state = ?", id, StatePending).
		Updates(map[string]any{"created_at": e.CreatedAt, "last_use": e.LastUse, "n_tokens": e.NTokens, "prefill_tps": e.PrefillTPS})
	if res.Error != nil {
		return false, fmt.Errorf("renewing a ticket: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// nodeSynced refuses a node that has purges to apply, or that restarted since
// its last sync: only that sync tells it what was purged while it was away.
func (s *Service) nodeSynced(ctx context.Context, nodeID, incarnation string) error {
	nodes, err := s.Ledger.Nodes(ctx)
	if err != nil {
		return fmt.Errorf("reading the purge cursors: %w", err)
	}
	last, err := s.Ledger.LastSeq(ctx)
	if err != nil {
		return fmt.Errorf("reading the purge log: %w", err)
	}
	n, ok := nodes[nodeID]
	if !ok || incarnation == "" || n.Incarnation != incarnation || n.PurgedThrough < last || n.FullPurgeAt != nil {
		return ErrPurgesPending
	}
	return nil
}

// purged reports whether a purge of the log covers e.
func (s *Service) purged(ctx context.Context, e Entry) (bool, error) {
	var seq int64
	for {
		page, err := s.Ledger.PurgesAfter(ctx, seq, purgePage)
		if err != nil {
			return false, fmt.Errorf("reading the purge log: %w", err)
		}
		for _, t := range page {
			if covers(t.Scope(), e) && before(e, t.CreatedAt) {
				return true, nil
			}
			seq = t.Seq
		}
		if len(page) < purgePage {
			return false, nil
		}
	}
}

// before reports whether a purge asked for at that time deletes e, when its
// scope covers e. An entry that was there already goes also when a worker used
// it since: the use can be the one of a copy that the purge has not reached.
func before(e Entry, purge time.Time) bool {
	return !e.CreatedAt.After(purge) || !e.LastUse.After(purge.Add(purgeMargin))
}

func covers(sc promptcachesvc.Scope, e Entry) bool {
	return sc.All || (sc.Model16 != "" && sc.Model16 == e.Model16) || slices.Contains(sc.NSIDs, e.NSID)
}

// ticket reads the row of a ticket of a node. A ticket that is gone and one of
// another node look the same.
func (s *Service) ticket(ctx context.Context, nodeID string, id int64) (Entry, error) {
	var e Entry
	err := s.DB.WithContext(ctx).Where("id = ? AND origin_node = ?", id, nodeID).Take(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return e, ErrExpired
	}
	return e, err
}

// ended says why a ticket that is not pending any more ended. A purge marks the
// row in place; a new ticket for the entry takes its key away.
func (s *Service) ended(ctx context.Context, id int64) error {
	var e Entry
	err := s.DB.WithContext(ctx).Where("id = ?", id).Take(&e).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return ErrExpired
	case err != nil:
		return err
	case e.State == StatePurged && !strings.HasPrefix(e.ObjectKey, replacedPrefix):
		return ErrPurged
	}
	return ErrExpired
}

// discard deletes the object and the row of a ticket that failed. The object is
// deleted also when the row is gone, for nothing else would find it before the
// sweep. Over a presigned URL the object can still arrive, so there the row
// stays for the sweep.
func (s *Service) discard(ctx context.Context, e Entry) error {
	// The end of the request must not leave the object behind.
	ctx = context.WithoutCancel(ctx)
	var now Entry
	err := s.DB.WithContext(ctx).Where("id = ?", e.ID).Take(&now).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return s.Objects.Delete(ctx, e.Object)
	}
	if err != nil || now.State == StateReady {
		return err
	}
	return s.drop(ctx, e, s.kind() == KindS3)
}

// Commit makes an uploaded entry readable, and then deletes the entries that
// it supersedes. A second commit of the same ticket succeeds, because the
// answer to the first one can be lost.
//
// A purge writes its log entry first and marks the rows after that. So either
// the log entry is there for the check below, or the row is marked before the
// update (which then finds no pending row) or after it (and the purge removes
// a ready entry).
func (s *Service) Commit(ctx context.Context, nodeID string, id int64, supersedes []string) error {
	if !s.enabled() {
		return ErrOff
	}
	e, err := s.ticket(ctx, nodeID, id)
	if err != nil {
		return err
	}
	var h pc.Header
	parsed := e.State != StateReady
	if parsed {
		if h, err = s.finish(ctx, e); err != nil {
			if errors.Is(err, ErrPurged) || errors.Is(err, ErrExpired) || errors.Is(err, ErrMismatch) {
				return errors.Join(err, s.discard(ctx, e))
			}
			return err
		}
	}

	if len(supersedes) > 0 {
		s.dropSuperseded(ctx, e, supersedes, h, parsed)
	}
	// Uploads can fill the disk of a frontend long before the next sweep.
	if used, err := s.readyBytes(ctx); err == nil && used > s.maxBytes(used) {
		if err := s.locked(ctx, func() error { return s.enforce(ctx) }); err != nil {
			xlog.Warn("Could not shrink the central prompt cache store", "error", err)
		}
	}
	return nil
}

// dropSuperseded deletes the named entries whose prompt e extends. h is the
// header of e when it was read already. A commit can be repeated, so the file
// is read only when there is something to delete.
func (s *Service) dropSuperseded(ctx context.Context, e Entry, names []string, h pc.Header, parsed bool) {
	var older []Entry
	if err := siblings(s.DB.WithContext(ctx), e).Where("name IN ?", names[:min(len(names), maxOlder)]).Find(&older).Error; err != nil {
		xlog.Warn("Could not list the superseded cluster copies", "error", err)
		return
	}
	if len(older) == 0 {
		return
	}
	if !parsed {
		var err error
		if h, err = s.header(ctx, e); err != nil {
			xlog.Warn("Could not read a cluster copy; the entries it extends stay", "key", e.ObjectKey, "error", err)
			return
		}
	}
	for _, o := range older {
		if !h.Extends(o.key(), o.NTokens) {
			continue
		}
		if err := s.drop(ctx, o, false); err != nil {
			xlog.Warn("Could not delete a superseded cluster copy; the sweep tries again", "key", o.ObjectKey, "error", err)
		}
	}
}

// finish checks a pending entry, makes it ready and gives its header.
func (s *Service) finish(ctx context.Context, e Entry) (pc.Header, error) {
	var none pc.Header
	if e.State != StatePending {
		return none, s.ended(ctx, e.ID)
	}
	if purged, err := s.purged(ctx, e); err != nil {
		return none, err
	} else if purged {
		return none, ErrPurged
	}
	// Exists tells a missing object from a store that does not answer: the
	// second one keeps the ticket.
	ok, err := s.Objects.Exists(ctx, e.Object)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, fmt.Errorf("%w: there is no object", ErrMismatch)
	}
	meta, err := s.Objects.Head(ctx, e.Object)
	if err != nil {
		return none, err
	}
	if meta.Size != e.SizeBytes {
		return none, fmt.Errorf("%w: another size", ErrMismatch)
	}
	if s.kind() == KindFrontend && !e.Received {
		return none, fmt.Errorf("%w: the upload did not finish", ErrMismatch)
	}
	h, err := s.checkHeader(ctx, e)
	if err != nil {
		return none, err
	}
	res := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND state = ?", e.ID, StatePending).Update("state", StateReady)
	if res.Error != nil {
		return none, res.Error
	}
	if res.RowsAffected == 0 {
		// Another commit of this ticket was faster, or a purge was.
		var now Entry
		if err := s.DB.WithContext(ctx).Where("id = ?", e.ID).Take(&now).Error; err == nil && now.State == StateReady {
			return h, nil
		}
		return none, s.ended(ctx, e.ID)
	}
	return h, nil
}

// checkHeader compares the prompt in the object with the claims of the ticket.
// It cannot check the state behind the prompt.
func (s *Service) checkHeader(ctx context.Context, e Entry) (pc.Header, error) {
	h, err := s.header(ctx, e)
	if errors.Is(err, pc.ErrBadFile) {
		return h, fmt.Errorf("%w: %w", ErrMismatch, err)
	}
	if err != nil {
		return h, err
	}
	if h.NTokens != e.NTokens {
		return h, fmt.Errorf("%w: another number of tokens", ErrMismatch)
	}
	// The hash of a prompt with media covers more than its tokens.
	if name, _, ok := pc.ParseEntry(e.key()); !ok || (!h.HasMedia && name.Hash32 != pc.PrefixHash32(h.Tokens)) {
		return h, fmt.Errorf("%w: another prompt", ErrMismatch)
	}
	return h, nil
}

// maxParses bounds the headers in memory at a time: the one of a file that is
// made for it takes more than 100 MiB.
const maxParses = 2

// header reads the prompt of a stored entry.
func (s *Service) header(ctx context.Context, e Entry) (pc.Header, error) {
	select {
	case s.parses <- struct{}{}:
		defer func() { <-s.parses }()
	case <-ctx.Done():
		return pc.Header{}, ctx.Err()
	}
	r, err := s.Objects.Get(ctx, e.Object)
	if err != nil {
		return pc.Header{}, err
	}
	defer func() { _ = r.Close() }()
	return pc.ReadHeader(bufio.NewReaderSize(r, 64<<10), e.SizeBytes)
}
