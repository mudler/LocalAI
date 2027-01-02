package mcpconns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/buildtrace"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/mcpapps"
	"github.com/mudler/LocalAI/pkg/stderrtail"
)

// AnonymousOwner is the owner of a server without accounts.
const AnonymousOwner = "anonymous"

// Prefix names a connector in the MCP list of a saved agent: "connector:<id>".
// A name without it is a server of the model.
const Prefix = "connector:"

// Defaults of Options.
const (
	DefaultIdleTimeout    = 10 * time.Minute
	DefaultConnectTimeout = 15 * time.Second
	DefaultCallTimeout    = 60 * time.Second
)

// Options configure a Service.
type Options struct {
	Store Store
	// Key returns the sealing key. The studio shares the key of its Telegram
	// connectors; a sealed value is tied to its connector and owner either way.
	Key func(ctx context.Context) ([]byte, error)
	// Permitted says whether the user may use MCP at all: the feature is on for
	// the user and the server has not turned MCP off. It is asked on every use.
	Permitted func(ctx context.Context, user string) bool
	// IsAdmin says whether the user is an administrator. Only an administrator
	// may use a local command. Nil: nobody is.
	IsAdmin func(ctx context.Context, user string) bool
	// AllowPrivate is the administrator's switch for addresses on private
	// networks. Nil: never allowed. It is read at each connection.
	AllowPrivate func() bool
	// DenyAddrs lists addresses a connector may not reach even when private
	// addresses are allowed, such as the server's own. Nil: none. Cloud
	// metadata addresses are always refused.
	DenyAddrs func() []netip.Prefix
	// Distributed refuses local commands: they would run on whichever frontend
	// serves the request.
	Distributed bool
	// StdioRefused says why the setting mcp_stdio forbids local commands now,
	// or nil. Nil function: the setting forbids nothing. It is read at each
	// save and each start, so a connector saved before the setting turned a
	// command off no longer starts.
	StdioRefused func() error
	// FileLimits are the limits of the files kept from one tool result. Nil:
	// the defaults. It is read at each call.
	FileLimits                               func() FileLimits
	Clock                                    func() time.Time
	IdleTimeout, ConnectTimeout, CallTimeout time.Duration
}

// Input is a connector as its owner writes it.
type Input struct {
	OAuth           *bool
	ClientID        string
	Scopes          string
	Name, Transport string
	URL             string
	Command         string
	Args            []string
	// Token, Headers and Env are write-only. Nil keeps what is stored; an empty
	// value clears it.
	Token   *string
	Headers *map[string]string
	Env     *map[string]string
	Enabled bool
	// AgentsOnly: see Connector.AgentsOnly. Like Enabled, an update replaces it.
	AgentsOnly bool
}

// Probe is the outcome of a connection test. Error is empty when it worked.
type Probe struct {
	Tools []string
	// Details holds the name and the description of each tool, in the order
	// of Tools, so a person can see what a tool does before switching it on.
	Details []ToolInfo
	Error   string
	// Output is what a local command wrote to its error stream before it
	// failed, with secrets removed. It is empty for a remote server and when
	// the command was silent. Error stays one sentence.
	Output string
}

// ToolInfo is a tool as a connection test lists it.
type ToolInfo struct {
	Name, Description string
}

// Tool is a tool of a connector, ready to run.
type Tool struct {
	ConnectorID, Connector string
	Name, Description      string
	Schema                 json.RawMessage
	// Meta is the _meta of the tool, where MCP Apps declare their view.
	Meta map[string]any
	// Run returns the text for the model. It never holds a blob of an embedded
	// resource; the text of a text resource is in it when the result has no
	// text of its own.
	Run func(ctx context.Context, args json.RawMessage) (string, error)
	// RunFiles runs the tool like Run, and also returns the resources that the
	// result embeds, as files.
	RunFiles func(ctx context.Context, args json.RawMessage) (out string, files []File, err error)
	// RunApp runs the tool like Run, and also returns the full result for an
	// app: the structured content that the model's text leaves out.
	RunApp func(ctx context.Context, args json.RawMessage) (mcpapps.CallResult, error)
}

type session struct {
	owner   string
	version int64
	conn    *conn
	last    time.Time
	// suspect is set when a request on the session failed. The next use
	// pings the session before it trusts it.
	suspect bool
	// private is true when the session was opened while the administrator
	// allowed private addresses. It must not outlive that permission.
	private bool
	// hidden are the values scrub removes from the server's answers.
	hidden []string
}

// appFilesNote tells the model that the files of a tool with an app view are
// not saved, so it does not look for them.
const appFilesNote = "The files were not saved: a tool with an app view does not save files."

// Service is the connectors of the users and the MCP sessions they open. The
// session cache lives in the memory of one frontend: in a cluster the records
// are shared in the database and each frontend opens its own sessions. A
// frontend notices an edit made on another by the record's update time.
type Service struct {
	o      Options
	mu     sync.Mutex // guards sess, failures and closed; never held across I/O
	closed bool       // Close has run: no session may be added
	// failures are the connectors that could not be reached, per instance.
	failures map[string]failure
	wmu      sync.Mutex // serialises writes, so the per-user limit holds
	// sealMu guards sealer. It is held while the key is read from the store,
	// so it is not mu: a slow key read must not block the sessions.
	sealMu sync.Mutex
	sealer *connectors.Sealer
	sess   map[string]*session
	stop   chan struct{}
	once   sync.Once
}

// New returns a Service.
func New(o Options) (*Service, error) {
	if o.Store == nil || o.Key == nil {
		return nil, errors.New("mcpconns: a store and a key are required")
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Permitted == nil {
		o.Permitted = func(context.Context, string) bool { return true }
	}
	if o.IsAdmin == nil {
		o.IsAdmin = func(context.Context, string) bool { return false }
	}
	if o.AllowPrivate == nil {
		o.AllowPrivate = func() bool { return false }
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = DefaultIdleTimeout
	}
	if o.ConnectTimeout <= 0 {
		o.ConnectTimeout = DefaultConnectTimeout
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = DefaultCallTimeout
	}
	s := &Service{o: o, sess: map[string]*session{}, stop: make(chan struct{})}
	s.startReaper()
	return s, nil
}

// Close ends every session and the reaper.
func (s *Service) Close() {
	s.once.Do(func() { close(s.stop) })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for id, se := range s.sess {
		se.conn.close()
		delete(s.sess, id)
	}
}

// Sessions is the number of open sessions.
func (s *Service) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sess)
}

// ReapIdle closes the sessions that nobody used for the idle timeout.
func (s *Service) ReapIdle() {
	cutoff := s.o.Clock().Add(-s.o.IdleTimeout)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, se := range s.sess {
		if se.last.Before(cutoff) {
			se.conn.close()
			delete(s.sess, id)
		}
	}
}

func (s *Service) startReaper() {
	go func() {
		t := time.NewTicker(max(s.o.IdleTimeout/2, time.Second))
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.ReapIdle()
			}
		}
	}()
}

func (s *Service) invalidate(id string) {
	s.mu.Lock()
	se := s.sess[id]
	delete(s.sess, id)
	s.mu.Unlock()
	if se != nil {
		se.conn.close()
	}
}

func owner(user string) string {
	if user == "" {
		return AnonymousOwner
	}
	return user
}

func aad(id, own string) string { return "mcpconn|" + id + "|" + own }

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Service) sealerFor(ctx context.Context) (*connectors.Sealer, error) {
	s.sealMu.Lock()
	defer s.sealMu.Unlock()
	if s.sealer != nil {
		return s.sealer, nil
	}
	key, err := s.o.Key(ctx)
	if err != nil {
		return nil, err
	}
	sl, err := connectors.NewSealer(key)
	if err != nil {
		return nil, err
	}
	s.sealer = sl
	return sl, nil
}

func (s *Service) seal(ctx context.Context, c Connector, sec Secrets) ([]byte, error) {
	if sec.OAuth == nil && sec.Token == "" && len(sec.Headers) == 0 && len(sec.Env) == 0 {
		return nil, nil
	}
	sl, err := s.sealerFor(ctx)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(sec)
	return sl.Seal(aad(c.ID, c.Owner), raw)
}

func (s *Service) open(ctx context.Context, c Connector) (Secrets, error) {
	var sec Secrets
	if len(c.Secrets) == 0 {
		return sec, nil
	}
	sl, err := s.sealerFor(ctx)
	if err != nil {
		return sec, err
	}
	raw, err := sl.Open(aad(c.ID, c.Owner), c.Secrets)
	if err != nil {
		return sec, errors.New("the saved secrets cannot be read: save the connector again with them")
	}
	if err := json.Unmarshal(raw, &sec); err != nil {
		return Secrets{}, err
	}
	if sec.OAuth != nil && sec.OAuth.Grant != nil {
		sec.Redact = append(sec.Redact, sec.OAuth.Grant.Access)
	}
	return sec, nil
}

func (s *Service) permit(ctx context.Context, user string) error {
	if !s.o.Permitted(ctx, user) {
		return fmt.Errorf("%w: MCP is not available to this account", ErrForbidden)
	}
	return nil
}

// stdioAllowed says why a local command may not run, or nil.
func (s *Service) stdioAllowed(ctx context.Context, user string) error {
	if s.o.StdioRefused != nil {
		if err := s.o.StdioRefused(); err != nil {
			return fmt.Errorf("%w: %v", ErrForbidden, err)
		}
	}
	if s.o.Distributed {
		return bad("a local command cannot run in distributed mode: it would run on whichever frontend answers. Use an http server")
	}
	if !s.o.IsAdmin(ctx, user) {
		return fmt.Errorf("%w: only an administrator can use a local command", ErrForbidden)
	}
	return nil
}

func (s *Service) public(ctx context.Context, c Connector) Connector {
	if c.OAuth {
		sec, _ := s.open(ctx, c)
		c.OAuthStatus = sec.OAuth.status()
	}
	c.Secrets = nil
	return c.clone()
}

func (s *Service) owned(ctx context.Context, user, id string) (Connector, error) {
	c, err := s.o.Store.Get(ctx, id)
	if err != nil || c.Owner != owner(user) {
		return Connector{}, ErrNotFound // another user's connector is a missing one
	}
	return c, nil
}

// apply builds the connector of an input over the stored one (zero for a new one).
func (s *Service) apply(ctx context.Context, user string, old Connector, in Input) (Connector, error) {
	c := old
	c.Name, c.Transport, c.Enabled, c.AgentsOnly = strings.TrimSpace(in.Name), in.Transport, in.Enabled, in.AgentsOnly
	c.URL, c.Command, c.Args = strings.TrimSpace(in.URL), strings.TrimSpace(in.Command), in.Args
	if err := Validate(c, s.o.AllowPrivate()); err != nil {
		return c, err
	}
	if c.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			return c, err
		}
	}
	sec := Secrets{}
	if len(old.Secrets) > 0 {
		var err error
		if sec, err = s.open(ctx, old); err != nil {
			sec = Secrets{} // unreadable: whatever is given now replaces it
			c.HasToken, c.HasHeaders, c.HasEnv = false, false, false
		}
	}
	if in.Token != nil {
		sec.Token = strings.TrimSpace(*in.Token)
	}
	if in.Headers != nil {
		sec.Headers = *in.Headers
	}
	if in.Env != nil {
		sec.Env = *in.Env
	}
	if c.Transport == TransportHTTP {
		sec.Env = nil
	} else {
		sec.Token, sec.Headers = "", nil
	}
	if err := configureOAuth(&c, old, in, &sec); err != nil {
		return c, err
	}
	if err := ValidateSecrets(sec); err != nil {
		return c, err
	}
	c.HasToken, c.HasHeaders, c.HasEnv = sec.Token != "", len(sec.Headers) > 0, len(sec.Env) > 0
	var err error
	c.Secrets, err = s.seal(ctx, c, sec)
	return c, err
}

// Create makes a connector of the user.
func (s *Service) Create(ctx context.Context, user string, in Input) (Connector, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, err
	}
	own := owner(user)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	mine, err := s.o.Store.List(ctx, own)
	if err != nil {
		return Connector{}, err
	}
	made := 0
	for _, c := range mine {
		if c.PluginInstallID == "" {
			made++ // a plugin's connectors do not count against the user's
		}
	}
	if made >= MaxPerUser {
		return Connector{}, bad("you can have at most %d connectors", MaxPerUser)
	}
	c, err := s.apply(ctx, user, Connector{ID: newID(), Owner: own}, in)
	if err != nil {
		return Connector{}, err
	}
	c.Created = s.o.Clock().UTC()
	c.Updated = c.Created
	if err := s.o.Store.Put(ctx, c); err != nil {
		return Connector{}, err
	}
	return s.public(ctx, c), nil
}

// Update replaces the connector's definition. The secrets that the input does
// not name are kept.
func (s *Service) Update(ctx context.Context, user, id string, in Input) (Connector, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	old, err := s.owned(ctx, user, id)
	if err != nil {
		return Connector{}, err
	}
	if old.PluginInstallID != "" {
		return Connector{}, ErrPluginOwned
	}
	c, err := s.apply(ctx, user, old, in)
	if err != nil {
		return Connector{}, err
	}
	c.Updated = s.o.Clock().UTC()
	if !c.Updated.After(old.Updated) {
		c.Updated = old.Updated.Add(time.Nanosecond)
	}
	if err := s.o.Store.Replace(ctx, old, c); err != nil {
		return Connector{}, err
	}
	s.invalidate(id)
	return s.public(ctx, c), nil
}

// SetEnabled switches a connector on or off.
func (s *Service) SetEnabled(ctx context.Context, user, id string, on bool) (Connector, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return Connector{}, err
	}
	if c.PluginInstallID != "" {
		return Connector{}, ErrPluginOwned
	}
	old := c
	if c.OAuth {
		sec, err := s.open(ctx, c)
		if err != nil || sec.OAuth == nil || (on && sec.OAuth.Grant == nil) {
			return Connector{}, bad("connect with OAuth before turning this server on")
		}
		sec.OAuth.Pending = nil
		sec.Redact = nil
		c.Secrets, err = s.seal(ctx, c, sec)
		if err != nil {
			return Connector{}, err
		}
	}
	c.Enabled = on
	if on {
		if err := Validate(c, s.o.AllowPrivate()); err != nil {
			return Connector{}, err
		}
		if c.Transport == TransportStdio {
			if err := s.stdioAllowed(ctx, user); err != nil {
				return Connector{}, err
			}
		}
	}
	c.Updated = s.o.Clock().UTC()
	if err := s.o.Store.Replace(ctx, old, c); err != nil {
		return Connector{}, err
	}
	s.invalidate(id)
	return s.public(ctx, c), nil
}

// Get returns a connector of the user without its secrets.
func (s *Service) Get(ctx context.Context, user, id string) (Connector, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, err
	}
	c, err := s.owned(ctx, user, id)
	return s.public(ctx, c), err
}

// List returns the user's connectors without their secrets.
func (s *Service) List(ctx context.Context, user string) ([]Connector, error) {
	if err := s.permit(ctx, user); err != nil {
		return nil, err
	}
	all, err := s.o.Store.List(ctx, owner(user))
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i] = s.public(ctx, all[i])
	}
	return all, nil
}

// Delete removes a connector of the user and closes its session. It works
// without the MCP feature, so a user can always clean up.
func (s *Service) Delete(ctx context.Context, user, id string) error {
	c, err := s.remove(ctx, user, id)
	if err != nil {
		return err
	}
	if c.OAuth {
		if sec, err := s.open(ctx, c); err == nil && sec.OAuth != nil {
			s.revoke(ctx, sec.OAuth.Grant)
		}
	}
	return nil
}

// Do not hold the writer lock while waiting for provider revocation.
func (s *Service) remove(ctx context.Context, user, id string) (Connector, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return Connector{}, err
	}
	if c.PluginInstallID != "" {
		return Connector{}, ErrPluginOwned
	}
	if err := s.o.Store.Delete(ctx, id); err != nil {
		return Connector{}, err
	}
	s.invalidate(id)
	return c, nil
}

// Test connects with the stored definition and lists the tool names. The
// session is not kept. It works for a connector that is switched off, so a
// person can check one before turning it on.
func (s *Service) Test(ctx context.Context, user, id string) (Probe, error) {
	if err := s.permit(ctx, user); err != nil {
		return Probe{}, err
	}
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return Probe{}, err
	}
	if c.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			return Probe{}, err
		}
	}
	sec, err := s.open(ctx, c)
	if err != nil {
		return Probe{Error: reason(err)}, nil
	}
	cn, err := s.openConn(ctx, c, sec)
	if err != nil {
		msg, out := stderrtail.Split(err)
		return Probe{Error: redact(reason(errors.New(msg)), c, sec), Output: redact(out, c, sec)}, nil
	}
	defer cn.close()
	sec.Redact = cn.secrets(sec.Redact)
	p := Probe{Tools: make([]string, 0, len(cn.tools)), Details: make([]ToolInfo, 0, len(cn.tools))}
	for _, t := range cn.tools {
		p.Tools = append(p.Tools, t.Name)
		p.Details = append(p.Details, ToolInfo{Name: t.Name, Description: scrub(t.Description, sec.Redact)})
	}
	return p, nil
}

// reason is the text of err for a person: the package's own marker is left out,
// as the routes leave it out of their errors.
func reason(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
}

// retryBackoff is how long a connector that failed n times in a row is not
// tried again, so that one that is down does not cost every turn its
// connection timeout. The first retry is at the next lookup. It is the rule of
// the sessions of a model's own MCP servers.
var retryBackoff = []time.Duration{0, 5 * time.Second, 15 * time.Second, 30 * time.Second, 60 * time.Second}

// failure is the last failed connection of a connector. It holds only for the
// record and the network policy it was made under: a change of either is
// tried at once.
type failure struct {
	version int64
	private bool
	count   int
	at      time.Time
	err     error
}

// failed and backingOff keep and read the failures. backingOff is called with
// s.mu held.
func (s *Service) failed(c Connector, version int64, err error) {
	private := s.o.AllowPrivate()
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.failures[c.ID]
	if f.version != version || f.private != private {
		f = failure{version: version, private: private}
	}
	f.count, f.at, f.err = f.count+1, s.o.Clock(), err
	if s.failures == nil {
		s.failures = map[string]failure{}
	}
	s.failures[c.ID] = f
}

func (s *Service) backingOff(c Connector, version int64) error {
	f, ok := s.failures[c.ID]
	if !ok || f.version != version || f.private != s.o.AllowPrivate() {
		return nil
	}
	if s.o.Clock().Sub(f.at) < retryBackoff[min(f.count-1, len(retryBackoff)-1)] {
		return f.err
	}
	return nil
}

// session returns the open session of a connector, opening one when there is
// none, when the record changed since it was opened, or when a suspect one
// does not answer a ping.
func (s *Service) session(ctx context.Context, c Connector) (*session, error) {
	version := c.Updated.UnixNano()
	s.mu.Lock()
	se := s.sess[c.ID]
	if se != nil && (se.owner != c.Owner || se.version != version || s.stale(se)) {
		delete(s.sess, c.ID)
		defer se.conn.close()
		se = nil
	}
	if se != nil {
		suspect := se.suspect
		se.last = s.o.Clock()
		s.mu.Unlock()
		if !suspect {
			return se, nil
		}
		alive, err := s.alive(ctx, c.ID, se)
		if err != nil {
			return nil, err
		}
		if alive {
			return se, nil
		}
		s.mu.Lock()
	}
	if err := s.backingOff(c, version); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	sec, err := s.open(ctx, c)
	if err != nil {
		return nil, err
	}
	cn, err := s.openConn(ctx, c, sec)
	if err != nil {
		err = errors.New(redact(err.Error(), c, sec))
		if ctx.Err() == nil { // a stopped caller says nothing about the server
			s.failed(c, version, err)
		}
		return nil, err
	}
	s.mu.Lock()
	delete(s.failures, c.ID)
	s.mu.Unlock()
	se = &session{owner: c.Owner, version: version, conn: cn, last: s.o.Clock(), private: s.o.AllowPrivate(), hidden: sec.Redact}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cn.close()
		return nil, ErrClosed
	}
	if other := s.sess[c.ID]; other != nil && other.version == version && other.owner == c.Owner {
		s.mu.Unlock()
		cn.close()
		return other, nil
	}
	s.sess[c.ID] = se
	s.mu.Unlock()
	return se, nil
}

// alive pings a suspect session and forgets it when it does not answer. The
// error is set only when ctx ended, which says nothing about the session.
func (s *Service) alive(ctx context.Context, id string, se *session) (bool, error) {
	pctx, cancel := context.WithTimeout(ctx, s.o.ConnectTimeout)
	defer cancel()
	// Ping can block past its context: the SDK then sends a cancellation
	// notice and waits for the server to take it.
	done := make(chan error, 1)
	go func() { done <- se.conn.cs.Ping(pctx, nil) }()
	var err error
	select {
	case err = <-done:
	case <-pctx.Done():
		err = pctx.Err()
	}
	if err != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		se.suspect = false
		return true, nil
	}
	xlog.Warn("mcpconns: a session does not answer, reconnecting", "connector", id, "error", redact(err.Error(), Connector{}, Secrets{Redact: se.conn.secrets(se.hidden)}))
	if s.sess[id] == se {
		delete(s.sess, id)
		// Close waits for the requests in flight, which may never end.
		go se.conn.close()
	}
	return false, nil
}

// suspect makes the next use of the session ping it. A failed request does
// not close the session: after a timeout or a cancellation it is usually
// healthy, and other turns share it.
func (s *Service) suspect(se *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se.suspect = true
}

// stale says that the administrator's policy no longer allows the session.
func (s *Service) stale(se *session) bool { return se.private && !s.o.AllowPrivate() }

// drop closes and forgets the session of a connector, if there is one.
func (s *Service) drop(id string) {
	s.mu.Lock()
	se := s.sess[id]
	delete(s.sess, id)
	s.mu.Unlock()
	if se != nil {
		se.conn.close()
	}
}

func label(c Connector, reason string) string {
	return "MCP connector " + c.Name + " (" + reason + ")"
}

// Resolve returns the tools of the user's connectors, and a phrase for each
// connector that could not be used, for a note to the model. With all, every
// enabled connector of the user that is not for agents only is used (the set of
// a chat with no agent); otherwise refs are connector IDs. A
// connector that is switched off, deleted, another user's or unreachable is a
// phrase, never an error: a turn must not fail because of it.
func (s *Service) Resolve(ctx context.Context, user string, refs []string, all bool) ([]Tool, []string) {
	own := owner(user)
	if err := s.permit(ctx, user); err != nil {
		if all {
			return nil, nil
		}
		out := make([]string, len(refs))
		for i, r := range refs {
			out[i] = "MCP connector " + r + " (not permitted)"
		}
		return nil, out
	}
	var list []Connector
	var missing []string
	if all {
		mine, err := s.o.Store.List(ctx, own)
		if err != nil {
			xlog.Warn("mcpconns: could not list connectors", "error", err)
			return nil, nil
		}
		for _, c := range mine {
			if c.Enabled && !c.AgentsOnly {
				list = append(list, c)
			}
		}
	} else {
		seen := map[string]bool{}
		for _, id := range refs {
			if seen[id] {
				continue
			}
			seen[id] = true
			c, err := s.o.Store.Get(ctx, id)
			switch {
			case err != nil || c.Owner != own:
				missing = append(missing, "MCP connector "+id+" (not found)")
			case !c.Enabled:
				missing = append(missing, label(c, "switched off"))
			default:
				list = append(list, c)
			}
		}
	}
	type outcome struct {
		tools   []Tool
		missing string
	}
	res := make([]outcome, len(list))
	var wg sync.WaitGroup
	for i, c := range list {
		wg.Go(func() {
			res[i].tools, res[i].missing = s.toolsOf(ctx, user, c)
		})
	}
	wg.Wait()
	var tools []Tool
	for _, r := range res {
		tools = append(tools, r.tools...)
		if r.missing != "" {
			missing = append(missing, r.missing)
		}
	}
	return tools, missing
}

func (s *Service) toolsOf(ctx context.Context, user string, c Connector) ([]Tool, string) {
	if c.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			s.drop(c.ID) // a command that is not allowed any more must not keep running
			return nil, label(c, "a local command is not allowed here")
		}
	}
	done := buildtrace.Start(ctx, "connector:"+c.ID)
	se, err := s.session(ctx, c)
	done()
	if err != nil {
		xlog.Warn("mcpconns: a connector could not be reached", "connector", c.ID, "error", err)
		return nil, label(c, "cannot be reached")
	}
	hidden := se.conn.secrets(se.hidden)
	tools := make([]Tool, 0, len(se.conn.tools))
	for _, t := range se.conn.tools {
		name := t.Name
		schema := json.RawMessage(`{"type":"object"}`)
		if t.InputSchema != nil {
			if raw, err := json.Marshal(t.InputSchema); err == nil {
				schema = raw
			}
		}
		if len(hidden) > 0 {
			schema = json.RawMessage(scrub(string(schema), hidden))
		}
		tools = append(tools, Tool{ConnectorID: c.ID, Connector: c.Name, Name: name, Description: scrub(t.Description, hidden), Schema: schema, Meta: t.Meta,
			Run: func(ctx context.Context, args json.RawMessage) (string, error) {
				out, _, _, err := s.call(ctx, user, c, name, args)
				return out, err
			},
			RunFiles: func(ctx context.Context, args json.RawMessage) (string, []File, error) {
				out, files, _, err := s.call(ctx, user, c, name, args)
				return out, files, err
			},
			RunApp: func(ctx context.Context, args json.RawMessage) (mcpapps.CallResult, error) {
				out, files, raw, err := s.call(ctx, user, c, name, args)
				if err == nil && len(files) > 0 {
					out = strings.TrimLeft(out+"\n"+appFilesNote, "\n")
				}
				return mcpapps.CallResult{Text: out, Result: raw}, err
			}})
	}
	return tools, ""
}

// current returns the session for a tool of c that was handed out earlier.
// The tool holds no session: a session can be replaced during a turn. The
// record and the permissions are read again, so that a replacement is never
// opened for a connector that may no longer be used.
func (s *Service) current(ctx context.Context, user string, c Connector) (*session, error) {
	if err := s.permit(ctx, user); err != nil {
		return nil, err
	}
	now, err := s.o.Store.Get(ctx, c.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("the connector %s could not be read: %w", c.Name, err)
	}
	if err != nil || now.Owner != c.Owner || !now.Enabled {
		s.drop(c.ID)
		return nil, fmt.Errorf("the connector %s was switched off or removed", c.Name)
	}
	if !now.Updated.Equal(c.Updated) {
		// The tool came from the old definition, maybe of another server.
		return nil, fmt.Errorf("the connector %s changed; its tools are renewed in the next turn", c.Name)
	}
	if now.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			s.drop(c.ID)
			return nil, err
		}
	}
	se, err := s.session(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("the connector %s cannot be reached: %w", c.Name, err)
	}
	return se, nil
}

// call runs a tool and returns the text for the model, the files the result
// embeds and the full result for an app. It never runs a failed call again: a
// tool can change state, and the server may have run it.
func (s *Service) call(ctx context.Context, user string, c Connector, name string, args json.RawMessage) (string, []File, json.RawMessage, error) {
	// A tool without parameters is called with an empty object, never null:
	// many MCP servers validate the arguments against an object schema and
	// reject null ("got null, want object"), and a model may send "", "null"
	// or nothing at all for such a tool.
	in := map[string]any{}
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &in); err != nil {
			return "", nil, nil, fmt.Errorf("the arguments of %s are not a JSON object", name)
		}
		if in == nil {
			in = map[string]any{}
		}
	}
	se, err := s.current(ctx, user, c)
	if err != nil {
		return "", nil, nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	res, err := se.conn.cs.CallTool(cctx, &mcp.CallToolParams{Name: name, Arguments: in})
	if err != nil {
		s.suspect(se)
		if cctx.Err() != nil {
			return "", nil, nil, fmt.Errorf("the tool %s of %s did not answer within %s", name, c.Name, s.o.CallTimeout)
		}
		sec, _ := s.open(ctx, c)
		sec.Redact = se.conn.secrets(sec.Redact)
		out := commandOutput(se.conn.tail, c, sec)
		if se.conn.tail != nil {
			xlog.Warn("A tool of an MCP connector failed", "connector", c.Name, "tool", name, "error", redact(err.Error(), c, sec), "command_output", out)
		}
		return "", nil, nil, stderrtail.Wrap(fmt.Errorf("the tool %s of %s failed: %s", name, c.Name, redact(err.Error(), c, sec)), out)
	}
	s.mu.Lock()
	se.last = s.o.Clock()
	s.mu.Unlock()
	var texts []string
	// other is the content that is neither text nor an embedded resource.
	var other []mcp.Content
	// resources is the text of the text resources.
	var resources []string
	embedded := false
	for _, ct := range res.Content {
		switch v := ct.(type) {
		case *mcp.TextContent:
			texts = append(texts, v.Text)
		case *mcp.EmbeddedResource:
			embedded = true
			if r := v.Resource; r != nil && r.Blob == nil && r.Text != "" {
				resources = append(resources, r.Text)
			}
		default:
			other = append(other, ct)
		}
	}
	hidden := se.conn.secrets(se.hidden)
	files, notes := resultFiles(res, hidden, s.fileLimits())
	var out string
	switch {
	case len(texts) == 1:
		out = texts[0]
	case len(texts) > 1:
		raw, _ := json.Marshal(texts)
		out = string(raw)
	case !embedded:
		raw, _ := json.Marshal(res.Content)
		out = string(raw)
	default:
		// The bytes of a resource must not reach the model as JSON.
		var lines []string
		if len(other) > 0 {
			raw, _ := json.Marshal(other)
			lines = append(lines, string(raw))
		}
		if len(files) > 0 {
			names := make([]string, len(files))
			for i, f := range files {
				names[i] = f.Name
			}
			lines = append(lines, "The tool returned files: "+strings.Join(names, ", "))
		}
		out = strings.Join(lines, "\n")
	}
	if len(notes) > 0 {
		out = strings.TrimPrefix(out+"\n"+strings.Join(notes, "\n"), "\n")
	}
	// A document that is only a resource must reach the model also when its
	// file is not saved, or the model has no tool to read it. It comes last, so
	// that a cut takes its end and not the lines above. It is scrubbed before
	// the cut, which could leave a part of a secret.
	if len(texts) == 0 && len(resources) > 0 {
		out = strings.TrimPrefix(out+"\n"+capText(scrub(strings.Join(resources, "\n"), hidden)), "\n")
	}
	if res.IsError {
		out = "tool error: " + out
	}
	full := mcpapps.FromCallResult(res)
	if len(hidden) > 0 && full != nil {
		full = json.RawMessage(scrub(string(full), hidden))
	}
	return scrub(out, hidden), files, full, nil
}

// ReadResource reads a ui:// resource of the user's own enabled connector.
// The caller decides whether a tool of the connector declared the resource.
// An error never holds a secret of the connector.
func (s *Service) ReadResource(ctx context.Context, user, id, uri string) (mcpapps.Resource, error) {
	if err := s.permit(ctx, user); err != nil {
		return mcpapps.Resource{}, err
	}
	if err := mcpapps.CheckURI(uri); err != nil {
		return mcpapps.Resource{}, bad("%s", err)
	}
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return mcpapps.Resource{}, err
	}
	if !c.Enabled {
		return mcpapps.Resource{}, fmt.Errorf("%w: the connector is switched off", ErrForbidden)
	}
	if c.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			return mcpapps.Resource{}, err
		}
	}
	se, err := s.session(ctx, c)
	if err != nil {
		return mcpapps.Resource{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	res, err := se.conn.cs.ReadResource(cctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		s.suspect(se)
		sec, _ := s.open(ctx, c)
		return mcpapps.Resource{}, fmt.Errorf("the connector could not read the resource: %s", redact(err.Error(), c, sec))
	}
	s.mu.Lock()
	se.last = s.o.Clock()
	s.mu.Unlock()
	out, err := mcpapps.FromReadResult(res, uri)
	out.HTML = scrub(out.HTML, se.conn.secrets(se.hidden))
	return out, err
}
