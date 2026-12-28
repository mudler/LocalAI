package instancejoin

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The share link:
//
//	localai://join?v=1&u=<base URL of the instance>&t=<join token>&e=<unix expiry>&i=<instance ID>&n=<name>
//
// It is not the P2P pairing link (localai://pair): that one names a peer of
// the P2P layer and a pairing code that is redeemed over P2P. The worker pool
// takes workers on a websocket tunnel to an HTTP address, so the link carries
// that address and a join token. Values are query escaped; a parser ignores
// keys it does not know and refuses a version other than 1.
const (
	linkScheme  = "localai"
	linkHost    = "join"
	linkVersion = 1
	maxLinkLen  = 2048
	maxNameLen  = 64
)

// ErrBadLink is wrapped by every ParseLink failure.
var ErrBadLink = errors.New("not a valid share link")

// Link is a decoded share link.
type Link struct {
	// URL is the base URL of the instance to join, http or https.
	URL string
	// Token is the join token. It is a credential.
	Token string
	// Expires is when the token ends.
	Expires time.Time
	// Instance is the ID of the instance to join.
	Instance string
	// Name is a label of the instance to join, for people.
	Name string
}

// String returns the link text.
func (l Link) String() string {
	q := url.Values{}
	q.Set("v", strconv.Itoa(linkVersion))
	q.Set("u", l.URL)
	q.Set("t", l.Token)
	q.Set("e", strconv.FormatInt(l.Expires.Unix(), 10))
	q.Set("i", l.Instance)
	if l.Name != "" {
		q.Set("n", l.Name)
	}
	return linkScheme + "://" + linkHost + "?" + q.Encode()
}

// Expired reports whether the link has expired at now.
func (l Link) Expired(now time.Time) bool { return !now.Before(l.Expires) }

func badLink(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadLink, fmt.Sprintf(format, a...))
}

// ParseLink decodes and checks a share link. It does not check the expiry
// (see Expired).
func ParseLink(s string) (Link, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxLinkLen {
		return Link{}, badLink("longer than %d bytes", maxLinkLen)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != linkScheme || u.Host != linkHost || (u.Path != "" && u.Path != "/") || u.User != nil || u.Fragment != "" {
		return Link{}, badLink("it does not start with %s://%s", linkScheme, linkHost)
	}
	q := u.Query()
	if q.Get("v") != strconv.Itoa(linkVersion) {
		return Link{}, badLink("version %q is not supported", q.Get("v"))
	}
	base, err := normalizeBaseURL(q.Get("u"))
	if err != nil {
		return Link{}, err
	}
	token := q.Get("t")
	if !strings.HasPrefix(token, "ljt_") || !strings.Contains(token, ".") || len(token) > 256 {
		return Link{}, badLink("it carries no join token")
	}
	exp, err := strconv.ParseInt(q.Get("e"), 10, 64)
	if err != nil || exp <= 0 {
		return Link{}, badLink("it carries no expiry")
	}
	instance := q.Get("i")
	if _, err := uuid.Parse(instance); err != nil {
		return Link{}, badLink("it carries no instance ID")
	}
	name := q.Get("n")
	if !utf8.ValidString(name) || len(name) > maxNameLen || strings.ContainsAny(name, "\r\n\t") {
		return Link{}, badLink("the name is not valid")
	}
	return Link{URL: base, Token: token, Expires: time.Unix(exp, 0), Instance: instance, Name: name}, nil
}

// normalizeBaseURL checks the base URL of an instance and drops a trailing
// slash.
func normalizeBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", badLink("the address of the instance is not an http or https URL")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// IsLoopbackURL reports whether the base URL names this machine only
// (localhost or a loopback address). Such a link works on the same machine
// only.
func IsLoopbackURL(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || strings.HasPrefix(h, "127.") || h == "::1"
}
