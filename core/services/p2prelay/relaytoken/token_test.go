package relaytoken_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
)

func newKey() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).ToNot(HaveOccurred())
	return pub, priv
}

var _ = Describe("relay enrolment tokens", func() {
	var (
		now    time.Time
		claims relaytoken.Claims
		pub    ed25519.PublicKey
		priv   ed25519.PrivateKey
		keys   relaytoken.KeySet
	)

	BeforeEach(func() {
		now = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		pub, priv = newKey()
		claims = relaytoken.Claims{
			Issuer:      "issuer.example.test",
			KeyID:       "k1",
			Tenant:      "tenant-a",
			Peer:        "12D3KooWFakePeerForTests",
			IssuedAt:    now.Add(-time.Minute),
			Expires:     now.Add(24 * time.Hour),
			MaxMembers:  5,
			MaxPasses:   3,
			MaxCircuits: 10,
			RateBPS:     1 << 20,
		}
		keys = relaytoken.KeySet{"k1": pub}
	})

	It("verifies a signed token and returns equal claims", func() {
		tok, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		Expect(tok).To(MatchRegexp(`^[A-Za-z0-9_.-]+$`))

		got, err := keys.Verify(tok, now, time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(got.IssuedAt.Equal(claims.IssuedAt)).To(BeTrue())
		Expect(got.Expires.Equal(claims.Expires)).To(BeTrue())
		got.IssuedAt, got.Expires = claims.IssuedAt, claims.Expires
		Expect(got).To(Equal(claims))
	})

	It("rejects a token with a flipped byte", func() {
		tok, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		// Flip a character inside the payload, away from the separator.
		b := []byte(tok)
		b[3] ^= 0x01
		_, err = keys.Verify(string(b), now, time.Minute)
		Expect(err).To(HaveOccurred())
		Expect(err).To(Or(MatchError(relaytoken.ErrBadSignature), MatchError(relaytoken.ErrMalformed)))

		// Flip a signature byte: always a bad signature.
		i := strings.LastIndex(tok, ".")
		b = []byte(tok)
		if b[i+2] == 'A' {
			b[i+2] = 'B'
		} else {
			b[i+2] = 'A'
		}
		_, err = keys.Verify(string(b), now, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrBadSignature))
	})

	It("rejects an unknown key id", func() {
		claims.KeyID = "other"
		tok, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		_, err = keys.Verify(tok, now, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrUnknownKey))
	})

	It("rejects a token signed by a different key under a known id", func() {
		_, other := newKey()
		tok, err := relaytoken.Sign(other, claims)
		Expect(err).ToNot(HaveOccurred())
		_, err = keys.Verify(tok, now, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrBadSignature))
	})

	It("rejects a token at its expiry instant", func() {
		tok, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		_, err = keys.Verify(tok, claims.Expires.Add(-time.Second), time.Minute)
		Expect(err).ToNot(HaveOccurred())
		_, err = keys.Verify(tok, claims.Expires, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrExpired))
		_, err = keys.Verify(tok, claims.Expires.Add(time.Hour), time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrExpired))
	})

	It("rejects a token issued after now plus skew", func() {
		claims.IssuedAt = now.Add(10 * time.Minute)
		claims.Expires = now.Add(time.Hour)
		tok, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		_, err = keys.Verify(tok, now, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrNotYetValid))
		_, err = keys.Verify(tok, now, 10*time.Minute)
		Expect(err).ToNot(HaveOccurred())
	})

	It("stops verifying a retired key while another key still works", func() {
		pub2, priv2 := newKey()
		keys["k2"] = pub2
		old, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		c2 := claims
		c2.KeyID = "k2"
		fresh, err := relaytoken.Sign(priv2, c2)
		Expect(err).ToNot(HaveOccurred())

		_, err = keys.Verify(old, now, time.Minute)
		Expect(err).ToNot(HaveOccurred())

		delete(keys, "k1")
		_, err = keys.Verify(old, now, time.Minute)
		Expect(err).To(MatchError(relaytoken.ErrUnknownKey))
		_, err = keys.Verify(fresh, now, time.Minute)
		Expect(err).ToNot(HaveOccurred())
	})

	It("rejects malformed input", func() {
		for _, s := range []string{"", "x", "a.b", "a.b.c", "!!!.???", "..", "e30.e30"} {
			_, err := keys.Verify(s, now, time.Minute)
			Expect(err).To(MatchError(relaytoken.ErrMalformed), s)
		}
	})

	It("never puts any part of the token in an error", func() {
		good, err := relaytoken.Sign(priv, claims)
		Expect(err).ToNot(HaveOccurred())
		parts := strings.Split(good, ".")
		Expect(parts).To(HaveLen(2))

		unknown := claims
		unknown.KeyID = "other"
		unknownTok, _ := relaytoken.Sign(priv, unknown)
		expired := claims
		expired.Expires = now.Add(-time.Second)
		expired.IssuedAt = now.Add(-time.Hour)
		expiredTok, _ := relaytoken.Sign(priv, expired)
		future := claims
		future.IssuedAt = now.Add(time.Hour)
		future.Expires = now.Add(2 * time.Hour)
		futureTok, _ := relaytoken.Sign(priv, future)
		b := []byte(good)
		b[len(b)-3] ^= 0x01

		for _, tok := range []string{unknownTok, expiredTok, futureTok, string(b), "garbage." + parts[1]} {
			_, err := keys.Verify(tok, now, time.Minute)
			Expect(err).To(HaveOccurred())
			for _, p := range strings.Split(tok, ".") {
				Expect(err.Error()).ToNot(ContainSubstring(p))
			}
			Expect(err.Error()).ToNot(ContainSubstring(claims.Tenant))
			Expect(err.Error()).ToNot(ContainSubstring(claims.Peer))
		}
	})

	Describe("Sign validation", func() {
		It("rejects an empty tenant", func() {
			claims.Tenant = ""
			_, err := relaytoken.Sign(priv, claims)
			Expect(err).To(HaveOccurred())
		})
		It("rejects an empty key id", func() {
			claims.KeyID = ""
			_, err := relaytoken.Sign(priv, claims)
			Expect(err).To(MatchError(ContainSubstring("key id")))
		})
		It("rejects an empty peer", func() {
			claims.Peer = ""
			_, err := relaytoken.Sign(priv, claims)
			Expect(err).To(HaveOccurred())
		})
		It("rejects an expiry that is not after the issue time", func() {
			claims.Expires = claims.IssuedAt
			_, err := relaytoken.Sign(priv, claims)
			Expect(err).To(HaveOccurred())
		})
		It("rejects a private key of the wrong length", func() {
			_, err := relaytoken.Sign(priv[:10], claims)
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("LoadKeySet", func() {
		var dir string
		BeforeEach(func() {
			var err error
			dir, err = os.MkdirTemp("", "relaytoken")
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(os.RemoveAll, dir)
		})
		write := func(s string) string {
			p := filepath.Join(dir, "keys")
			Expect(os.WriteFile(p, []byte(s), 0o600)).To(Succeed())
			return p
		}
		enc := func(k ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(k) }

		It("loads kid and key lines, skipping blanks and comments", func() {
			pub2, _ := newKey()
			p := write("# issuer keys\n\nk1 " + enc(pub) + "\n  \n# retired soon\nk2   " + enc(pub2) + "\n")
			ks, err := relaytoken.LoadKeySet(p)
			Expect(err).ToNot(HaveOccurred())
			Expect(ks).To(HaveLen(2))
			Expect(ks["k1"].Equal(pub)).To(BeTrue())
			Expect(ks["k2"].Equal(pub2)).To(BeTrue())
		})
		It("rejects a duplicate kid", func() {
			p := write("k1 " + enc(pub) + "\nk1 " + enc(pub) + "\n")
			_, err := relaytoken.LoadKeySet(p)
			Expect(err).To(HaveOccurred())
		})
		It("rejects a key of the wrong length", func() {
			p := write("k1 " + base64.StdEncoding.EncodeToString(pub[:16]) + "\n")
			_, err := relaytoken.LoadKeySet(p)
			Expect(err).To(HaveOccurred())
		})
		It("rejects bad base64 and malformed lines", func() {
			_, err := relaytoken.LoadKeySet(write("k1 not*base64\n"))
			Expect(err).To(HaveOccurred())
			_, err = relaytoken.LoadKeySet(write("k1\n"))
			Expect(err).To(HaveOccurred())
			_, err = relaytoken.LoadKeySet(write("k1 " + enc(pub) + " extra\n"))
			Expect(err).To(HaveOccurred())
		})
		It("fails on a missing file", func() {
			_, err := relaytoken.LoadKeySet(filepath.Join(dir, "nope"))
			Expect(err).To(HaveOccurred())
		})
	})
})
