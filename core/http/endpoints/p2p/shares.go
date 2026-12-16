package p2p

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// ShareService is what the handlers of the folder shares need: the shares
// this instance offers to its paired peers, and the shares that paired peers
// offer to it. Read-only in v1.
type ShareService interface {
	// ListShares lists the shares this instance offers.
	ListShares(ctx context.Context) ([]p2pshare.Share, error)
	// CreateShare adds a share; by is the administrator.
	CreateShare(ctx context.Context, by string, req p2pshare.CreateRequest) (p2pshare.Share, error)
	// DeleteShare revokes a share: its streams close at once.
	DeleteShare(ctx context.Context, id string) error
	// RemoteShares asks every paired peer what it offers, and lists the mounts.
	RemoteShares(ctx context.Context) (RemoteShares, error)
	// MountRemote mounts a share of a peer in the Files view, read-only.
	MountRemote(ctx context.Context, peer, share string) (p2pshare.Mount, error)
	// UnmountRemote removes a mount and its cache.
	UnmountRemote(ctx context.Context, peer, share string) error
}

// ShareList is the answer of GET /api/p2p/shares.
type ShareList struct {
	Shares []p2pshare.Share `json:"shares"`
}

// RemoteShares is the answer of GET /api/p2p/shares/remote: "Shared with you".
type RemoteShares struct {
	Peers  []RemotePeer     `json:"peers"`
	Mounts []p2pshare.Mount `json:"mounts"`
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
	ID      string `json:"id"`
	Name    string `json:"name"`
	Access  string `json:"access"`
	Mounted bool   `json:"mounted"`
	// Ref is the value of the remote parameter of the files routes.
	Ref string `json:"ref"`
}

// MountRequest is the body of POST /api/p2p/shares/remote/mounts.
type MountRequest struct {
	Peer  string `json:"peer"`
	Share string `json:"share"`
}

// ListSharesEndpoint lists the shares of this instance.
//
//	@Summary	List the folder shares this instance offers
//	@Description	The folders that paired LocalAI instances may read. Read-only. Needs P2P mode share. Admin only.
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
			shares = []p2pshare.Share{}
		}
		return c.JSON(http.StatusOK, ShareList{Shares: shares})
	}
}

// CreateShareEndpoint offers a folder.
//
//	@Summary	Share a folder with paired instances
//	@Description	Offers a folder under the data path, read-only, to the paired peers named in peers, or to every paired peer when peers is empty. The path must stay inside the data path. Needs P2P mode share. Admin only.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		request	body		p2pshare.CreateRequest	true	"Share to create"
//	@Success	201		{object}	p2pshare.Share
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	409		{object}	schema.ErrorResponse
//	@Router		/api/p2p/shares [post]
func CreateShareEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req p2pshare.CreateRequest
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

// DeleteShareEndpoint revokes a share.
//
//	@Summary	Revoke a folder share
//	@Description	Removes the share and closes the streams that read it. Paired instances that mounted it lose access. Admin only.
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

// RemoteSharesEndpoint lists what paired peers offer.
//
//	@Summary	Folder shares offered to this instance
//	@Description	Asks every paired peer which folders it shares with this instance ("Shared with you"), and lists the mounts. A peer that does not answer is listed as offline.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	RemoteShares
//	@Router		/api/p2p/shares/remote [get]
func RemoteSharesEndpoint(svc ShareService) echo.HandlerFunc {
	return func(c echo.Context) error {
		out, err := svc.RemoteShares(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, out)
	}
}

// MountRemoteEndpoint mounts a share of a peer.
//
//	@Summary	Mount a remote folder share, read-only
//	@Description	Adds the share to the Files view: read it with the remote parameter of GET /api/chats/files and /api/chats/files/content. Files are pulled on demand and cached; nothing syncs.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		request	body		MountRequest	true	"Peer and share"
//	@Success	201		{object}	p2pshare.Mount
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
//	@Summary	Unmount a remote folder share
//	@Description	Removes the mount and the files cached for it.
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
