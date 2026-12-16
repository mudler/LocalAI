// SPDX-License-Identifier: MIT
package brandlayer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var remotePNG = []byte("\x89PNG\r\n\x1a\nA")

// fakeOwner answers like the owner route: from one view, or with a canned
// body and error.
type fakeOwner struct {
	mu    sync.Mutex
	view  View
	has   bool
	body  []byte
	err   error
	calls []string
}

func (f *fakeOwner) fetch(_ context.Context, known string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, known)
	if f.err != nil {
		return nil, f.err
	}
	if f.body != nil {
		return f.body, nil
	}
	version := ViewVersion(f.view)
	if !f.has {
		version = ViewVersion(View{})
		no := false
		return json.Marshal(Wire{Version: version, Present: &no})
	}
	if known == version {
		return json.Marshal(Wire{Unchanged: true})
	}
	yes := true
	l := Layer{Name: f.view.InstanceName, Tagline: f.view.InstanceTagline, AccentLight: f.view.AccentLight, AccentDark: f.view.AccentDark}
	if len(f.view.Assets) > 0 {
		l.Assets = map[string]Asset{}
		for k, a := range f.view.Assets {
			l.Assets[k] = Asset{MediaType: a.ContentType, Data: a.Data}
		}
	}
	return json.Marshal(Wire{Version: version, Present: &yes, Layer: &l})
}

func (f *fakeOwner) set(fn func(*fakeOwner)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeOwner) knowns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func ownerView() View {
	return View{InstanceName: "Acme", InstanceTagline: "Hello", AccentLight: "#111111", AccentDark: "#222222",
		Assets: map[string]ViewAsset{"logo": {ContentType: "image/png", Data: remotePNG}}}
}

func wireOf(v View, mutate func(*Wire)) []byte {
	yes := true
	l := Layer{Name: v.InstanceName, Tagline: v.InstanceTagline, AccentLight: v.AccentLight, AccentDark: v.AccentDark}
	if len(v.Assets) > 0 {
		l.Assets = map[string]Asset{}
		for k, a := range v.Assets {
			l.Assets[k] = Asset{MediaType: a.ContentType, Data: a.Data}
		}
	}
	w := Wire{Version: ViewVersion(v), Present: &yes, Layer: &l}
	if mutate != nil {
		mutate(&w)
	}
	b, _ := json.Marshal(w)
	return b
}

var _ = Describe("Remote", func() {
	var (
		owner *fakeOwner
		r     *Remote
		ctx   = context.Background()
	)
	BeforeEach(func() {
		owner = &fakeOwner{view: ownerView(), has: true}
		r = NewRemote(owner.fetch)
	})

	It("shows nothing before the first answer", func() {
		_, ok := r.BrandingLayer()
		Expect(ok).To(BeFalse())
	})

	It("applies the first answer with recomputed asset versions", func() {
		Expect(r.Refresh(ctx)).To(Succeed())
		v, ok := r.BrandingLayer()
		Expect(ok).To(BeTrue())
		Expect(v.InstanceName).To(Equal("Acme"))
		Expect(v.Assets["logo"].Version).To(Equal(AssetVersion(remotePNG)))
		Expect(ViewVersion(v)).To(Equal(ViewVersion(ownerView())))
	})

	It("sends the owner's version as known and keeps the layer on unchanged", func() {
		Expect(r.Refresh(ctx)).To(Succeed())
		Expect(r.Refresh(ctx)).To(Succeed())
		Expect(owner.knowns()).To(Equal([]string{"", ViewVersion(ownerView())}))
		v, ok := r.BrandingLayer()
		Expect(ok).To(BeTrue())
		Expect(v.InstanceName).To(Equal("Acme"))
	})

	It("picks up a changed layer and clears on present false", func() {
		Expect(r.Refresh(ctx)).To(Succeed())
		owner.set(func(f *fakeOwner) { f.view.InstanceName = "Other" })
		Expect(r.Refresh(ctx)).To(Succeed())
		v, _ := r.BrandingLayer()
		Expect(v.InstanceName).To(Equal("Other"))
		owner.set(func(f *fakeOwner) { f.has = false })
		Expect(r.Refresh(ctx)).To(Succeed())
		_, ok := r.BrandingLayer()
		Expect(ok).To(BeFalse())
	})

	It("answers present false at once on the first ask", func() {
		owner.set(func(f *fakeOwner) { f.has = false })
		Expect(r.Refresh(ctx)).To(Succeed())
		Expect(r.answered()).To(BeTrue())
	})

	Describe("a failed answer keeps the last good layer", func() {
		BeforeEach(func() { Expect(r.Refresh(ctx)).To(Succeed()) })
		keeps := func() {
			v, ok := r.BrandingLayer()
			ExpectWithOffset(1, ok).To(BeTrue())
			ExpectWithOffset(1, v.InstanceName).To(Equal("Acme"))
			ExpectWithOffset(1, ViewVersion(v)).To(Equal(ViewVersion(ownerView())))
		}
		It("on an error", func() {
			owner.set(func(f *fakeOwner) { f.err = errors.New("unreachable") })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a 503", func() {
			owner.set(func(f *fakeOwner) { f.err = errUnavailableForTest })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a timeout", func() {
			defer func(d time.Duration) { remoteTimeout = d }(remoteTimeout)
			remoteTimeout = 20 * time.Millisecond
			slow := NewRemote(func(ctx context.Context, known string) ([]byte, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
			slow.adopt(ownerView(), ViewVersion(ownerView()))
			Expect(slow.Refresh(ctx)).To(HaveOccurred())
			v, ok := slow.BrandingLayer()
			Expect(ok).To(BeTrue())
			Expect(v.InstanceName).To(Equal("Acme"))
		})
		It("on a 404, and says the owner does not serve it", func() {
			owner.set(func(f *fakeOwner) { f.err = ErrNotServed })
			Expect(r.Refresh(ctx)).To(MatchError(ErrNotServed))
			keeps()
		})
		It("on a body that is not JSON", func() {
			owner.set(func(f *fakeOwner) { f.body = []byte("{not json") })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a truncated body", func() {
			full := wireOf(func() View { v := ownerView(); v.InstanceName = "Other"; return v }(), nil)
			owner.set(func(f *fakeOwner) { f.body = full[:len(full)/2] })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a body over the file bound", func() {
			big := append(wireOf(ownerView(), nil), make([]byte, MaxBody)...)
			owner.set(func(f *fakeOwner) { f.body = big })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a layer that fails Check", func() {
			v := ownerView()
			v.InstanceName = "Other"
			owner.set(func(f *fakeOwner) {
				f.body = wireOf(v, func(w *Wire) { w.Layer.AccentLight = "red" })
			})
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on an asset over the size limit", func() {
			v := ownerView()
			v.InstanceName = "Other"
			huge := append(append([]byte{}, remotePNG...), make([]byte, MaxAssetBytes)...)
			v.Assets = map[string]ViewAsset{"logo": {ContentType: "image/png", Data: huge}}
			owner.set(func(f *fakeOwner) { f.body = wireOf(v, nil) })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on an asset of a wrong media type", func() {
			v := ownerView()
			v.InstanceName = "Other"
			owner.set(func(f *fakeOwner) {
				f.body = wireOf(v, func(w *Wire) { w.Layer.Assets["logo"] = Asset{MediaType: "text/html", Data: []byte("<b>")} })
			})
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a body whose version differs from the recomputed one", func() {
			v := ownerView()
			v.InstanceName = "Other"
			owner.set(func(f *fakeOwner) {
				f.body = wireOf(v, func(w *Wire) { w.Version = "0123456789abcdef0123456789abcdef" })
			})
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a damaged asset byte under the right version", func() {
			v := ownerView()
			v.InstanceName = "Other"
			owner.set(func(f *fakeOwner) {
				f.body = wireOf(v, func(w *Wire) {
					a := w.Layer.Assets["logo"]
					a.Data = append(append([]byte{}, a.Data...), 'Z')
					w.Layer.Assets["logo"] = a
				})
			})
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a present answer with no layer", func() {
			owner.set(func(f *fakeOwner) { f.body = wireOf(ownerView(), func(w *Wire) { w.Layer = nil }) })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on a clear answer with a wrong version", func() {
			no := false
			b, _ := json.Marshal(Wire{Version: "bad", Present: &no})
			owner.set(func(f *fakeOwner) { f.body = b })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
		It("on an unchanged answer to a damaged exchange", func() {
			owner.set(func(f *fakeOwner) { f.body = []byte(`{}`) })
			Expect(r.Refresh(ctx)).To(HaveOccurred())
			keeps()
		})
	})

	It("never accepts a bad first answer", func() {
		owner.set(func(f *fakeOwner) { f.body = wireOf(ownerView(), func(w *Wire) { w.Layer.AccentDark = "x" }) })
		Expect(r.Refresh(ctx)).To(HaveOccurred())
		_, ok := r.BrandingLayer()
		Expect(ok).To(BeFalse())
		Expect(r.answered()).To(BeFalse())
	})

	It("gives two remotes with the same bytes the same asset URL", func() {
		a, b := NewRemote(owner.fetch), NewRemote(owner.fetch)
		Expect(a.Refresh(ctx)).To(Succeed())
		Expect(b.Refresh(ctx)).To(Succeed())
		va, _ := a.BrandingLayer()
		vb, _ := b.BrandingLayer()
		Expect(va.Assets["logo"].Version).To(Equal(vb.Assets["logo"].Version))
		Expect(va.Assets["logo"].Version).To(Equal(AssetVersion(remotePNG)))
	})

	It("writes no file", func() {
		dir := GinkgoT().TempDir()
		wd, _ := os.Getwd()
		Expect(os.Chdir(dir)).To(Succeed())
		defer func() { _ = os.Chdir(wd) }()
		Expect(r.Refresh(ctx)).To(Succeed())
		entries, _ := os.ReadDir(dir)
		Expect(entries).To(BeEmpty())
		_ = filepath.Join(dir)
	})

	Describe("the loop", func() {
		BeforeEach(func() {
			f, i, b, t := remoteFirstRetry, remoteInterval, remoteBackoff, remoteTimeout
			DeferCleanup(func() { remoteFirstRetry, remoteInterval, remoteBackoff, remoteTimeout = f, i, b, t })
			remoteFirstRetry, remoteInterval, remoteBackoff = 10*time.Millisecond, 40*time.Millisecond, 400*time.Millisecond
		})
		run := func() context.CancelFunc {
			c, cancel := context.WithCancel(ctx)
			go r.Run(c)
			return cancel
		}

		It("asks at once, retries fast until the first answer, then slowly", func() {
			owner.set(func(f *fakeOwner) { f.err = errors.New("down") })
			cancel := run()
			defer cancel()
			Eventually(func() int { return len(owner.knowns()) }, time.Second).Should(BeNumerically(">=", 3))
			owner.set(func(f *fakeOwner) { f.err = nil })
			Eventually(r.answered, time.Second).Should(BeTrue())
			n := len(owner.knowns())
			time.Sleep(25 * time.Millisecond) // between first retry and interval
			Expect(len(owner.knowns()) - n).To(BeNumerically("<=", 1))
			Eventually(func() int { return len(owner.knowns()) }, time.Second).Should(BeNumerically(">", n+1))
		})

		It("backs off on a 404", func() {
			owner.set(func(f *fakeOwner) { f.err = ErrNotServed })
			cancel := run()
			defer cancel()
			Eventually(func() int { return len(owner.knowns()) }, time.Second).Should(Equal(1))
			Consistently(func() int { return len(owner.knowns()) }, 200*time.Millisecond).Should(Equal(1))
		})

		It("stops with its context", func() {
			cancel := run()
			Eventually(r.answered, time.Second).Should(BeTrue())
			cancel()
			time.Sleep(60 * time.Millisecond)
			n := len(owner.knowns())
			time.Sleep(120 * time.Millisecond)
			Expect(len(owner.knowns())).To(Equal(n))
		})
	})
})

var errUnavailableForTest = errors.New("owner unavailable")
