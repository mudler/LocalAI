package application

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/core/http/auth"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pgroups"
	"github.com/mudler/LocalAI/core/services/p2ppair"
)

// p2pGroups holds the sharing groups service of this server, built on first
// use.
type p2pGroups struct {
	once sync.Once
	svc  p2papi.GroupService
}

// P2PGroups returns the sharing groups as the HTTP handlers see them. The
// groups live in the auth database when there is one, else in a JSON file under
// the data path. When neither exists every call answers with an error that says
// so.
func (a *Application) P2PGroups() p2papi.GroupService {
	g := &a.p2p().groups
	g.once.Do(func() {
		svc, err := a.newP2PGroups()
		if err != nil {
			g.svc = unavailableGroups{err: fmt.Errorf("%w: %v", p2papi.ErrUnavailable, err)}
			return
		}
		g.svc = svc
	})
	return g.svc
}

func (a *Application) newP2PGroups() (*p2pgroups.Service, error) {
	var st p2pgroups.Store
	var err error
	if db := a.AuthDB(); db != nil {
		st, err = p2pgroups.NewGormStore(db)
	} else if dir := a.ApplicationConfig().DataPath; dir != "" {
		st, err = p2pgroups.NewJSONStore(filepath.Join(dir, "p2p"))
	} else {
		err = errors.New("no data path for the sharing groups")
	}
	if err != nil {
		return nil, err
	}
	svc := p2pgroups.New(st, p2pgroups.Directory{Peers: a.groupPeers, Accounts: a.groupAccounts})
	svc.RegisterKind(remoteShares{a})
	svc.RegisterKind(federationShares{a})
	return svc, nil
}

// groupPeers lists the paired devices that are not revoked and can see shares:
// not the workers and split nodes, which lend their memory and nothing else.
func (a *Application) groupPeers(ctx context.Context) ([]p2pgroups.Peer, error) {
	st, err := a.p2pPairStore()
	if err != nil {
		return nil, nil // nothing is paired without a pairing store
	}
	devs, err := st.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	var out []p2pgroups.Peer
	for _, d := range devs {
		if d.Status() != p2ppair.DeviceActive || (d.Kind != p2ppair.KindDevice && d.Kind != p2ppair.KindRemote) {
			continue
		}
		out = append(out, p2pgroups.Peer{PeerID: d.PeerID, Label: d.Label})
	}
	return out, nil
}

// groupAccounts returns the names of the active accounts among ids. Without an
// auth database there are no accounts.
func (a *Application) groupAccounts(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	db := a.AuthDB()
	if db == nil || len(ids) == 0 {
		return out, nil
	}
	var rows []auth.User
	if err := db.WithContext(ctx).Select("id", "name", "email").Where("id IN ? AND status = ?", ids, auth.StatusActive).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, u := range rows {
		out[u.ID] = u.Name
		if u.Name == "" {
			out[u.ID] = u.Email
		}
	}
	return out, nil
}

// remoteShares makes the remotes assignable. A remote is shared by name and ID
// only: the URL and the key never leave the remotes service.
type remoteShares struct{ a *Application }

func (remoteShares) Kind() p2pgroups.Kind { return p2pgroups.KindRemote }

func (r remoteShares) List(ctx context.Context) ([]p2pgroups.Resource, error) {
	svc := r.a.Remotes()
	if svc == nil {
		return nil, nil
	}
	rs, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]p2pgroups.Resource, 0, len(rs))
	for _, x := range rs {
		out = append(out, p2pgroups.Resource{ID: x.ID, Name: x.Name})
	}
	return out, nil
}

// federationShares makes the federation groups assignable. A federation group
// is a model name served by several instances; it is not a sharing group.
type federationShares struct{ a *Application }

func (federationShares) Kind() p2pgroups.Kind { return p2pgroups.KindFederation }

func (f federationShares) List(ctx context.Context) ([]p2pgroups.Resource, error) {
	fed := f.a.Federation()
	if fed == nil {
		return nil, nil
	}
	v, err := fed.View(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]p2pgroups.Resource, 0, len(v.Groups))
	for _, g := range v.Groups {
		out = append(out, p2pgroups.Resource{ID: g.Name, Name: g.Name})
	}
	return out, nil
}

// unavailableGroups answers every call with err.
type unavailableGroups struct{ err error }

func (u unavailableGroups) List(context.Context) ([]p2pgroups.GroupView, error) { return nil, u.err }
func (u unavailableGroups) Get(context.Context, string) (p2pgroups.GroupView, error) {
	return p2pgroups.GroupView{}, u.err
}
func (u unavailableGroups) Create(context.Context, p2pgroups.CreateRequest) (p2pgroups.GroupView, error) {
	return p2pgroups.GroupView{}, u.err
}
func (u unavailableGroups) Update(context.Context, string, p2pgroups.UpdateRequest) (p2pgroups.GroupView, error) {
	return p2pgroups.GroupView{}, u.err
}
func (u unavailableGroups) Delete(context.Context, string) error { return u.err }
func (u unavailableGroups) Assign(context.Context, string, p2pgroups.ShareRef) (p2pgroups.GroupView, error) {
	return p2pgroups.GroupView{}, u.err
}
func (u unavailableGroups) Unassign(context.Context, string, p2pgroups.ShareRef) (p2pgroups.GroupView, error) {
	return p2pgroups.GroupView{}, u.err
}
func (u unavailableGroups) Matrix(context.Context) (p2pgroups.Matrix, error) {
	return p2pgroups.Matrix{}, u.err
}
func (u unavailableGroups) VisibleTo(context.Context, string) ([]p2pgroups.VisibleShare, error) {
	return nil, u.err
}
