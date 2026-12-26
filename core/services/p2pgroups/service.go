package p2pgroups

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Service manages sharing groups. One lock makes each change one step on this
// frontend.
type Service struct {
	mu    sync.Mutex // one change at a time
	kmu   sync.Mutex // guards kinds
	st    Store
	dir   Directory
	kinds map[Kind]Resolver
	now   func() time.Time
	// OnChange is called after a group was created, changed or deleted. The
	// sharing center sets it, so a call that lost its audience ends at once.
	OnChange func()
}

// New returns a Service over st. dir checks the members and people that a
// change adds.
func New(st Store, dir Directory) *Service {
	return &Service{st: st, dir: dir, kinds: map[Kind]Resolver{}, now: time.Now}
}

// RegisterKind makes a kind of resource assignable. A second call for the same
// kind replaces the first.
func (s *Service) RegisterKind(r Resolver) {
	s.kmu.Lock()
	defer s.kmu.Unlock()
	s.kinds[r.Kind()] = r
}

func (s *Service) resolver(k Kind) (Resolver, bool) {
	s.kmu.Lock()
	defer s.kmu.Unlock()
	r, ok := s.kinds[k]
	return r, ok
}

func (s *Service) kindList() []Kind {
	s.kmu.Lock()
	defer s.kmu.Unlock()
	out := make([]Kind, 0, len(s.kinds))
	for k := range s.kinds {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// cleanList trims, drops empties and repeats, and keeps the order.
func cleanList(in []string, what string, max, maxLen int) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(out, v) {
			continue
		}
		if len(v) > maxLen {
			return nil, invalid("a %s is too long", what)
		}
		out = append(out, v)
	}
	if len(out) > max {
		return nil, invalid("a group has at most %d %s", max, what+"s")
	}
	return out, nil
}

func cleanName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || len(n) > MaxNameLen {
		return "", invalid("the name is 1 to %d characters", MaxNameLen)
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return "", invalid("the name has a control character")
		}
	}
	return n, nil
}

func cleanShares(in []ShareRef) ([]ShareRef, error) {
	out := make([]ShareRef, 0, len(in))
	for _, r := range in {
		r.ID = strings.TrimSpace(r.ID)
		r.Kind = Kind(strings.TrimSpace(string(r.Kind)))
		if r.Kind == "" || r.ID == "" {
			return nil, invalid("a share needs a kind and an id")
		}
		if len(r.ID) > maxIDLen {
			return nil, invalid("a share id is too long")
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if len(out) > MaxShares {
		return nil, invalid("a group has at most %d shares", MaxShares)
	}
	return out, nil
}

// added returns the elements of next that cur lacks.
func added[T comparable](cur, next []T) []T {
	var out []T
	for _, v := range next {
		if !slices.Contains(cur, v) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Service) checkPeers(ctx context.Context, ids []string) error {
	if len(ids) == 0 || s.dir.Peers == nil {
		return nil
	}
	peers, err := s.dir.Peers(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(peers, func(p Peer) bool { return p.PeerID == id }) {
			return invalid("%s is not a paired peer", id)
		}
	}
	return nil
}

func (s *Service) checkPeople(ctx context.Context, ids []string) error {
	if len(ids) == 0 || s.dir.Accounts == nil {
		return nil
	}
	known, err := s.dir.Accounts(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			return invalid("%s is not a local account", id)
		}
	}
	return nil
}

// resources returns the resources of every registered kind by kind and ID.
func (s *Service) resources(ctx context.Context) (map[ShareRef]Resource, error) {
	s.kmu.Lock()
	rs := make([]Resolver, 0, len(s.kinds))
	for _, r := range s.kinds {
		rs = append(rs, r)
	}
	s.kmu.Unlock()
	out := map[ShareRef]Resource{}
	for _, r := range rs {
		list, err := r.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, res := range list {
			res.Kind = r.Kind()
			out[ShareRef{Kind: res.Kind, ID: res.ID}] = res
		}
	}
	return out, nil
}

func (s *Service) checkShares(ctx context.Context, refs []ShareRef) error {
	if len(refs) == 0 {
		return nil
	}
	for _, r := range refs {
		if _, ok := s.resolver(r.Kind); !ok {
			return invalid("%q shares are not available", r.Kind)
		}
	}
	all, err := s.resources(ctx)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if _, ok := all[r]; !ok {
			return invalid("no %s %q to share", r.Kind, r.ID)
		}
	}
	return nil
}

func sameName(a, b string) bool { return strings.EqualFold(a, b) }

func (s *Service) nameTaken(ctx context.Context, name, except string) error {
	all, err := s.st.List(ctx)
	if err != nil {
		return err
	}
	for _, g := range all {
		if g.ID != except && sameName(g.Name, name) {
			return ErrConflict
		}
	}
	return nil
}

// Create makes a group.
func (s *Service) Create(ctx context.Context, r CreateRequest) (GroupView, error) {
	name, err := cleanName(r.Name)
	if err != nil {
		return GroupView{}, err
	}
	members, err := cleanList(r.Members, "member", MaxMembers, maxPeerIDLen)
	if err != nil {
		return GroupView{}, err
	}
	people, err := cleanList(r.People, "person", MaxPeople, maxAccountIDLen)
	if err != nil {
		return GroupView{}, err
	}
	shares, err := cleanShares(r.Shares)
	if err != nil {
		return GroupView{}, err
	}
	if err := s.checkPeers(ctx, members); err != nil {
		return GroupView{}, err
	}
	if err := s.checkPeople(ctx, people); err != nil {
		return GroupView{}, err
	}
	if err := s.checkShares(ctx, shares); err != nil {
		return GroupView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.st.List(ctx)
	if err != nil {
		return GroupView{}, err
	}
	if len(all) >= MaxGroups {
		return GroupView{}, invalid("at most %d groups", MaxGroups)
	}
	for _, g := range all {
		if sameName(g.Name, name) {
			return GroupView{}, ErrConflict
		}
	}
	now := s.now().UTC()
	g := Group{ID: uuid.NewString(), Name: name, Members: members, People: people, Shares: shares, CreatedAt: now, UpdatedAt: now}
	if err := s.st.Save(ctx, g); err != nil {
		return GroupView{}, err
	}
	s.changed()
	return s.view(ctx, g)
}

// Update changes a group. Only the members, people and shares that the change
// adds are checked, so a group keeps a peer that was revoked until an admin
// removes it.
func (s *Service) Update(ctx context.Context, id string, r UpdateRequest) (GroupView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(ctx, id, r)
}

// update is Update with s.mu held.
func (s *Service) update(ctx context.Context, id string, r UpdateRequest) (GroupView, error) {
	g, err := s.st.Get(ctx, id)
	if err != nil {
		return GroupView{}, err
	}
	if r.Name != nil {
		name, err := cleanName(*r.Name)
		if err != nil {
			return GroupView{}, err
		}
		if err := s.nameTaken(ctx, name, g.ID); err != nil {
			return GroupView{}, err
		}
		g.Name = name
	}
	if r.Members != nil {
		m, err := cleanList(*r.Members, "member", MaxMembers, maxPeerIDLen)
		if err != nil {
			return GroupView{}, err
		}
		if err := s.checkPeers(ctx, added(g.Members, m)); err != nil {
			return GroupView{}, err
		}
		g.Members = m
	}
	if r.People != nil {
		p, err := cleanList(*r.People, "person", MaxPeople, maxAccountIDLen)
		if err != nil {
			return GroupView{}, err
		}
		if err := s.checkPeople(ctx, added(g.People, p)); err != nil {
			return GroupView{}, err
		}
		g.People = p
	}
	if r.Shares != nil {
		sh, err := cleanShares(*r.Shares)
		if err != nil {
			return GroupView{}, err
		}
		if err := s.checkShares(ctx, added(g.Shares, sh)); err != nil {
			return GroupView{}, err
		}
		g.Shares = sh
	}
	g.UpdatedAt = s.now().UTC()
	if err := s.st.Save(ctx, g); err != nil {
		return GroupView{}, err
	}
	s.changed()
	return s.view(ctx, g)
}

// Delete removes a group. Its members stop seeing what only it shared.
func (s *Service) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.Delete(ctx, id); err != nil {
		return err
	}
	s.changed()
	return nil
}

func (s *Service) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// Assign adds a resource to a group; assigning it again changes nothing.
func (s *Service) Assign(ctx context.Context, id string, ref ShareRef) (GroupView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.st.Get(ctx, id)
	if err != nil {
		return GroupView{}, err
	}
	next := append(slices.Clone(g.Shares), ref)
	return s.update(ctx, id, UpdateRequest{Shares: &next})
}

// Unassign removes a resource from a group; one that is not there is not an
// error.
func (s *Service) Unassign(ctx context.Context, id string, ref ShareRef) (GroupView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.st.Get(ctx, id)
	if err != nil {
		return GroupView{}, err
	}
	ref.Kind, ref.ID = Kind(strings.TrimSpace(string(ref.Kind))), strings.TrimSpace(ref.ID)
	next := slices.DeleteFunc(slices.Clone(g.Shares), func(r ShareRef) bool { return r == ref })
	return s.update(ctx, id, UpdateRequest{Shares: &next})
}

// Get returns one group.
func (s *Service) Get(ctx context.Context, id string) (GroupView, error) {
	g, err := s.st.Get(ctx, id)
	if err != nil {
		return GroupView{}, err
	}
	return s.view(ctx, g)
}

// List returns the groups by name.
func (s *Service) List(ctx context.Context) ([]GroupView, error) {
	all, err := s.st.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupView, 0, len(all))
	for _, g := range all {
		v, err := s.view(ctx, g)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, g Group) (GroupView, error) {
	v := GroupView{ID: g.ID, Name: g.Name, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
		Members: []MemberView{}, People: []PersonView{}, Shares: []Resource{}}
	var peers []Peer
	if s.dir.Peers != nil {
		var err error
		if peers, err = s.dir.Peers(ctx); err != nil {
			return GroupView{}, err
		}
	}
	for _, m := range g.Members {
		mv := MemberView{PeerID: m, Paired: s.dir.Peers == nil}
		if i := slices.IndexFunc(peers, func(p Peer) bool { return p.PeerID == m }); i >= 0 {
			mv.Paired, mv.Label = true, peers[i].Label
		}
		v.Members = append(v.Members, mv)
	}
	names := map[string]string{}
	if s.dir.Accounts != nil && len(g.People) > 0 {
		var err error
		if names, err = s.dir.Accounts(ctx, g.People); err != nil {
			return GroupView{}, err
		}
	}
	for _, p := range g.People {
		v.People = append(v.People, PersonView{ID: p, Name: names[p]})
	}
	if len(g.Shares) > 0 {
		all, err := s.resources(ctx)
		if err != nil {
			return GroupView{}, err
		}
		for _, r := range g.Shares {
			// A resource that was deleted is no share any more.
			if res, ok := all[r]; ok {
				v.Shares = append(v.Shares, res)
			}
		}
	}
	return v, nil
}

// Matrix returns every resource that can be shared against every group.
func (s *Service) Matrix(ctx context.Context) (Matrix, error) {
	all, err := s.st.List(ctx)
	if err != nil {
		return Matrix{}, err
	}
	res, err := s.resources(ctx)
	if err != nil {
		return Matrix{}, err
	}
	m := Matrix{Groups: []GroupRef{}, Rows: []MatrixRow{}, Kinds: s.kindList()}
	for _, g := range all {
		m.Groups = append(m.Groups, GroupRef{ID: g.ID, Name: g.Name})
	}
	for ref, r := range res {
		row := MatrixRow{Resource: r, Groups: []string{}}
		for _, g := range all {
			if slices.Contains(g.Shares, ref) {
				row.Groups = append(row.Groups, g.ID)
			}
		}
		m.Rows = append(m.Rows, row)
	}
	slices.SortFunc(m.Rows, func(a, b MatrixRow) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return m, nil
}

// VisibleTo returns what the paired peer sees: the resources of every group
// that has the peer as a member, once each, with the groups that give them. A
// peer that is in no group sees nothing, and so does a peer the directory no
// longer knows as paired.
func (s *Service) VisibleTo(ctx context.Context, peerID string) ([]VisibleShare, error) {
	out := []VisibleShare{}
	if peerID == "" {
		return out, nil
	}
	if s.dir.Peers != nil {
		peers, err := s.dir.Peers(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(peers, func(p Peer) bool { return p.PeerID == peerID }) {
			return out, nil
		}
	}
	all, err := s.st.List(ctx)
	if err != nil {
		return nil, err
	}
	var mine []Group
	for _, g := range all {
		if slices.Contains(g.Members, peerID) && len(g.Shares) > 0 {
			mine = append(mine, g)
		}
	}
	if len(mine) == 0 {
		return out, nil
	}
	res, err := s.resources(ctx)
	if err != nil {
		return nil, err
	}
	idx := map[ShareRef]int{}
	for _, g := range mine {
		for _, ref := range g.Shares {
			r, ok := res[ref]
			if !ok {
				continue
			}
			i, seen := idx[ref]
			if !seen {
				i = len(out)
				idx[ref] = i
				out = append(out, VisibleShare{Resource: r})
			}
			out[i].Groups = append(out[i].Groups, GroupRef{ID: g.ID, Name: g.Name})
		}
	}
	slices.SortFunc(out, func(a, b VisibleShare) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// GroupsOfPerson returns the groups a local account belongs to.
func (s *Service) GroupsOfPerson(ctx context.Context, account string) ([]GroupRef, error) {
	all, err := s.st.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []GroupRef{}
	for _, g := range all {
		if slices.Contains(g.People, account) {
			out = append(out, GroupRef{ID: g.ID, Name: g.Name})
		}
	}
	return out, nil
}
