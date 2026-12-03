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
)

// addonChatURL is the chat route as the in-process transport serves it.
const addonChatURL = "http://studio.invalid/v1/chat/completions"

// maxAddonChatAnswer bounds the answer of one model call of an add-on.
const maxAddonChatAnswer = 8 << 20

// AddonChatRefusal is a refusal of the chat route for a model call of an
// add-on: the model list of the owner, the quota, a request the model cannot
// take. Message is the route's own sentence.
type AddonChatRefusal struct {
	Status  int
	Message string
}

func (e *AddonChatRefusal) Error() string {
	return fmt.Sprintf("the chat route refused the call (%d): %s", e.Status, e.Message)
}

// AddonChat runs one chat completion for a model call of an add-on (the host
// operation model.chat) as the owner of its delegation. It goes through the
// application's own chat route in memory, so the route's whole chain applies
// as for a chat of the owner: the feature, the model list, the quota, the
// usage log. body is the request; the answer is the body of the response.
func (s *Service) AddonChat(ctx context.Context, owner string, body []byte) ([]byte, error) {
	if s.d.Provider == nil {
		return nil, errors.New("studio: no model provider")
	}
	var user *auth.User
	if s.d.Users != nil && owner != AnonymousPrincipal {
		u, err := s.d.Users(ctx, owner)
		if err != nil {
			return nil, &AddonChatRefusal{Status: http.StatusForbidden, Message: "the owner of the delegation is not an active account"}
		}
		user = u
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addonChatURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.d.Provider.Transport().Client(user).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxAddonChatAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxAddonChatAnswer {
		return nil, errors.New("studio: the answer of the model is too large")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &AddonChatRefusal{Status: resp.StatusCode, Message: routeMessage(out)}
	}
	return out, nil
}

// routeMessage reads the message of an error body of the chat route.
func routeMessage(b []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) == nil {
		if e.Error.Message != "" {
			return e.Error.Message
		}
		if e.Message != "" {
			return e.Message
		}
	}
	return ""
}
