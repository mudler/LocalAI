package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/provider"
)

// addonChatURL is the chat route as the in-process transport serves it.
const addonChatURL = "http://studio.invalid/v1/chat/completions"

// maxAddonChatAnswer bounds the answer of one model call of an add-on.
const maxAddonChatAnswer = 8 << 20

// AddonChatRefusal is a refusal of the chat route for a model call of an
// add-on: the account, the model list, the quota, a request the model cannot
// take, a model that is loading or failed. Status is the route's status.
// Message is the route's own sentence for a 4xx answer, which the route
// builds without a path; it is empty for a server error, whose text may name
// files and is only logged.
type AddonChatRefusal struct {
	Status  int
	Message string
	// Loading is set when the model is still loading: the add-on may try
	// again later.
	Loading bool
}

func (e *AddonChatRefusal) Error() string {
	return fmt.Sprintf("the chat route refused the call (%d): %s", e.Status, e.Message)
}

// AddonChat runs one chat completion for a model call of an add-on (the host
// operation model.chat) as the owner of its delegation. It goes through the
// application's own chat route in memory, so the route's whole chain applies
// as for a chat of the owner: the feature, the model list, the quota, the
// usage log. The call runs no tool on the server: no MCP server, also on a
// model with mcp.auto, and no assistant or add-on tool. body is the request;
// the answer is the body of the response. Every refusal of the route is an
// *AddonChatRefusal.
func (s *Service) AddonChat(ctx context.Context, owner string, body []byte) ([]byte, error) {
	if s.d.Provider == nil {
		return nil, errors.New("studio: no model provider")
	}
	ctx = auth.WithoutServerTools(ctx)
	if s.d.Users != nil && owner != AnonymousPrincipal {
		u, err := s.d.Users(ctx, owner)
		if err != nil || u == nil {
			return nil, &AddonChatRefusal{Status: http.StatusForbidden, Message: "the owner of the delegation is not an active account"}
		}
		ctx = auth.WithInternalUser(ctx, u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addonChatURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The transport itself, not a client of a chat turn: a turn turns a
	// refusal into an error with no status, and an add-on must learn which
	// refusal it met.
	resp, err := s.d.Provider.Transport().RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && provider.IsLoading(resp) {
		return nil, &AddonChatRefusal{Status: resp.StatusCode, Loading: true}
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxAddonChatAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxAddonChatAnswer {
		return nil, errors.New("studio: the answer of the model is too large")
	}
	if resp.StatusCode == http.StatusOK {
		return out, nil
	}
	if resp.StatusCode >= http.StatusInternalServerError {
		if s.log != nil {
			s.log.Warn("studio: a model call of an add-on failed", "owner", owner, "status", resp.StatusCode, "detail", truncate(string(out), 500))
		}
		return nil, &AddonChatRefusal{Status: resp.StatusCode}
	}
	return nil, &AddonChatRefusal{Status: resp.StatusCode, Message: routeMessage(out)}
}

// routeMessage reads the message of an error body of the chat route.
func routeMessage(b []byte) string {
	var e struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(b, &e) != nil {
		return ""
	}
	var nested struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(e.Error, &nested) == nil && nested.Message != "" {
		return nested.Message
	}
	var plain string
	if json.Unmarshal(e.Error, &plain) == nil && plain != "" {
		return plain
	}
	return e.Message
}
