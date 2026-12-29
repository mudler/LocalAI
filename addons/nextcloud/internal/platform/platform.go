// SPDX-License-Identifier: MIT

// Package platform is the connector route of the Nextcloud add-on. A binding
// of kind nextcloud carries no messages: it holds the sealed record that the
// tools use. The host's Test call asks "me" with the credential, so Me tells
// the person whose login the record holds, from the record alone and without a
// request: it is never given more than the credential.
package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/account"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Kind is the one kind of binding this add-on serves.
const Kind = "nextcloud"

// ErrNoMessages is what the ops that send answer.
var ErrNoMessages = errors.New("this add-on does not carry messages")

// Platform is Nextcloud as a connector.Platform.
type Platform struct{}

var _ connector.Platform = Platform{}

func (Platform) Kind() string  { return Kind }
func (Platform) MaxRunes() int { return 4000 }

// Poll returns no update. It waits for the time the host allows so the loop
// of an enabled binding does not spin.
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

// Me reads the record and names its login. A token that is not a valid record
// is refused as unauthorized. The app password is not part of the answer.
func (Platform) Me(_ context.Context, token string) (connector.Bot, error) {
	a, err := account.Parse(token)
	if err != nil {
		return connector.Bot{}, connector.ErrUnauthorized
	}
	srv, err := a.ServerAddr()
	if err != nil {
		return connector.Bot{}, connector.ErrUnauthorized
	}
	// The same login on the same server is one account whatever app password
	// it holds, so a second connection to it is found. The name is a hash:
	// the host limits it to 128 bytes and an address can be longer.
	sum := sha256.Sum256([]byte(strings.ToLower(srv.Label()) + "|" + a.Username))
	return connector.Bot{ID: "nextcloud", Username: a.Username, AccountID: hex.EncodeToString(sum[:])}, nil
}
