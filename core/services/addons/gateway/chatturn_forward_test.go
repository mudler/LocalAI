// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("forwarded chat turn mark", func() {
	actor := contract.Actor{UserID: "u", CredentialID: "k", Mode: "local-owner"}

	It("signs the mark so it cannot be added after the fact, and signs other requests as before", func() {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		Expect(e).NotTo(HaveOccurred())
		v := &ForwardVerifier{OwnerID: "owner", Keys: map[string]ed25519.PublicKey{"front": pub}, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		peer := PeerIdentity{ID: "front", Verified: true}
		msg := func(nonce string, mark bool) ForwardedRequest {
			return ForwardedRequest{PeerID: "front", Audience: "owner", Actor: actor, OperationID: "op", Nonce: nonce, ExpiresAt: time.Now().Add(time.Minute), Body: []byte(`{"operationId":"op"}`), ChatTurn: mark}
		}
		m := msg("n1", true)
		m.Sign(priv)
		_, e = v.Verify(context.Background(), peer, m)
		Expect(e).NotTo(HaveOccurred())
		added := msg("n2", false)
		added.Sign(priv)
		added.ChatTurn = true
		_, e = v.Verify(context.Background(), peer, added)
		Expect(e).To(MatchError(ErrForbidden))
		plain := msg("n3", false)
		plain.Sign(priv)
		Expect(string(plain.signingBytes())).NotTo(ContainSubstring("chatTurn"))
		_, e = v.Verify(context.Background(), peer, plain)
		Expect(e).NotTo(HaveOccurred())
	})

	It("reads a payload from an older sender as no chat turn", func() {
		var m ForwardedRequest
		Expect(json.Unmarshal([]byte(`{"peerId":"front","audience":"owner","operationId":"op","nonce":"n","body":"e30="}`), &m)).To(Succeed())
		Expect(m.ChatTurn).To(BeFalse())
	})

	It("restores the mark in the context of the owner call, and only when the sender set it", func() {
		var seen []bool
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Revalidate: func(ctx context.Context, _ contract.Actor) error {
				seen = append(seen, IsChatTurn(ctx))
				return nil
			}})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		a := contract.Actor{UserID: "u", CredentialID: "key:k", Mode: "named-user"}
		_, _ = cs["front-a"].Dispatch(WithChatTurn(context.Background()), a, contract.Request{OperationID: "op1", Action: "operation-status"})
		Expect(seen).NotTo(BeEmpty())
		// Verify checks the account before the mark is restored; the later
		// checks of the call run under it.
		Expect(seen[len(seen)-1]).To(BeTrue())
		seen = nil
		_, _ = cs["front-a"].Dispatch(context.Background(), a, contract.Request{OperationID: "op2", Action: "operation-status"})
		Expect(seen).NotTo(BeEmpty())
		Expect(seen).To(HaveEach(false))
	})
})
