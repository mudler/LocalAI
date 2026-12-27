// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var ErrForbidden = errors.New("addon forwarding denied")

// PeerIdentity must be derived by the carrier from a verified TLS chain and
// explicit certificate identity binding, never HTTP forwarding headers.
type PeerIdentity struct {
	ID       string
	Verified bool
}

type ForwardedRequest struct {
	PeerID      string         `json:"peerId"`
	Audience    string         `json:"audience"`
	Actor       contract.Actor `json:"actor"`
	OperationID string         `json:"operationId"`
	Nonce       string         `json:"nonce"`
	ExpiresAt   time.Time      `json:"expiresAt"`
	Body        []byte         `json:"body"`
	// Chat is the chat the frontend made the call for, when a chat made it.
	// It is covered by the signature, and the owner records it next to the
	// envelope (hostops.InFlight) so the add-on's workspace operations act
	// with the chat's access. It is never put in the envelope the add-on
	// receives. Nil (omitted) for a call that no chat made, so such a
	// request signs as before.
	Chat *hostops.Binding `json:"chat,omitempty"`
	// Connection is the binding the frontend chose for a credentialed call of
	// that chat (see WithConnection). It is covered by the signature and is
	// sent only together with Chat: the owner checks it against the
	// connections the chat enables now, so it cannot widen access. Without
	// it a chat that enables several connections of an add-on cannot run a
	// forwarded call. Empty (omitted) otherwise, so such a request signs as
	// before.
	Connection string `json:"connection,omitempty"`
	// HumanSurface says the receiving frontend found the request to come from
	// the administrator's own browser tab (see WithHumanSurface). It is
	// covered by the signature and honored only for host access and publisher
	// management calls. Omitted when false, so other requests sign as before.
	HumanSurface bool `json:"humanSurface,omitempty"`
	// ChatTurn says the call ran inside a chat turn on the frontend (see
	// WithChatTurn). It is covered by the signature, and the owner restores
	// it into the call's context so a proposal that waits for a person is
	// not confirmed on behalf of a model. Omitted when false, so other
	// requests sign as before and an older sender reads as no chat turn.
	ChatTurn bool `json:"chatTurn,omitempty"`
	// Chain is where the call stands in a chain of reactions (see
	// contract.EventChain), such as a step of an automation that an event
	// started. It is covered by the signature, and the owner records it next
	// to the envelope, so the events the add-on emits carry it. Omitted for a
	// call that no event caused, so such a request signs as before.
	Chain *contract.EventChain `json:"chain,omitempty"`
	// Privacy is the privacy level of the frontend's request, by name. It is
	// covered by the signature, and the owner restores it, so the add-on is
	// told and its callbacks are handled at that level. Omitted for a normal
	// request, so such a request signs as before.
	Privacy string `json:"privacy,omitempty"`
	// AgentLimit is the resource limit of the agent of the call (see
	// contract.WithAgentLimit). It is covered by the signature, and the owner
	// restores it, so its client writes it in the request as it would for a
	// call made on the owner itself. Omitted when there is none.
	AgentLimit *contract.AgentLimit `json:"agentLimit,omitempty"`
	// Requester is who asked for the call (see contract.WithRequester). It is
	// covered by the signature, and the owner restores it. Omitted when there
	// is none.
	Requester *contract.Requester `json:"requester,omitempty"`
	// Language is the language of the person of the call (see
	// contract.WithLanguage). It is covered by the signature, and the owner
	// restores it, so its client writes it in the request as it would for a
	// call made on the owner itself. Omitted when it is not known.
	Language  string `json:"language,omitempty"`
	Signature []byte `json:"signature"`
}

// Binding returns the chat binding of the request. Call it only on a request
// that Verify accepted: only then is the binding the signed one.
func (m ForwardedRequest) Binding() (hostops.Binding, bool) {
	if m.Chat == nil || !m.Chat.Valid() {
		return hostops.Binding{}, false
	}
	return *m.Chat, true
}

func (m ForwardedRequest) signingBytes() []byte {
	m.Signature = nil
	b, _ := json.Marshal(m)
	return b
}
func (m *ForwardedRequest) Sign(key ed25519.PrivateKey) {
	m.Signature = ed25519.Sign(key, m.signingBytes())
}

// ForwardVerifier validates the payload independently of the HTTP carrier.
// Replay state is process-local: the carrier must rotate the configured owner
// audience at each owner startup before accepting envelopes. An audience must
// never be reused across verifier instances.
type ForwardVerifier struct {
	OwnerID        string
	Keys           map[string]ed25519.PublicKey
	PublisherAdmin func(context.Context, contract.Actor) error
	Revalidate     func(context.Context, contract.Actor) error
	// Account is the account check of a forwarded sharing call of a kind
	// that is not an add-on. Without it such a call is checked with
	// Revalidate, the add-ons feature included.
	Account func(context.Context, contract.Actor) error
	// ReminderPerson checks the named account of a forwarded test reminder on
	// a host with one local owner, see Gateway.ReminderPerson.
	ReminderPerson func(context.Context, contract.Actor) error
	mu             sync.Mutex
	seen           map[string]time.Time
}

func (v *ForwardVerifier) Verify(ctx context.Context, peer PeerIdentity, message ForwardedRequest) (contract.Actor, error) {
	return v.verify(ctx, peer, message, false)
}
func (v *ForwardVerifier) verify(ctx context.Context, peer PeerIdentity, message ForwardedRequest, portable bool) (contract.Actor, error) {
	limit := int(contract.DefaultLimits().EnvelopeBytes)
	if portable {
		limit = PortableWireLimit
	}
	denied := func() (contract.Actor, error) { return contract.Actor{}, ErrForbidden }
	now := time.Now()
	key := v.Keys[peer.ID]
	if ctx.Err() != nil || !peer.Verified || peer.ID == "" || peer.ID != message.PeerID || v.OwnerID == "" || message.Audience != v.OwnerID || len(key) != ed25519.PublicKeySize || len(message.Body) > limit || len(message.Body) == 0 || len(message.Nonce) < 1 || len(message.Nonce) > 128 || message.OperationID == "" || len(message.OperationID) > 256 || !message.ExpiresAt.After(now) || message.ExpiresAt.After(now.Add(time.Minute)) || !ed25519.Verify(key, message.signingBytes(), message.Signature) {
		return denied()
	}
	if message.Chat != nil && !message.Chat.Valid() {
		return denied()
	}
	if message.Connection != "" && (message.Chat == nil || len(message.Connection) > 256) {
		return denied()
	}
	if message.Chain != nil && (!message.Chain.Caused() || !message.Chain.Valid()) {
		return denied()
	}
	if _, err := privacy.ParseLevel(message.Privacy); err != nil {
		return denied()
	}
	if !contract.ValidAgentLimit(message.AgentLimit) {
		return denied()
	}
	if !contract.ValidRequester(message.Requester) {
		return denied()
	}
	if message.Language != "" {
		if l, ok := contract.CleanLanguage(message.Language); !ok || l != message.Language {
			return denied()
		}
	}
	a := message.Actor
	if a.UserID == "" || a.CredentialID == "" || len(a.UserID) > 256 || len(a.CredentialID) > 256 || (a.Mode != "named-user" && a.Mode != "local-owner") || v.Revalidate == nil {
		return denied()
	}
	// The signature above covers the body, so the call it names is the one
	// the frontend sent.
	check := v.Revalidate
	if !portable && v.Account != nil && forwardedSharing(message.Body) {
		check = v.Account
	}
	// Publisher management retains the named credential even on a host whose
	// other add-on actions use the synthetic local owner.
	if !portable && v.PublisherAdmin != nil && forwardedPublisher(message.Body) {
		check = v.PublisherAdmin
	}
	if !portable && v.ReminderPerson != nil && a.Mode == "named-user" && forwardedReminderTest(message.Body) {
		check = v.ReminderPerson
	}
	if err := ClassifyCheck(check(ctx, a)); err != nil {
		return contract.Actor{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = make(map[string]time.Time)
	}
	for nonce, expiry := range v.seen {
		if !expiry.After(now) {
			delete(v.seen, nonce)
		}
	}
	nonce := peer.ID + "\x00" + message.Nonce
	if _, ok := v.seen[nonce]; ok {
		return denied()
	}
	if len(v.seen) >= 10000 {
		return denied()
	}
	v.seen[nonce] = message.ExpiresAt
	return a, nil
}

// forwardedSharing says whether a forwarded body is a sharing call of a kind
// that is not an add-on and nothing else. The owner serves exactly that call
// from it, so the lighter account check covers nothing more.
func forwardedSharing(body []byte) bool {
	var w wireRequest
	if decode(bytes.NewReader(body), &w) != nil || w.Resource == nil || !w.exclusive() {
		return false
	}
	return w.Resource.sharing() && w.Request.Action == w.Resource.wireAction()
}

// VerifierConfig is copied at bootstrap; request callers cannot choose an audience.
type VerifierConfig struct {
	Keys           map[string]ed25519.PublicKey
	PublisherAdmin func(context.Context, contract.Actor) error
	Revalidate     func(context.Context, contract.Actor) error
	// Account is the account check of the sharing calls, see
	// ForwardVerifier.Account.
	Account        func(context.Context, contract.Actor) error
	ReminderPerson func(context.Context, contract.Actor) error
}

func NewForwardVerifier(c VerifierConfig) (*ForwardVerifier, error) {
	if len(c.Keys) == 0 || c.Revalidate == nil {
		return nil, ErrForbidden
	}
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	v := &ForwardVerifier{OwnerID: hex.EncodeToString(seed[:]), Keys: make(map[string]ed25519.PublicKey), Revalidate: c.Revalidate, Account: c.Account, ReminderPerson: c.ReminderPerson, PublisherAdmin: c.PublisherAdmin}
	for id, key := range c.Keys {
		if id == "" || len(key) != ed25519.PublicKeySize {
			return nil, ErrForbidden
		}
		v.Keys[id] = append(ed25519.PublicKey(nil), key...)
	}
	return v, nil
}
func (v *ForwardVerifier) Audience() string { return v.OwnerID }
