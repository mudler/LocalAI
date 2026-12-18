package studio

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// The delegation page of an add-on and the host operations that read a
// delegation list the tools of each delegated agent, to say which of them
// changed. Building that list takes the work of a turn (see addonRunBuild),
// which is seconds on a busy instance, so a read that only lists names,
// hashes and flags keeps the answer for a short time.
//
// What is kept is the list of an agent, never a way to run a tool: a call of
// a tool (CallAddonTool) always builds its tools afresh, and the policy
// checks of every call run against the policy as it is then.
//
// A kept answer is used only when all of these hold:
//   - It is for the same owner, agent, delegation and agent revision. The
//     owner's right to the agent is read for each call, never kept.
//   - Nothing was invalidated since it was built: a save of the agent changes
//     its revision; a change of a project of the owner bumps the project
//     generation; InvalidateAddonRunTools bumps the generation of the cache.
//   - It is younger than addonRunViewTTL. The TTL is the bound for what the
//     host cannot see: an add-on installed, removed or granted something, an
//     MCP server or connector that changed its tools, or a change that another
//     frontend made. With several frontends, the worst case is one TTL of
//     staleness for those changes; a change of the agent itself shows at once
//     on every frontend, because the revision is read from the shared store.
//
// A read that must be exact, the one that stores the person's choice
// (AddonRunTools), never uses a kept answer and refreshes the kept one.
const addonRunViewTTL = 3 * time.Second

// addonRunViewMax bounds the kept answers; a full cache is emptied.
const addonRunViewMax = 512

type addonRunViewEntry struct {
	val      any
	gen, pgn uint64
	at       time.Time
}

// addonRunViews keeps the answers per instance by design: it is a cache and
// the agent, the add-ons and the policy are the record. The zero value is
// ready.
type addonRunViews struct {
	mu     sync.Mutex
	m      map[string]addonRunViewEntry
	gen    atomic.Uint64
	flight singleflight.Group
	// builds counts the builds that ran, for the specs.
	builds atomic.Int64
}

// InvalidateAddonRunTools drops every kept list of the tools of an agent run.
// Call it when something that the lists depend on changed through this
// process and the change should show at once.
func (s *Service) InvalidateAddonRunTools() {
	s.addonViews.gen.Add(1)
	s.addonViews.mu.Lock()
	clear(s.addonViews.m)
	s.addonViews.mu.Unlock()
}

func (s *Service) projectGeneration() uint64 {
	if s.d.Projects == nil {
		return 0
	}
	return s.d.Projects.Generation()
}

// addonRunViewKey is the key of a kept answer. The agent revision is part of
// it, so a saved agent never reads an answer built for its old self. The
// owner is checked by ownAgent before the key is made.
func addonRunViewKey(kind, owner, agentID, originID, revision string) string {
	return strings.Join([]string{kind, owner, agentID, originID, revision}, "\x00")
}

// addonRunView returns the answer for key from the cache, or builds it. The
// builds of one key at one time are one build. When fresh is set the cache is
// not read, only refreshed. The caller owns the value it gets: copy clones it.
func addonRunView[T any](ctx context.Context, s *Service, key string, fresh bool, build func(context.Context) (T, error), clone func(T) T) (T, error) {
	v := &s.addonViews
	gen, pgn := v.gen.Load(), s.projectGeneration()
	if !fresh {
		v.mu.Lock()
		e, ok := v.m[key]
		v.mu.Unlock()
		if ok && e.gen == gen && e.pgn == pgn && time.Since(e.at) < addonRunViewTTL {
			return clone(e.val.(T)), nil
		}
	}
	run := func() (any, error) {
		v.builds.Add(1)
		// The build is shared by the readers of the key: it must not end with
		// the request of the first one.
		out, err := build(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		v.mu.Lock()
		// An answer that an invalidation overtook is given to the caller who
		// asked, but not kept.
		if v.gen.Load() == gen && s.projectGeneration() == pgn {
			if v.m == nil || len(v.m) >= addonRunViewMax {
				v.m = map[string]addonRunViewEntry{}
			}
			v.m[key] = addonRunViewEntry{val: clone(out), gen: gen, pgn: pgn, at: time.Now()}
		}
		v.mu.Unlock()
		return out, nil
	}
	var zero T
	var res any
	var err error
	if fresh {
		// A fresh read does not wait for a build that began before it.
		res, err = run()
	} else {
		res, err, _ = v.flight.Do(key, run)
	}
	if err != nil {
		return zero, err
	}
	return clone(res.(T)), nil
}

func cloneChoices(c AddonRunChoices) AddonRunChoices {
	return AddonRunChoices{Tools: slices.Clone(c.Tools), Acts: slices.Clone(c.Acts)}
}

func cloneTools(t []session.Tool) []session.Tool { return slices.Clone(t) }

// AddonRunToolsRead is AddonRunTools for a read that may be a few seconds
// old: the delegation page and the host operations that list a delegation.
// It answers what AddonRunTools answered, built at most addonRunViewTTL ago.
func (s *Service) AddonRunToolsRead(ctx context.Context, owner, agentID string) (AddonRunChoices, error) {
	return s.addonRunChoicesKept(ctx, owner, agentID, false)
}

// AddonRunTools lists the tools a run of the owner's agent for an add-on can
// be given: the tools a turn of such a run builds, before the person's
// choice cuts them, with the act grants the agent holds. The person picks
// from this list; nothing else can be allowed. The list is built now; it also
// refreshes what AddonRunToolsRead keeps.
func (s *Service) AddonRunTools(ctx context.Context, owner, agentID string) (AddonRunChoices, error) {
	return s.addonRunChoicesKept(ctx, owner, agentID, true)
}

func (s *Service) addonRunChoicesKept(ctx context.Context, owner, agentID string, fresh bool) (AddonRunChoices, error) {
	if s.d.Agents == nil {
		return AddonRunChoices{}, ErrAgentsOff
	}
	// The owner's right to the agent is read for each call.
	ag, err := s.ownAgent(ctx, owner, agentID)
	if err != nil {
		return AddonRunChoices{}, err
	}
	key := addonRunViewKey("choices", owner, agentID, addonRunNoDelegation, AgentRevision(ag))
	return addonRunView(ctx, s, key, fresh, func(ctx context.Context) (AddonRunChoices, error) {
		return s.addonRunChoices(ctx, owner, agentID)
	}, cloneChoices)
}

// addonRunPreviewKept is addonRunPreview for the reads that only list: the
// tools, with no way to run them, for the delegation originID.
//
// The tools of a delegation carry what its act policy refuses (ActRefused), so
// the key holds the policy as it is now: a person who changed the policy gets
// another key, and so a list built for it, on the next read.
func (s *Service) addonRunPreviewKept(ctx context.Context, owner, agentID, originID string, pol AddonRunPolicy) ([]session.Tool, error) {
	if s.d.Agents == nil {
		return nil, ErrAgentsOff
	}
	ag, err := s.ownAgent(ctx, owner, agentID)
	if err != nil {
		return nil, err
	}
	key := addonRunViewKey("preview", owner, agentID, originID, AgentRevision(ag)+"\x00"+policyPrint(pol))
	return addonRunView(ctx, s, key, false, func(ctx context.Context) ([]session.Tool, error) {
		_, tools, err := s.addonRunPreview(ctx, owner, agentID, originID)
		return tools, err
	}, cloneTools)
}

// policyPrint is a string that differs when the policy differs.
func policyPrint(p AddonRunPolicy) string {
	acts := slices.Clone(p.Acts)
	slices.Sort(acts)
	var b strings.Builder
	b.WriteString(p.AddonID + "\x01" + p.AgentID + "\x01" + strings.Join(acts, ","))
	if p.Inherit {
		b.WriteString("\x01inherit")
	}
	b.WriteString("\x01")
	for _, e := range p.Excluded {
		b.WriteString("\x02" + e.Name + "\x03" + e.ID)
	}
	for _, t := range p.Tools {
		b.WriteString("\x01" + t.Name + "\x02" + t.Source + "\x02" + t.Hash)
	}
	return b.String()
}
