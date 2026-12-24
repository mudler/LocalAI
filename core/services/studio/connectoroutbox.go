package studio

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The outbox is the one door for text that the host writes to a platform on
// its own, not as the answer to a message: the report of a trigger run and the
// text of a proposal. A platform limits how fast a bot may write, so a binding
// sends at most outboxPerMinute of these in a minute. A message over the limit
// waits in a queue, in order, and goes when the minute allows; it is not
// dropped.
const (
	outboxPerMinute = 20
	outboxMaxQueue  = 100
	outboxPollEvery = time.Second
)

// Errors of the outbox.
var (
	// ErrBindingOff means the binding is missing or off, so nothing is sent.
	ErrBindingOff = errors.New("studio: the connector binding is not on")
	// ErrOutboxFull means a binding has the most messages it may have waiting.
	ErrOutboxFull = errors.New("studio: too many connector messages are waiting to be sent")
)

// Post is one message the host writes to a chat of a binding.
type Post struct {
	Binding, Chat, Thread, Text string
	// check revalidates access to the original destination before delivery.
	check func(context.Context) bool
	// place marks a Chat that the owner granted to an add-on: it needs no
	// listing on the connection, and check decides alone.
	place bool
	// Actions are the buttons of the message. A kind that does not show
	// buttons gets Hint as one more line instead.
	Actions []contract.MessageAction
	Hint    string
	// OnFail is called, from another goroutine, when a message that waited in
	// the queue could not be sent. A message that goes at once reports its
	// error as the result of Connectors.Post.
	OnFail func(error)
	// Private is a message whose words must stay out of the logs. A platform
	// may quote the message in its refusal, so no error text of it is logged.
	Private bool
	// Sent is called with the platform's ID of a sent message, when it gives
	// one.
	Sent func(messageID string)
	// Delivered is called, from the goroutine that sent the message, after
	// each successful send, with "" when the platform gives no ID. It is the
	// only sign of success: Done also fires for a message that was dropped.
	// A post that waits when the process stops gets none.
	Delivered func(messageID string)
	// File, when set, makes the post a file and not a text: a staged copy to
	// send. A file never goes inside Connectors.Post.
	File *connectors.OutboundFile
	// Done, when set, is called once when the post is over: sent, failed,
	// refused or dropped. A post that waits when the process stops gets none.
	Done func()
}

func (p Post) done() {
	if p.Done != nil {
		p.Done()
	}
}

type outItem struct {
	token string
	// lead is shared by a message and the posts that go after it: set when
	// the message could not be sent. follows marks the posts after it.
	lead    *bool
	follows bool
	Post
}

type outbox struct {
	sent     []time.Time
	queue    []outItem
	draining bool
}

type outboxes struct {
	mu sync.Mutex
	by map[string]*outbox
}

func (o *outboxes) get(id string) *outbox {
	if o.by == nil {
		o.by = map[string]*outbox{}
	}
	q := o.by[id]
	if q == nil {
		q = &outbox{}
		o.by[id] = q
	}
	return q
}

// prune forgets the sends of more than a minute ago.
func (q *outbox) prune(now time.Time) {
	kept := q.sent[:0]
	for _, t := range q.sent {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	q.sent = kept
}

// Post sends text to a chat of a binding. It sends at once when the binding is
// under its limit and nothing waits, and otherwise queues the message and
// reports queued. The binding must be on. The posts of after wait in the
// queue behind p, in order, and are dropped when p cannot be sent; each counts
// against the limit as a message does.
func (c *Connectors) Post(ctx context.Context, p Post, after ...Post) (queued bool, err error) {
	refuse := func(err error) (bool, error) {
		p.done()
		for _, a := range after {
			a.done()
		}
		return false, err
	}
	b, err := c.o.Store.GetBinding(ctx, p.Binding)
	if err != nil || !b.Enabled {
		return refuse(ErrBindingOff)
	}
	token, err := c.openToken(ctx, b)
	if err != nil {
		return refuse(err)
	}
	lead := new(bool)
	items := []outItem{{token: token, lead: lead, Post: p}}
	for _, a := range after {
		if p.check != nil {
			a.check = p.check
		}
		items = append(items, outItem{token: token, lead: lead, follows: true, Post: a})
	}
	o := &c.outbox
	o.mu.Lock()
	q := o.get(b.ID)
	q.prune(c.o.Clock())
	if p.File == nil && len(q.queue) == 0 && len(q.sent) < outboxPerMinute {
		q.sent = append(q.sent, c.o.Clock())
		o.mu.Unlock()
		if p.check != nil && !p.check(ctx) {
			return refuse(ErrAddonPlaceChanged)
		}
		if err := c.sendPost(ctx, b, items[0]); err != nil {
			return refuse(err)
		}
		p.done()
		if len(after) > 0 {
			// The message is out, so its files wait whatever the queue holds.
			o.mu.Lock()
			c.enqueue(b, q, items[1:])
		}
		return false, nil
	}
	if len(q.queue)+len(items) > outboxMaxQueue {
		o.mu.Unlock()
		return refuse(ErrOutboxFull)
	}
	c.enqueue(b, q, items)
	return true, nil
}

// enqueue adds items to the queue of a binding and starts its drain. The
// caller holds the lock of the outbox, which enqueue releases.
func (c *Connectors) enqueue(b connectors.Binding, q *outbox, items []outItem) {
	o := &c.outbox
	q.queue = append(q.queue, items...)
	start := !q.draining
	q.draining = true
	o.mu.Unlock()
	if start && !c.spawn(func() { c.drain(b) }) {
		o.mu.Lock()
		q.draining = false
		o.mu.Unlock()
	}
}

func (c *Connectors) sendPost(ctx context.Context, b connectors.Binding, it outItem) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := contract.ConnectorRequest{Op: contract.ConnectorOpSend, Token: it.token, Chat: it.Chat, Thread: it.Thread, Text: it.Text}
	if len(it.Actions) > 0 {
		k := c.kindOf(ctx, b)
		req.Text, req.Actions = withActions(it.Text, it.Actions, it.Hint, k != nil && k.Actions)
	}
	req.Kind = b.Kind
	resp, err := c.o.Transport.Call(ctx, BindingConnectorScope(b), req)
	if err == nil && resp.Error != nil {
		err = resp.Error
	}
	if err == nil && it.Sent != nil && resp.MessageID != "" {
		it.Sent(resp.MessageID)
	}
	if err == nil && it.Delivered != nil {
		it.Delivered(resp.MessageID)
	}
	return err
}

// withActions gives the text and the buttons of a message: the buttons for a
// kind that shows them, when the contract takes them; otherwise the text with
// the hint that stands for them as one more line.
func withActions(text string, actions []contract.MessageAction, hint string, buttons bool) (string, []contract.MessageAction) {
	if buttons && contract.ValidMessageActions(actions) == nil {
		return text, actions
	}
	if hint != "" {
		text += "\n" + hint
	}
	return text, nil
}

// drain sends the queue of a binding as the limit allows, then stops.
func (c *Connectors) drain(b connectors.Binding) {
	o := &c.outbox
	poll := c.o.OutboxPoll
	if poll <= 0 {
		poll = outboxPollEvery
	}
	for {
		o.mu.Lock()
		q := o.get(b.ID)
		q.prune(c.o.Clock())
		if len(q.queue) == 0 {
			q.draining = false
			o.mu.Unlock()
			return
		}
		it := q.queue[0]
		// No file starts once the manager closes: Close waits for this.
		if (it.follows && *it.lead) || (it.File != nil && c.closed()) {
			q.queue = q.queue[1:]
			o.mu.Unlock()
			it.done()
			continue
		}
		if len(q.sent) >= outboxPerMinute {
			o.mu.Unlock()
			select {
			case <-c.done:
				c.giveUp(b.ID)
				return
			case <-time.After(poll):
			}
			continue
		}
		q.queue = q.queue[1:]
		q.sent = append(q.sent, c.o.Clock())
		o.mu.Unlock()
		if it.check != nil && !it.check(context.Background()) {
			if !it.follows {
				*it.lead = true
			}
			if it.OnFail != nil {
				it.OnFail(ErrAddonPlaceChanged)
			}
		} else if it.File != nil {
			c.sendQueuedFile(b, it)
		} else if err := c.sendPost(context.Background(), b, it); err != nil {
			if !it.follows {
				*it.lead = true
			}
			attrs := []any{"binding", b.ID}
			if !it.Private {
				attrs = append(attrs, "error", err)
			}
			c.log.Warn("studio: could not send a queued connector message", attrs...)
			if it.OnFail != nil {
				it.OnFail(err)
			}
		}
		it.done()
	}
}

// giveUp ends what waits for a binding when the manager closes.
func (c *Connectors) giveUp(bindingID string) {
	c.outbox.mu.Lock()
	q := c.outbox.get(bindingID)
	left := q.queue
	q.queue, q.draining = nil, false
	c.outbox.mu.Unlock()
	for _, it := range left {
		it.done()
	}
}

// Queued is how many messages of a binding wait for the limit.
func (c *Connectors) Queued(bindingID string) int {
	c.outbox.mu.Lock()
	defer c.outbox.mu.Unlock()
	return len(c.outbox.get(bindingID).queue)
}
