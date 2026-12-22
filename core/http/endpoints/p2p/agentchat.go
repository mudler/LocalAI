package p2p

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
)

// AgentChatService is what the handlers of the cross-instance agent chat need
// from the P2P layer: the shares of this instance (the agents it offers to its
// paired peers) and the chats with the agents the paired peers offer to it.
type AgentChatService interface {
	// ListAgentShares lists the agents this instance shares.
	ListAgentShares(ctx context.Context) ([]AgentShare, error)
	// ShareAgent shares a saved agent with paired peers; sharing it again
	// replaces its peers and description.
	ShareAgent(ctx context.Context, req ShareAgentRequest) (AgentShare, error)
	// UnshareAgent removes a share and stops its running chats.
	UnshareAgent(ctx context.Context, id string) error
	// RemoteAgents lists the agents paired peers share with this instance.
	RemoteAgents(ctx context.Context) ([]RemoteAgent, error)
	// ChatRemoteAgent sends a chat completion request to a shared agent of a
	// peer and returns the streamed answer.
	ChatRemoteAgent(ctx context.Context, peer, share string, body []byte) (io.ReadCloser, error)
}

// AgentShare is an agent of this instance offered to paired peers.
type AgentShare struct {
	ID          string `json:"id"`
	AgentID     string `json:"agent_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Peers are the peer IDs the share is limited to; empty means every
	// paired peer.
	Peers     []string  `json:"peers"`
	CreatedAt time.Time `json:"created_at"`
}

// ShareAgentRequest is the body of POST /api/p2p/agent-shares.
type ShareAgentRequest struct {
	AgentID string `json:"agent_id"`
	// Name defaults to the name of the agent.
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// Peers limits the share to these paired peers; empty shares with every
	// paired peer.
	Peers []string `json:"peers,omitempty"`
}

// RemoteAgent is an agent of another instance, as the agent list shows it.
type RemoteAgent struct {
	// ID is "<peer>:<share>", the ID of the agent in the list.
	ID          string `json:"id"`
	PeerID      string `json:"peer_id"`
	ShareID     string `json:"share_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Instance is the name of the owner instance, for the badge.
	Instance string `json:"instance"`
	Remote   bool   `json:"remote"`
}

const maxAgentChatBody = 4 << 20

// ListAgentSharesEndpoint lists the agents this instance shares.
//
//	@Summary	List the agents shared with paired peers
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{array}	AgentShare
//	@Router		/api/p2p/agent-shares [get]
func ListAgentSharesEndpoint(svc AgentChatService) echo.HandlerFunc {
	return func(c echo.Context) error {
		out, err := svc.ListAgentShares(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, out)
	}
}

// ShareAgentEndpoint shares an agent with paired peers.
//
//	@Summary	Share an agent with paired peers
//	@Tags		p2p
//	@Accept		json
//	@Produce	json
//	@Param		share	body		ShareAgentRequest	true	"The agent and the peers"
//	@Success	200		{object}	AgentShare
//	@Failure	400		"Unknown agent, or a peer that is not paired"
//	@Router		/api/p2p/agent-shares [post]
func ShareAgentEndpoint(svc AgentChatService) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req ShareAgentRequest
		if err := bind(c, &req); err != nil {
			return err
		}
		out, err := svc.ShareAgent(c.Request().Context(), req)
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, out)
	}
}

// UnshareAgentEndpoint stops sharing an agent. The chats that run on the share
// end at once.
//
//	@Summary	Stop sharing an agent
//	@Tags		p2p
//	@Param		id	path	string	true	"Share ID"
//	@Success	204
//	@Router		/api/p2p/agent-shares/{id} [delete]
func UnshareAgentEndpoint(svc AgentChatService) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := svc.UnshareAgent(c.Request().Context(), c.Param("id")); err != nil {
			return fail(c, err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// RemoteAgentsEndpoint lists the agents paired peers share with this instance.
//
//	@Summary	List the remote agents
//	@Tags		p2p
//	@Produce	json
//	@Success	200	{array}	RemoteAgent
//	@Router		/api/p2p/remote-agents [get]
func RemoteAgentsEndpoint(svc AgentChatService) echo.HandlerFunc {
	return func(c echo.Context) error {
		out, err := svc.RemoteAgents(c.Request().Context())
		if err != nil {
			return fail(c, err)
		}
		return c.JSON(http.StatusOK, out)
	}
}

// RemoteAgentChatEndpoint forwards a chat completion request to a shared agent
// of a paired peer, over P2P, and streams the answer back. The request is the
// body of POST /v1/chat/completions.
//
//	@Summary	Chat with a remote agent
//	@Tags		p2p
//	@Accept		json
//	@Produce	text/event-stream
//	@Param		peer	path	string	true	"Peer ID"
//	@Param		share	path	string	true	"Share ID"
//	@Router		/api/p2p/remote-agents/{peer}/{share}/chat/completions [post]
func RemoteAgentChatEndpoint(svc AgentChatService) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxAgentChatBody)
		body, err := io.ReadAll(c.Request().Body)
		if err != nil || len(body) == 0 {
			return fail(c, ErrInvalid)
		}
		rc, err := svc.ChatRemoteAgent(c.Request().Context(), c.Param("peer"), c.Param("share"), body)
		if err != nil {
			var se interface{ ChatStatus() int }
			if errors.As(err, &se) {
				return c.JSON(se.ChatStatus(), schema.ErrorResponse{Error: &schema.APIError{Message: err.Error(), Code: se.ChatStatus(), Type: "p2p_error"}})
			}
			return fail(c, err)
		}
		defer rc.Close()
		w := c.Response()
		w.Header().Set(echo.HeaderContentType, "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		buf := make([]byte, 4096)
		for {
			n, err := rc.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return nil
				}
				w.Flush()
			}
			if err != nil {
				return nil
			}
		}
	}
}
