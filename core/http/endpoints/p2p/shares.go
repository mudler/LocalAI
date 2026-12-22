package p2p

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/services/p2pshare"
	"github.com/mudler/LocalAI/core/services/p2psharing"
)

// ShareService is what the handlers of the sharing center need: the shares
// this instance offers to its paired peers, the shares that paired peers
// offer to it, and the pulls and leases that go with them.
type ShareService interface {
	// ListShares lists the shares this instance offers, every kind.
	ListShares(ctx context.Context) ([]p2psharing.Share, error)
	// CreateShare adds a share; by is the administrator.
	CreateShare(ctx context.Context, by string, req CreateShareRequest) (p2psharing.Share, error)
	// UpdateShare changes the name, audience, access, state or settings of a
	// share. A call that lost its right ends at once.
	UpdateShare(ctx context.Context, id string, patch p2psharing.Patch) (p2psharing.Share, error)
	// DeleteShare revokes a share: its calls close at once.
	DeleteShare(ctx context.Context, id string) error
	// Resources lists what can be shared of a kind (agents with their tools,
	// collections, the audience choices).
	Resources(ctx context.Context, by, kind string) (Resources, error)
	// SharedWithMe asks every paired peer what it offers, and lists the
	// mounts and the lent workers.
	SharedWithMe(ctx context.Context) (SharedWithMe, error)
	// MountRemote mounts a folder or collection of a peer in the Files view,
	// read-only.
	MountRemote(ctx context.Context, peer, share string) (p2pshare.Mount, error)
	// UnmountRemote removes a mount and its cache.
	UnmountRemote(ctx context.Context, peer, share string) error
	// PurgeCache empties the pull cache of a mount, and keeps the mount.
	PurgeCache(ctx context.Context, peer, share string) error
	// Leases lists the workers this instance lends and to whom.
	Leases(ctx context.Context) ([]p2psharing.Lease, error)
	// DecideLease approves (with the caps the lender chose), denies or
	// revokes a lease.
	DecideLease(ctx context.Context, id, decision string, caps *p2psharing.Caps) error
	// Borrow starts using a worker that a peer lends; Unborrow ends it.
	Borrow(ctx context.Context, peer, share string) error
	Unborrow(ctx context.Context, peer, share string) error
}

// CreateShareRequest is the body of POST /api/p2p/shares.
type CreateShareRequest struct {
	Kind p2psharing.Kind `json:"kind"`
	// Ref is the resource: a folder path, a collection name, an agent ID.
	Ref      string              `json:"ref"`
	Name     string              `json:"name,omitempty"`
	Audience p2psharing.Audience `json:"audience"`
	Access   p2psharing.Access   `json:"access,omitempty"`
	Params   map[string]any      `json:"params,omitempty"`
}

// ShareList is the answer of GET /api/p2p/shares.
type ShareList struct {
	Shares []p2psharing.Share `json:"shares"`
}

// Resources is the answer of GET /api/p2p/shares/resources.
type Resources struct {
	Kind p2psharing.Kind `json:"kind"`
	// Options are the things of the kind that can be shared.
	Options []ResourceOption `json:"options"`
	// Peers are the paired peers that an audience can name.
	Peers []AudiencePeer `json:"peers"`
	// Groups are the sharing groups that an audience can name.
	Groups []AudienceGroup `json:"groups"`
	// People are the local accounts that an audience can name.
	People []AudiencePerson `json:"people"`
}

// ResourceOption is one thing that can be shared.
type ResourceOption struct {
	Ref         string                `json:"ref"`
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Tools       []p2psharing.ToolInfo `json:"tools,omitempty"`
	// Resources is what this machine can lend (kind worker).
	Resources *p2psharing.Resources `json:"resources,omitempty"`
	// Shared says that a share of the resource exists.
	Shared bool `json:"shared,omitempty"`
}

// AudiencePeer, AudienceGroup and AudiencePerson are the choices of an audience.
type AudiencePeer struct {
	PeerID string `json:"peer_id"`
	Name   string `json:"name,omitempty"`
}

// AudienceGroup is a sharing group.
type AudienceGroup struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Members int    `json:"members"`
}

// AudiencePerson is a local account.
type AudiencePerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SharedWithMe is the answer of GET /api/p2p/shared-with-me.
type SharedWithMe struct {
	Peers  []RemotePeer     `json:"peers"`
	Mounts []p2pshare.Mount `json:"mounts"`
	// Lent are the workers that peers lend to this instance and that this
	// instance borrows now.
	Lent []LentWorker `json:"lent"`
}

// LentWorker is a worker a peer lends to this instance.
type LentWorker struct {
	Peer   string `json:"peer"`
	Share  string `json:"share"`
	Name   string `json:"name"`
	State  string `json:"state"`
	NodeID string `json:"node_id,omitempty"`
}

// RemotePeer is what one paired peer offers.
type RemotePeer struct {
	PeerID string `json:"peer_id"`
	// Name is the label of the device.
	Name string `json:"name,omitempty"`
	// Online is false when the peer did not answer; Error says why.
	Online bool   `json:"online"`
	Error  string `json:"error,omitempty"`
	// Relayed warns that the path is a relay: file transfer needs a direct one.
	Relayed bool          `json:"relayed,omitempty"`
	Shares  []RemoteShare `json:"shares"`
}

// RemoteShare is a share that a peer offers.
type RemoteShare struct {
	p2psharing.CatalogEntry
	Mounted bool `json:"mounted,omitempty"`
	// Borrowed is set for a worker that this instance uses now.
	Borrowed bool `json:"borrowed,omitempty"`
	// Ref is the value of the remote parameter of the files routes (folders
	// and collections).
	Ref string `json:"ref"`
}

// MountRequest is the body of POST /api/p2p/shares/remote/mounts.
type MountRequest struct {
	Peer  string `json:"peer"`
	Share string `json:"share"`
}

// LeaseDecision is the body of POST /api/p2p/leases/{id}.
type LeaseDecision struct {
	// Decision is approve, deny or revoke.
	Decision string           `json:"decision"`
	Caps     *p2psharing.Caps `json:"caps,omitempty"`
}

// BorrowRequest is the body of POST /api/p2p/shared-with-me/borrow.
type BorrowRequest struct {
	Peer  string `json:"peer"`
	Share string `json:"share"`
}

// ListSharesEndpoint lists the shares of this instance.
//
//	@Summary	List what this instance shares
//	@Description	The folders, collections, agents and workers that paired instances may use, with their audience, access and state. Needs P2P mode share. Admin only.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	ShareList
//	@Router		/api/p2p/shares [get]
func ListSharesEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		shares, err := svc.ListShares(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		if shares == nil {
			shares = []p2psharing.Share{}
		}
		return c.JSON(http.StatusOK, ShareList{Shares: shares})
	}
}

// CreateShareEndpoint makes a share.
//
//	@Summary	Share something with paired instances
//	@Description	Shares a folder, a collection, an agent or a worker with an audience: every paired peer, listed peers, sharing groups, or the devices of local people. Needs P2P mode share. Admin only.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		request	body		CreateShareRequest	true	"Share to create"
//	@Success	201		{object}	p2psharing.Share
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	409		{object}	schema.ErrorResponse
//	@Router		/api/p2p/shares [post]
func CreateShareEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req CreateShareRequest
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		s, err := svc.CreateShare(c.Request().Context(), userID(c), req)
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusCreated, s)
	}
}

// UpdateShareEndpoint changes a share.
//
//	@Summary	Change a share
//	@Description	Changes the name, audience, access, state (active or paused) or settings of a share. A peer that falls out of the audience loses its running calls at once. Admin only.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string			true	"Share ID"
//	@Param		request	body		p2psharing.Patch	true	"Changes"
//	@Success	200		{object}	p2psharing.Share
//	@Failure	404		{object}	schema.ErrorResponse
//	@Router		/api/p2p/shares/{id} [patch]
func UpdateShareEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req p2psharing.Patch
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		s, err := svc.UpdateShare(c.Request().Context(), c.Param("id"), req)
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, s)
	}
}

// DeleteShareEndpoint revokes a share.
//
//	@Summary	Revoke a share
//	@Description	Removes the share and closes its calls. A lent worker drains and deregisters on the borrower. Admin only.
//	@Tags		p2p
//	@Param		id	path	string	true	"Share ID"
//	@Success	204
//	@Failure	404	{object}	schema.ErrorResponse
//	@Router		/api/p2p/shares/{id} [delete]
func DeleteShareEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.DeleteShare(c.Request().Context(), c.Param("id")); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// ShareResourcesEndpoint lists what can be shared.
//
//	@Summary	What can be shared, and with whom
//	@Description	The agents (with the tools each can expose), the collections or the machine of a kind, and the peers, groups and people an audience can name. Admin only.
//	@Tags		p2p
//	@Produce	json
//	@Param		kind	query		string	true	"folder, collection, agent or worker"
//	@Success	200		{object}	Resources
//	@Router		/api/p2p/shares/resources [get]
func ShareResourcesEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		r, err := svc.Resources(c.Request().Context(), userID(c), c.QueryParam("kind"))
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, r)
	}
}

// SharedWithMeEndpoint lists what paired peers offer.
//
//	@Summary	What paired peers share with this instance
//	@Description	Asks every paired peer for its catalog ("Shared with me"): the folders, collections, agents and workers it offers to this instance, and lists the mounts. A peer that does not answer is listed as offline.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	SharedWithMe
//	@Router		/api/p2p/shared-with-me [get]
func SharedWithMeEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		r, err := svc.SharedWithMe(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, r)
	}
}

// MountRemoteEndpoint mounts a share of a peer.
//
//	@Summary	Mount a folder or collection of a paired instance
//	@Description	Mounts the share in the Files view, read-only. Files are pulled on first read and cached.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		request	body		MountRequest	true	"Peer and share"
//	@Success	201		{object}	p2pshare.Mount
//	@Failure	404		{object}	schema.ErrorResponse
//	@Router		/api/p2p/shares/remote/mounts [post]
func MountRemoteEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req MountRequest
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		m, err := svc.MountRemote(c.Request().Context(), req.Peer, req.Share)
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusCreated, m)
	}
}

// UnmountRemoteEndpoint removes a mount.
//
//	@Summary	Unmount a remote share
//	@Description	Removes the mount and its cache.
//	@Tags		p2p
//	@Param		peer	path	string	true	"Peer ID"
//	@Param		share	path	string	true	"Share ID"
//	@Success	204
//	@Router		/api/p2p/shares/remote/mounts/{peer}/{share} [delete]
func UnmountRemoteEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.UnmountRemote(c.Request().Context(), c.Param("peer"), c.Param("share")); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// PurgeCacheEndpoint empties the pull cache of a mount.
//
//	@Summary	Empty the pull cache of a mount
//	@Description	Deletes the files that were pulled; the mount stays, and the next read pulls again.
//	@Tags		p2p
//	@Param		peer	path	string	true	"Peer ID"
//	@Param		share	path	string	true	"Share ID"
//	@Success	204
//	@Router		/api/p2p/shares/remote/mounts/{peer}/{share}/cache [delete]
func PurgeCacheEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.PurgeCache(c.Request().Context(), c.Param("peer"), c.Param("share")); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// ListLeasesEndpoint lists the workers lent by this instance.
//
//	@Summary	List the leases of the workers this instance lends
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{array}	p2psharing.Lease
//	@Router		/api/p2p/leases [get]
func ListLeasesEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		ls, err := svc.Leases(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		if ls == nil {
			ls = []p2psharing.Lease{}
		}
		return c.JSON(http.StatusOK, ls)
	}
}

// DecideLeaseEndpoint approves, denies or revokes a lease.
//
//	@Summary	Approve, deny or revoke a lease
//	@Description	The lender approves a borrower with the caps it chooses, or refuses it. A revoked lease makes the borrower drain and deregister the node.
//	@Tags		p2p
//	@Accept		json
//	@Param		id		path	string			true	"Lease ID"
//	@Param		request	body	LeaseDecision	true	"Decision"
//	@Success	204
//	@Failure	404	{object}	schema.ErrorResponse
//	@Router		/api/p2p/leases/{id} [post]
func DecideLeaseEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req LeaseDecision
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		if err := svc.DecideLease(c.Request().Context(), c.Param("id"), req.Decision, req.Caps); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// BorrowEndpoint starts using a worker that a peer lends.
//
//	@Summary	Use a worker that a paired instance lends
//	@Description	Asks the lender for a lease. When the lender approves, this instance registers a node "lent by" the peer; when the lender revokes, the node drains and is removed.
//	@Tags		p2p
//	@Accept		json
//	@Param		request	body	BorrowRequest	true	"Peer and share"
//	@Success	202
//	@Router		/api/p2p/shared-with-me/borrow [post]
func BorrowEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req BorrowRequest
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		if err := svc.Borrow(c.Request().Context(), req.Peer, req.Share); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusAccepted)
	}
}

// UnborrowEndpoint stops using a lent worker.
//
//	@Summary	Stop using a lent worker
//	@Description	Ends the lease from the borrower's side: the node drains and is removed.
//	@Tags		p2p
//	@Param		peer	path	string	true	"Peer ID"
//	@Param		share	path	string	true	"Share ID"
//	@Success	204
//	@Router		/api/p2p/shared-with-me/borrow/{peer}/{share} [delete]
func UnborrowEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.Unborrow(c.Request().Context(), c.Param("peer"), c.Param("share")); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}
