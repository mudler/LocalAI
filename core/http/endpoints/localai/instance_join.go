package localai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/instancejoin"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
)

// InstanceJoinPath is the admin API of the join of this instance to another
// one as a worker.
const InstanceJoinPath = "/api/instance-join"

// InstanceJoiner is the join of this instance to another one.
// *instancejoin.Manager is one.
type InstanceJoiner interface {
	Status() instancejoin.Status
	Check(ctx context.Context, link string) (instancejoin.Link, error)
	Join(ctx context.Context, link, nodeName string, offer instancejoin.Offer) (instancejoin.Status, error)
	SetOffer(offer instancejoin.Offer) (instancejoin.Status, error)
	Leave() (instancejoin.Status, error)
}

// InstanceJoinPreviewRequest is the body of POST /api/instance-join/preview.
type InstanceJoinPreviewRequest struct {
	// Link is the share link that the other instance made.
	Link string `json:"link"`
}

// InstanceJoinHost is the instance that a link leads to.
type InstanceJoinHost struct {
	URL       string    `json:"url"`
	Name      string    `json:"name,omitempty"`
	Instance  string    `json:"instance"`
	ExpiresAt time.Time `json:"expires_at"`
	// Loopback says that the address names the machine of the other
	// instance only: the link works only when both run on one machine.
	Loopback bool `json:"loopback"`
}

// InstanceJoinMachine is what this machine has to offer.
type InstanceJoinMachine struct {
	NodeName      string `json:"node_name"`
	GPUVendor     string `json:"gpu_vendor,omitempty"`
	TotalVRAM     uint64 `json:"total_vram"`
	TotalRAM      uint64 `json:"total_ram"`
	UnifiedMemory bool   `json:"unified_memory"`
}

// InstanceJoinPreview is the answer of POST /api/instance-join/preview.
type InstanceJoinPreview struct {
	Host    InstanceJoinHost    `json:"host"`
	Machine InstanceJoinMachine `json:"machine"`
	// Offer is the offer that the form starts from. The admin confirms it,
	// or changes it, before the join.
	Offer instancejoin.Offer `json:"offer"`
}

// InstanceJoinRequest is the body of POST /api/instance-join.
type InstanceJoinRequest struct {
	Link string `json:"link"`
	// NodeName is the name of this instance on the other one. Empty is the
	// host name of this machine.
	NodeName string `json:"node_name"`
	// Offer is what this instance lends. It is required: the admin chooses
	// it at the first join.
	Offer *instancejoin.Offer `json:"offer"`
}

// DefaultInstanceJoinOffer is the offer that the form of a first join starts
// from: one model of the other instance at a time, in at most 80% of the GPU
// memory.
var DefaultInstanceJoinOffer = instancejoin.Offer{Enabled: true, MaxLoads: 1, MemoryPercent: 80}

func instanceJoinError(c echo.Context, err error) error {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, instancejoin.ErrBadLink), errors.Is(err, instancejoin.ErrExpired):
		status = http.StatusBadRequest
	case errors.Is(err, instancejoin.ErrLoop), errors.Is(err, instancejoin.ErrAlreadyJoined):
		status = http.StatusConflict
	case errors.Is(err, instancejoin.ErrNotJoined):
		status = http.StatusNotFound
	}
	// The messages never hold the link or the token: the checks name what is
	// wrong, not what the link carries.
	return c.JSON(status, map[string]string{"error": err.Error()})
}

// UnavailableInstanceJoinEndpoint answers on an instance that cannot join
// another one.
func UnavailableInstanceJoinEndpoint() echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{
			"error": "this instance cannot join another one: it runs in distributed mode or has no data path",
		})
	}
}

// GetInstanceJoinEndpoint returns the join of this instance.
//
// @Summary The join of this instance to another one
// @Description Returns whether this instance joined another LocalAI instance as a worker, and the state: none, connecting, waiting_approval, connected, reconnecting, paused, stopping, ended or left, with the last error. It never shows the share link or the token. Admin only.
// @Tags Nodes
// @Success 200 {object} instancejoin.Status
// @Failure 503 {object} map[string]string "This instance cannot join another one"
// @Router /api/instance-join [get]
func GetInstanceJoinEndpoint(j InstanceJoiner) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, j.Status())
	}
}

// PreviewInstanceJoinEndpoint reads a share link and says what a join would do.
//
// @Summary Check a share link before joining
// @Description Reads a share link of another instance, checks its expiry and that it makes no loop (a link to this instance, or to an instance that is a worker of this one), and returns the instance it leads to, what this machine has to offer and the offer that the form starts from. It does not contact the other instance and spends nothing. Admin only; with authentication off, only from this machine.
// @Tags Nodes
// @Param request body localai.InstanceJoinPreviewRequest true "share link"
// @Success 200 {object} localai.InstanceJoinPreview
// @Failure 400 {object} map[string]string "Not a share link, or an expired one"
// @Failure 409 {object} map[string]string "The link makes a loop"
// @Router /api/instance-join/preview [post]
func PreviewInstanceJoinEndpoint(j InstanceJoiner, nodeName func() string) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req InstanceJoinPreviewRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		l, err := j.Check(c.Request().Context(), req.Link)
		if err != nil {
			return instanceJoinError(c, err)
		}
		out := InstanceJoinPreview{
			Host: InstanceJoinHost{
				URL: l.URL, Name: l.Name, Instance: l.Instance, ExpiresAt: l.Expires,
				Loopback: instancejoin.IsLoopbackURL(l.URL),
			},
			Machine: InstanceJoinMachine{NodeName: nodeName(), UnifiedMemory: xsysinfo.HasUnifiedMemory()},
			Offer:   DefaultInstanceJoinOffer,
		}
		if v, err := xsysinfo.TotalAvailableVRAM(); err == nil {
			out.Machine.TotalVRAM = v
		}
		if vendor, err := xsysinfo.DetectGPUVendor(); err == nil {
			out.Machine.GPUVendor = vendor
		}
		if ram, err := xsysinfo.GetSystemRAMInfo(); err == nil && ram != nil {
			out.Machine.TotalRAM = ram.Total
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, out)
	}
}

// JoinInstanceEndpoint joins another instance as a worker.
//
// @Summary Join another instance as a worker
// @Description Redeems a share link of another LocalAI instance: this instance runs a worker in its own process, which registers with the other instance and holds a websocket tunnel to it. This instance keeps serving its own users; only the compute of its backends is shared. The offer is required: enabled (off keeps the join paused), max_loads (models of the other instance loaded at once, 0 is no cap) and memory_percent (share of the GPU memory, 0 is no cap). The join is kept in the data path and comes back after a restart. Admin only; with authentication off, only from this machine.
// @Tags Nodes
// @Param request body localai.InstanceJoinRequest true "share link and offer"
// @Success 202 {object} instancejoin.Status
// @Failure 400 {object} map[string]string "Not a share link, an expired one, or no offer"
// @Failure 409 {object} map[string]string "The link makes a loop, or this instance joined another one already"
// @Router /api/instance-join [post]
func JoinInstanceEndpoint(j InstanceJoiner) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req InstanceJoinRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		if req.Offer == nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "choose what this instance offers first: offer.enabled, offer.max_loads and offer.memory_percent"})
		}
		if len(req.NodeName) > 255 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "node_name exceeds 255 characters"})
		}
		if err := req.Offer.Validate(); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		st, err := j.Join(c.Request().Context(), req.Link, req.NodeName, *req.Offer)
		if err != nil {
			return instanceJoinError(c, err)
		}
		return c.JSON(http.StatusAccepted, st)
	}
}

// SetInstanceJoinOfferEndpoint changes the offer of the join.
//
// @Summary Change what this instance offers to the instance it joined
// @Description Changes the offer: enabled off pauses it (the worker stops and the other instance drains this node, the join is kept), on resumes it; a change of max_loads or memory_percent starts the worker again with the new limits. Admin only; with authentication off, only from this machine.
// @Tags Nodes
// @Param request body instancejoin.Offer true "offer"
// @Success 200 {object} instancejoin.Status
// @Failure 400 {object} map[string]string "A limit is out of range"
// @Failure 404 {object} map[string]string "This instance joined no other instance"
// @Router /api/instance-join/offer [put]
func SetInstanceJoinOfferEndpoint(j InstanceJoiner) echo.HandlerFunc {
	return func(c echo.Context) error {
		var offer instancejoin.Offer
		if err := c.Bind(&offer); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		if err := offer.Validate(); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		st, err := j.SetOffer(offer)
		if err != nil {
			return instanceJoinError(c, err)
		}
		return c.JSON(http.StatusOK, st)
	}
}

// LeaveInstanceEndpoint leaves the instance that this one joined.
//
// @Summary Leave the instance that this instance joined
// @Description Stops the worker of the join: the other instance drains this node and it deregisters, as any worker that stops. Then the join, the own credential of the node and the models that the other instance staged here are removed. Admin only; with authentication off, only from this machine.
// @Tags Nodes
// @Success 200 {object} instancejoin.Status
// @Failure 404 {object} map[string]string "This instance joined no other instance"
// @Router /api/instance-join [delete]
func LeaveInstanceEndpoint(j InstanceJoiner) echo.HandlerFunc {
	return func(c echo.Context) error {
		st, err := j.Leave()
		if err != nil {
			return instanceJoinError(c, err)
		}
		return c.JSON(http.StatusOK, st)
	}
}
