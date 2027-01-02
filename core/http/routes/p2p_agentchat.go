package routes

import (
	"github.com/labstack/echo/v4"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
)

// registerP2PAgentChatRoutes registers the cross-instance agent chat: the
// administrator shares an agent with the paired peers, and a user with the
// p2p_pair feature lists the agents the peers share and chats with them. The
// user routes are in auth.RouteFeatureRegistry under the p2p_pair feature.
func registerP2PAgentChatRoutes(e *echo.Echo, svc p2papi.AgentChatService, adminMw echo.MiddlewareFunc) {
	e.GET("/api/p2p/agent-shares", p2papi.ListAgentSharesEndpoint(svc), adminMw)
	e.POST("/api/p2p/agent-shares", p2papi.ShareAgentEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/agent-shares/:id", p2papi.UnshareAgentEndpoint(svc), adminMw)
	e.GET("/api/p2p/remote-agents", p2papi.RemoteAgentsEndpoint(svc))
	e.POST("/api/p2p/remote-agents/:peer/:share/chat/completions", p2papi.RemoteAgentChatEndpoint(svc))
}
