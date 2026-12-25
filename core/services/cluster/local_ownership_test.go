package cluster_test

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/cluster"
)

// The record of a single frontend must keep the contract of the table, so that
// the tunnel registry and the health monitor cannot tell the two apart.
var _ = Describe("LocalOwnership", func() {
	var (
		ctx context.Context
		own *cluster.LocalOwnership
		now time.Time
	)

	BeforeEach(func() {
		ctx = context.Background()
		own = cluster.NewLocalOwnership()
		now = time.Now()
		own.SetNow(func() time.Time { return now })
	})

	It("has no owner and an unknown presence for a node that never connected", func() {
		_, _, err := own.Owner(ctx, "n1")
		Expect(errors.Is(err, cluster.ErrNoConnection)).To(BeTrue(), "got %v", err)
		p, err := own.Presence(ctx, "n1", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(p).To(Equal(cluster.PresenceUnknown))
	})

	It("names the owner of a claim and reports the node connected", func() {
		epoch, err := own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		owner, got, err := own.Owner(ctx, "n1")
		Expect(err).ToNot(HaveOccurred())
		Expect(owner).To(Equal("me"))
		Expect(got).To(Equal(epoch))
		p, err := own.Presence(ctx, "n1", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(p).To(Equal(cluster.PresenceConnected))
	})

	It("refuses a claim with no owner", func() {
		_, err := own.Claim(ctx, "n1", "")
		Expect(err).To(HaveOccurred())
	})

	It("never issues an epoch twice, also from many goroutines", func() {
		var (
			mu   sync.Mutex
			seen = map[int64]bool{}
			wg   sync.WaitGroup
		)
		for i := range 50 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				node := "n" + string(rune('a'+i%5))
				epoch, err := own.Claim(ctx, node, "me")
				Expect(err).ToNot(HaveOccurred())
				mu.Lock()
				defer mu.Unlock()
				Expect(seen[epoch]).To(BeFalse(), "epoch %d was issued twice", epoch)
				seen[epoch] = true
			}()
		}
		wg.Wait()
		Expect(seen).To(HaveLen(50))
	})

	It("does not let the release of an old claim clear the claim that replaced it", func() {
		old, err := own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		fresh, err := own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(fresh).ToNot(Equal(old))

		err = own.Release(ctx, "n1", "me", old)
		Expect(errors.Is(err, cluster.ErrNoConnection)).To(BeTrue(), "got %v", err)
		owner, epoch, err := own.Owner(ctx, "n1")
		Expect(err).ToNot(HaveOccurred())
		Expect(owner).To(Equal("me"))
		Expect(epoch).To(Equal(fresh))
	})

	It("does not release the claim of another owner, nor a claim twice", func() {
		epoch, err := own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(errors.Is(own.Release(ctx, "n1", "other", epoch), cluster.ErrNoConnection)).To(BeTrue())
		Expect(own.Release(ctx, "n1", "me", epoch)).To(Succeed())
		Expect(errors.Is(own.Release(ctx, "n1", "me", epoch), cluster.ErrNoConnection)).To(BeTrue())
		Expect(errors.Is(own.Release(ctx, "n1", "", epoch), cluster.ErrNoConnection)).To(BeTrue(),
			"a release that names no owner must not stamp a new departure over the old one")
	})

	It("reports a departure as reconnecting inside the grace and gone after it", func() {
		epoch, err := own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(own.Release(ctx, "n1", "me", epoch)).To(Succeed())

		_, _, err = own.Owner(ctx, "n1")
		Expect(errors.Is(err, cluster.ErrNoConnection)).To(BeTrue())
		p, _ := own.Presence(ctx, "n1", time.Minute)
		Expect(p).To(Equal(cluster.PresenceReconnecting))

		now = now.Add(61 * time.Second)
		p, _ = own.Presence(ctx, "n1", time.Minute)
		Expect(p).To(Equal(cluster.PresenceGone))

		_, err = own.Claim(ctx, "n1", "me")
		Expect(err).ToNot(HaveOccurred())
		p, _ = own.Presence(ctx, "n1", time.Minute)
		Expect(p).To(Equal(cluster.PresenceConnected), "a new claim clears the departure")
	})

	It("lists the held nodes among the ones asked for", func() {
		_, err := own.Claim(ctx, "a", "me")
		Expect(err).ToNot(HaveOccurred())
		_, err = own.Claim(ctx, "b", "other")
		Expect(err).ToNot(HaveOccurred())
		gone, err := own.Claim(ctx, "c", "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(own.Release(ctx, "c", "me", gone)).To(Succeed())

		held, mine, err := own.ConnectedAmong(ctx, []string{"a", "b", "c", "never"}, "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(held).To(ConsistOf("a", "b"))
		Expect(mine).To(ConsistOf("a"))
	})

	It("forgets old departures and never a held claim", func() {
		_, err := own.Claim(ctx, "held", "me")
		Expect(err).ToNot(HaveOccurred())
		epoch, err := own.Claim(ctx, "left", "me")
		Expect(err).ToNot(HaveOccurred())
		Expect(own.Release(ctx, "left", "me", epoch)).To(Succeed())

		now = now.Add(time.Hour)
		n, err := own.PurgeDepartedBefore(ctx, 10*time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeEquivalentTo(1))
		p, _ := own.Presence(ctx, "left", time.Minute)
		Expect(p).To(Equal(cluster.PresenceUnknown))
		p, _ = own.Presence(ctx, "held", time.Minute)
		Expect(p).To(Equal(cluster.PresenceConnected))
	})
})
