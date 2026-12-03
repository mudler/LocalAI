// SPDX-License-Identifier: MIT
package hostops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeBranding struct {
	set     []brandlayer.Layer
	by      []string
	cleared []string
	err     error
	block   func()
	mu      sync.Mutex
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (f *fakeBranding) Set(addonID, key string, l brandlayer.Layer) error {
	if f.block != nil {
		f.block()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		f.by = append(f.by, addonID+" "+key)
		f.set = append(f.set, l)
	}
	return f.err
}

func (f *fakeBranding) Clear(addonID string) error {
	f.cleared = append(f.cleared, addonID)
	return f.err
}

var _ = Describe("Branding operations", func() {
	const addon = "fixture-distro"
	pngHeader := []byte("\x89PNG\r\n\x1a\n")

	var (
		f       *fixture
		store   *fakeBranding
		audited []string
		auditor error
		auth    scopedLive
	)
	BeforeEach(func() {
		store, audited, auditor = &fakeBranding{}, nil, nil
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterBranding(f.b, store, func(op, addonID, target, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" ["+target+"] "+outcome)
			return auditor
		})).To(Succeed())
		auth = scopedLive{
			liveAuthority: &liveAuthority{grants: map[string]Reason{OpBrandingSet: ReasonNone, OpBrandingClear: ReasonNone}},
			scope:         CredentialScope{Key: "k1"},
		}
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
	})
	call := func(op, args string) (int, string) {
		status, out := f.call("secret", "background", op, args)
		body, err := json.Marshal(out)
		Expect(err).NotTo(HaveOccurred())
		return status, string(body)
	}
	withLogo := func(data []byte) string {
		return `{"name":"Example Box","accentDark":"#4fd1b8","assets":{"logo":{"mediaType":"image/png","data":"` +
			base64.StdEncoding.EncodeToString(data) + `"}}}`
	}

	It("sets the layer for the package that calls and records it without values", func() {
		status, body := call(OpBrandingSet, withLogo(pngHeader))
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"present":true`))
		Expect(store.by).To(Equal([]string{addon + " k1"}))
		Expect(store.set[0].Name).To(Equal("Example Box"))
		Expect(store.set[0].Assets["logo"].Data).To(Equal(pngHeader))
		Expect(audited).To(Equal([]string{
			"branding.set " + addon + " [name accentDark logo] requested",
			"branding.set " + addon + " [name accentDark logo] done",
		}))
	})

	It("clears the layer", func() {
		status, body := call(OpBrandingClear, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"present":false`))
		Expect(store.cleared).To(Equal([]string{addon}))
		Expect(audited).To(HaveLen(2))
	})

	DescribeTable("refuses bad input without echoing it, and records nothing",
		func(args string) {
			status, body := call(OpBrandingSet, args)
			Expect(status).To(Equal(http.StatusBadRequest), body)
			Expect(body).NotTo(ContainSubstring("EVIL"))
			Expect(store.set).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		},
		Entry("nothing", `{}`),
		Entry("CSS as a colour", `{"accentLight":"#000000;}EVIL{"}`),
		Entry("an unknown field", `{"css":"EVIL"}`),
		Entry("an unknown asset", `{"assets":{"EVIL":{"mediaType":"image/png","data":""}}}`),
		Entry("a file name for an asset", `{"assets":{"logo":{"mediaType":"image/png","data":"","file":"EVIL"}}}`),
		Entry("HTML as an image", `{"assets":{"logo":{"mediaType":"image/png","data":"PGh0bWw+RVZJTDwvaHRtbD4="}}}`),
		Entry("data that is not base64", `{"assets":{"logo":{"mediaType":"image/png","data":"EVIL!!"}}}`),
	)

	It("refuses an image over the limit on its decoded bytes", func() {
		big := append(bytes.Clone(pngHeader), make([]byte, 5<<20)...)
		status, body := call(OpBrandingSet, withLogo(big))
		Expect(status).To(Equal(http.StatusBadRequest), body)
		Expect(body).To(ContainSubstring("larger than"))
		Expect(store.set).To(BeEmpty())
	})

	It("takes a request over the payload limit of other operations", func() {
		image := append(bytes.Clone(pngHeader), make([]byte, 2<<20)...)
		status, body := call(OpBrandingSet, withLogo(image))
		Expect(status).To(Equal(http.StatusOK), body)
		status, body = call(OpBrandingClear, `{"pad":"`+strings.Repeat("a", 2<<20)+`"}`)
		Expect(status).To(Equal(http.StatusRequestEntityTooLarge), body)
	})

	It("reads no large request of an add-on without the grant", func() {
		auth.set(OpBrandingSet, ReasonNotGranted)
		body := &countingReader{r: strings.NewReader(`{"operationId":"background","op":"branding.set","arguments":{"name":"` + strings.Repeat("a", 4<<20) + `"}}`)}
		req := httptest.NewRequest(http.MethodPost, "/host", body)
		req.Header.Set(contract.HostCredentialHeader, "secret")
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusRequestEntityTooLarge), rec.Body.String())
		Expect(body.n).To(BeNumerically("<=", contract.DefaultLimits().PayloadBytes+64<<10))
	})

	It("handles one large request at a time", func() {
		entered, release := make(chan struct{}, 2), make(chan struct{})
		store.block = func() { entered <- struct{}{}; <-release }
		image := append(bytes.Clone(pngHeader), make([]byte, 2<<20)...)
		done := make(chan int, 2)
		for range 2 {
			go func() {
				defer GinkgoRecover()
				status, _ := f.call("secret", "background", OpBrandingSet, withLogo(image))
				done <- status
			}()
		}
		Eventually(entered).Should(Receive())
		Consistently(entered, "200ms").ShouldNot(Receive())
		// A small request does not wait for the large one.
		status, body := call(OpBrandingClear, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		close(release)
		for range 2 {
			Eventually(done).Should(Receive(Equal(http.StatusOK)))
		}
	})

	It("records the refusal of a package with no identity", func() {
		auth.scope.Key = ""
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpBrandingSet, `{"name":"x"}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(audited).To(Equal([]string{
			"branding.set " + addon + " [name] requested",
			"branding.set " + addon + " [name] refused",
		}))
	})

	It("lets the SDK client send a large set and no other large call", func() {
		server := httptest.NewServer(f.h)
		DeferCleanup(server.Close)
		client := hostclient.New(protocol.Startup{HostEndpoint: server.URL, HostCredential: "secret", Limits: contract.DefaultLimits()})
		image := append(bytes.Clone(pngHeader), make([]byte, 2<<20)...)
		args := map[string]any{"assets": map[string]any{"logo": map[string]any{"mediaType": "image/png", "data": image}}}
		Expect(client.Do(context.Background(), "background", OpBrandingSet, args, nil)).To(Succeed())
		err := client.Do(context.Background(), "background", OpBrandingClear, args, nil)
		Expect(err).To(MatchError(ContainSubstring("too large")))
	})

	It("changes nothing for the candidate of an upgrade", func() {
		f.b.SetCandidate(func(string, uint64) (string, string, bool) { return "u1", "id", true })
		for op, args := range map[string]string{OpBrandingSet: `{"name":"x"}`, OpBrandingClear: `{}`} {
			status, body := call(op, args)
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring(`"code":"not_committed"`))
		}
		Expect(store.set).To(BeEmpty())
		Expect(store.cleared).To(BeEmpty())
	})

	It("refuses a package with no identity", func() {
		auth.scope.Key = ""
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpBrandingSet, `{"name":"x"}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(store.set).To(BeEmpty())
	})

	It("changes nothing that cannot be recorded", func() {
		auditor = errors.New("disk full")
		status, _ := call(OpBrandingSet, `{"name":"x"}`)
		Expect(status).NotTo(Equal(http.StatusOK))
		Expect(store.set).To(BeEmpty())
	})

	DescribeTable("answers and records how the store refused",
		func(err error, status int, text, outcome string) {
			store.err = err
			got, body := call(OpBrandingSet, `{"name":"x"}`)
			Expect(got).To(Equal(status), body)
			Expect(body).To(ContainSubstring(text))
			Expect(body).NotTo(ContainSubstring("/secret/path"))
			Expect(audited).To(ContainElement(HaveSuffix(outcome)))
		},
		Entry("another holder", brandlayer.ErrHeld, http.StatusConflict, "another add-on holds the branding", "refused"),
		Entry("no right any more", brandlayer.ErrForbidden, http.StatusForbidden, "not allowed", "refused"),
		Entry("a failed write", errors.New("write /secret/path"), http.StatusServiceUnavailable, "unavailable", "failed"),
	)

	It("answers unavailable where nothing keeps a layer", func() {
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterBranding(f.b, nil, nil)).To(Succeed())
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpBrandingSet, `{"name":"x"}`)
		Expect(status).To(Equal(http.StatusServiceUnavailable))
	})

	It("needs a person on an add-on page for a call with a request", func() {
		// Without the page mark the live call is refused, as for every
		// System operation.
		for _, s := range []string{OpBrandingSet, OpBrandingClear} {
			Expect(Privileged(s)).To(BeTrue())
			Expect(SupportedOperations()).To(ContainElement(s))
			Expect(f.b.specs[s].System).To(BeTrue())
			Expect(f.b.specs[s].Idempotent).To(BeFalse())
		}
	})
})
