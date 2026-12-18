// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("who asked, in a forwarded request", func() {
	actor := contract.Actor{UserID: "user", CredentialID: "key", Mode: "named-user"}
	peer := PeerIdentity{ID: "front", Verified: true}

	It("is covered by the signature, and refused when it is not valid", func() {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		Expect(e).NotTo(HaveOccurred())
		v := &ForwardVerifier{OwnerID: "owner", Keys: map[string]ed25519.PublicKey{"front": pub}, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		signed := func(nonce string, r *contract.Requester) ForwardedRequest {
			m := ForwardedRequest{PeerID: "front", Audience: "owner", Actor: actor, OperationID: "op", Nonce: nonce, ExpiresAt: time.Now().Add(time.Minute), Body: []byte(`{"operationId":"op"}`), Requester: r}
			m.Sign(priv)
			return m
		}
		_, e = v.Verify(context.Background(), peer, signed("r1", &contract.Requester{Name: "Bea"}))
		Expect(e).NotTo(HaveOccurred())
		promoted := signed("r2", &contract.Requester{Name: "Bea"})
		promoted.Requester = &contract.Requester{Owner: true}
		_, e = v.Verify(context.Background(), peer, promoted)
		Expect(e).To(MatchError(ErrForbidden))
		removed := signed("r3", &contract.Requester{Name: "Bea"})
		removed.Requester = nil
		_, e = v.Verify(context.Background(), peer, removed)
		Expect(e).To(MatchError(ErrForbidden))
		_, e = v.Verify(context.Background(), peer, signed("r4", &contract.Requester{Name: "a\nb"}))
		Expect(e).To(MatchError(ErrForbidden))
	})
})
