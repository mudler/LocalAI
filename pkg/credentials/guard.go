package credentials

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// ErrWithheld is a request that would have taken a managed credential to a
// host it may not reach.
var ErrWithheld = errors.New("registry credential withheld")

// Guard keeps a managed credential on the hosts it may reach. A registry names
// its own token server and redirect targets, and the registry clients send the
// username and password there, so the check has to sit under them: give Guard
// as the inner transport of every client that can carry a stored credential.
//
// A request with a managed credential passes over https to the host of its
// rule, or to another host the same add-on may use now. Elsewhere a redirect
// goes on without the header and any other request fails, naming the host.
// Credentials of the operator are not touched.
func Guard(base http.RoundTripper) http.RoundTripper { return guard{base} }

type guard struct{ base http.RoundTripper }

func (g guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if Default().permits(req) {
		return g.base.RoundTrip(req)
	}
	if req.Response != nil {
		clean := req.Clone(req.Context())
		clean.Header.Del("Authorization")
		return g.base.RoundTrip(clean)
	}
	// RoundTripper must close the body even when it fails before sending.
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, fmt.Errorf("%w from %s: an add-on set it for another host; to send it there too, the add-on must be allowed that host (credentialHosts) and the request must use https", ErrWithheld, req.URL.Host)
}

// permits reports whether the Authorization header of req may be sent.
func (s *Store) permits(req *http.Request) bool {
	header := req.Header.Get("Authorization")
	if header == "" || s.Len() == 0 {
		return true
	}
	managed, allowed := false, false
	scheme := req.URL.Scheme
	host := normalizeHost(scheme, req.URL.Host)
	for _, c := range s.creds {
		if !c.managed || c.basicHeader() != header {
			continue
		}
		managed = true
		if scheme == "https" && (req.Host == "" || normalizeHost(scheme, req.Host) == host) &&
			(host == c.host || slices.ContainsFunc(c.allowed, func(h string) bool { return normalizeHost(scheme, h) == host })) {
			allowed = true
		}
	}
	if !managed || allowed {
		return true
	}
	// The operator named this host for the very same username and password.
	own, ok := s.Match(req.URL.String())
	return ok && !own.managed && own.basicHeader() == header
}

// basicHeader is the Authorization header of a basic rule, or empty.
func (c Credential) basicHeader() string {
	if c.Kind != KindBasic {
		return ""
	}
	r, err := c.resolve()
	if err != nil {
		return ""
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(r.username+":"+r.password))
}

// Managed reports whether LocalAI keeps this rule for an add-on, rather than
// the operator.
func (c Credential) Managed() bool { return c.managed }
