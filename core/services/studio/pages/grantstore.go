package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// A published grant says that the author of a page lets the viewers of one
// version of it call a model or an agent as the author. It is kept on the
// server, against the node ID of the page's folder and the hash of its code,
// like a consent: everything that acts as the author in the workspace (the
// assistant, a page's bridge) can write the author's files, so a grant kept
// there could be written by the code it is meant to hold back. A change of
// the page changes the hash, and the grant stops working until the author
// confirms it again.

// PublishedGrant is one confirmed author grant.
type PublishedGrant struct {
	Owner  string // the author: calls run as this principal
	PageID int64  // node ID of the page's folder
	Name   string // the page's name, for the audit
	Hash   string // the version of the page that was confirmed
	Kind   string
	ID     string
	Limits GrantLimits
	// ConfirmedAt is when the author confirmed it.
	ConfirmedAt time.Time
}

// GrantEvent is one line of the audit of published grants.
type GrantEvent struct {
	Owner  string
	PageID int64
	Name   string
	Hash   string
	Kind   string
	ID     string
	Action string // publish, revoke
	At     time.Time
}

// GrantStore keeps the published grants and their audit. A page has at most
// one published grant for each kind and id.
type GrantStore interface {
	// Get returns the published grant of a page for a kind and id, whatever
	// version it was confirmed for.
	Get(ctx context.Context, pageID int64, kind, id string) (PublishedGrant, bool, error)
	// List returns the published grants of a page, sorted by kind and id.
	List(ctx context.Context, pageID int64) ([]PublishedGrant, error)
	// Put stores a grant and replaces the one of the same page, kind and id.
	// ev is written in the same step.
	Put(ctx context.Context, g PublishedGrant, ev GrantEvent) error
	// Delete removes the grant and writes ev when there was one. It says
	// whether it removed one.
	Delete(ctx context.Context, pageID int64, kind, id string, ev GrantEvent) (bool, error)
	// Events returns the newest audit lines of an author, newest first.
	Events(ctx context.Context, owner string, limit int) ([]GrantEvent, error)
}

// ---------- GORM ----------

type grantRow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement"`
	Owner       string `gorm:"size:255;index;not null"`
	PageID      int64  `gorm:"uniqueIndex:idx_page_grant,priority:1;not null"`
	Kind        string `gorm:"uniqueIndex:idx_page_grant,priority:2;size:16;not null"`
	GrantID     string `gorm:"uniqueIndex:idx_page_grant,priority:3;size:255;not null"`
	Name        string `gorm:"size:64"`
	Hash        string `gorm:"size:64"`
	Rate        int
	DailyTokens int
	ConfirmedAt time.Time
}

func (grantRow) TableName() string { return "studio_page_grants" }

type grantEventRow struct {
	Seq     int64  `gorm:"primaryKey;autoIncrement"`
	Owner   string `gorm:"index;size:255"`
	PageID  int64
	Name    string `gorm:"size:64"`
	Hash    string `gorm:"size:64"`
	Kind    string `gorm:"size:16"`
	GrantID string `gorm:"size:255"`
	Action  string `gorm:"size:16"`
	At      time.Time
}

func (grantEventRow) TableName() string { return "studio_page_grant_events" }

type gormGrants struct{ db *gorm.DB }

// NewGORMGrants returns a GrantStore on db and creates its tables.
func NewGORMGrants(db *gorm.DB) (GrantStore, error) {
	if db == nil {
		return nil, errors.New("pages: nil *gorm.DB")
	}
	if err := db.AutoMigrate(&grantRow{}, &grantEventRow{}); err != nil {
		return nil, fmt.Errorf("pages: migrate grants: %w", err)
	}
	return &gormGrants{db: db}, nil
}

func (r grantRow) grant() PublishedGrant {
	return PublishedGrant{Owner: r.Owner, PageID: r.PageID, Name: r.Name, Hash: r.Hash, Kind: r.Kind, ID: r.GrantID,
		Limits: GrantLimits{RatePerMinute: r.Rate, DailyTokens: r.DailyTokens}, ConfirmedAt: r.ConfirmedAt.UTC()}
}

func grantRowOf(g PublishedGrant) grantRow {
	return grantRow{Owner: g.Owner, PageID: g.PageID, Kind: g.Kind, GrantID: g.ID, Name: g.Name, Hash: g.Hash,
		Rate: g.Limits.RatePerMinute, DailyTokens: g.Limits.DailyTokens, ConfirmedAt: g.ConfirmedAt.UTC()}
}

func grantEventRowOf(e GrantEvent) grantEventRow {
	return grantEventRow{Owner: e.Owner, PageID: e.PageID, Name: e.Name, Hash: e.Hash, Kind: e.Kind, GrantID: e.ID, Action: e.Action, At: e.At.UTC()}
}

func (g *gormGrants) Get(ctx context.Context, pageID int64, kind, id string) (PublishedGrant, bool, error) {
	var r grantRow
	err := g.db.WithContext(ctx).Where("page_id = ? AND kind = ? AND grant_id = ?", pageID, kind, id).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PublishedGrant{}, false, nil
	}
	if err != nil {
		return PublishedGrant{}, false, err
	}
	return r.grant(), true, nil
}

func (g *gormGrants) List(ctx context.Context, pageID int64) ([]PublishedGrant, error) {
	var rows []grantRow
	if err := g.db.WithContext(ctx).Where("page_id = ?", pageID).Order("kind, grant_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PublishedGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.grant())
	}
	return out, nil
}

func (g *gormGrants) Put(ctx context.Context, p PublishedGrant, ev GrantEvent) error {
	return g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("page_id = ? AND kind = ? AND grant_id = ?", p.PageID, p.Kind, p.ID).Delete(&grantRow{}).Error; err != nil {
			return err
		}
		row := grantRowOf(p)
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		er := grantEventRowOf(ev)
		return tx.Create(&er).Error
	})
}

func (g *gormGrants) Delete(ctx context.Context, pageID int64, kind, id string, ev GrantEvent) (bool, error) {
	removed := false
	err := g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("page_id = ? AND kind = ? AND grant_id = ?", pageID, kind, id).Delete(&grantRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		removed = true
		er := grantEventRowOf(ev)
		return tx.Create(&er).Error
	})
	return removed, err
}

func (g *gormGrants) Events(ctx context.Context, owner string, limit int) ([]GrantEvent, error) {
	q := g.db.WithContext(ctx).Order("seq DESC").Limit(limit)
	if owner != "" {
		q = q.Where("owner = ?", owner)
	}
	var rows []grantEventRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]GrantEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, GrantEvent{Owner: r.Owner, PageID: r.PageID, Name: r.Name, Hash: r.Hash, Kind: r.Kind, ID: r.GrantID, Action: r.Action, At: r.At.UTC()})
	}
	return out, nil
}

// ---------- JSON file, or memory ----------

// maxGrantEvents bounds the audit that the file store keeps.
const maxGrantEvents = 10000

type fileGrants struct {
	mu   sync.Mutex
	path string // empty: memory only
	d    struct {
		Grants []PublishedGrant `json:"grants"`
		Events []GrantEvent     `json:"events"`
	}
}

// NewJSONGrants returns a GrantStore in the file grants.json of dir, or in
// memory when dir is empty. One process owns the file: a cluster uses the
// GORM store.
func NewJSONGrants(dir string) (GrantStore, error) {
	s := &fileGrants{}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("pages: grants folder: %w", err)
	}
	s.path = filepath.Join(dir, "grants.json")
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("pages: read grants: %w", err)
	default:
		if err := json.Unmarshal(raw, &s.d); err != nil {
			return nil, fmt.Errorf("pages: read grants: %w", err)
		}
	}
	return s, nil
}

func (s *fileGrants) save() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.Marshal(&s.d)
	if err != nil {
		return err
	}
	return atomicfile.Write(s.path, raw, 0o600)
}

func (s *fileGrants) log(ev GrantEvent) {
	s.d.Events = append(s.d.Events, ev)
	if n := len(s.d.Events) - maxGrantEvents; n > 0 {
		s.d.Events = slices.Clone(s.d.Events[n:])
	}
}

func sameGrantKey(g PublishedGrant, pageID int64, kind, id string) bool {
	return g.PageID == pageID && g.Kind == kind && g.ID == id
}

func (s *fileGrants) Get(_ context.Context, pageID int64, kind, id string) (PublishedGrant, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.d.Grants {
		if sameGrantKey(g, pageID, kind, id) {
			return g, true, nil
		}
	}
	return PublishedGrant{}, false, nil
}

func (s *fileGrants) List(_ context.Context, pageID int64) ([]PublishedGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PublishedGrant{}
	for _, g := range s.d.Grants {
		if g.PageID == pageID {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b PublishedGrant) int {
		if a.Kind != b.Kind {
			return compareStrings(a.Kind, b.Kind)
		}
		return compareStrings(a.ID, b.ID)
	})
	return out, nil
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (s *fileGrants) Put(_ context.Context, p PublishedGrant, ev GrantEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Grants = slices.DeleteFunc(s.d.Grants, func(g PublishedGrant) bool { return sameGrantKey(g, p.PageID, p.Kind, p.ID) })
	s.d.Grants = append(s.d.Grants, p)
	s.log(ev)
	return s.save()
}

func (s *fileGrants) Delete(_ context.Context, pageID int64, kind, id string, ev GrantEvent) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := len(s.d.Grants)
	s.d.Grants = slices.DeleteFunc(s.d.Grants, func(g PublishedGrant) bool { return sameGrantKey(g, pageID, kind, id) })
	if len(s.d.Grants) == before {
		return false, nil
	}
	s.log(ev)
	return true, s.save()
}

func (s *fileGrants) Events(_ context.Context, owner string, limit int) ([]GrantEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []GrantEvent{}
	for i := len(s.d.Events) - 1; i >= 0 && len(out) < limit; i-- {
		if owner == "" || s.d.Events[i].Owner == owner {
			out = append(out, s.d.Events[i])
		}
	}
	return out, nil
}
