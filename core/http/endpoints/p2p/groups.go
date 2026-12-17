package p2p

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/services/p2pgroups"
)

// GroupService is what the sharing group handlers need. The application
// implements it with p2pgroups.Service; its methods are those of that type.
type GroupService interface {
	List(ctx context.Context) ([]p2pgroups.GroupView, error)
	Get(ctx context.Context, id string) (p2pgroups.GroupView, error)
	Create(ctx context.Context, r p2pgroups.CreateRequest) (p2pgroups.GroupView, error)
	Update(ctx context.Context, id string, r p2pgroups.UpdateRequest) (p2pgroups.GroupView, error)
	Delete(ctx context.Context, id string) error
	Assign(ctx context.Context, id string, ref p2pgroups.ShareRef) (p2pgroups.GroupView, error)
	Unassign(ctx context.Context, id string, ref p2pgroups.ShareRef) (p2pgroups.GroupView, error)
	Matrix(ctx context.Context) (p2pgroups.Matrix, error)
	// VisibleTo is what the paired peer sees.
	VisibleTo(ctx context.Context, peerID string) ([]p2pgroups.VisibleShare, error)
}

// GroupList is the answer of GET /api/p2p/groups.
type GroupList struct {
	Groups []p2pgroups.GroupView `json:"groups"`
}

// SetSharesRequest is the body of PUT /api/p2p/groups/{id}/shares.
type SetSharesRequest struct {
	Shares []p2pgroups.ShareRef `json:"shares"`
}

// GroupShares is the answer of GET /api/p2p/groups/shares: what the calling
// peer sees through its groups.
type GroupShares struct {
	Shares []p2pgroups.VisibleShare `json:"shares"`
}

// failGroup maps the errors of the sharing groups, then those of the P2P layer.
func failGroup(c echo.Context, err error) error {
	switch {
	case errors.Is(err, p2pgroups.ErrNotFound):
		err = ErrNotFound
	case errors.Is(err, p2pgroups.ErrConflict):
		err = errors.Join(ErrConflict, err)
	case errors.Is(err, p2pgroups.ErrInvalid):
		err = errors.Join(ErrInvalid, err)
	}
	return fail(c, err)
}

// ListGroupsEndpoint lists the sharing groups.
//
//	@Summary	List sharing groups
//	@Description	A sharing group is a named set of paired peers and local accounts to which resources (remotes, federation groups) are shared: every member instance sees the resources of its groups. It is not a federation group. Admin only.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	GroupList
//	@Router		/api/p2p/groups [get]
func ListGroupsEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		gs, err := svc.List(c.Request().Context())
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, GroupList{Groups: gs})
	}
}

// CreateGroupEndpoint makes a sharing group.
//
//	@Summary	Create a sharing group
//	@Description	Members are peer IDs of paired devices or remotes over P2P; people are IDs of local accounts; shares are {kind, id} of a remote or a federation group. 400 for an unknown peer, account or resource, 409 when the name is taken.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		request	body		p2pgroups.CreateRequest	true	"The group"
//	@Success	201		{object}	p2pgroups.GroupView
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	409		{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups [post]
func CreateGroupEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req p2pgroups.CreateRequest
		if err := bind(c, &req); err != nil {
			return err
		}
		g, err := svc.Create(c.Request().Context(), req)
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusCreated, g)
	}
}

// GetGroupEndpoint returns one sharing group.
//
//	@Summary	Get a sharing group
//	@Tags		p2p
//	@Produce	json
//	@Param		id	path		string	true	"Group ID"
//	@Success	200	{object}	p2pgroups.GroupView
//	@Failure	404	{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id} [get]
func GetGroupEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		g, err := svc.Get(c.Request().Context(), c.Param("id"))
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, g)
	}
}

// UpdateGroupEndpoint changes a sharing group.
//
//	@Summary	Update a sharing group
//	@Description	A field that is absent is left as it is; members, people and shares are replaced as a whole.
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string					true	"Group ID"
//	@Param		request	body		p2pgroups.UpdateRequest	true	"The change"
//	@Success	200		{object}	p2pgroups.GroupView
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	404		{object}	schema.ErrorResponse
//	@Failure	409		{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id} [patch]
func UpdateGroupEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req p2pgroups.UpdateRequest
		if err := bind(c, &req); err != nil {
			return err
		}
		g, err := svc.Update(c.Request().Context(), c.Param("id"), req)
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, g)
	}
}

// DeleteGroupEndpoint deletes a sharing group.
//
//	@Summary	Delete a sharing group
//	@Description	Its members stop seeing what only this group shared. The resources, peers and accounts stay.
//	@Tags		p2p
//	@Produce	json
//	@Param		id	path		string	true	"Group ID"
//	@Success	200	{object}	OKResponse
//	@Failure	404	{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id} [delete]
func DeleteGroupEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.Delete(c.Request().Context(), c.Param("id")); err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, OKResponse{OK: true})
	}
}

// SetGroupSharesEndpoint replaces the resources of a group.
//
//	@Summary	Set the shares of a sharing group
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string				true	"Group ID"
//	@Param		request	body		SetSharesRequest	true	"The resources"
//	@Success	200		{object}	p2pgroups.GroupView
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	404		{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id}/shares [put]
func SetGroupSharesEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req SetSharesRequest
		if err := bind(c, &req); err != nil {
			return err
		}
		if req.Shares == nil {
			req.Shares = []p2pgroups.ShareRef{}
		}
		g, err := svc.Update(c.Request().Context(), c.Param("id"), p2pgroups.UpdateRequest{Shares: &req.Shares})
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, g)
	}
}

// AssignGroupShareEndpoint assigns one resource to a group.
//
//	@Summary	Assign a resource to a sharing group
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string				true	"Group ID"
//	@Param		request	body		p2pgroups.ShareRef	true	"The resource"
//	@Success	200		{object}	p2pgroups.GroupView
//	@Failure	400		{object}	schema.ErrorResponse
//	@Failure	404		{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id}/shares [post]
func AssignGroupShareEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var ref p2pgroups.ShareRef
		if err := bind(c, &ref); err != nil {
			return err
		}
		g, err := svc.Assign(c.Request().Context(), c.Param("id"), ref)
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, g)
	}
}

// UnassignGroupShareEndpoint takes one resource out of a group.
//
//	@Summary	Remove a resource from a sharing group
//	@Tags		p2p
//	@Produce	json
//	@Param		id		path		string	true	"Group ID"
//	@Param		kind	query		string	true	"Kind of the resource"
//	@Param		rid		query		string	true	"ID of the resource"
//	@Success	200		{object}	p2pgroups.GroupView
//	@Failure	404		{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/{id}/shares [delete]
func UnassignGroupShareEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		ref := p2pgroups.ShareRef{Kind: p2pgroups.Kind(c.QueryParam("kind")), ID: c.QueryParam("rid")}
		g, err := svc.Unassign(c.Request().Context(), c.Param("id"), ref)
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, g)
	}
}

// GroupMatrixEndpoint returns the resources by groups.
//
//	@Summary	Resources by sharing groups
//	@Description	One row per resource that can be shared, one column per group: the table of the Groups page.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	p2pgroups.Matrix
//	@Router		/api/p2p/groups/matrix [get]
func GroupMatrixEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		m, err := svc.Matrix(c.Request().Context())
		if err != nil {
			return failGroup(c, err)
		}
		return c.JSON(http.StatusOK, m)
	}
}

// MyGroupSharesEndpoint tells a paired peer what its groups share with it. Like
// the routes it is served only over P2P: the caller is the peer the connection
// authenticated, and a request that did not arrive over P2P gets 404.
//
//	@Summary	What the groups of this peer share (over P2P only)
//	@Description	Served only on the P2P protocol /localai/http/1, and only to a paired device; the normal HTTP listener answers 404 and a peer that is not paired gets 403. The answer lists, once each, the resources of every sharing group that has the caller as a member, with the names of the groups. It has no address, key or path: a resource is reached the usual way.
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{object}	GroupShares
//	@Failure	403	{object}	schema.ErrorResponse
//	@Failure	404	{object}	schema.ErrorResponse
//	@Router		/api/p2p/groups/shares [get]
func MyGroupSharesEndpoint(svc GroupService) echo.HandlerFunc {
	return func(c echo.Context) error {
		from, ok := PeerFrom(c.Request().Context())
		if !ok {
			return fail(c, ErrNotFound)
		}
		shares, err := svc.VisibleTo(c.Request().Context(), from)
		if err != nil {
			return failGroup(c, err)
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, GroupShares{Shares: shares})
	}
}
