package profiles_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestCloseStopsAPullAndRefusesNewWork(t *testing.T) {
	g := NewWithT(t)
	c := newCache()
	image := ref("base")
	c.gate[image] = make(chan struct{}) // never opened
	d := newDelivery(t, c, profiles.Images{profiles.Base: image}, func(o *profiles.Options) { o.WaitBudget = time.Hour })
	done := make(chan struct{})
	go func() { defer close(done); d.Prepare(context.Background(), profiles.Base) }()
	g.Eventually(func() int { c.mu.Lock(); defer c.mu.Unlock(); return c.pulls[image] }).Should(Equal(1))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.Expect(d.Close(ctx)).To(Succeed())
	g.Expect(done).To(BeClosed(), "the preparation had not ended when Close returned")

	d.Prepare(context.Background(), profiles.Base)
	_, err := d.Resolve(context.Background(), profiles.Base, false, profiles.Caps{})
	g.Expect(err).To(HaveOccurred())
	c.mu.Lock()
	defer c.mu.Unlock()
	g.Expect(c.pulls[image]).To(Equal(1), "a pull started after Close")
}

func TestCloseWaitsForASweepInTheBackground(t *testing.T) {
	g := NewWithT(t)
	c := newCache()
	d := newDelivery(t, c, profiles.Images{profiles.Base: ref("base")}, nil)
	def := contract.ImageProfile{ID: "tools", Title: "Tools", Image: ref("tools"), Tools: []string{"bash"}}
	d.Sync(context.Background(), &contract.CustomProfiles{Selected: &def, Live: []string{"tools"}})
	d.Prepare(context.Background(), "tools")

	c.forgetGate, c.forgetEntered = make(chan struct{}), make(chan struct{}, 1)
	d.SyncLater(context.Background(), &contract.CustomProfiles{}) // drops the profile
	g.Eventually(c.forgetEntered).Should(Receive())

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	g.Expect(d.Close(ctx)).To(MatchError(context.DeadlineExceeded))
	close(c.forgetGate)
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.Expect(d.Close(ctx)).To(Succeed())
	c.mu.Lock()
	defer c.mu.Unlock()
	g.Expect(c.forgot).NotTo(BeEmpty())
}
