// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the agent limit of a forwarded request", func() {
	actor := contract.Actor{UserID: "user", CredentialID: "key", Mode: "named-user"}
	peer := PeerIdentity{ID: "front", Verified: true}
	setup := func() (*ForwardVerifier, ed25519.PrivateKey) {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		Expect(e).NotTo(HaveOccurred())
		return &ForwardVerifier{OwnerID: "owner", Keys: map[string]ed25519.PublicKey{"front": pub}, Revalidate: func(context.Context, contract.Actor) error { return nil }}, priv
	}
	message := func(nonce string, l *contract.AgentLimit) ForwardedRequest {
		return ForwardedRequest{PeerID: "front", Audience: "owner", Actor: actor, OperationID: "op", Nonce: nonce, ExpiresAt: time.Now().Add(time.Minute), Body: []byte(`{"operationId":"op"}`), AgentLimit: l}
	}
	one := &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "read"}}}

	It("is covered by the signature: it cannot be widened, added or removed in transit", func() {
		v, priv := setup()
		m := message("n1", one)
		m.Sign(priv)
		_, e := v.Verify(context.Background(), peer, m)
		Expect(e).NotTo(HaveOccurred())

		widened := message("n2", one)
		widened.Sign(priv)
		widened.AgentLimit = &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "write"}, {ResourceID: "r2", Mode: "write"}}}
		_, e = v.Verify(context.Background(), peer, widened)
		Expect(e).To(MatchError(ErrForbidden))

		removed := message("n3", one)
		removed.Sign(priv)
		removed.AgentLimit = nil
		_, e = v.Verify(context.Background(), peer, removed)
		Expect(e).To(MatchError(ErrForbidden), "a limit cannot be taken off a signed request")

		added := message("n4", nil)
		added.Sign(priv)
		added.AgentLimit = one
		_, e = v.Verify(context.Background(), peer, added)
		Expect(e).To(MatchError(ErrForbidden))
	})

	It("is refused when it is not valid, even if it is signed", func() {
		v, priv := setup()
		m := message("n5", &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "x y", Mode: "write"}}})
		m.Sign(priv)
		_, e := v.Verify(context.Background(), peer, m)
		Expect(e).To(MatchError(ErrForbidden))
	})

	It("is refused with 101 entries, even if it is signed", func() {
		v, priv := setup()
		l := &contract.AgentLimit{}
		for i := 0; i <= contract.MaxAgentLimitEntries; i++ {
			l.Resources = append(l.Resources, contract.AgentLimitEntry{ResourceID: fmt.Sprintf("r%03d", i), Mode: "read"})
		}
		m := message("n7", l)
		m.Sign(priv)
		_, e := v.Verify(context.Background(), peer, m)
		Expect(e).To(MatchError(ErrForbidden))
	})

	It("keeps a limit to nothing as a limit when it goes through the wire", func() {
		m := message("n6", &contract.AgentLimit{Resources: []contract.AgentLimitEntry{}})
		b, err := json.Marshal(m)
		Expect(err).NotTo(HaveOccurred())
		var back ForwardedRequest
		Expect(json.Unmarshal(b, &back)).To(Succeed())
		Expect(back.AgentLimit).NotTo(BeNil(), "dropping it would make the call unlimited")
		Expect(back.AgentLimit.Resources).To(BeEmpty())
	})
})
