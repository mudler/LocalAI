// SPDX-License-Identifier: MIT
package cosignverify

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"math/big"
	"slices"
	"time"

	"github.com/cyberphone/json-canonicalization/go/src/webpki.org/jsoncanonicalizer"
	ct "github.com/google/certificate-transparency-go"
	"github.com/google/certificate-transparency-go/tls"
	"github.com/google/certificate-transparency-go/x509util"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tlog"
)

// This is an integrity diagnostic for a local file, not an alternative trust
// store. Support only the single-leaf, single hashedrekord promise format.
// A known authority, extra proof, or unsupported algorithm is a hard refusal;
// no failing independently verifiable evidence can be skipped.
func (p Policy) unfamiliarFile(host root.TrustedMaterial, digest v1.Hash, b *bundle.Bundle) bool {
	version, err := b.Version()
	if err != nil || version != "v0.1" {
		return false
	}
	material := b.GetVerificationMaterial()
	chain := material.GetX509CertificateChain().GetCertificates()
	entries := material.GetTlogEntries()
	if !p.NotBefore.IsZero() || !boolOrTrue(p.RequireSCT) || len(chain) != 1 || len(entries) != 1 || material.GetTimestampVerificationData() != nil {
		return false
	}
	e := entries[0]
	id := e.GetLogId().GetKeyId()
	if len(id) != sha256.Size || e.GetInclusionProof() != nil || e.GetKindVersion().GetKind() != "hashedrekord" || e.GetKindVersion().GetVersion() != "0.0.1" || !p256Signature(e.GetInclusionPromise().GetSignedEntryTimestamp()) {
		return false
	}
	body := e.GetCanonicalizedBody()
	canonical, err := jsoncanonicalizer.Transform(body)
	if err != nil || !bytes.Equal(canonical, body) {
		return false
	}
	if _, known := host.RekorLogs()[hex.EncodeToString(id)]; known {
		return false
	}
	leaf, err := x509.ParseCertificate(chain[0].GetRawBytes())
	if err != nil || leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 || !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageCodeSigning) || len(leaf.UnhandledCriticalExtensions) != 0 || leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 || !p256Signature(leaf.Signature) {
		return false
	}
	now := time.Now()
	integrated := time.Unix(e.GetIntegratedTime(), 0)
	valid := func(t time.Time) bool { return !t.Before(leaf.NotBefore) && !t.After(leaf.NotAfter) }
	if !valid(now) || !valid(integrated) || integrated.After(now) || !unfamiliarIssuer(host, leaf) {
		return false
	}
	scts, err := x509util.ParseSCTsFromCertificate(leaf.Raw)
	if err != nil || len(scts) != 1 {
		return false
	}
	sct := scts[0]
	st := time.UnixMilli(int64(sct.Timestamp))
	if !valid(st) || st.After(now) || sct.SCTVersion != ct.V1 || sct.Signature.Algorithm.Hash != tls.SHA256 || sct.Signature.Algorithm.Signature != tls.ECDSA || !p256Signature(sct.Signature.Signature) {
		return false
	}
	if _, known := host.CTLogs()[hex.EncodeToString(sct.LogID.KeyID[:])]; known {
		return false
	}
	identity, err := p.certificateIdentity()
	if err != nil {
		return false
	}
	summary, err := certificate.SummarizeCertificate(leaf)
	if err != nil || identity.Verify(summary) != nil {
		return false
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	msg := b.GetMessageSignature()
	hash, err := hex.DecodeString(digest.Hex)
	if err != nil || !ok || key.Curve != elliptic.P256() || !bytes.Equal(hash, msg.GetMessageDigest().GetDigest()) || !ecdsa.VerifyASN1(key, hash, msg.GetSignature()) {
		return false
	}
	parsed, err := tlog.ParseEntry(e)
	if err != nil || tlog.ValidateEntry(parsed) != nil {
		return false
	}
	record, algo, ok := parsed.GetHashedRekordDigest()
	if !ok || algo != "sha256" || !bytes.Equal(record, hash) || !bytes.Equal(parsed.Signature(), msg.GetSignature()) {
		return false
	}
	cert, ok := parsed.PublicKey().(*x509.Certificate)
	return ok && cert.Equal(leaf)
}

// Never downgrade a damaged certificate purporting to come from a host CA.
// Names alone cannot authenticate a CA; a match here can only deny review.
func unfamiliarIssuer(host root.TrustedMaterial, leaf *x509.Certificate) bool {
	cas := host.FulcioCertificateAuthorities()
	if len(cas) == 0 || len(leaf.AuthorityKeyId) == 0 || bytes.Equal(leaf.RawSubject, leaf.RawIssuer) {
		return false
	}
	for _, ca := range cas {
		f, ok := ca.(*root.FulcioCertificateAuthority)
		if !ok || f.Root == nil {
			return false
		}
		for _, c := range append(slices.Clone(f.Intermediates), f.Root) {
			if c == nil || bytes.Equal(c.RawSubject, leaf.RawIssuer) || bytes.Equal(c.SubjectKeyId, leaf.AuthorityKeyId) || leaf.CheckSignatureFrom(c) == nil {
				return false
			}
		}
	}
	return true
}

// An unknown log's signature cannot be authenticated. Require at least a
// well-formed signature of the supported shape; do not assert it is valid.
func p256Signature(raw []byte) bool {
	var sig struct{ R, S *big.Int }
	rest, err := asn1.Unmarshal(raw, &sig)
	n := elliptic.P256().Params().N
	if err != nil || len(rest) != 0 || sig.R == nil || sig.S == nil || sig.R.Sign() <= 0 || sig.S.Sign() <= 0 || sig.R.Cmp(n) >= 0 || sig.S.Cmp(n) >= 0 {
		return false
	}
	// encoding/asn1 permits trailing sequence fields. Require exact DER.
	der, err := asn1.Marshal(sig)
	return err == nil && bytes.Equal(raw, der)
}
