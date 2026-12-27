// SPDX-License-Identifier: MIT
package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Client is an incarnation-bound capability. Only the supervisor creates one.
// Callers must obtain Authority from host authentication, never model arguments.
type Client struct {
	mu     sync.Mutex
	accept bool
	active int
	// polls counts the connector long polls in flight. They have a pool of
	// their own (maxPolls) so that a binding that waits up to 25 s does not
	// take a slot from the short calls (see admitIn).
	polls int
	// clientCalls counts the client route calls in flight. A route may run for
	// a minute, so these calls have a pool of their own (clientCallLimit):
	// paired clients cannot take every slot of the short calls that the chat
	// tool calls of the add-on use.
	clientCalls          int
	observationLeases    int
	observations         map[string]context.CancelFunc
	endpoint, credential string
	registration         Registration
	limits               contract.Limits
	http                 *http.Client
	// inflight, when set, records the envelope of each call while it runs, so
	// a host operation of this add-on can find the request it belongs to.
	inflight *hostops.InFlight
	// featureLevel is the level the manifest of the running package declares.
	// It decides whether a request carries the privacy level of the call.
	featureLevel uint64
}

var _ contract.Runtime = (*Client)(nil)

func newClient(r Registration, credential string, l contract.Limits) (*Client, error) {
	u, e := url.Parse(r.Endpoint)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() || len(credential) != 64 {
		return nil, ErrRuntime
	}
	t := httpclient.HardenedTransport()
	t.Proxy = nil
	t.MaxResponseHeaderBytes = 16 << 10
	return &Client{inflight: hostops.NewInFlight(), endpoint: r.Endpoint, credential: credential, registration: r, limits: l, http: httpclient.New(httpclient.WithTransport(t))}, nil
}
func (c *Client) admitting() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.accept }
func (c *Client) withdraw() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accept = false
	for _, cancel := range c.observations {
		cancel()
	}
}
func (c *Client) drain(ctx context.Context) {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		c.mu.Lock()
		n := c.active + c.polls + c.clientCalls + c.observationLeases
		c.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// maxPolls bounds the connector long polls in flight to one add-on. The host
// keeps one poll per binding, so this is also the most pull bindings of one
// add-on. A poll holds its slot for up to contract.MaxPollSeconds, which is
// why it must not draw on limits.Concurrency, the budget of the short calls.
const maxPolls = 64

// pool names the budget a call draws on.
type pool int

const (
	poolCall   pool = iota // short calls: read, act, preview, connector pushes
	poolPoll               // connector long polls and client streams
	poolClient             // client route calls that do not stream
)

// clientCallLimit is how many client route calls may run at once in one
// add-on: half of the short call budget, and at least one. The other half stays
// for the tool calls of chats. A client call also counts in the short call
// budget (active), so the sum of both never passes limits.Concurrency.
func (c *Client) clientCallLimit() int {
	return int(max(1, c.limits.Concurrency/2))
}

func (c *Client) admit() (func(), error) { return c.admitIn(poolCall) }

// admitIn admits one call into the pool of short calls, the poll pool or the
// client call pool. All pools stop at withdraw, and the returned function
// frees the slot once.
func (c *Client) admitIn(p pool) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.accept {
		return nil, ErrNotSent
	}
	switch p {
	case poolClient:
		// A client call takes a slot of the short call budget, so the add-on
		// never gets more calls than it declared, and it takes no more than
		// half of them, so the tool calls of chats keep the other half.
		if c.clientCalls >= c.clientCallLimit() || int64(c.active) >= c.limits.Concurrency {
			return nil, ErrNotSent
		}
		c.clientCalls++
		c.active++
		var once sync.Once
		return func() { once.Do(func() { c.mu.Lock(); c.clientCalls--; c.active--; c.mu.Unlock() }) }, nil
	case poolPoll:
		if c.polls >= maxPolls {
			return nil, ErrNotSent
		}
		c.polls++
		var once sync.Once
		return func() { once.Do(func() { c.mu.Lock(); c.polls--; c.mu.Unlock() }) }, nil
	}
	if int64(c.active) >= c.limits.Concurrency {
		return nil, ErrNotSent
	}
	c.active++
	var once sync.Once
	return func() { once.Do(func() { c.mu.Lock(); c.active--; c.mu.Unlock() }) }, nil
}

// withHostFields sets the privacy level of the call that ctx carries in the
// request, replacing any value a caller put there. An add-on that declares a
// feature level below contract.PrivacyFeatureLevel gets no field: its SDK
// refuses a request with a field it does not know.
//
// It also sets the idempotency key that ctx carries, under the same rule for
// contract.ActionsFeatureLevel. Whatever limit a caller put in the request is
// dropped here; withAgentLimit is the only way one gets in.
func (c *Client) withHostFields(ctx context.Context, e *contract.Envelope) {
	e.Request.Privacy = ""
	e.Request.AgentLimit = nil
	e.Request.Requester = nil
	e.Request.Language = ""
	e.Request.IdempotencyKey = ""
	if l := contract.LanguageFrom(ctx); l != "" && c.featureLevel >= contract.LanguageFeatureLevel {
		e.Request.Language = l
	}
	if k := contract.IdempotencyKeyFrom(ctx); k != "" && c.featureLevel >= contract.ActionsFeatureLevel && contract.ValidIdempotencyKey(k) {
		e.Request.IdempotencyKey = k
	}
	if c.featureLevel < contract.PrivacyFeatureLevel {
		return
	}
	switch privacy.FromContext(ctx) {
	case privacy.MemoryOff:
		e.Request.Privacy = contract.PrivacyMemoryOff
	case privacy.ZeroRetention:
		e.Request.Privacy = contract.PrivacyZeroRetention
	}
}

// withRequester puts in the request who asked for the call, when ctx says, for
// an add-on that declares the level. An older SDK refuses the field.
func (c *Client) withRequester(ctx context.Context, e *contract.Envelope) {
	if r, ok := contract.RequesterFrom(ctx); ok && c.featureLevel >= contract.RequesterFeatureLevel {
		e.Request.Requester = &r
	}
}

// withAgentLimit puts the resource limit of the agent of the call, which ctx
// carries, in the request. It is for the calls that run a tool on behalf of a
// chat (read, act and preview). The apply that follows a confirmation, the
// output stream and the progress read carry none: the list of the agent may
// have changed since, and the add-on must not depend on it there. An add-on
// that declares a level below contract.AgentScopeFeatureLevel gets no field,
// because its SDK refuses a request with a field it does not know.
//
// A limit that is not valid (see contract.ValidAgentLimit) is never dropped:
// a request with no limit means "no limit", so the call is refused with
// ErrAgentLimitInvalid and nothing is sent.
func (c *Client) withAgentLimit(ctx context.Context, e *contract.Envelope) error {
	if c.featureLevel < contract.AgentScopeFeatureLevel {
		return nil
	}
	l, ok := contract.AgentLimitFrom(ctx)
	if !ok || l == nil {
		return nil
	}
	if !contract.ValidAgentLimit(l) {
		return ErrAgentLimitInvalid
	}
	e.Request.AgentLimit = l.Clone()
	return nil
}
func (c *Client) valid(e contract.Envelope, scope string) error {
	if e.Validate(time.Now(), c.limits) != nil || e.Authority.Scope != scope || e.Request.AddonID != c.registration.AddonID || e.Request.Generation != c.registration.Generation {
		return ErrNotSent
	}
	return nil
}
func (c *Client) send(ctx context.Context, path string, in any) (*http.Response, error) {
	b, e := json.Marshal(in)
	if e != nil || int64(len(b)) > c.limits.EnvelopeBytes {
		return nil, ErrNotSent
	}
	// wrote is set once the request headers are on the connection. Until then
	// the add-on cannot have seen the request, so a failure is ErrNotSent.
	var wrote atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }})
	req, e := http.NewRequestWithContext(ctx, "POST", c.endpoint+path, bytes.NewReader(b))
	if e != nil {
		return nil, ErrNotSent
	}
	req.Header.Set("Authorization", "Bearer "+c.credential)
	req.Header.Set("X-LocalAI-Incarnation", c.registration.Incarnation)
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.http.Do(req)
	if e != nil {
		if !wrote.Load() {
			return nil, ErrNotSent
		}
		return nil, ErrRuntime
	}
	if resp.StatusCode != http.StatusOK {
		reason := refusalReason(resp.Body)
		wait := resp.Header.Get("Retry-After")
		upstream, _ := strconv.Atoi(resp.Header.Get(contract.HeaderUpstreamStatus))
		if !contract.ValidUpstreamStatus(upstream) {
			upstream = 0
		}
		hint := contract.CleanHint(resp.Header.Get(contract.HeaderUpstreamHint))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && reason == "rate_limited" {
			// The service behind the add-on asks the caller to wait. The call
			// had no effect and the same call may succeed later.
			n, _ := strconv.Atoi(wait)
			return nil, contract.RateLimitedAfter(n)
		}
		if resp.StatusCode == http.StatusConflict {
			return nil, ErrConflict
		}
		if resp.StatusCode == http.StatusForbidden && reason == "forbidden" {
			// The answer of an add-on runtime to a permission it checked. A 403
			// with another body is the envelope check, a host fault.
			return nil, ErrDenied
		}
		if resp.StatusCode == http.StatusUnauthorized && reason == "credential_rejected" {
			// The service refused the access token and the call changed
			// nothing. Any other 401 is not this answer and stays an outage.
			return nil, ErrCredentialRejected
		}
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			r := &Refusal{Status: resp.StatusCode, Reason: reason}
			if upstream != 0 {
				r.Upstream, r.Hint = upstream, hint
			}
			return nil, r
		}
		return nil, ErrRuntime
	}
	return resp, nil
}

// MaxRefusalReason bounds the reason a refusal carries, in bytes. A host that
// takes a reason from another host applies the same bound.
const MaxRefusalReason = 200

// refusalReason reads the first line of an error answer. The model reads it to
// correct its call, so all printable ASCII survives: an add-on names the
// pattern or the field it expects. Control bytes and non-ASCII are dropped and
// the length is bounded, so the reason cannot forge a log line or echo a whole
// request.
func refusalReason(body io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(body, MaxRefusalReason*4))
	out := make([]byte, 0, MaxRefusalReason)
	for _, c := range b {
		if c == '\n' || len(out) == MaxRefusalReason {
			break
		}
		if c >= ' ' && c <= '~' {
			out = append(out, c)
		}
	}
	return strings.TrimSpace(string(out))
}
func decode(body io.Reader, max int64, out any) error {
	b, e := io.ReadAll(io.LimitReader(body, max+1))
	if e != nil || int64(len(b)) > max {
		return ErrRuntime
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return ErrRuntime
	}
	if d.Decode(new(any)) != io.EOF {
		return ErrRuntime
	}
	return nil
}
func (c *Client) health(ctx context.Context, r Registration) error {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	resp, e := c.send(ctx, "/health", struct{}{})
	if e != nil {
		return e
	}
	defer func() { _ = resp.Body.Close() }()
	var got Registration
	if decode(resp.Body, c.limits.ManifestBytes, &got) != nil {
		return failed(StageRegistrationRejected, "the health answer is not a valid registration")
	}
	if !reflect.DeepEqual(got, r) {
		return failed(StageRegistrationRejected, "the health answer does not repeat the registration the host sent")
	}
	return nil
}

// begin records the envelope of a call for the host operation channel, with
// the chat the call was made for when ctx carries one (hostops.WithBinding)
// whether an add-on page made it (hostops.WithPageCall), whether it is
// the apply of a chat's write tool (hostops.WithChatFiles), the chain of
// reactions it stands at and its privacy level. The record stays
// in the host's record: the envelope sent to the add-on is
// the same with or without it. The returned function ends the record.
func (c *Client) begin(ctx context.Context, env *contract.Envelope) func() {
	if c.inflight == nil || env == nil {
		return func() {}
	}
	return c.inflight.BeginCall(ctx, *env, c.registration.Incarnation)
}
func (c *Client) call(ctx context.Context, path string, env *contract.Envelope, in, out any, timeout time.Duration) error {
	return c.callIn(poolCall, ctx, path, env, in, out, timeout)
}
func (c *Client) callIn(p pool, ctx context.Context, path string, env *contract.Envelope, in, out any, timeout time.Duration) error {
	return c.callThen(p, ctx, path, env, in, out, timeout, nil)
}

// callThen is callIn with a step that runs after a good answer and before the
// envelope stops being live: a job lease must take over a request that is
// still in flight.
func (c *Client) callThen(p pool, ctx context.Context, path string, env *contract.Envelope, in, out any, timeout time.Duration, then func()) error {
	done, e := c.admitIn(p)
	if e != nil {
		return e
	}
	defer done()
	defer c.begin(ctx, env)()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, e := c.send(ctx, path, in)
	if e != nil {
		return e
	}
	defer func() { _ = resp.Body.Close() }()
	if e = decode(resp.Body, c.limits.EnvelopeBytes, out); e == nil && then != nil {
		then()
	}
	return e
}
func (c *Client) Read(ctx context.Context, v contract.Envelope) (contract.Result, error) {
	var r contract.Result
	if e := c.valid(v, "read"); e != nil {
		return r, e
	}
	c.withHostFields(ctx, &v)
	c.withRequester(ctx, &v)
	if e := c.withAgentLimit(ctx, &v); e != nil {
		return r, e
	}
	e := c.call(ctx, "/read", &v, v, &r, c.limits.ReadTimeout)
	if e == nil {
		e = r.Validate(c.limits)
	}
	return r, e
}

var _ contract.ActRuntime = (*Client)(nil)

// Act runs an action tool. It is sent only to an add-on that declared actions,
// with the act action and the act scope, and it may run up to
// contract.ActTimeout. It is never retried here: a call that may have run is
// the caller's to report as an unknown outcome.
func (c *Client) Act(ctx context.Context, v contract.Envelope) (contract.Result, error) {
	var r contract.Result
	if v.Request.Action != "act" || !c.registration.Capabilities.Actions {
		return r, ErrNotSent
	}
	if e := c.valid(v, "act"); e != nil {
		return r, e
	}
	c.withHostFields(ctx, &v)
	c.withRequester(ctx, &v)
	if e := c.withAgentLimit(ctx, &v); e != nil {
		return r, e
	}
	slot, refusal := c.reserveJobLease(v)
	if refusal != nil {
		return *refusal, nil
	}
	defer slot.Release()
	e := c.callThen(poolCall, ctx, "/act", &v, v, &r, contract.ActTimeout, func() {
		if r.Validate(c.limits) == nil {
			c.leaseJobs(v, r, slot)
		}
	})
	if e == nil {
		e = r.Validate(c.limits)
	}
	return r, e
}

var _ contract.ConnectorRuntime = (*Client)(nil)

// Connector calls the connector route of an add-on that declared the
// connector capability. The call carries no envelope: it is the host's own,
// made for a binding, and the add-on authenticates the host by the credential
// of the incarnation. A call that may have run (a send) is not retried here.
func (c *Client) Connector(ctx context.Context, v contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	var r contract.ConnectorResponse
	if c.registration.Capabilities.Connector == nil {
		return r, ErrNotSent
	}
	p := poolCall
	if v.Op == contract.ConnectorOpPoll {
		p = poolPoll
	}
	e := c.callIn(p, ctx, "/connector", nil, v, &r, v.CallTimeout())
	return r, e
}

var _ contract.EventsRuntime = (*Client)(nil)

// Events calls the /events route of an add-on that declares an event to
// describe or to watch. Like Connector, the call is the host's own and
// carries no envelope. The answer is checked against the declaration.
func (c *Client) Events(ctx context.Context, v contract.EventsRequest) (contract.EventsResponse, error) {
	var r contract.EventsResponse
	if v.Op == contract.EventsDeliverOp {
		return c.deliver(ctx, v)
	}
	d, ok := c.registration.Capabilities.FindEvent(v.Type)
	if !ok {
		return r, ErrNotSent
	}
	if err := v.Validate(d); err != nil {
		return r, ErrNotSent
	}
	if e := c.callIn(poolCall, ctx, "/events", nil, v, &r, contract.EventsTimeout); e != nil {
		return r, e
	}
	if err := r.Validate(v, d); err != nil {
		return contract.EventsResponse{}, fmt.Errorf("%w: the answer to %s: %v", ErrRuntime, v.Op, err)
	}
	return r, nil
}

// deliver hands an event of another add-on to this one, which subscribes to
// its type. Only an add-on of contract.ActionsFeatureLevel or higher gets it:
// an older SDK does not know the op.
func (c *Client) deliver(ctx context.Context, v contract.EventsRequest) (contract.EventsResponse, error) {
	var r contract.EventsResponse
	self := contract.Manifest{ID: c.registration.AddonID, Capabilities: c.registration.Capabilities}
	if c.featureLevel < contract.ActionsFeatureLevel || v.Event == nil {
		return r, ErrUndeliverable
	}
	// Each attempt gets an operation of its own, made here: the add-on may
	// report what it did under it (hostops.DeliveryOps), and what it reports
	// is one hop further in the chain of the delivered event. A caller's
	// value is never kept.
	ev := *v.Event
	ev.OperationID = ""
	v.Event = &ev
	if v.ValidateDelivery(self) != nil {
		return r, ErrUndeliverable
	}
	end, e := c.beginDelivery(ctx, &ev)
	if e != nil {
		return r, e
	}
	defer end()
	if e := c.callIn(poolCall, ctx, "/events", nil, v, &r, contract.DeliverTimeout); e != nil {
		return r, e
	}
	if err := r.Validate(v, contract.EventDeclaration{}); err != nil {
		return contract.EventsResponse{}, fmt.Errorf("%w: the answer to %s: %v", ErrRuntime, v.Op, err)
	}
	return r, nil
}

// beginDelivery records the hand-over of ev for the host operation channel
// and sets ev.OperationID. Without the actor of the emit (hostops.
// WithDeliveryActor) the delivery has no operation: the add-on can report
// nothing while it handles it.
func (c *Client) beginDelivery(ctx context.Context, ev *contract.DeliveredEvent) (func(), error) {
	actor, ok := hostops.DeliveryActorOf(ctx)
	if c.inflight == nil || !ok || actor.UserID != ev.Owner {
		return func() {}, nil
	}
	var nonce [12]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuntime, e)
	}
	op := "deliver-" + hex.EncodeToString(nonce[:])
	env := contract.Envelope{
		Request:   contract.Request{AddonID: c.registration.AddonID, Generation: c.registration.Generation, OperationID: op, Action: "read"},
		Authority: contract.Authority{Actor: actor, Scope: "read", ExpiresAt: time.Now().Add(contract.DeliverTimeout + 5*time.Second)},
	}
	chain := contract.EventChain{Trace: ev.Trace, Hops: ev.Hops}.Next()
	end, e := c.inflight.BeginDelivery(env, c.registration.Incarnation, chain, privacy.FromContext(ctx))
	if e != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuntime, e)
	}
	ev.OperationID = op
	return end, nil
}

var (
	_ contract.ClientCaller      = (*Client)(nil)
	_ contract.ClientRouteSource = (*Client)(nil)
)

// ClientRoutes are the routes the running incarnation declared for clients.
func (c *Client) ClientRoutes() []contract.ClientRoute {
	if d := c.registration.Capabilities.Client; d != nil {
		return append([]contract.ClientRoute(nil), d.Routes...)
	}
	return nil
}

// clientRoute finds the declared route a request names and checks the request
// against it, so a request that the host did not match is never sent.
func (c *Client) clientRoute(v contract.ClientRequest, stream bool) (contract.ClientRoute, error) {
	for _, r := range c.ClientRoutes() {
		if r.ID != v.RouteID {
			continue
		}
		if r.Method != v.Method || r.Stream != stream || int64(len(v.Body)) > r.BodyLimit() ||
			contract.ValidateClientQuery(v.Query) != nil || !contract.ValidEventID(v.LastEventID) || v.Client.ID == "" {
			return r, ErrNotSent
		}
		return r, nil
	}
	return contract.ClientRoute{}, ErrNotSent
}

// clientEnvelope is the host's record of a live client call. It never goes to
// the add-on: it is what the host operations of the call are checked against.
// The authority is a read scope (see below for the one exception), and the call
// can reach only the operations of hostops.ClientCallOps. It lasts as long as
// the call.
//
// A call on a route that changes things (any method but GET) gets the apply
// scope, so that client.workspace.write can run for it. The broker still limits
// a client call to the exact operations of hostops.ClientCallOps, so the apply
// scope reaches that one operation and no other. A GET route and every stream
// keep the read scope, and no client call gets the act scope.
func (c *Client) clientEnvelope(actor contract.Actor, op string, life time.Duration, mutating bool) (contract.Envelope, error) {
	if !strings.HasPrefix(actor.CredentialID, contract.ClientCredentialPrefix) || actor.UserID == "" {
		return contract.Envelope{}, ErrNotSent
	}
	scope := "read"
	if mutating {
		scope = "apply"
	}
	return contract.Envelope{
		Request:   contract.Request{AddonID: c.registration.AddonID, OperationID: op, Generation: c.registration.Generation, Action: "client", Arguments: json.RawMessage(`{}`)},
		Authority: contract.Authority{Actor: actor, Scope: scope, ExpiresAt: time.Now().Add(life + time.Minute)},
	}, nil
}

func newClientOperationID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrNotSent
	}
	return "cl-" + hex.EncodeToString(b[:]), nil
}

// ClientCallAs calls a client route that does not stream. It is not retried here: a
// call that may have run is the caller's to report.
func (c *Client) ClientCallAs(ctx context.Context, actor contract.Actor, v contract.ClientRequest) (contract.ClientResponse, error) {
	var r contract.ClientResponse
	route, e := c.clientRoute(v, false)
	if e != nil {
		return r, e
	}
	if v.OperationID, e = newClientOperationID(); e != nil {
		return r, e
	}
	env, e := c.clientEnvelope(actor, v.OperationID, route.Timeout(), route.Method != http.MethodGet)
	if e != nil {
		return r, e
	}
	if e = c.callIn(poolClient, ctx, "/client", &env, v, &r, route.Timeout()); e == nil {
		e = r.Validate(c.limits)
	}
	return r, e
}

// ClientStreamAs opens a client route that streams. A stream holds a slot of
// the long call pool until it closes, and ends after
// contract.MaxClientStreamSeconds. The live record of the call lasts as long as
// the stream, so the add-on may make host operations while it serves it.
func (c *Client) ClientStreamAs(ctx context.Context, actor contract.Actor, v contract.ClientRequest) (io.ReadCloser, error) {
	if _, e := c.clientRoute(v, true); e != nil {
		return nil, e
	}
	var e error
	if v.OperationID, e = newClientOperationID(); e != nil {
		return nil, e
	}
	env, e := c.clientEnvelope(actor, v.OperationID, contract.MaxClientStreamSeconds*time.Second, false)
	if e != nil {
		return nil, e
	}
	done, e := c.admitIn(poolPoll)
	if e != nil {
		return nil, e
	}
	end := c.begin(ctx, &env)
	ctx, cancel := context.WithTimeout(ctx, contract.MaxClientStreamSeconds*time.Second)
	resp, e := c.send(ctx, "/client/stream", v)
	if e != nil {
		cancel()
		end()
		done()
		return nil, e
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		_ = resp.Body.Close()
		cancel()
		end()
		done()
		return nil, ErrRuntime
	}
	stream := &boundedStream{body: resp.Body, remaining: 1 << 50, finish: func() { cancel(); end(); done() }}
	context.AfterFunc(ctx, func() { _ = stream.Close() })
	return stream, nil
}
func (c *Client) Preview(ctx context.Context, v contract.Envelope) (contract.Preview, error) {
	var r contract.Preview
	if e := c.valid(v, "preview"); e != nil {
		return r, e
	}
	c.withHostFields(ctx, &v)
	c.withRequester(ctx, &v)
	if e := c.withAgentLimit(ctx, &v); e != nil {
		return r, e
	}
	e := c.call(ctx, "/preview", &v, v, &r, c.limits.PreviewTimeout)
	if e == nil {
		e = r.Validate(time.Now(), c.limits)
		if r.OperationID != v.Request.OperationID {
			e = ErrRuntime
		}
	}
	return r, e
}

type ApplyRequest struct {
	Envelope contract.Envelope `json:"envelope"`
	Revision contract.Revision `json:"revision"`
}
type ReceiptRequest struct {
	OperationID string `json:"operationId"`
}
type OutputRequest struct {
	Envelope contract.Envelope `json:"envelope"`
	Handle   string            `json:"handle"`
}

func (c *Client) Apply(ctx context.Context, v contract.Envelope, revision contract.Revision) (contract.Receipt, error) {
	var r contract.Receipt
	if e := c.valid(v, "apply"); e != nil {
		return r, e
	}
	if revision.Schema == 0 {
		return r, ErrNotSent
	}
	c.withHostFields(ctx, &v)
	if c.chatOutputTool(v.Request.Arguments) {
		var wire chatApplyReceipt
		if err := c.call(ctx, "/apply", &v, ApplyRequest{v, revision}, &wire, c.limits.ApplyTimeout); err != nil {
			return r, err
		}
		if wire.OperationID != v.Request.OperationID {
			return r, ErrRuntime
		}
		return wire.receipt(c.limits)
	}
	e := c.call(ctx, "/apply", &v, ApplyRequest{v, revision}, &r, c.limits.ApplyTimeout)
	if e == nil {
		e = r.Validate(c.limits)
		if r.OperationID != v.Request.OperationID {
			e = ErrRuntime
		}
	}
	return r, e
}
func (c *Client) Receipt(ctx context.Context, id string) (contract.Receipt, error) {
	var r contract.Receipt
	if (contract.Receipt{OperationID: id, State: contract.ReceiptUnknown}).Validate(c.limits) != nil {
		return r, ErrRuntime
	}
	e := c.call(ctx, "/receipt", nil, ReceiptRequest{id}, &r, c.limits.ReadTimeout)
	if e == nil {
		e = r.Validate(c.limits)
		if r.OperationID != id {
			e = ErrRuntime
		}
	}
	return r, e
}
func (c *Client) OpenOutput(ctx context.Context, v contract.Envelope, handle string) (io.ReadCloser, error) {
	if e := c.valid(v, "output"); e != nil {
		return nil, e
	}
	c.withHostFields(ctx, &v)
	if (contract.Receipt{OperationID: handle, State: contract.ReceiptUnknown}).Validate(c.limits) != nil {
		return nil, ErrRuntime
	}
	admitted, e := c.admit()
	if e != nil {
		return nil, e
	}
	// The record lasts as long as the stream, like the admission slot.
	end := c.begin(ctx, &v)
	done := func() { end(); admitted() }
	ctx, cancel := context.WithTimeout(ctx, c.limits.ReadTimeout)
	resp, e := c.send(ctx, "/output", OutputRequest{v, handle})
	if e != nil {
		cancel()
		done()
		return nil, e
	}
	if resp.ContentLength > c.limits.ArtifactBytes {
		_ = resp.Body.Close()
		cancel()
		done()
		return nil, ErrRuntime
	}
	stream := &boundedStream{body: resp.Body, remaining: c.limits.ArtifactBytes, finish: func() { cancel(); done() }}
	context.AfterFunc(ctx, func() { _ = stream.Close() })
	return stream, nil
}

type boundedStream struct {
	body      io.ReadCloser
	remaining int64
	once      sync.Once
	finish    func()
}

func (s *boundedStream) Read(p []byte) (int, error) {
	if s.remaining == 0 {
		var b [1]byte
		n, e := s.body.Read(b[:])
		_ = s.Close()
		if n > 0 {
			return 0, ErrRuntime
		}
		return 0, e
	}
	if int64(len(p)) > s.remaining {
		p = p[:s.remaining]
	}
	n, e := s.body.Read(p)
	s.remaining -= int64(n)
	if e != nil {
		_ = s.Close()
	}
	return n, e
}
func (s *boundedStream) Close() error {
	var e error
	s.once.Do(func() { e = s.body.Close(); s.finish() })
	return e
}
