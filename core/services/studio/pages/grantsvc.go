package pages

import (
	"context"
	"errors"
	"time"

	"github.com/mudler/xlog"
)

// ErrNotDeclared means the page does not declare an author grant for the model
// or agent in its page.json, so the author has nothing to confirm.
var ErrNotDeclared = errors.New("pages: the page does not declare an author grant for this in page.json")

// Grants publishes, revokes and looks up the author grants of the pages of a
// home. It is the only writer of a GrantStore.
type Grants struct {
	pages *Service
	store GrantStore
	now   func() time.Time
}

// NewGrants returns the grants of the pages of svc, kept in store.
func NewGrants(svc *Service, store GrantStore) *Grants {
	return &Grants{pages: svc, store: store, now: time.Now}
}

// WithNow sets the clock, for tests.
func (g *Grants) WithNow(now func() time.Time) *Grants { g.now = now; return g }

// Find returns the grant that is published for the version hash of the page
// pageID, with the author whose rights the calls run with: an author-mode
// call runs as that person, and only while they still own the page. It is
// nil when the grant was never published, was revoked, or was confirmed for
// another version of the page.
func (g *Grants) Find(ctx context.Context, pageID int64, hash, kind, id string) (*PublishedGrant, error) {
	if pageID <= 0 || hash == "" {
		return nil, nil
	}
	p, ok, err := g.store.Get(ctx, pageID, kind, id)
	if err != nil || !ok || p.Hash != hash {
		return nil, err
	}
	return &p, nil
}

// PublishedView is a published grant as the settings screen shows it. Stale
// is set when the page changed after the author confirmed it: the grant does
// not work until the author confirms it again.
type PublishedView struct {
	PublishedGrant
	Stale bool
}

// State is what a page declares and what its author published.
type State struct {
	Hash      string
	Declared  []Grant
	Published []PublishedView
}

// State returns the grants of the owner's page name.
func (g *Grants) State(ctx context.Context, owner, name string) (State, error) {
	p, err := g.pages.OwnShareState(ctx, owner, name)
	if err != nil {
		return State{}, err
	}
	list, err := g.store.List(ctx, p.PageID)
	if err != nil {
		return State{}, err
	}
	out := State{Hash: p.Hash, Declared: append([]Grant{}, p.Grants...), Published: make([]PublishedView, 0, len(list))}
	for _, pg := range list {
		if pg.Owner != owner {
			continue
		}
		out.Published = append(out.Published, PublishedView{PublishedGrant: pg, Stale: pg.Hash != p.Hash})
	}
	return out, nil
}

// Base returns the page (its node ID, which a rename keeps) and the version of
// the owner's page that a confirmation would bind to, and checks that the page
// declares the grant in author mode.
func (g *Grants) Base(ctx context.Context, owner, name, kind, id string) (int64, string, error) {
	p, err := g.pages.OwnShareState(ctx, owner, name)
	if err != nil {
		return 0, "", err
	}
	if d, ok := FindGrant(p.Grants, kind, id); !ok || d.Mode != ModeAuthor {
		return 0, "", ErrNotDeclared
	}
	return p.PageID, p.Hash, nil
}

// Publish records the author's confirmation of the grant for the current
// version of the owner's page. The page must declare the grant in author
// mode. A non-empty hash must be the page's current version, so what the
// author looked at is what runs; a page that changed in between is ErrChanged.
// A nil limits takes the limits the page declares.
func (g *Grants) Publish(ctx context.Context, owner, name, kind, id string, limits *GrantLimits, hash string) (PublishedGrant, error) {
	p, err := g.pages.OwnShareState(ctx, owner, name)
	if err != nil {
		return PublishedGrant{}, err
	}
	if hash != "" && hash != p.Hash {
		return PublishedGrant{}, ErrChanged
	}
	want, err := Grant{Kind: kind, ID: id, Mode: ModeAuthor, Limits: limits}.Normalize()
	if err != nil {
		return PublishedGrant{}, err
	}
	d, ok := FindGrant(p.Grants, want.Kind, want.ID)
	if !ok || d.Mode != ModeAuthor {
		return PublishedGrant{}, ErrNotDeclared
	}
	l := *want.Limits
	if limits == nil {
		l = *d.Limits
	}
	now := g.now().UTC()
	pg := PublishedGrant{Owner: owner, PageID: p.PageID, Name: name, Hash: p.Hash, Kind: want.Kind, ID: want.ID, Limits: l, ConfirmedAt: now}
	ev := GrantEvent{Owner: owner, PageID: p.PageID, Name: name, Hash: p.Hash, Kind: want.Kind, ID: want.ID, Action: "publish", At: now}
	if err := g.store.Put(ctx, pg, ev); err != nil {
		return PublishedGrant{}, err
	}
	xlog.Info("pages: an author grant was published", "user", owner, "page", name, "kind", kind, "id", id, "hash", p.Hash)
	return pg, nil
}

// Revoke takes the published grant back. It holds from the next call of a
// page on every frontend, because the store is shared. Revoking what is not
// published is not an error.
func (g *Grants) Revoke(ctx context.Context, owner, name, kind, id string) error {
	p, err := g.pages.OwnShareState(ctx, owner, name)
	if err != nil {
		return err
	}
	ev := GrantEvent{Owner: owner, PageID: p.PageID, Name: name, Hash: p.Hash, Kind: kind, ID: id, Action: "revoke", At: g.now().UTC()}
	removed, err := g.store.Delete(ctx, p.PageID, kind, id, ev)
	if err != nil {
		return err
	}
	if removed {
		xlog.Info("pages: an author grant was revoked", "user", owner, "page", name, "kind", kind, "id", id)
	}
	return nil
}

// RevokePage is Revoke for the page pageID, whatever its name is now: the undo
// of a confirmed proposal names the page it published for, which may have been
// renamed since. Only a grant that owner published is taken back.
func (g *Grants) RevokePage(ctx context.Context, owner string, pageID int64, kind, id string) error {
	p, ok, err := g.store.Get(ctx, pageID, kind, id)
	if err != nil || !ok || p.Owner != owner {
		return err
	}
	ev := GrantEvent{Owner: owner, PageID: pageID, Name: p.Name, Hash: p.Hash, Kind: kind, ID: id, Action: "revoke", At: g.now().UTC()}
	removed, err := g.store.Delete(ctx, pageID, kind, id, ev)
	if err != nil {
		return err
	}
	if removed {
		xlog.Info("pages: an author grant was revoked", "user", owner, "page", p.Name, "kind", kind, "id", id)
	}
	return nil
}

// Events returns the audit of the author's grants, newest first.
func (g *Grants) Events(ctx context.Context, owner string, limit int) ([]GrantEvent, error) {
	return g.store.Events(ctx, owner, limit)
}
