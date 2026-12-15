package p2prelay

import (
	"errors"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
)

const (
	// errEnrolRefused is the one answer to every failed enrolment: bad
	// signature, unknown key, expired, wrong peer, denied tenant, malformed
	// request, rate limit. The relay says nothing about why.
	errEnrolRefused = "enrol refused"

	// maxEnrolToken caps the token read from the stream before it is verified.
	maxEnrolToken = 4 << 10
	// enrolEnvelope leaves room for the JSON around the token.
	enrolEnvelope = 512
)

// handleEnrol serves relayproto.EnrolID. A stranger presents a signed token
// that names its own peer ID and becomes an admin of its own set until the
// token expires. The tries of one peer and of one address are capped. The
// reason of a refusal goes to the debug log, never to the peer, and no log
// line carries token bytes.
func (r *Relay) handleEnrol(s network.Stream) {
	defer func() { _ = s.Close() }()
	_ = s.SetDeadline(time.Now().Add(r.cfg.StrangerTimeout))
	p := s.Conn().RemotePeer()
	from := s.Conn().RemoteMultiaddr()
	refused := relayproto.EnrolResponse{V: relayproto.MinVersion, Err: errEnrolRefused}
	refuse := func(reason string, err error) {
		xlog.Debug("relay: enrol refused", "peer", p, "addr", from, "reason", reason, "error", err)
		r.reply(s, refused)
	}

	// The tries are counted before anything is read, so that unreadable
	// requests and those of an unknown version count too.
	now := r.gate.now()
	ipOK := r.enrolIP.allow(ipKey(from), now)
	peerOK := r.enrolPeer.allow(p.String(), now)
	if !ipOK || !peerOK {
		refuse("too many tries", nil)
		return
	}
	// Any stranger may open this stream in token mode: the declared length
	// is checked before the body is allocated, as a token needs far less
	// than the megabyte of the frame reader.
	var req relayproto.EnrolRequest
	if err := relayproto.ReadMax(s, &req, maxEnrolToken+enrolEnvelope); err != nil {
		refuse("unreadable request", err)
		return
	}
	if !relayproto.Supported(req.V) {
		refuse("unsupported version", nil)
		return
	}
	refused.V = req.V
	if len(req.Token) > maxEnrolToken {
		refuse("token too long", nil)
		return
	}
	claims, err := r.cfg.IssuerKeys.Verify(req.Token, now, r.cfg.Skew)
	if err != nil {
		refuse("token not valid", err)
		return
	}
	if claims.Peer != p.String() {
		refuse("token names another peer", nil)
		return
	}
	if r.gate.denied(claims.Tenant) {
		refuse("tenant denied", nil)
		return
	}
	drop, err := r.gate.enrolAndDrop(p, claims, now)
	if err != nil {
		refuse("gate refused", err)
		return
	}
	r.reply(s, relayproto.EnrolResponse{V: req.V, OK: true, ExpiresUnix: claims.Expires.Unix()})
	r.disconnect(drop, "tenant changed")
}

var errNotTokenMode = errors.New("p2prelay: relay is not in token mode")
