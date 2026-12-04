// SPDX-License-Identifier: MIT

// Package egress is the network proxy of the sandboxes. The guest has no
// network device; its tools are set to use a proxy on guest port 3128, and the
// guest agent forwards each connection to that port to a handler here. The
// handler reads the CONNECT or the absolute-form HTTP request, asks the host
// whether the chat may reach that host (host operation egress.check), dials
// through the shared guard of pkg/web/safehttp, and pipes the bytes. The host
// decides; the proxy only carries out the verdict and reports what moved
// (egress.audit). It never decrypts TLS.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/pkg/web/safehttp"
)

// Port is the guest port of the proxy. The guest image points its tools at
// http://127.0.0.1:3128.
const Port = 3128

// Limits of the proxy. A test may lower them.
type Limits struct {
	TunnelsPerSandbox int           // concurrent connections of one sandbox
	TunnelsTotal      int           // concurrent connections of the process
	Rate              float64       // new connections per second, per sandbox
	Burst             int           // burst of new connections, per sandbox
	Dial              time.Duration // one dial
	Idle              time.Duration // a tunnel with no bytes either way
	Header            time.Duration // reading a request head
	Hello             time.Duration // reading the TLS ClientHello
	HeaderBytes       int           // size of a request head
	UpBytes           int64         // bytes from the guest, per call or per job
	DownBytes         int64         // bytes to the guest, per call or per job
	CheckTimeout      time.Duration // one egress.check, card wait included
}

// DefaultLimits are the limits of the design: 32 tunnels per sandbox, 256 per
// process, 20 new connections a second (burst 40), a 10 s dial, 120 s idle,
// 64 MiB up and 4 GiB down per call. Every connection needs a fresh verdict.
func DefaultLimits() Limits {
	return Limits{
		TunnelsPerSandbox: 32, TunnelsTotal: 256, Rate: 20, Burst: 40,
		Dial: 10 * time.Second, Idle: 120 * time.Second, Header: 30 * time.Second, Hello: 10 * time.Second,
		HeaderBytes: 16 << 10, UpBytes: 64 << 20, DownBytes: 4 << 30,
		CheckTimeout: 75 * time.Second,
	}
}

// CheckArgs are the arguments of egress.check. The chat and the user are not
// among them: the host takes them from the live request.
type CheckArgs struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Kind    string `json:"kind"`
	TLS     bool   `json:"tls"`
	Private bool   `json:"private,omitempty"`
}

// Verdict is the answer of egress.check.
type Verdict struct {
	Action       string `json:"action"` // allow, block
	Reason       string `json:"reason"`
	AllowPrivate bool   `json:"allowPrivate,omitempty"`
	Card         string `json:"card,omitempty"`
	// Self lists the server's own addresses as CIDR strings, sent with an
	// allow. The proxy refuses them on every dial, besides its own.
	Self []string `json:"self,omitempty"`
}

// Event is one line of egress.audit.
type Event struct {
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Kind       string    `json:"kind"`
	Verdict    string    `json:"verdict"` // done (an allowed connection ended) or block
	Reason     string    `json:"reason"`
	Addr       string    `json:"addr,omitempty"`
	BytesUp    int64     `json:"bytesUp,omitempty"`
	BytesDown  int64     `json:"bytesDown,omitempty"`
	DurationMS int64     `json:"durationMs,omitempty"`
	At         time.Time `json:"at"`
}

// MaxAuditEvents bounds one egress.audit call.
const MaxAuditEvents = 500

// Host is the host side the proxy asks. The add-on's main implements it over
// the host operation channel.
type Host interface {
	Check(ctx context.Context, operation string, a CheckArgs) (Verdict, error)
	Audit(ctx context.Context, operation string, evs []Event) error
}

// Options configures a Proxy.
type Options struct {
	Host Host
	// Resolver resolves host names for the guard. Nil: the system resolver.
	Resolver safehttp.Resolver
	// DenyAddrs lists the addresses of this machine. Nil: safehttp.SelfAddrs.
	// The server's own addresses, which the host sends with each allow, are
	// refused as well.
	DenyAddrs func() []netip.Prefix
	// TreatAsPublic are addresses the guard lets through as public. Tests
	// only.
	TreatAsPublic []netip.Addr
	Limits        Limits
	Now           func() time.Time
	// TLSPort is the port whose tunnels must start with a TLS ClientHello
	// that names the CONNECT host. Zero: 443. Tests set the port of their
	// TLS server.
	TLSPort int
}

// Proxy serves port 3128 of every sandbox of the add-on process.
type Proxy struct {
	o    Options
	deny func() []netip.Prefix
	// Only the offline Git fixture substitutes an unprivileged listener port.
	// The resolver and socket-address guard still check the real dial.
	testDialPort func(CheckArgs) int
	// server holds the server's own addresses as the host sent them last
	// ([]netip.Prefix). The host owns the list (web_fetch refuses the same
	// one); the add-on cannot see the server's public address itself.
	server atomic.Value
	mu     sync.Mutex
	boxes  map[string]*box
	open   int // tunnels of the process
}

// New returns a proxy. Zero limits take the defaults.
func New(o Options) *Proxy {
	d := DefaultLimits()
	l := &o.Limits
	if l.TunnelsPerSandbox <= 0 {
		l.TunnelsPerSandbox = d.TunnelsPerSandbox
	}
	if l.TunnelsTotal <= 0 {
		l.TunnelsTotal = d.TunnelsTotal
	}
	if l.Rate <= 0 {
		l.Rate = d.Rate
	}
	if l.Burst <= 0 {
		l.Burst = d.Burst
	}
	if l.Dial <= 0 {
		l.Dial = d.Dial
	}
	if l.Idle <= 0 {
		l.Idle = d.Idle
	}
	if l.Header <= 0 {
		l.Header = d.Header
	}
	if l.Hello <= 0 {
		l.Hello = d.Hello
	}
	if l.HeaderBytes <= 0 {
		l.HeaderBytes = d.HeaderBytes
	}
	if l.UpBytes <= 0 {
		l.UpBytes = d.UpBytes
	}
	if l.DownBytes <= 0 {
		l.DownBytes = d.DownBytes
	}
	if l.CheckTimeout <= 0 {
		l.CheckTimeout = d.CheckTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.TLSPort == 0 {
		o.TLSPort = 443
	}
	p := &Proxy{o: o, boxes: map[string]*box{}}
	local := o.DenyAddrs
	if local == nil {
		local = safehttp.SelfAddrs(nil)
	}
	p.server.Store([]netip.Prefix(nil))
	p.deny = safehttp.JoinDeny(local, p.serverAddrs)
	return p
}

// serverAddrs returns the server's own addresses the host sent last.
func (p *Proxy) serverAddrs() []netip.Prefix {
	return p.server.Load().([]netip.Prefix)
}

// learn keeps the server's own addresses of a verdict. A verdict without
// them (a host before this field) leaves the last list in force.
func (p *Proxy) learn(v Verdict) {
	if len(v.Self) > 0 {
		p.server.Store(safehttp.ParseDenyList(v.Self))
	}
}

// Key names the sandbox of a user and a conversation.
func Key(user, conv string) string { return user + "\x00" + conv }

// box is the state of one sandbox: the call in progress, the background jobs
// that run in it, and what they used.
type box struct {
	mu sync.Mutex
	// call is the meter of the call in progress, or nil.
	call *meter
	// jobs are the meters of the live background jobs, oldest first.
	jobs    []*meter
	tunnels int
	tokens  float64
	last    time.Time
	idle    []Event // connections while neither a call nor a job ran
}

// meter is what one call or one background job may use and has used. Each
// has the operation the host knows it by, and its own byte caps.
type meter struct {
	op     string
	job    bool
	ctx    context.Context
	cancel context.CancelFunc // ends the tunnels of the call or the job
	conns  sync.WaitGroup     // handlers of the call or the job
	up     int64              // guarded by box.mu
	down   int64              // guarded by box.mu
	events []Event            // audit lines not sent yet, guarded by box.mu
}

// use is a connection's view of its sandbox: the box, for the tunnel count
// and the rate, and the meter the connection counts against.
type use struct {
	*box
	m *meter
}

func (p *Proxy) box(key string) *box {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.boxes[key]
	if b == nil {
		b = &box{tokens: float64(p.o.Limits.Burst)}
		p.boxes[key] = b
	}
	return b
}

// Ports returns the port handlers of a sandbox: the proxy on Port. The set is
// the same whatever the chat's preset, since Resume needs a handler for each
// port the sandbox was made with; the preset is enforced by the verdict.
func (p *Proxy) Ports(user, conv string) map[int]sandbox.PortHandler {
	key := Key(user, conv)
	return map[int]sandbox.PortHandler{Port: func(ctx context.Context, conn net.Conn) { p.serve(ctx, key, conn) }}
}

// Begin marks the call in progress of a sandbox. It sends the connections
// counted while no call ran (an idle sandbox has no live operation to send
// them with). The returned end closes every tunnel of the call, sends the
// audit of the call and clears the mark; it may be called more than once.
func (p *Proxy) Begin(ctx context.Context, user, conv, op string) (end func()) {
	b := p.box(Key(user, conv))
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m := &meter{op: op, ctx: callCtx, cancel: cancel}
	b.mu.Lock()
	b.call = m
	idle := b.idle
	b.idle = nil
	b.mu.Unlock()
	if len(idle) > 0 {
		p.send(ctx, op, idle)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			evs := p.close(b, m)
			b.mu.Lock()
			if b.call == m {
				b.call = nil
			}
			b.mu.Unlock()
			if len(evs) > 0 {
				p.send(ctx, op, evs)
			}
		})
	}
}

// BeginJob marks a background job of a sandbox, under the operation the host
// keeps live for it (the job lease). While no call runs, a connection of the
// sandbox counts against the oldest live job: the proxy cannot tell which
// process opened it. Each job has its own byte caps. The returned end closes
// the job's tunnels and sends its audit; it may be called more than once.
func (p *Proxy) BeginJob(user, conv, op string) (end func()) {
	b := p.box(Key(user, conv))
	jobCtx, cancel := context.WithCancel(context.Background())
	m := &meter{op: op, job: true, ctx: jobCtx, cancel: cancel}
	b.mu.Lock()
	b.jobs = append(b.jobs, m)
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			evs := p.close(b, m)
			b.mu.Lock()
			for i, j := range b.jobs {
				if j == m {
					b.jobs = append(b.jobs[:i:i], b.jobs[i+1:]...)
					break
				}
			}
			b.mu.Unlock()
			if len(evs) > 0 {
				p.send(context.Background(), op, evs)
			}
		})
	}
}

// close ends the tunnels of a meter, waits a little for their handlers and
// returns the audit lines they left.
func (p *Proxy) close(b *box, m *meter) []Event {
	m.cancel()
	done := make(chan struct{})
	go func() { m.conns.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	evs := m.events
	m.events = nil
	return evs
}

// send reports audit lines, in calls of at most MaxAuditEvents. A failure is
// dropped: the host audited each verdict when it gave it.
func (p *Proxy) send(ctx context.Context, op string, evs []Event) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for len(evs) > 0 {
		n := min(len(evs), MaxAuditEvents)
		_ = p.o.Host.Audit(ctx, op, evs[:n])
		evs = evs[n:]
	}
}

// recordIdle keeps an audit line of a connection while nothing ran.
func (b *box) recordIdle(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.idle) < MaxAuditEvents {
		b.idle = append(b.idle, ev)
	}
}

// record keeps an audit line of the call or the job of a connection.
func (u *use) record(ev Event, _ bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.m.events) < 4*MaxAuditEvents {
		u.m.events = append(u.m.events, ev)
	}
}

// admit takes a token of the rate limit and a tunnel place, or says no.
func (p *Proxy) admit(b *box) bool {
	now := p.o.Now()
	l := p.o.Limits
	b.mu.Lock()
	if !b.last.IsZero() {
		b.tokens = min(float64(l.Burst), b.tokens+now.Sub(b.last).Seconds()*l.Rate)
	}
	b.last = now
	if b.tokens < 1 || b.tunnels >= l.TunnelsPerSandbox {
		b.mu.Unlock()
		return false
	}
	p.mu.Lock()
	if p.open >= l.TunnelsTotal {
		p.mu.Unlock()
		b.mu.Unlock()
		return false
	}
	p.open++
	p.mu.Unlock()
	b.tokens--
	b.tunnels++
	b.mu.Unlock()
	return true
}

func (p *Proxy) release(b *box) {
	p.mu.Lock()
	p.open--
	p.mu.Unlock()
	b.mu.Lock()
	b.tunnels--
	b.mu.Unlock()
}

// meterOf returns the meter a new connection counts against, and joins its
// wait group; done leaves it. During a call it is the call's; otherwise it is
// the oldest live job's; nil when neither runs.
func (b *box) meterOf() (m *meter, done func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m = b.call
	if m == nil && len(b.jobs) > 0 {
		m = b.jobs[0]
	}
	if m == nil {
		return nil, func() {}
	}
	m.conns.Add(1)
	return m, m.conns.Done
}

// verdict asks the host for every new upstream connection, including HTTP
// requests on a kept-alive guest connection. No verdict is cached: a previous
// allow must not bypass a policy change, consumed grant, or unavailable owner.
func (p *Proxy) verdict(ctx context.Context, b *use, op string, a CheckArgs) Verdict {
	cctx, cancel := context.WithTimeout(ctx, p.o.Limits.CheckTimeout)
	defer cancel()
	v, err := p.o.Host.Check(cctx, op, a)
	if err != nil {
		return Verdict{Action: "block", Reason: "unavailable"}
	}
	p.learn(v)
	return v
}

// guard returns the guard of one port and verdict.
func (p *Proxy) guard(port int, allowPrivate bool) *safehttp.Guard {
	return safehttp.NewGuard(safehttp.GuardPolicy{AllowPrivate: allowPrivate, Ports: []int{port}, DenyAddrs: p.deny, TreatAsPublic: p.o.TreatAsPublic}, p.o.Resolver)
}

// dialReason maps a dial error of the guard to an audit reason.
func dialReason(err error) string {
	switch {
	case errors.Is(err, safehttp.ErrMetadataAddress):
		return "metadata"
	case errors.Is(err, safehttp.ErrSelfAddress):
		return "self"
	case errors.Is(err, safehttp.ErrBlockedAddress):
		return "private"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) || errors.Is(err, safehttp.ErrURL) {
		return "resolve"
	}
	return "dial"
}

// dial connects to host:port for a verdict. When the guard finds private
// answers and the verdict did not allow them, the host is asked again with
// Private set: only an administrator's rule or answer, with the private
// switch on, lets it through.
func (p *Proxy) dial(ctx context.Context, b *use, op string, a CheckArgs, v Verdict) (net.Conn, Verdict, error) {
	port := a.Port
	if p.testDialPort != nil {
		port = p.testDialPort(a)
	}
	addr := net.JoinHostPort(a.Host, strconv.Itoa(port))
	dctx, cancel := context.WithTimeout(ctx, p.o.Limits.Dial)
	conn, err := p.guard(a.Port, v.AllowPrivate).DialContext(dctx, "tcp", addr)
	cancel()
	if err == nil || v.AllowPrivate || dialReason(err) != "private" {
		return conn, v, err
	}
	a.Private = true
	v2 := p.verdict(ctx, b, op, a)
	if v2.Action != "allow" || !v2.AllowPrivate {
		return nil, v2, fmt.Errorf("%w (private)", err)
	}
	dctx, cancel = context.WithTimeout(ctx, p.o.Limits.Dial)
	defer cancel()
	conn, err = p.guard(a.Port, true).DialContext(dctx, "tcp", addr)
	return conn, v2, err
}
