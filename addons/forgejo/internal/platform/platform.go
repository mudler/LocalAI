// SPDX-License-Identifier: MIT

// Package platform is the connector route of the Forgejo add-on. It carries no
// messages: a connection of kind forgejo holds the instance address and the
// token that the tools use. The route gets the token only, with no address, so
// it cannot reach the instance; the "check" tool does that, and the settings
// page calls it.
package platform

import (
	"context"
	"errors"
	"time"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Kind is the one kind of binding this add-on serves.
const Kind = "forgejo"

// ErrNoMessages is what the ops that send answer.
var ErrNoMessages = errors.New("this add-on does not carry messages")

// Platform is Forgejo as a connector.Platform.
type Platform struct{}

var _ connector.Platform = Platform{}

func (Platform) Kind() string  { return Kind }
func (Platform) MaxRunes() int { return 60000 }

// Poll returns no update. It waits for the time the host allows so the loop of
// an enabled binding does not spin.
func (Platform) Poll(ctx context.Context, _ string, _ int64, wait int) ([]contract.ConnectorMessage, error) {
	if wait <= 0 {
		return nil, nil
	}
	t := time.NewTimer(time.Duration(wait) * time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, nil
	}
}

func (Platform) Send(context.Context, contract.ConnectorRequest) (string, error) {
	return "", ErrNoMessages
}
func (Platform) Edit(context.Context, contract.ConnectorRequest) error   { return ErrNoMessages }
func (Platform) Typing(context.Context, contract.ConnectorRequest) error { return nil }

// Me answers for a token with no address to ask: it only refuses an empty one.
func (Platform) Me(_ context.Context, token string) (connector.Bot, error) {
	if token == "" {
		return connector.Bot{}, connector.ErrUnauthorized
	}
	return connector.Bot{ID: "forgejo", Username: "access token"}, nil
}
