package p2p

import (
	"net/http"

	"github.com/labstack/echo/v4"
)

type LANState struct {
	Enabled bool      `json:"enabled"`
	Name    string    `json:"name"`
	Peers   []LANPeer `json:"peers"`
}

type LANPeer struct {
	PeerID    string   `json:"peer_id"`
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	SessionID string   `json:"session_id"`
	Words     []string `json:"words"`
	Approved  bool     `json:"approved"`
}

type LANDecision struct {
	PeerID    string `json:"peer_id"`
	SessionID string `json:"session_id"`
	Approve   *bool  `json:"approve"`
}

// LANEndpoint lists live comparisons for an administrator.
//
// @Summary List pending LAN peers and their four confirmation words
// @Tags p2p
// @Produce json
// @Success 200 {object} LANState
// @Router /api/p2p/lan [get]
func LANEndpoint(svc Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		state, err := svc.LAN(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, state)
	}
}

// DecideLANEndpoint accepts one administrator decision for the shown session.
//
// @Summary Approve or reject a LAN comparison after checking both screens
// @Tags p2p
// @Accept json
// @Param decision body LANDecision true "Session and explicit decision"
// @Success 204 "Decision recorded"
// @Failure 400 "Incomplete request"
// @Failure 409 "Session closed, disabled or already decided"
// @Router /api/p2p/lan/decision [post]
func DecideLANEndpoint(svc Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req LANDecision
		if err := bind(c, &req); err != nil || c.Response().Committed {
			return err
		}
		if req.PeerID == "" || req.SessionID == "" || req.Approve == nil {
			return fail(c, ErrInvalid)
		}
		if err := svc.DecideLAN(c.Request().Context(), req); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}
