package p2prelaymgr

import (
	"context"
	"errors"
	"time"

	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/mudler/xlog"
	"github.com/multiformats/go-multistream"

	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
)

// maxEnrolBackoff caps the delay between two enrolment tries on a relay that
// refuses the token. The relay also caps the tries of one peer, so a server
// that kept trying at the pace of the loop would lock itself out.
const maxEnrolBackoff = 5 * time.Minute

var (
	// errNoEnrolStream means the relay does not offer the enrol protocol, so
	// no token bytes were sent.
	errNoEnrolStream = errors.New("the relay does not take enrolment tokens")
	// errEnrolRefused is all the manager keeps of a refusal. The relay gives
	// the same answer for every reason, and the error never has the token.
	errEnrolRefused = errors.New("the relay refused the enrolment token")
	// errEnrolNoAnswer means the stream broke before the relay answered. It
	// is not a refusal: the connection dropped, or the relay was busy or
	// went down, so the manager shows the relay as unreachable.
	errEnrolNoAnswer = errors.New("the relay did not answer the enrolment")
)

func (m *manager) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now()
	}
	return time.Now()
}

// credential returns the token for relayID, or false when this server holds
// none for that relay. The caller must not store or log it.
func (m *manager) credential(ctx context.Context, relayID string) (string, bool) {
	if m.cfg.Credentials == nil {
		return "", false
	}
	tok, ok := m.cfg.Credentials.RelayCredential(ctx, relayID)
	return tok, ok && tok != ""
}

// enrolBackoff is the delay after the n-th failed try in a row.
func (m *manager) enrolBackoff(n int) time.Duration {
	d := m.cfg.Retry
	for i := 1; i < n && d < maxEnrolBackoff; i++ {
		d *= 2
	}
	return min(d, maxEnrolBackoff)
}

// enrolState is what the manager remembers of the enrolment of one relay.
// The entry's mu guards it. It never holds the token.
type enrolState struct {
	expires time.Time
	// renewAt is when the enrolment is renewed: half of the lifetime that
	// was left when it was granted.
	renewAt time.Time
	// fails counts the failed tries in a row; nextTry is the earliest time
	// of the next try that the loop makes by itself.
	fails   int
	nextTry time.Time
	// noAnswer says the last failed try got no answer, not a refusal.
	noAnswer bool
	// note is shown with the state while a renewal fails and the old
	// enrolment still holds.
	note string
}

func (s *enrolState) valid(now time.Time) bool {
	return !s.expires.IsZero() && now.Before(s.expires)
}

// due reports whether the loop should look at the relay for the enrolment:
// a renewal is due, or a refused enrolment may be tried again.
func (s *enrolState) due(now time.Time, state string) bool {
	if s.fails > 0 && now.Before(s.nextTry) {
		return false
	}
	if state == StateUnauthorised {
		return true
	}
	return !s.renewAt.IsZero() && !now.Before(s.renewAt)
}

// enrolCall presents the token on the enrol protocol of the relay. v is the
// version of the request. It returns when the enrolment ends. It returns
// errNoEnrolStream, without having sent the token, when the relay has no
// such protocol.
func (m *manager) enrolCall(ctx context.Context, e *entry, token string, v int) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, relayproto.CallTimeout)
	defer cancel()
	s, err := m.lh().NewStream(ctx, e.info.ID, relayproto.EnrolID)
	if err != nil {
		if ctx.Err() != nil {
			return time.Time{}, ctx.Err()
		}
		// Only a relay that does not speak the protocol has no enrolment; a
		// connection that failed to open the stream is tried again later.
		if errors.Is(err, multistream.ErrNotSupported[protocol.ID]{}) {
			return time.Time{}, errNoEnrolStream
		}
		return time.Time{}, errEnrolNoAnswer
	}
	defer func() { _ = s.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = s.SetDeadline(dl)
	}
	if err := relayproto.Write(s, relayproto.EnrolRequest{V: v, Token: token}); err != nil {
		_ = s.Reset()
		return time.Time{}, errors.New("could not send the enrolment token")
	}
	if err := s.CloseWrite(); err != nil {
		_ = s.Reset()
		return time.Time{}, errors.New("could not send the enrolment token")
	}
	var resp relayproto.EnrolResponse
	if err := relayproto.Read(s, &resp); err != nil {
		_ = s.Reset()
		if ctx.Err() != nil {
			return time.Time{}, ctx.Err()
		}
		return time.Time{}, errEnrolNoAnswer
	}
	if !resp.OK || resp.ExpiresUnix <= 0 {
		return time.Time{}, errEnrolRefused
	}
	return time.Unix(resp.ExpiresUnix, 0), nil
}

// enrolOutcome says what refreshLocked does after the enrolment step.
type enrolOutcome int

const (
	// enrolContinue: go on with the status already read.
	enrolContinue enrolOutcome = iota
	// enrolRetry: the server enrolled just now; read the status again.
	enrolRetry
	// enrolStop: the state is set; skip the sync.
	enrolStop
)

// enrolStep runs for a relay that has a credential, after the first status
// call (resp, err). It sends the token to this relay only.
//
// A relay in token mode closes the admin stream of a peer that is not
// enrolled yet, so a failed status without an answer is no sign that the
// relay is old: the server then tries the enrol stream, with the version
// that every relay takes, since the status could not say whether the relay
// takes version 2. A relay that has no such stream gets no token bytes, and
// the failed status is classified as before. A status that came back
// without the Tokens flag is an old relay: it is skipped.
func (m *manager) enrolStep(ctx context.Context, e *entry, token string, resp relayproto.Response, err error, o refreshOpts) (enrolOutcome, error) {
	v, denied := relayproto.MinVersion, false
	switch {
	case ctx.Err() != nil:
		return enrolContinue, nil
	case err == nil:
		if resp.Status == nil || !resp.Status.Tokens {
			m.set(e, func(r *Relay) {
				r.State, r.Health = StateNoTokens, "this server has an enrolment token for the relay, but the relay does not take tokens"
			})
			return enrolStop, nil
		}
		v = relayproto.Version
	case resp.V != 0 || errors.Is(err, context.DeadlineExceeded):
		return enrolContinue, nil
	default:
		denied = true
	}
	switch out, cerr := m.enrol(ctx, e, token, v, denied, o); out {
	case enrolRetry:
		return enrolRetry, nil
	case enrolStop:
		return enrolStop, cerr
	}
	return enrolContinue, nil
}

// enrol brings the enrolment of a relay up to date when it is missing, due
// for renewal, or o.enrol asks for it; force says that the relay needs it
// now. A refusal is followed by a growing delay.
func (m *manager) enrol(ctx context.Context, e *entry, token string, v int, force bool, o refreshOpts) (enrolOutcome, error) {
	now := m.now()
	e.mu.Lock()
	valid := e.enr.valid(now)
	need := force || o.enrol || !valid || !now.Before(e.enr.renewAt)
	wait := e.enr.fails > 0 && now.Before(e.enr.nextTry) && !o.enrol
	noAnswer := e.enr.noAnswer
	e.mu.Unlock()
	if !need {
		return enrolContinue, nil
	}
	if wait {
		if valid && !force {
			return enrolContinue, nil
		}
		m.set(e, func(r *Relay) {
			if noAnswer {
				r.State, r.Health = StateUnreachable, "the relay did not answer the enrolment; trying again later"
				return
			}
			r.State, r.Health = StateUnauthorised, "the relay refused the enrolment token; trying again later"
		})
		return enrolStop, nil
	}

	expires, err := m.enrolCall(ctx, e, token, v)
	if err != nil && ctx.Err() != nil {
		return enrolStop, ctx.Err()
	}
	if errors.Is(err, errNoEnrolStream) {
		return enrolContinue, nil
	}
	now = m.now()
	e.mu.Lock()
	if err != nil {
		e.enr.fails++
		e.enr.noAnswer = errors.Is(err, errEnrolNoAnswer)
		e.enr.nextTry = now.Add(m.enrolBackoff(e.enr.fails))
		valid = e.enr.valid(now) && !force
		if valid {
			e.enr.note = "the renewal of the enrolment failed; the current one ends " + e.enr.expires.UTC().Format(time.RFC3339)
		}
		e.mu.Unlock()
		xlog.Debug("relay enrolment failed", "relay", e.relay.ID, "error", err)
		if valid {
			return enrolContinue, nil
		}
		if errors.Is(err, errEnrolNoAnswer) {
			m.set(e, func(r *Relay) {
				r.State, r.Health = StateUnreachable, "the relay did not answer the enrolment; trying again later"
			})
			return enrolStop, nil
		}
		m.set(e, func(r *Relay) {
			r.State, r.Health = StateUnauthorised, "the relay refused the enrolment token: "+shorten(err)
		})
		return enrolStop, nil
	}
	renewAt := now.Add(expires.Sub(now) / 2)
	if !expires.After(e.enr.expires) {
		// The credential did not change, so renewing early gains nothing.
		renewAt = expires
	}
	e.enr = enrolState{expires: expires, renewAt: renewAt}
	e.mu.Unlock()
	xlog.Debug("relay enrolled", "relay", e.relay.ID)
	return enrolRetry, nil
}
