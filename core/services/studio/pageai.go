package studio

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// A page calls a saved agent or its chat through the host (the page SDK): the
// host sends one message to a chat of the person the call runs as and streams
// the answer back to the page. That chat has the origin page_sdk, which gets no
// tool at all (see pageSDKTurnTools): the message was written by the page's
// code, and for an author's agent by any viewer of the page.

// Errors of RunPageConversation.
var (
	// ErrPageRunBusy means the chat had a turn running already, started by
	// something other than this call (another frontend, or the person in the
	// chat itself), or the call waited PageRunWait for the turns before it,
	// or the viewer has a turn of this chat running or waiting already: the
	// message is taken back and the caller may try again.
	ErrPageRunBusy = errors.New("studio: the page's chat is busy; try again")
	// ErrPageRunLost means the answer could not be followed to its end.
	ErrPageRunLost = errors.New("studio: the answer of the page's chat was lost")
	// ErrPageRunTimeout means the turn ran longer than its limit; it was
	// stopped.
	ErrPageRunTimeout = errors.New("studio: the answer took too long and was stopped")
	// ErrPageRunBudget means the turn used more tokens than PageRun.Budget; it
	// was stopped.
	ErrPageRunBudget = errors.New("studio: the answer used the tokens that were left and was stopped")
)

const (
	// PageRunLimit bounds one call of a page to an agent or a chat that runs
	// as the viewer.
	PageRunLimit = 5 * time.Minute
	// AuthorPageRunLimit bounds one call to an agent that its author
	// published for a page: the turn runs on the author's account for
	// someone else, and holds the one chat that every viewer shares.
	AuthorPageRunLimit = 2 * time.Minute
	// PageRunWait is how long a call waits for the turns of the same chat
	// before it on this frontend before it gives up with ErrPageRunBusy.
	PageRunWait = time.Minute
)

// PageRun is one message of a page to a chat.
type PageRun struct {
	// User is who the chat belongs to and who the turn runs as.
	User string
	// Viewer is the person who opened the page. For an author's agent it is
	// not User: one viewer has at most one turn of the chat running or
	// waiting, so the viewers take turns on the shared chat.
	Viewer string
	// OriginID names the chat among the user's page chats: one per page,
	// kind and agent, so a page that calls two agents has two chats.
	OriginID string
	Title    string
	// AgentID is a saved agent of User, or empty for a chat with no agent. An
	// agent runs on its own model only: one without a model is ErrNoModel.
	AgentID string
	// Model is the model of a new chat with no agent; empty takes the model
	// of User's most recent chat.
	Model string
	Text  string
	// Limit bounds the turn; zero is PageRunLimit.
	Limit time.Duration
	// Budget, when positive, is the most tokens the turn may use: the turn is
	// stopped once its reported usage passes it.
	Budget int64
}

// PageRunEvent is a piece of the answer: a delta of its text, or the name of a
// tool that the turn started.
type PageRunEvent struct {
	Text string
	Tool string
}

// PageRunEnd is how a run ended. Tokens are the prompt and completion tokens
// of the turn's model requests. When the turn ended before its model reported
// its usage (an abort), the message and the text streamed so far are counted
// as an estimate.
type PageRunEnd struct {
	Tokens  int64
	Aborted bool
	// Failed is the reason of a turn that failed, empty otherwise.
	Failed string
}

// pageRuns serializes the runs of one page chat on this frontend: an author's
// published agent is one chat for every viewer, and a message sent during a
// running turn would join that turn and lose its own answer. Waiting calls are
// served in the order they came (a channel serves its blocked senders first in,
// first out), and a viewer holds at most one place in the line.
type pageRuns struct {
	mu     sync.Mutex
	slots  map[string]chan struct{}
	queued map[string]bool // chat key + viewer: a turn of that viewer runs or waits
}

func (r *pageRuns) slot(key string) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slots == nil {
		r.slots = map[string]chan struct{}{}
	}
	c, ok := r.slots[key]
	if !ok {
		c = make(chan struct{}, 1)
		r.slots[key] = c
	}
	return c
}

// enter takes the viewer's one place in the line of chat key; false when the
// viewer has one already.
func (r *pageRuns) enter(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued == nil {
		r.queued = map[string]bool{}
	}
	if r.queued[key] {
		return false
	}
	r.queued[key] = true
	return true
}

func (r *pageRuns) leave(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.queued, key)
}

// pageSDKNote tells the model of a page SDK chat why it has no tools.
const pageSDKNote = "This conversation comes from a page through the page SDK. You have no tools: answer in text only."

// pageSDKTurnTools are the tools of a turn of a page SDK chat: none. Only the
// instructions of the chat's agent go in the prompt; the persona, the notes
// and the skills of the account stay out, since the person writing may not be
// the account's owner.
func (s *Service) pageSDKTurnTools(ctx context.Context, rec session.ChatRecord) session.TurnTools {
	tt := session.TurnTools{Note: pageSDKNote}
	if sc := s.scopeOf(ctx, rec); sc != nil {
		tt.Prompt = sc.instructions
	}
	return tt
}

// RunPageConversation sends in.Text to the page chat of in.User, creating the
// chat on first use, and calls emit with each piece of the answer until the
// turn ends. A cancelled ctx stops the turn and ends with Aborted. It waits up
// to PageRunWait for an earlier run of the same chat on this frontend to end
// first. A page chat keeps what is said in it, so an incognito request is
// ErrIncognito.
func (s *Service) RunPageConversation(ctx context.Context, in PageRun, emit func(PageRunEvent)) (PageRunEnd, error) {
	if privacy.FromContext(ctx).Incognito() {
		return PageRunEnd{}, ErrIncognito
	}
	p := principal(in.User)
	chatKey := key(p, in.OriginID)
	line := chatKey + "\x00" + in.Viewer
	if !s.pageRuns.enter(line) {
		return PageRunEnd{}, ErrPageRunBusy
	}
	defer s.pageRuns.leave(line)
	slot := s.pageRuns.slot(chatKey)
	wait := time.NewTimer(PageRunWait)
	defer wait.Stop()
	select {
	case slot <- struct{}{}:
	case <-wait.C:
		return PageRunEnd{}, ErrPageRunBusy
	case <-ctx.Done():
		return PageRunEnd{Aborted: true}, nil
	}
	defer func() { <-slot }()

	rec, err := s.pageRunChat(ctx, in)
	if err != nil {
		return PageRunEnd{}, err
	}
	events, cancel, err := s.Events(ctx, in.User, rec.ID)
	if err != nil {
		return PageRunEnd{}, err
	}
	defer cancel()
	res, err := s.Send(ctx, in.User, rec.ID, in.Text)
	if err != nil {
		return PageRunEnd{}, err
	}
	if !res.Started {
		if res.PendingID != "" {
			_ = s.CancelPending(context.WithoutCancel(ctx), in.User, rec.ID, res.PendingID)
		}
		return PageRunEnd{}, ErrPageRunBusy
	}
	return s.followPageRun(ctx, in, rec.ID, events, emit)
}

// pageRunChat finds the page chat of the run, or creates it.
func (s *Service) pageRunChat(ctx context.Context, in PageRun) (session.ChatRecord, error) {
	found, err := s.ListChatsWhere(ctx, in.User, 1, func(r session.ChatRecord) bool {
		return r.Origin == session.OriginPageSDK && r.OriginID == in.OriginID
	})
	if err != nil {
		return session.ChatRecord{}, err
	}
	if len(found) > 0 {
		return found[0], nil
	}
	model := in.Model
	switch {
	case in.AgentID != "":
		// An agent runs on its own model, never on one the account happened
		// to use last: for an author's agent that would be a model the
		// author never published.
		ag, err := s.chatAgent(ctx, principal(in.User), in.AgentID)
		if err != nil {
			return session.ChatRecord{}, err
		}
		if model = ag.Model; model == "" {
			return session.ChatRecord{}, ErrNoModel
		}
	case model == "":
		recent, err := s.ListChatsWhere(ctx, in.User, 1, func(r session.ChatRecord) bool { return r.Model != "" })
		if err != nil {
			return session.ChatRecord{}, err
		}
		if len(recent) == 0 {
			return session.ChatRecord{}, ErrNoModel
		}
		model = recent[0].Model
	}
	return s.CreateAs(ctx, in.User, CreateInput{Title: in.Title, Model: model, AgentID: in.AgentID},
		Origin{Kind: session.OriginPageSDK, ID: in.OriginID})
}

// followPageRun reads the events of the turn that Send started: the first
// turn_start after the send is its start, and its turn_end is the end.
func (s *Service) followPageRun(ctx context.Context, in PageRun, chatID string, events <-chan session.Event, emit func(PageRunEvent)) (PageRunEnd, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = PageRunLimit
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	var end PageRunEnd
	started, reported := false, false
	// unreported counts the text of the model request that has not reported
	// its usage yet, so an abort still charges what was streamed.
	unreported := 0
	// settle adds the estimate of what no usage covers: the streamed text,
	// and the message when no request reported a prompt.
	settle := func() {
		end.Tokens += pages.EstimateTokens(unreported)
		if !reported {
			end.Tokens += pages.EstimateTokens(utf8.RuneCountInString(in.Text))
		}
	}
	stop := func() {
		_ = s.Stop(context.WithoutCancel(ctx), in.User, chatID)
		settle()
	}
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				stop()
				return end, ErrPageRunLost
			}
			switch ev.Kind {
			case session.KindTurnStart:
				started = true
			case session.KindText:
				if started && ev.Text != "" {
					unreported += utf8.RuneCountInString(ev.Text)
					emit(PageRunEvent{Text: ev.Text})
				}
			case session.KindToolStart:
				if started && ev.Tool != nil {
					emit(PageRunEvent{Tool: ev.Tool.Name})
				}
			case session.KindUsage:
				if started && ev.Usage != nil {
					end.Tokens += int64(ev.Usage.Used + ev.Usage.Completion)
					unreported, reported = 0, true
					if in.Budget > 0 && end.Tokens >= in.Budget {
						stop()
						return end, ErrPageRunBudget
					}
				}
			case session.KindError:
				if started && ev.Fatal {
					end.Failed = ev.Text
				}
			case session.KindTurnEnd:
				if started {
					settle()
					return end, nil
				}
			}
		case <-ctx.Done():
			stop()
			end.Aborted = true
			return end, nil
		case <-timer.C:
			stop()
			return end, ErrPageRunTimeout
		}
	}
}

// PageUsage returns the store of the budgets of author-mode page grants. It is
// never nil.
func (s *Service) PageUsage() pages.UsageStore { return s.d.PageUsage }

// LookupUser returns the active user with id. With auth off it returns nil and
// no error.
func (s *Service) LookupUser(ctx context.Context, id string) (*auth.User, error) {
	if s.d.Users == nil {
		return nil, nil
	}
	return s.d.Users(ctx, id)
}

// ModelRoundTrip sends req to the application's own router in this process as
// user, through the transport of the chats' model client: the route's whole
// chain (feature gate, model allowlist, quota, usage log) applies to user, and
// the route adds no server tool. A nil user sends it with no identity, which
// works when auth is off.
func (s *Service) ModelRoundTrip(req *http.Request, user *auth.User) (*http.Response, error) {
	ctx := auth.WithoutServerTools(req.Context())
	if user != nil {
		ctx = auth.WithInternalUser(ctx, user)
	}
	return s.d.Provider.Transport().RoundTrip(req.WithContext(ctx))
}
