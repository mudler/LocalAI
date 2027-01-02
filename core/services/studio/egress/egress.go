// Package egress is the network policy of the commands a chat runs in an
// add-on that declares a network capability. The environment has no network
// device; its only way out is a proxy that asks the host, and every connection
// the proxy is asked for is decided here: by the administrator's ceiling, the
// chat's preset, the rules the person stored for the chat and the answers to
// the cards that asked them. The package holds the policy and nothing that
// does I/O, so the same decision is made on every frontend.
package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/egresspolicy"
	"github.com/mudler/LocalAI/pkg/web/safehttp"
)

// Preset is how much of the network the commands of a chat may reach.
type Preset string

// The presets, from the narrowest.
const (
	PresetOff        Preset = "off"
	PresetRegistries Preset = "registries"
	PresetAll        Preset = "all"
)

// Rank orders the presets: off 0, registries 1, all 2. An unknown preset is off.
func (p Preset) Rank() int {
	switch p {
	case PresetRegistries:
		return 1
	case PresetAll:
		return 2
	}
	return 0
}

// Valid says whether p is one of the presets.
func (p Preset) Valid() bool { return p == PresetOff || p == PresetRegistries || p == PresetAll }

// Min returns the narrower of two presets. An unknown preset counts as off.
func Min(a, b Preset) Preset {
	if a.Rank() <= b.Rank() {
		return normal(a)
	}
	return normal(b)
}

func normal(p Preset) Preset {
	if !p.Valid() {
		return PresetOff
	}
	return p
}

// The kinds of a request.
const (
	KindConnect = "connect" // CONNECT host:port, a tunnel
	KindHTTP    = "http"    // an absolute-form plain HTTP request
)

// Request is one connection a command asked the proxy for.

type Request struct {
	ExactDestinations bool   // supplied by the host from the authenticated provider's network declaration
	AddonID           string // authenticated identity from the host, not the command provider selected in chat settings
	Host              string // canonical: lower case, no trailing dot, punycode
	Port              int
	Kind              string
	// TLS is true for a CONNECT to a TLS port; a plain HTTP request is not.
	TLS bool
	// Private is set when an earlier dial of this host found private answers:
	// the host can only be reached with the private switch and an
	// administrator's rule or card answer.
	Private bool
}

// Rule is a person's answer for one host and port, kept with the chat. An
// allow rule lets the host through; a deny rule blocks it without asking again.
type Rule struct {
	Host  string    `json:"host"`
	Port  int       `json:"port"`
	Allow bool      `json:"allow"`
	By    string    `json:"by,omitempty"`
	Admin bool      `json:"admin,omitempty"` // the person who stored it was an administrator
	At    time.Time `json:"at"`
	Card  string    `json:"card,omitempty"` // the card it answered, if any
	// DestinationDeny distinguishes an explicit provider-specific destination block from
	// legacy card rules, which the administrator's always-allowed list overrides.
	Provider        string `json:"provider,omitempty"`
	DestinationDeny bool   `json:"destination_deny,omitempty"`
}

// Grant is an "allow once": the host is allowed for the rest of one command
// (Op is the operation of that call). A late answer grants the next call of
// the chat: Op is empty until a call takes it, and it lapses at Expires.
type Grant struct {
	Host    string    `json:"host"`
	Port    int       `json:"port"`
	Op      string    `json:"op,omitempty"`
	Admin   bool      `json:"admin,omitempty"`
	Expires time.Time `json:"expires"`
}

// The states of a card.
const (
	CardPending = "pending"
	CardOnce    = "once"
	CardChat    = "chat"
	CardDenied  = "denied"
	CardExpired = "expired"
	// CardRefused: the ceiling was lowered under the host while the card waited.
	CardRefused = "refused"
)

// Card asks the person whether a command of the chat may reach one host.
type Card struct {
	ID      string `json:"id"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Kind    string `json:"kind"`
	State   string `json:"state"`
	Private bool   `json:"private,omitempty"` // only an administrator may allow it
	Op      string `json:"op,omitempty"`      // the call that asked
	// Turn is the turn that asked. A card waits only while that turn holds
	// the chat; one left by a frontend that died is not pending any more.
	Turn       string    `json:"turn,omitempty"`
	ToolSeq    int64     `json:"tool_seq,omitempty"`
	AskedAt    time.Time `json:"asked_at"`
	AnsweredAt time.Time `json:"answered_at,omitempty"`
	AnsweredBy string    `json:"answered_by,omitempty"`
}

// ChatState is what a chat keeps about its network: the preset, the rules,
// the cards and the "once" grants. It lives in the chat record.
type ChatState struct {
	Preset Preset `json:"preset,omitempty"` // empty: off
	// ExplicitOff distinguishes a user turning the network off from a legacy
	// default-off chat, where a connection can still ask for approval.
	ExplicitOff bool    `json:"explicit_off,omitempty"`
	Rules       []Rule  `json:"rules,omitempty"`
	Cards       []Card  `json:"cards,omitempty"`
	Once        []Grant `json:"once,omitempty"`
	// Profile is the sandbox profile the person picked for the chat. The state
	// is the one record of what a chat keeps about its commands: the network
	// and the environment they run in. Empty: the agent's or the default
	// profile.
	Profile string `json:"profile,omitempty"`
	// HostCommands is set when an administrator chose, for this chat only,
	// to run its commands on this machine instead of in the add-on that
	// isolates them. Unset: the isolating add-on serves, as for any chat.
	HostCommands bool `json:"host_commands,omitempty"`
}

// Limits of the state of one chat.
const (
	MaxRules        = 200
	MaxCards        = 50
	MaxPendingCards = 3
	MaxGrants       = 50
	// LateOnce is how long a late "allow once" waits for the next call.
	LateOnce = 10 * time.Minute
)

// Clone returns a deep copy of s.
func (s ChatState) Clone() ChatState {
	s.Rules = append([]Rule(nil), s.Rules...)
	s.Cards = append([]Card(nil), s.Cards...)
	s.Once = append([]Grant(nil), s.Once...)
	return s
}

// Empty says whether s holds nothing.
func (s ChatState) Empty() bool {
	return s.Preset == "" && s.Profile == "" && !s.HostCommands && len(s.Rules) == 0 && len(s.Cards) == 0 && len(s.Once) == 0
}

// Rule returns the ordinary rule of a host and port.
func (s ChatState) Rule(host string, port int) (Rule, bool) {
	for _, r := range s.Rules {
		if r.Host == host && r.Port == port && !r.DestinationDeny {
			return r, true
		}
	}
	return Rule{}, false
}

var ErrRulesFull = errors.New("chat network rules are full")

// PutRule replaces only a rule for the same endpoint and scope. A full chat
// must explicitly remove a rule: eviction could turn an old denial into access.
// A failed write leaves the rules unchanged.
func (s *ChatState) PutRule(r Rule) error {
	out := s.Rules[:0:0]
	for _, x := range s.Rules {
		if x.Host != r.Host || x.Port != r.Port || x.DestinationDeny != r.DestinationDeny || x.Provider != r.Provider {
			out = append(out, x)
		}
	}
	if len(out) >= MaxRules {
		return ErrRulesFull
	}
	s.Rules = append(out, r)
	return nil
}

// DeleteRule removes only the requested scope, even when both share an endpoint.
func (s *ChatState) DeleteRule(host string, port int, provider string) bool {
	out := s.Rules[:0:0]
	found := false
	for _, x := range s.Rules {
		if x.Host == host && x.Port == port && x.DestinationDeny == (provider != "") && x.Provider == provider {
			found = true
			continue
		}
		out = append(out, x)
	}
	s.Rules = out
	return found
}

// Card returns the card with an ID.
func (s ChatState) Card(id string) (Card, bool) {
	for _, c := range s.Cards {
		if c.ID == id {
			return c, true
		}
	}
	return Card{}, false
}

// PutCard stores c, replacing the card with the same ID. Past MaxCards the
// oldest answered cards are dropped; the audit keeps them.
func (s *ChatState) PutCard(c Card) {
	replaced := false
	for i := range s.Cards {
		if s.Cards[i].ID == c.ID {
			s.Cards[i] = c
			replaced = true
		}
	}
	if !replaced {
		s.Cards = append(s.Cards, c)
	}
	for len(s.Cards) > MaxCards {
		drop := -1
		for i, x := range s.Cards {
			if x.State != CardPending {
				drop = i
				break
			}
		}
		if drop < 0 {
			break
		}
		s.Cards = append(s.Cards[:drop], s.Cards[drop+1:]...)
	}
}

// Pending returns the cards that wait for an answer.
func (s ChatState) Pending() []Card {
	var out []Card
	for _, c := range s.Cards {
		if c.State == CardPending {
			out = append(out, c)
		}
	}
	return out
}

// Grants returns the "once" grants that apply to the call op at now: the ones
// of that call, and a late one no call took yet.
func (s ChatState) Grants(op string, now time.Time) []Grant {
	var out []Grant
	for _, g := range s.Once {
		if !now.Before(g.Expires) {
			continue
		}
		if g.Op == op || g.Op == "" {
			out = append(out, g)
		}
	}
	return out
}

// AddGrant stores g. Lapsed grants are dropped, and the oldest past MaxGrants.
func (s *ChatState) AddGrant(g Grant, now time.Time) {
	out := s.Once[:0:0]
	for _, x := range s.Once {
		if now.Before(x.Expires) {
			out = append(out, x)
		}
	}
	out = append(out, g)
	if n := len(out) - MaxGrants; n > 0 {
		out = out[n:]
	}
	s.Once = out
}

// Settings are the administrator's limits, from the runtime settings.
type Settings struct {
	// Ceiling is the widest preset any chat may use.
	Ceiling Preset
	// Default is the preset of a new chat, capped by the ceiling.
	Default Preset
	// AllowPrivate lets an administrator's rule or card answer reach private
	// addresses. A preset alone never does.
	AllowPrivate bool
	// Ports are the ports a command may reach. Empty: 80 and 443.
	Ports []int
	// ExtraRegistries are host names added to the registries list.
	ExtraRegistries []string
	// AllowedHosts are exact hosts or wildcard patterns an administrator allows: any
	// chat whose effective preset is registries or all may reach them, on any
	// request kind. They pass the same guard as everything else.
	AllowedHosts []AllowedHost
	// AllowedDestinations are exact DNS host and TCP port pairs, not ordinary allow rules.
	AllowedDestinations map[string][]AllowedHost
}

// AllowedHost shares the parser's canonical exact or wildcard representation.
type AllowedHost = egresspolicy.EgressAllowedHost

// AllowedHostList is the list as canonical entries, never nil.
func (s Settings) AllowedHostList() []string {
	out := make([]string, 0, len(s.AllowedHosts))
	for _, h := range s.AllowedHosts {
		out = append(out, h.String())
	}
	return out
}

// AllowsHost says whether the always-allowed list admits host on port. The
// ports setting still applies; Decide checks it first.
func (s Settings) AllowsHost(host string, port int) bool {
	for _, h := range s.AllowedHosts {
		if h.Matches(host, port) {
			return true
		}
	}
	return false
}

// PortAllowed says whether port is one of the settings' ports.
func (s Settings) PortAllowed(port int) bool {
	if port == 22 || port == 25 {
		return false
	}
	ports := s.Ports
	if len(ports) == 0 {
		ports = []int{80, 443}
	}
	return slices.Contains(ports, port)
}

// DefaultPreset is the preset of a new chat: the default, capped by the ceiling.
func (s Settings) DefaultPreset() Preset { return Min(normal(s.Default), s.Ceiling) }

// The actions of a verdict.
const (
	Allow = "allow"
	Block = "block"
	Ask   = "ask"
)

// The reasons of a verdict, and of the audit lines the proxy adds.
const (
	ReasonPreset             = "preset"
	ReasonRule               = "rule"
	ReasonAllowedDestination = "allowed_destination"
	ReasonAllowedHost        = "allowed_host" // on the administrator's always-allowed list
	ReasonOnce               = "once"
	ReasonCard               = "card" // ask: a card was shown
	ReasonDenied             = "denied"
	ReasonPort               = "port"
	ReasonCeiling            = "ceiling"
	ReasonOff                = "off"
	ReasonRegistriesTLS      = "registries-tls"
	ReasonUnattended         = "unattended"
	ReasonCardsFull          = "cards-full"
	ReasonNoAnswer           = "no-answer"
	ReasonPrivate            = "private"
	ReasonSelf               = "self"
	ReasonMetadata           = "metadata"
	ReasonResolve            = "resolve"
	ReasonSNI                = "sni"
	ReasonIdle               = "idle"
	ReasonHost               = "host"
	ReasonLimit              = "limit"
)

// Verdict is the decision about one request.
type Verdict struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
	// AllowPrivate says the dial may reach private addresses. It is true only
	// with the private switch on and an administrator's rule or answer.
	AllowPrivate bool `json:"allowPrivate,omitempty"`
}

// Chat is what Decide needs to know about the chat of a request.
type Chat struct {
	// Preset is the chat's preset (for a sub-agent its parent's, for an
	// unattended run its agent's).
	Preset      Preset
	ExplicitOff bool
	Rules       []Rule
	// Once holds the grants that apply to the call in progress.
	Once []Grant
	// Attended says a person watches the chat, so a card can ask them.
	Attended bool
	// Pending holds the cards that wait for an answer.
	Pending []Card
}

// PrivateLiteral says whether host is an IP literal outside the public
// internet. A name is not a literal: its addresses are checked when it is
// dialled.
func PrivateLiteral(host string) bool {
	a, err := netip.ParseAddr(host)
	return err == nil && !safehttp.Allowed(a, false)
}

// needs is the lowest ceiling that can admit a host: registries for a
// registry host on TLS, all for anything else.
func needs(r Request, reg *Registries, extra []string) Preset {
	if r.TLS && reg.Has(r.Host, extra) {
		return PresetRegistries
	}
	return PresetAll
}

// Decide decides one request. The first match wins: the port, explicit Off, a host on the
// administrator's always-allowed list (whatever the chat's preset, while the
// ceiling has the network on; a private address only for an IP address or range
// the list names, with the private switch on), a deny rule, the effective preset (the
// chat's preset under the ceiling), an allow rule or a "once" grant the
// ceiling still admits, then a card when one can ask, else a block.
func Decide(s Settings, c Chat, r Request, reg *Registries) Verdict {
	// Only the authenticated grantee may use the exact-pair exception. All
	// other requests still go through their independent ordinary port policy.
	destination := r.AddonID != "" && r.ExactDestinations && (r.Kind == KindHTTP || r.Kind == KindConnect) && slices.Contains(s.AllowedDestinations[r.AddonID], AllowedHost{Host: r.Host, Port: r.Port})
	ordinaryPort := s.PortAllowed(r.Port)
	if !destination && !ordinaryPort {
		return Verdict{Action: Block, Reason: ReasonPort}
	}
	if c.ExplicitOff {
		return Verdict{Action: Block, Reason: ReasonOff}
	}
	ceiling := normal(s.Ceiling)
	eff := Min(c.Preset, ceiling)
	private := r.Private || PrivateLiteral(r.Host)
	denied := false
	for _, rule := range c.Rules {
		if !rule.Allow && rule.Host == r.Host && rule.Port == r.Port {
			// Revoking an exact grant must not expose another path to this pair.
			if rule.DestinationDeny {
				if r.AddonID != "" && r.AddonID == rule.Provider {
					return Verdict{Action: Block, Reason: ReasonDenied}
				}
				continue // Only ordinary rules apply to other providers.
			}
			denied = true
		}
	}
	// The administrator's lists are decided in advance: a listed host is
	// allowed without a card, so that a chat nobody watches (a trigger, a
	// scheduled run, a connector) can use them. They hold even when the chat
	// has no preset of its own (a new chat starts on off and is not
	// "explicitly" off); only the person's explicit Off and a ceiling of off
	// stop them. They keep their historical precedence over card denials.
	if !destination && ceiling.Rank() >= PresetRegistries.Rank() {
		for _, h := range s.AllowedHosts {
			if !h.Matches(r.Host, r.Port) {
				continue
			}
			if private {
				// A private address is reached only by an IP address or a
				// range the administrator wrote, with the private switch on.
				// A name that turned out to be private is never reached this
				// way: the answers of a name can change, so it still needs an
				// administrator's rule or card answer. The dial still refuses
				// the metadata addresses and the server's own.
				if !r.Private && h.Literal() && s.AllowPrivate && ceiling == PresetAll {
					return Verdict{Action: Allow, Reason: ReasonAllowedHost, AllowPrivate: true}
				}
				continue
			}
			// Exact hosts retain their historical registries exception. A
			// wildcard or a range must not turn a registries ceiling into
			// public-all.
			if !(h.Pattern() || h.Range()) || ceiling.Rank() >= needs(r, reg, s.ExtraRegistries).Rank() {
				return Verdict{Action: Allow, Reason: ReasonAllowedHost}
			}
		}
	}
	if denied {
		return Verdict{Action: Block, Reason: ReasonDenied}
	}
	// An exact grant never authorizes a private dial. On an ordinary port
	// private access still requires its own independent authorization below.
	if destination {
		switch {
		case ceiling == PresetOff:
			return Verdict{Action: Block, Reason: ReasonCeiling}
		case private && !ordinaryPort:
			return Verdict{Action: Block, Reason: ReasonPrivate}
		case !private:
			return Verdict{Action: Allow, Reason: ReasonAllowedDestination}
		}
	}
	registry := reg.Has(r.Host, s.ExtraRegistries)
	if !private {
		if registry && eff.Rank() >= PresetRegistries.Rank() {
			if r.TLS {
				return Verdict{Action: Allow, Reason: ReasonPreset}
			}
			if eff != PresetAll {
				return Verdict{Action: Block, Reason: ReasonRegistriesTLS}
			}
		}
		if eff == PresetAll {
			return Verdict{Action: Allow, Reason: ReasonPreset}
		}
	}
	need := needs(r, reg, s.ExtraRegistries)
	if private {
		need = PresetAll
	}
	admits := ceiling.Rank() >= need.Rank() && (!private || s.AllowPrivate)
	for _, x := range c.Rules {
		if x.Host == r.Host && x.Port == r.Port && x.Allow && admits && (!private || x.Admin) {
			return Verdict{Action: Allow, Reason: ReasonRule, AllowPrivate: s.AllowPrivate && x.Admin}
		}
	}
	for _, g := range c.Once {
		if g.Host == r.Host && g.Port == r.Port && admits && (!private || g.Admin) {
			return Verdict{Action: Allow, Reason: ReasonOnce, AllowPrivate: s.AllowPrivate && g.Admin}
		}
	}
	if !admits {
		if ceiling == PresetOff || ceiling.Rank() < need.Rank() {
			return Verdict{Action: Block, Reason: ReasonCeiling}
		}
		return Verdict{Action: Block, Reason: ReasonPrivate}
	}
	if !c.Attended {
		return Verdict{Action: Block, Reason: ReasonUnattended}
	}
	if len(c.Pending) >= MaxPendingCards {
		return Verdict{Action: Block, Reason: ReasonCardsFull}
	}
	return Verdict{Action: Ask, Reason: ReasonCard}
}

// Admits says whether the ceiling of s still admits a card or a rule for r:
// the check a card answer makes again, since the ceiling may have changed
// while the card waited.
func Admits(s Settings, r Request, reg *Registries) bool {
	// A chat answer cannot grant a restricted port, even for a destination.
	if !s.PortAllowed(r.Port) {
		return false
	}
	private := r.Private || PrivateLiteral(r.Host)
	need := needs(r, reg, s.ExtraRegistries)
	if private {
		need = PresetAll
	}
	return normal(s.Ceiling).Rank() >= need.Rank() && (!private || s.AllowPrivate)
}

// Describe is the one line the model reads about the network of its commands.
// name is the title of the environment that runs them, from the add-on's
// declaration. asks says whether a blocked host can raise a card that a person
// answers: only in a chat a person watches, under a ceiling wider than the chat's
// preset. Without it the model is told to ask the user in its answer, since
// no card can appear.
func Describe(p Preset, reg *Registries, asks bool, name string) string {
	return DescribeFor(Settings{}, p, reg, asks, name, "")
}

// maxNamedDomains caps the administrator's domains that Describe names.
const maxNamedDomains = 20

// ExtraDomains are the domains the registries preset reaches beyond the
// built-in list: the administrator's extra registries, then the always-allowed
// hosts, as written (wildcards included), without repeats.
func (s Settings) ExtraDomains() []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range append(append([]string(nil), s.ExtraRegistries...), s.AllowedHostList()...) {
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// DescribeFor is Describe for the settings in force: under the registries
// preset it also names the administrator's extra registries and always-allowed
// hosts, which the chat reaches too.
func DescribeFor(s Settings, p Preset, reg *Registries, asks bool, name, provider string) string {
	tail := " A blocked host asks the user; do not try to get around the proxy."
	if !asks {
		tail = " A blocked host is refused, and nothing asks the user; say which host you need in your answer, and do not try to get around the proxy."
	}
	switch normal(p) {
	case PresetRegistries:
		extra := s.ExtraDomains()
		for _, dest := range s.AllowedDestinations[provider] {
			extra = append(extra, dest.String())
		}
		if len(extra) == 0 {
			return "Network for commands: package registries only (" + strings.Join(reg.Titles(), ", ") + ")." + tail
		}
		more := ""
		if len(extra) > maxNamedDomains {
			more = fmt.Sprintf(", and %d more", len(extra)-maxNamedDomains)
			extra = extra[:maxNamedDomains]
		}
		return "Network for commands: package registries (" + strings.Join(reg.Titles(), ", ") + ") and the domains an administrator added (" + strings.Join(extra, ", ") + more + ")." + tail
	case PresetAll:
		return "Network for commands: all public sites, through the proxy that " + name + " sets." + tail
	}
	return "Network for commands: off." + tail
}

// Listed returns what an administrator allows in advance to a chat that has no
// network preset of its own: the always-allowed hosts and the exact
// destinations of provider, as written. It is empty when the ceiling is off.
func (s Settings) Listed(provider string) []string {
	if normal(s.Ceiling) == PresetOff {
		return nil
	}
	out := s.AllowedHostList()
	for _, dest := range s.AllowedDestinations[provider] {
		out = append(out, dest.String())
	}
	return out
}

// DescribeListedOnly is Describe for a chat on the off preset that is not
// explicitly off (a new chat, an agent run): the commands reach the hosts the
// administrator allows in advance, and nothing else.
func DescribeListedOnly(listed []string, asks bool, name string) string {
	tail := " Any other host asks the user; do not try to get around the proxy."
	if !asks {
		tail = " Any other host is refused, and nothing asks the user; say which host you need in your answer, and do not try to get around the proxy."
	}
	more := ""
	if len(listed) > maxNamedDomains {
		more = fmt.Sprintf(", and %d more", len(listed)-maxNamedDomains)
		listed = listed[:maxNamedDomains]
	}
	return "Network for commands: off, except the hosts an administrator always allows (" + strings.Join(listed, ", ") + more + ") through the proxy that " + name + " sets." + tail
}

// DescribeLimit is the line of the turn's note when the server's own setting,
// not the chat, keeps the network narrower than the chat asked: the
// administrator's ceiling. Nobody can approve a host outside the limit, so
// the line says not to retry one; only an administrator can change it. asks
// and name are as for Describe, for the hosts inside the limit.
func DescribeLimit(eff, ceiling Preset, reg *Registries, asks bool, name string) string {
	return DescribeLimitFor(Settings{}, eff, ceiling, reg, asks, name, "")
}

// DescribeLimitFor is DescribeLimit for the settings in force, as DescribeFor
// is for Describe.
func DescribeLimitFor(s Settings, eff, ceiling Preset, reg *Registries, asks bool, name, provider string) string {
	const where = "An administrator can change it on the Settings tab of the add-on that runs the commands, on the Add-ons page."
	if normal(ceiling) == PresetOff {
		return "Network for commands: off. The server's setting for the " + name + " network does not allow any access, and no user approval changes that, so do not wait for one or retry a blocked request. " +
			"Tell the user the network is off by the server's setting. " + where
	}
	return DescribeFor(s, eff, reg, asks, name, provider) + " The server's setting for the " + name + " network limits it; a host outside the limit is blocked by that setting, not by a missing approval, so do not retry it. Tell the user. " + where
}

// Hint is the sentence after Describe in the turn's note: which tool to use
// for what. With the network off, curl and the installers cannot reach
// anything, so the sentence says that instead. web says whether the chat has
// web_fetch or web_search (the built-in ones or an add-on's): only then are
// they named.
func Hint(p Preset, web bool, name string) string {
	if normal(p) == PresetOff {
		return "curl, pip and git cannot reach anything now; ask the user to turn the network on if a task needs it."
	}
	if web {
		return "curl, pip and git work in " + name + " through the proxy. To read or search web pages use web_fetch or web_search; use curl for APIs, downloads and installs."
	}
	return "curl, pip and git work in " + name + " through the proxy."
}
