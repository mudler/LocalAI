package routes

import (
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
)

// InstanceJoinRoutes are the inputs of RegisterInstanceJoinRoutes.
type InstanceJoinRoutes struct {
	// Joiner is the join of this instance. Nil on an instance that cannot
	// join another one: the routes answer 503.
	Joiner localai.InstanceJoiner
	// NodeName is the name this instance takes on the other one by default.
	NodeName func() string
	// LocalOnly, when set, runs after the admin middleware on the routes that
	// read a link or change the join. An instance with authentication off sets
	// it to the local operator check: every caller is an administrator there,
	// and a join lends the compute of this machine and lets the other
	// instance install backends here.
	LocalOnly echo.MiddlewareFunc
}

// RegisterInstanceJoinRoutes registers the admin API of the join of this
// instance to another one as a worker:
//
//	GET    /api/instance-join          the state of the join
//	POST   /api/instance-join/preview  check a share link
//	POST   /api/instance-join          join with a share link and an offer
//	PUT    /api/instance-join/offer    change the offer, pause or resume
//	DELETE /api/instance-join          leave
func RegisterInstanceJoinRoutes(e *echo.Echo, adminMw echo.MiddlewareFunc, r InstanceJoinRoutes) {
	path := localai.InstanceJoinPath
	if r.Joiner == nil {
		unavailable := localai.UnavailableInstanceJoinEndpoint()
		e.GET(path, unavailable, adminMw)
		e.POST(path+"/preview", unavailable, adminMw)
		e.POST(path, unavailable, adminMw)
		e.PUT(path+"/offer", unavailable, adminMw)
		e.DELETE(path, unavailable, adminMw)
		return
	}
	change := []echo.MiddlewareFunc{adminMw}
	if r.LocalOnly != nil {
		change = append(change, r.LocalOnly)
	}
	nodeName := r.NodeName
	if nodeName == nil {
		nodeName = func() string { return "" }
	}
	e.GET(path, localai.GetInstanceJoinEndpoint(r.Joiner), adminMw)
	e.POST(path+"/preview", localai.PreviewInstanceJoinEndpoint(r.Joiner, nodeName), change...)
	e.POST(path, localai.JoinInstanceEndpoint(r.Joiner), change...)
	e.PUT(path+"/offer", localai.SetInstanceJoinOfferEndpoint(r.Joiner), change...)
	e.DELETE(path, localai.LeaveInstanceEndpoint(r.Joiner), change...)
}

// LocalOperatorInstanceJoinMessage is what a caller is told when an instance
// with authentication off refuses to change its join for it.
func LocalOperatorInstanceJoinMessage(listen string) string {
	port := localOperatorPort(listen)
	return "authentication is off, so this instance can join another one only from the machine that runs it, without a proxy. " +
		"Open the web UI there at http://127.0.0.1:" + port + ". To manage the join from another machine, turn on authentication (LOCALAI_AUTH=true)"
}
