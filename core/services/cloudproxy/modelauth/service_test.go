// SPDX-License-Identifier: MIT
package modelauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/oauth2"
)

func TestModelAuth(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cloud authorization")
}

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) { return t(req) }
func answer(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

var _ = Describe("Cloud authorization", func() {
	var s *Service
	var dir string
	ctx := context.Background()
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		key, err := connectors.NewKey()
		Expect(err).NotTo(HaveOccurred())
		s, err = New(nil, dir, func(context.Context) ([]byte, error) { return key, nil })
		Expect(err).NotTo(HaveOccurred())
	})
	It("binds PKCE and the verified identity to one admin login, then shares only with that model", func() {
		link, err := s.Start(ctx, "m", "owner")
		Expect(err).NotTo(HaveOccurred())
		u, err := url.Parse(link)
		Expect(err).NotTo(HaveOccurred())
		q := u.Query()
		Expect(q.Get("client_id")).To(Equal(registration))
		Expect(q.Get("redirect_uri")).To(Equal(callback))
		cb := Callback{Code: "once", State: q.Get("state"), ClientID: "issued"}
		Expect(s.Complete(ctx, "m", "someone", cb)).To(MatchError(ErrLogin))
		Expect(s.Complete(ctx, "other", "owner", cb)).To(MatchError(ErrLogin))
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
		Expect(err).NotTo(HaveOccurred())
		token, err := jwt.Signed(signer).Claims(map[string]any{"iss": issuer, "sub": "user", "aud": "issued", "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix()}).Serialize()
		Expect(err).NotTo(HaveOccurred())
		jwks, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey}}})
		Expect(err).NotTo(HaveOccurred())
		s.client.HTTP.Transport = transport(func(r *http.Request) (*http.Response, error) {
			defer GinkgoRecover()
			switch r.URL.String() {
			case issuer + "/.well-known/jwks.json":
				return answer(string(jwks)), nil
			case revokeURL:
				return answer(""), nil
			}
			Expect(r.URL.String()).To(Equal(tokenURL))
			Expect(r.ParseForm()).To(Succeed())
			Expect(oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier"))).To(Equal(q.Get("code_challenge")))
			Expect(r.Form.Get("client_id")).To(Equal("issued"))
			return answer(`{"access_token":"private-access","refresh_token":"private-refresh","token_type":"Bearer","scope":"resource.invoke chatgpt.tokens.use.direct","expires_in":3600,"id_token":"` + token + `"}`), nil
		})
		Expect(s.Complete(ctx, "m", "owner", cb)).To(Succeed())
		Expect(s.Complete(ctx, "m", "owner", cb)).To(MatchError(ErrLogin))
		Expect(s.Token(ctx, "m")).To(Equal("private-access"))
		_, err = s.Token(ctx, "other")
		Expect(err).To(MatchError(ErrConnect))
		raw, err := os.ReadFile(filepath.Join(dir, "cloud-authorizations", modelID("m")+".json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("private-"))
		Expect(s.Disconnect(ctx, "m")).To(BeTrue())
		Expect(s.Connected(ctx, "m")).To(BeFalse())
		link, err = s.Start(ctx, "m", "another-admin")
		Expect(err).NotTo(HaveOccurred())
		Expect(link).To(ContainSubstring("client_id=issued"))
	})
	It("refreshes once and a late rejection does not clear the new grant", func() {
		Expect(s.store.write(ctx, "m", 0, session{Access: "old", Refresh: "once", ClientID: "issued"})).To(Succeed())
		var count atomic.Int32
		s.client.HTTP.Transport = transport(func(r *http.Request) (*http.Response, error) {
			count.Add(1)
			return answer(`{"access_token":"new","refresh_token":"next","token_type":"Bearer","expires_in":3600}`), nil
		})
		done := make(chan string, 4)
		for range 4 {
			go func() { token, _ := s.Token(ctx, "m"); done <- token }()
		}
		for range 4 {
			Eventually(done, 2*time.Second).Should(Receive(Equal("new")))
		}
		Expect(count.Load()).To(Equal(int32(1)))
		s.Reject(ctx, "m", "old")
		Expect(s.Connected(ctx, "m")).To(BeTrue())
		s.Reject(ctx, "m", "new")
		Expect(s.Connected(ctx, "m")).To(BeFalse())
	})
})
