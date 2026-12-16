package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
)

// The test request of a webhook: the owner asks the host to wait, sends one
// call from the sender, and picks fields from what arrived. The state is in
// the trigger's row, so the call may reach another frontend than the page.

// StartCapture makes the next call to the hook of the trigger a test request:
// it is kept and starts no run.
func (h *Triggers) StartCapture(ctx context.Context, user, id string) (triggers.Trigger, error) {
	return h.setCapture(ctx, user, id, &triggers.Capture{Until: h.o.Clock().Add(triggers.CaptureWindow).UTC()})
}

// StopCapture stops waiting and forgets a received test request.
func (h *Triggers) StopCapture(ctx context.Context, user, id string) error {
	_, err := h.setCapture(ctx, user, id, nil)
	return err
}

// Capture reads the test request of a trigger. One older than the window is
// forgotten.
func (h *Triggers) Capture(ctx context.Context, user, id string) (*triggers.Capture, error) {
	t, err := h.owned(ctx, user, id)
	if err != nil {
		return nil, err
	}
	if c := t.Capture; c != nil && !h.o.Clock().Before(c.Until) {
		return nil, h.StopCapture(ctx, user, id)
	}
	return t.Capture, nil
}

func (h *Triggers) setCapture(ctx context.Context, user, id string, c *triggers.Capture) (triggers.Trigger, error) {
	h.wmu.Lock()
	defer h.wmu.Unlock()
	t, err := h.owned(ctx, user, id)
	if err != nil {
		return t, err
	}
	if t.Kind != triggers.KindEvent || t.Watch != nil {
		return t, bad("only a webhook takes a test request")
	}
	t.Capture = c
	return t, h.o.Store.PutTrigger(ctx, t)
}

// TakeCapture keeps the call as the test request when the trigger waits for
// one, and says whether it did. A request that keeps no content is not kept.
func (h *Triggers) TakeCapture(ctx context.Context, id string, ev triggers.Event) (bool, error) {
	h.wmu.Lock()
	defer h.wmu.Unlock()
	t, err := h.o.Store.GetTrigger(ctx, id)
	now := h.o.Clock()
	if err != nil || !t.Capture.Waiting(now) || !privacy.Allows(ctx, privacy.StoreContent) {
		return false, err
	}
	c := *t.Capture
	c.At, c.Until = now.UTC(), now.Add(triggers.CaptureWindow).UTC()
	c.ContentType, c.Body = ev.ContentType, string(ev.Payload)
	t.Capture = &c
	return true, h.o.Store.PutTrigger(ctx, t)
}
