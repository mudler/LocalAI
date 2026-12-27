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

var _ = Describe("the language of the person, in a forwarded request", func() {
	actor := contract.Actor{UserID: "user", CredentialID: "key", Mode: "named-user"}
	peer := PeerIdentity{ID: "front", Verified: true}

	It("is covered by the signature, and refused when it is not a tag", func() {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		Expect(e).NotTo(HaveOccurred())
		v := &ForwardVerifier{OwnerID: "owner", Keys: map[string]ed25519.PublicKey{"front": pub}, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		signed := func(nonce, lang string) ForwardedRequest {
			m := ForwardedRequest{PeerID: "front", Audience: "owner", Actor: actor, OperationID: "op", Nonce: nonce, ExpiresAt: time.Now().Add(time.Minute), Body: []byte(`{"operationId":"op"}`), Language: lang}
			m.Sign(priv)
			return m
		}
		_, e = v.Verify(context.Background(), peer, signed("l1", "pt-BR"))
		Expect(e).NotTo(HaveOccurred())
		changed := signed("l2", "it")
		changed.Language = "de"
		_, e = v.Verify(context.Background(), peer, changed)
		Expect(e).To(MatchError(ErrForbidden))
		removed := signed("l3", "it")
		removed.Language = ""
		_, e = v.Verify(context.Background(), peer, removed)
		Expect(e).To(MatchError(ErrForbidden))
		for i, bad := range []string{"it\nx", "x", "it_IT", "<script>"} {
			_, e = v.Verify(context.Background(), peer, signed("b"+string(rune('a'+i)), bad))
			Expect(e).To(MatchError(ErrForbidden), bad)
		}
	})
	It("is dropped from a request a caller sends", func() {
		r := contract.Request{Language: "it", Privacy: "memory-off"}
		scrub(&r)
		Expect(r.Language).To(BeEmpty())
	})
})
