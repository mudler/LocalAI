// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The operations of a library call. Each one is a carrier verb with the action
// "library-<op>". The first four sources verbs and the two backend verbs are
// reads; every other verb is a mutation, so a reply lost on the way is an
// unknown outcome with its operation ID.
const (
	LibraryList            = "list"
	LibraryAdd             = "add"
	LibraryUpdate          = "update"
	LibraryEnable          = "enable"
	LibraryDisable         = "disable"
	LibraryRemove          = "remove"
	LibraryBackendResolve  = "backend-resolve"
	LibraryBackendReleases = "backend-releases"
)

// CallLibrarySystem is the capability of an owner that serves the system call
// of the library: the background check for newer backend builds.
const CallLibrarySystem = "library-system"

// maxLibraryRefs bounds the backends of one backend-releases call.
const maxLibraryRefs = 256

// LibraryRef names one library backend in a backend-releases call.
type LibraryRef struct {
	SourceID string `json:"sourceId"`
	Name     string `json:"name"`
}

// LibraryCall asks the owner for a library operation: a change of the library
// sources, or the owner's half of a backend install. Only the fields of the
// operation are set.
type LibraryCall struct {
	Op string `json:"op"`
	// ID names the source of update, enable, disable and remove.
	ID string `json:"id,omitempty"`
	// Kind, URL, Name, Format and Mirrors describe the source of add (with
	// Issuer and Identity below); update
	// takes Mirrors.
	Kind    string   `json:"kind,omitempty"`
	URL     string   `json:"url,omitempty"`
	Name    string   `json:"name,omitempty"`
	Format  string   `json:"format,omitempty"`
	Mirrors []string `json:"mirrors,omitempty"`
	// MirrorsSet says an update changes the mirrors, so an empty list clears
	// them. Without it an update with a URL leaves the mirrors alone.
	MirrorsSet bool `json:"mirrorsSet,omitempty"`
	// Issuer and Identity pin the signer of an oci:// add-on library (add
	// only). IdentityRegex and SourceRepository are the pattern form of the
	// signer; see library.AddRequest.
	Issuer           string `json:"issuer,omitempty"`
	Identity         string `json:"identity,omitempty"`
	IdentityRegex    string `json:"identityRegex,omitempty"`
	SourceRepository string `json:"sourceRepository,omitempty"`
	// Known is the list version the caller holds (list only).
	Known string `json:"known,omitempty"`
	// SourceID, Backend and Version name the entry of backend-resolve.
	// Capability is the capability the installing host reports, which picks the
	// backend of a meta backend.
	SourceID   string `json:"sourceId,omitempty"`
	Backend    string `json:"backend,omitempty"`
	Version    string `json:"version,omitempty"`
	Capability string `json:"capability,omitempty"`
	// Refs are the backends of backend-releases, at most 256.
	Refs []LibraryRef `json:"refs,omitempty"`
	// System marks a call of the frontend itself, with no user behind it: the
	// background check for newer backend builds. The owner accepts it only on
	// the peer-authenticated system route and only for backend-releases, and it
	// runs no administrator check because it reads and changes nothing a user
	// owns. A call from /addons/forward never carries it.
	System bool `json:"system,omitempty"`
}

func (c LibraryCall) wireAction() string { return "library-" + c.Op }

func (c LibraryCall) valid() bool {
	if c.System && c.Op != LibraryBackendReleases {
		return false
	}
	switch c.Op {
	case LibraryList, LibraryAdd, LibraryUpdate, LibraryEnable, LibraryDisable, LibraryRemove, LibraryBackendResolve:
		return len(c.Refs) == 0
	case LibraryBackendReleases:
		return len(c.Refs) <= maxLibraryRefs
	}
	return false
}

// libraryRead are the library actions that change nothing.
func init() {
	markRead("library-"+LibraryList, "library-"+LibraryBackendResolve, "library-"+LibraryBackendReleases)
}

// The error types of a LibraryError. The frontend maps each to the sentinel the
// owner's own routes would have seen, so both answer with the same status.
const (
	LibraryNotFound   = "not_found"
	LibraryExists     = "exists"
	LibraryDuplicate  = "duplicate"
	LibraryInvalid    = "invalid"
	LibraryFixed      = "fixed"
	LibraryBadRequest = "bad_request"
	LibraryInternal   = "internal"
)

// LibraryError is a refusal the owner decided. It travels in the reply envelope
// with status 200, because typedError would map several of these to other
// statuses than the routes answer.
type LibraryError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (e *LibraryError) Error() string { return e.Message }

// libraryReply is the reply of a library call: data or error.
type libraryReply struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Error *LibraryError   `json:"error,omitempty"`
}

func (r *libraryReply) open() (json.RawMessage, bool, error) {
	if r.Error != nil {
		return nil, true, r.Error
	}
	return r.Data, true, nil
}

// LibraryAdmin is the owner's side of a library call. core/library imports this
// package through core/config, so the application implements it. Library runs
// after the verifier checked the signature, the audience and the actor, and it
// must check the administrator right of the actor again. Snapshot is the
// peer-authenticated read of the gallery-relevant source list and has no actor.
type LibraryAdmin interface {
	Library(ctx context.Context, actor contract.Actor, call LibraryCall) (json.RawMessage, error)
	Snapshot(ctx context.Context, known string) (json.RawMessage, error)
}

// UnavailableError is an unavailable answer that says why. It matches
// ErrUnavailable.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return e.Reason }
func (e *UnavailableError) Unwrap() error { return ErrUnavailable }

// UnavailableReason returns the message for the 503 of an unavailable error:
// its own reason when it has one, else the unreachable owner.
func UnavailableReason(e error) string {
	var u *UnavailableError
	if errors.As(e, &u) {
		return u.Reason
	}
	var unknown *OutcomeUnknown
	if errors.As(e, &unknown) {
		return "the add-on owner did not confirm the change (operation " + unknown.OperationID + "); read the list again"
	}
	return ReasonOwnerUnreached
}

// Reasons of the library calls that the owner cannot serve.
const (
	ReasonLibraryUnsupported = "the add-on owner does not support library operations; upgrade the owner"
	ReasonPlatformMismatch   = "this instance and the add-on owner run on different operating systems or architectures"
)

// Capabilities is the answer of GET /addons/capabilities, a separate call from
// the audience, whose reply an older frontend decodes strictly. Protocol 1 is an
// owner that answers 404.
type Capabilities struct {
	Protocol int      `json:"protocol"`
	Calls    []string `json:"calls"`
	// OS and Arch are the platform the owner resolves libraries for.
	OS   string `json:"os,omitempty"`
	Arch string `json:"arch,omitempty"`
}

func (c Capabilities) Supports(call string) bool {
	for _, s := range c.Calls {
		if s == call {
			return true
		}
	}
	return false
}

func (g *Gateway) capabilities() Capabilities {
	c := Capabilities{Protocol: 2, OS: g.OS, Arch: g.Arch}
	// Transport support is not permission to select or observe a provider.
	c.Calls = append(c.Calls, executionStatusAction, executionBindingAction)
	if c.OS == "" {
		c.OS = runtime.GOOS
	}
	if c.Arch == "" {
		c.Arch = runtime.GOARCH
	}
	if g.Libraries != nil {
		c.Calls = append(c.Calls, "library")
	}
	if g.Libraries != nil {
		c.Calls = append(c.Calls, CallLibrarySystem)
	}
	if g.Branding != nil {
		c.Calls = append(c.Calls, callBranding)
	}
	if g.ModelsProbe != nil {
		c.Calls = append(c.Calls, "models-probe")
	}
	if g.PublisherStore != nil && g.PublisherAdmin != nil {
		c.Calls = append(c.Calls, callPublishers)
	}
	if g.HostGrantsOwner != nil {
		c.Calls = append(c.Calls, CallHostGrants)
	}
	if g.OAuthOwner != nil {
		c.Calls = append(c.Calls, callOAuth)
	}
	if g.AccessRevoker != nil {
		c.Calls = append(c.Calls, callAccessRemoved)
	}
	if g.ReminderTester != nil {
		c.Calls = append(c.Calls, callReminderTest)
	}
	return c
}

// librarySystemLocal runs the system call on the owner. It has no actor. The
// call is read-only by construction: valid() lets System through for
// backend-releases only.
func (g *Gateway) librarySystemLocal(ctx context.Context, w http.ResponseWriter, call LibraryCall) {
	if !call.System || call.Op != LibraryBackendReleases || !call.valid() {
		http.Error(w, "invalid binding", 400)
		return
	}
	g.libraryLocal(ctx, w, contract.Actor{}, call)
}

// libraryLocal runs a library call on the owner and writes the reply envelope.
func (g *Gateway) libraryLocal(ctx context.Context, w http.ResponseWriter, actor contract.Actor, call LibraryCall) {
	if g.Libraries == nil {
		typedError(w, ErrUnavailable)
		return
	}
	raw, e := g.Libraries.Library(ctx, actor, call)
	writeReply(w, e, libraryReply{Data: raw}, decided(func(le *LibraryError) any { return libraryReply{Error: le} }))
}

// capsCache keeps the owner's capabilities for one owner audience.
type capsCache struct {
	mu       sync.Mutex
	audience string
	caps     Capabilities
}

// Capabilities asks the owner what it serves. The answer is kept for the
// owner's current audience, so it is asked again after the owner restarts. An
// owner that answers 404 is protocol 1.
func (c *Carrier) Capabilities(ctx context.Context) (Capabilities, error) {
	audience, e := c.audience(ctx)
	if e != nil {
		return Capabilities{}, e
	}
	c.caps.mu.Lock()
	defer c.caps.mu.Unlock()
	if c.caps.audience == audience {
		return c.caps.caps, nil
	}
	req, e := http.NewRequestWithContext(ctx, "GET", c.config.OwnerAddress+"/addons/capabilities", nil)
	if e != nil {
		return Capabilities{}, ErrUnavailable
	}
	resp, e := c.client.Do(req)
	if e != nil {
		return Capabilities{}, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	var caps Capabilities
	switch {
	case resp.StatusCode == http.StatusNotFound:
		caps = Capabilities{Protocol: 1}
	case resp.StatusCode != http.StatusOK:
		return Capabilities{}, ErrUnavailable
	default:
		if decode(io.LimitReader(resp.Body, 4096), &caps) != nil || caps.Protocol < 1 {
			return Capabilities{}, ErrUnavailable
		}
	}
	c.caps.audience, c.caps.caps = audience, caps
	return caps, nil
}

// Library forwards one library call to the owner and returns the data of its
// reply. A refusal the owner decided is a *LibraryError. The caller checks
// Capabilities first.
func (c *Carrier) Library(ctx context.Context, a contract.Actor, call LibraryCall) (json.RawMessage, error) {
	if !call.valid() {
		return nil, ErrForbidden
	}
	oc := ownerCall{action: call.wireAction(), limit: 2 << 20}
	return forward[json.RawMessage, libraryReply](ctx, c, a, oc, wireRequest{Library: &call})
}

// LibrarySnapshot asks the owner for the source list that decides the
// galleries, as the owner's peer-authenticated call: it carries no actor, so a
// frontend can poll it without a signed-in user. known is the version the
// caller holds; an unchanged list is answered without sources.
func (c *Carrier) LibrarySnapshot(ctx context.Context, known string) (json.RawMessage, error) {
	if _, e := c.audience(ctx); e != nil {
		return nil, e
	}
	u := c.config.OwnerAddress + "/addons/library/snapshot"
	if known != "" {
		u += "?known=" + url.QueryEscape(known)
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	resp, e := c.client.Do(req)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}
	raw, ok := readBounded(resp.Body, 2<<20)
	if !ok {
		return nil, ErrUnavailable
	}
	return raw, nil
}

// Branding asks the owner for its resolved branding, as its
// peer-authenticated call: it carries no actor. known is the version the
// caller holds. A 404 is an owner that does not serve the route
// (brandlayer.ErrNotServed); any other failure, 503 included, is
// ErrUnavailable. The caller checks Capabilities first.
func (c *Carrier) Branding(ctx context.Context, known string) ([]byte, error) {
	if _, e := c.audience(ctx); e != nil {
		return nil, e
	}
	u := c.config.OwnerAddress + brandingPath
	if known != "" {
		u += "?known=" + url.QueryEscape(known)
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	resp, e := c.client.Do(req)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, brandlayer.ErrNotServed
	default:
		return nil, ErrUnavailable
	}
	raw, ok := readBounded(resp.Body, brandlayer.MaxBody)
	if !ok {
		return nil, ErrUnavailable
	}
	return raw, nil
}

// LibrarySystem sends a system call to the owner on its peer-authenticated
// route. It carries no actor: the owner trusts the pinned carrier identity of
// this frontend, and accepts only a read-only verb. The caller checks
// Capabilities first.
func (c *Carrier) LibrarySystem(ctx context.Context, call LibraryCall) (json.RawMessage, error) {
	call.System = true
	if !call.valid() {
		return nil, ErrForbidden
	}
	if _, e := c.audience(ctx); e != nil {
		return nil, e
	}
	body, e := json.Marshal(call)
	if e != nil {
		return nil, ErrUnavailable
	}
	req, e := http.NewRequestWithContext(ctx, "POST", c.config.OwnerAddress+"/addons/library/system", bytes.NewReader(body))
	if e != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.client.Do(req)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}
	raw, ok := readBounded(resp.Body, 2<<20)
	var reply libraryReply
	if !ok || decode(bytes.NewReader(raw), &reply) != nil {
		return nil, ErrUnavailable
	}
	data, _, refusal := reply.open()
	return data, refusal
}
