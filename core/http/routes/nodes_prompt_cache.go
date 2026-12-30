package routes

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// maxPromptCacheRequestBytes bounds the JSON body of a ticket or a commit.
const maxPromptCacheRequestBytes = 64 << 10

// maxPromptCacheUsesBytes bounds the report of the last uses, which names up to
// 2000 entries.
const maxPromptCacheUsesBytes = 1 << 20

// PromptCacheCommitRequest is the body of the commit of a ticket.
type PromptCacheCommitRequest struct {
	// Supersedes names the older entries that the new one extends.
	Supersedes []string `json:"supersedes,omitempty"`
}

// RegisterNodePromptCacheRoutes registers the routes through which a worker
// copies its prompt cache entries to the central store and reads them back.
// They take the own credential of the node, like the other /api/node/:id
// routes. store gives the central store, or nil when this frontend has none.
//
// A stored entry holds a prompt in clear. A node that waits for the approval of
// an administrator is refused, a node gets a ticket only for a user whose
// request a frontend sent to it (cluster.Service.Routed), a ticket works only
// for the node that took it,
// and a node reads only the entries that a frontend granted it for a pull
// (cluster.Service.Grant).
func RegisterNodePromptCacheRoutes(e *echo.Echo, registry *nodes.NodeRegistry, store func() *cluster.Service, options ...localai.RegisterOption) {
	if registry == nil {
		return
	}
	g := e.Group("/api/node/:id/prompt-cache", nodeReadyMiddleware(registry), nodeCredentialAuth(registry, options...), approvedBackendNode(registry))

	with := func(h func(c echo.Context, s *cluster.Service) error) echo.HandlerFunc {
		return func(c echo.Context) error {
			var s *cluster.Service
			if store != nil {
				s = store()
			}
			if s == nil {
				return promptCacheError(c, cluster.ErrOff)
			}
			return h(c, s)
		}
	}

	g.POST("/tickets", with(func(c echo.Context, s *cluster.Service) error {
		var req workerctl.PromptCacheTicketRequest
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxPromptCacheRequestBytes)
		if err := c.Bind(&req); err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid ticket request")
		}
		reply, err := s.Ticket(c.Request().Context(), c.Param("id"), req)
		if err != nil {
			return promptCacheError(c, err)
		}
		return c.JSON(http.StatusOK, reply)
	}))

	g.PUT("/objects/:ticket", with(func(c echo.Context, s *cluster.Service) error {
		id, err := strconv.ParseInt(c.Param("ticket"), 10, 64)
		if err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid ticket")
		}
		if err := s.Upload(c.Request().Context(), c.Param("id"), id, c.Request().Body); err != nil {
			return promptCacheError(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}))

	g.POST("/tickets/:ticket/commit", with(func(c echo.Context, s *cluster.Service) error {
		id, err := strconv.ParseInt(c.Param("ticket"), 10, 64)
		if err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid ticket")
		}
		var req PromptCacheCommitRequest
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxPromptCacheRequestBytes)
		if err := c.Bind(&req); err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid commit request")
		}
		if err := s.Commit(c.Request().Context(), c.Param("id"), id, req.Supersedes); err != nil {
			return promptCacheError(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}))

	g.POST("/uses", with(func(c echo.Context, s *cluster.Service) error {
		var req workerctl.PromptCacheUsesRequest
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxPromptCacheUsesBytes)
		if err := c.Bind(&req); err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid report of last uses")
		}
		if err := s.Touch(c.Request().Context(), c.Param("id"), req.Entries); err != nil {
			return promptCacheError(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}))

	g.GET("/objects/:entry", with(func(c echo.Context, s *cluster.Service) error {
		id, err := strconv.ParseInt(c.Param("entry"), 10, 64)
		if err != nil {
			return nodeRouteError(c, http.StatusBadRequest, "invalid entry")
		}
		r, entry, err := s.Open(c.Request().Context(), c.Param("id"), id)
		if err != nil {
			return promptCacheError(c, err)
		}
		defer func() { _ = r.Close() }()
		c.Response().Header().Set(echo.HeaderContentLength, strconv.FormatInt(entry.SizeBytes, 10))
		return c.Stream(http.StatusOK, echo.MIMEOctetStream, r)
	}))
}

// approvedBackendNode refuses a node that no administrator approved, and one
// that runs no backends.
func approvedBackendNode(registry *nodes.NodeRegistry) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			node, err := registry.Get(c.Request().Context(), c.Param("id"))
			if err != nil {
				return nodeRouteError(c, http.StatusNotFound, "node not found")
			}
			if node.AwaitsApproval() || (node.NodeType != "" && node.NodeType != nodes.NodeTypeBackend) {
				return nodeRouteError(c, http.StatusForbidden, "this node has no prompt cache")
			}
			return next(c)
		}
	}
}

// promptCacheError maps the errors of the central store to a status that tells
// the worker what to do: 404 the ticket is gone, take another; 409 nothing until
// the next sync; 410 forget the entry; 412 ask again after the next request of
// its user; 413 never ask for it again; 423 go on with other entries and try
// this one later; 503 the copy is off.
func promptCacheError(c echo.Context, err error) error {
	for _, m := range []struct {
		err  error
		code int
	}{
		{cluster.ErrOff, http.StatusServiceUnavailable},
		{cluster.ErrPurgesPending, http.StatusConflict},
		{cluster.ErrBusy, http.StatusLocked},
		{cluster.ErrPurged, http.StatusGone},
		{cluster.ErrNotRouted, http.StatusPreconditionFailed},
		{cluster.ErrTooLarge, http.StatusRequestEntityTooLarge},
		{cluster.ErrBadEntry, http.StatusBadRequest},
		{cluster.ErrMismatch, http.StatusUnprocessableEntity},
		{cluster.ErrExpired, http.StatusNotFound},
		{cluster.ErrNotFound, http.StatusNotFound},
	} {
		if errors.Is(err, m.err) {
			return nodeRouteError(c, m.code, m.err.Error())
		}
	}
	// The cause can name paths or endpoints of this server.
	xlog.Warn("The central prompt cache store failed", "node", c.Param("id"), "error", err)
	return nodeRouteError(c, http.StatusInternalServerError, "the central prompt cache store failed")
}

func nodeRouteError(c echo.Context, code int, message string) error {
	return c.JSON(code, schema.ErrorResponse{Error: &schema.APIError{Code: code, Message: message, Type: "node_error"}})
}
