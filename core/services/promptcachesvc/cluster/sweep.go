package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/xlog"
)

// staleAge is the age after which an unfinished upload, or an object without a
// row, is a leftover: no URL that was given out for it is valid any more.
const staleAge = pc.StaleTmpAge

// Purge deletes the entries of a scope, finished or not. The caller writes the
// purge to the log first (see Commit). It works also while the cluster copy is
// off: a purge covers whatever the store still holds.
//
// The row of an unfinished entry stays, marked, because its upload can still
// arrive over the URL that the node holds. The commit or the sweep removes it
// with the object. An error means that objects are left; their entries are no
// longer readable, and the sweep tries again.
func (s *Service) Purge(ctx context.Context, sc promptcachesvc.Scope) (pc.Result, error) {
	var res pc.Result
	q := s.DB.WithContext(ctx)
	switch {
	case sc.All:
	case sc.Model16 != "":
		q = q.Where("model16 = ?", sc.Model16)
	case len(sc.NSIDs) > 0:
		q = q.Where("nsid IN ?", sc.NSIDs)
	default:
		return res, promptcachesvc.ErrNoScope
	}
	// Unreadable at once, before the objects, which take a while.
	var rows []Entry
	if err := q.Find(&rows).Error; err != nil {
		return res, fmt.Errorf("listing the cluster copies to purge: %w", err)
	}
	ids := make([]int64, 0, len(rows))
	for _, e := range rows {
		ids = append(ids, e.ID)
	}
	for page := range chunks(ids, touchPage) {
		if err := s.DB.WithContext(ctx).Model(&Entry{}).Where("id IN ?", page).Update("state", StatePurged).Error; err != nil {
			return res, fmt.Errorf("purging the cluster copies: %w", err)
		}
	}
	errs := []error{s.forgetRoutes(ctx, sc)}
	for _, e := range rows {
		if err := s.drop(ctx, e, e.State != StateReady); err != nil {
			errs = append(errs, fmt.Errorf("purging %s: %w", e.Name, err))
			continue
		}
		if e.State == StateReady {
			res.Files++
			res.Bytes += e.SizeBytes
		}
	}
	return res, errors.Join(errs...)
}

func chunks[T any](l []T, n int) func(yield func([]T) bool) {
	return func(yield func([]T) bool) {
		for len(l) > 0 {
			page := l[:min(len(l), n)]
			l = l[len(page):]
			if !yield(page) {
				return
			}
		}
	}
}

func (s *Service) locked(ctx context.Context, fn func() error) error {
	_, err := advisorylock.TryWithLockCtx(ctx, s.DB, advisorylock.KeyPromptCacheStore, fn)
	return err
}

// Sweep keeps the store in bounds: unfinished uploads, time to live, quota of a
// user, cap, and then the objects and rows that lost each other. It runs on one
// frontend at a time and does nothing on the others. It runs also while the
// cluster copy is off, so what the store holds still expires.
func (s *Service) Sweep(ctx context.Context) error {
	return s.locked(ctx, func() error {
		err := errors.Join(s.finishPurges(ctx), s.dropStale(ctx), s.enforce(ctx),
			s.DB.WithContext(ctx).Where("entry_id NOT IN (?)", s.DB.Model(&Entry{}).Select("id")).Delete(&Grant{}).Error,
			s.DB.WithContext(ctx).Where("last_at <= ?", dbTime(s.now().Add(-RouteTTL))).Delete(&Route{}).Error)
		// With another store on each frontend, an object that is missing here
		// can be on another one.
		if s.OffReason(ctx) == OffNoCommonStore {
			return err
		}
		// What a frontend left when it stopped during an upload.
		if c, ok := s.Objects.(interface{ RemoveStaleTemp() }); ok {
			c.RemoveStaleTemp()
		}
		return errors.Join(err, s.reconcile(ctx))
	})
}

// Empty reports whether the index holds nothing, so there is nothing to sweep.
func (s *Service) Empty(ctx context.Context) (bool, error) {
	for _, m := range []any{&Entry{}, &Grant{}, &Route{}} {
		var one []int
		if err := s.DB.WithContext(ctx).Model(m).Limit(1).Pluck("1", &one).Error; err != nil {
			return false, err
		}
		if len(one) > 0 {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) quotaBytes() int64 { return int64(max(s.Settings().ClusterUserQuotaMiB, 0)) << 20 }

func (s *Service) readyBytes(ctx context.Context) (int64, error) {
	var n int64
	err := s.DB.WithContext(ctx).Model(&Entry{}).Where("state = ?", StateReady).Select("COALESCE(SUM(size_bytes), 0)").Scan(&n).Error
	return n, err
}

// finishPurges does what is left of the purges in the log. A purge writes the
// log first, and the frontend can stop, or lose the database, before it deleted
// the entries. Nobody would ask for that purge again.
func (s *Service) finishPurges(ctx context.Context) error {
	// The latest purge of each scope covers what the earlier ones do.
	var all time.Time
	models, users := map[string]time.Time{}, map[string]time.Time{}
	later := func(m map[string]time.Time, k string, at time.Time) {
		if at.After(m[k]) {
			m[k] = at
		}
	}
	var seq int64
	for {
		page, err := s.Ledger.PurgesAfter(ctx, seq, purgePage)
		if err != nil {
			return fmt.Errorf("reading the purge log: %w", err)
		}
		for _, t := range page {
			seq = t.Seq
			sc := t.Scope()
			if sc.All && t.CreatedAt.After(all) {
				all = t.CreatedAt
			}
			if sc.Model16 != "" {
				later(models, sc.Model16, t.CreatedAt)
			}
			for _, u := range sc.NSIDs {
				later(users, u, t.CreatedAt)
			}
		}
		if len(page) < purgePage {
			break
		}
	}
	if seq == 0 {
		return nil
	}
	latest := func(model16, nsid string) time.Time {
		at := all
		for _, t := range []time.Time{models[model16], users[nsid]} {
			if t.After(at) {
				at = t
			}
		}
		return at
	}

	var errs []error
	var rows []Entry
	if err := s.DB.WithContext(ctx).Where("state = ?", StateReady).Find(&rows).Error; err != nil {
		return fmt.Errorf("listing the cluster copies: %w", err)
	}
	for _, e := range rows {
		if at := latest(e.Model16, e.NSID); at.IsZero() || !before(e, at) {
			continue
		}
		if err := s.drop(ctx, e, false); err != nil {
			errs = append(errs, fmt.Errorf("purging %s: %w", e.Name, err))
		}
	}
	// LastAt moves in steps, so this can also end a route that a request used
	// again within a minute after the purge. The next request restores it.
	var routes []Route
	if err := s.DB.WithContext(ctx).Find(&routes).Error; err != nil {
		return errors.Join(append(errs, fmt.Errorf("listing the routes of the nodes: %w", err))...)
	}
	for _, r := range routes {
		if r.LastAt.After(latest(r.Model16, r.NSID)) {
			continue
		}
		if err := s.DB.WithContext(ctx).Where("node_id = ? AND model16 = ? AND nsid = ? AND last_at = ?", r.NodeID, r.Model16, r.NSID, dbTime(r.LastAt)).
			Delete(&Route{}).Error; err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dropStale removes the uploads that never finished and the purged entries that
// were kept for a late one.
func (s *Service) dropStale(ctx context.Context) error {
	var rows []Entry
	if err := s.DB.WithContext(ctx).Where("state <> ? AND created_at < ?", StateReady, dbTime(s.now().Add(-staleAge))).Find(&rows).Error; err != nil {
		return fmt.Errorf("listing the unfinished cluster copies: %w", err)
	}
	var errs []error
	for _, e := range rows {
		// A commit can have finished it since.
		res := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND state <> ?", e.ID, StateReady).Update("state", StatePurged)
		if res.Error == nil && res.RowsAffected > 0 {
			res.Error = s.drop(ctx, e, false)
		}
		if res.Error != nil {
			errs = append(errs, fmt.Errorf("deleting %s: %w", e.Name, res.Error))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) enforce(ctx context.Context) error {
	used, err := s.readyBytes(ctx)
	if err != nil {
		return fmt.Errorf("summing the cluster copies: %w", err)
	}
	index := &indexStore{s: s}
	res, err := pc.Sweep(ctx, index, pc.Policy{
		TTL: s.Settings().TTL, ModelTTL: s.modelTTLs(),
		QuotaBytes: s.quotaBytes(), MaxBytes: s.maxBytes(used),
		Now: s.now,
	})
	if res.Files > 0 {
		xlog.Debug("central prompt cache store swept", "files", res.Files, "bytes", res.Bytes)
	}
	return errors.Join(append(index.errs, err)...)
}

// reconcile removes the objects without a row and the rows without an object.
func (s *Service) reconcile(ctx context.Context) error {
	// The rows are read first: a commit after this adds an object that the list
	// shows and a row that this pass does not know, and the age protects it.
	var rows []Entry
	if err := s.DB.WithContext(ctx).Find(&rows).Error; err != nil {
		return fmt.Errorf("reading the index of the cluster copies: %w", err)
	}
	keys, err := s.Objects.List(ctx, Prefix)
	if err != nil {
		return fmt.Errorf("listing the central prompt cache store: %w", err)
	}
	known := make(map[string]bool, len(rows))
	for _, e := range rows {
		known[e.Object] = true
	}
	stored := make(map[string]bool, len(keys))
	var errs []error
	for _, k := range keys {
		stored[k] = true
		if known[k] || k == markerKey {
			continue
		}
		meta, err := s.Objects.Head(ctx, k)
		if err != nil || s.now().Sub(meta.LastModified) <= staleAge {
			continue
		}
		var n int64
		if err := s.DB.WithContext(ctx).Model(&Entry{}).Where("object = ?", k).Count(&n).Error; err != nil || n > 0 {
			continue
		}
		if err := s.Objects.Delete(ctx, k); err != nil {
			errs = append(errs, err)
		}
	}
	for _, e := range rows {
		if e.State == StateReady && !stored[e.Object] {
			if err := s.DB.WithContext(ctx).Where("id = ?", e.ID).Delete(&Entry{}).Error; err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
