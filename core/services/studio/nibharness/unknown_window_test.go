package nibharness_test

import (
	"errors"
	"net/http"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

type recordingTransport struct {
	mu   sync.Mutex
	urls []string
}

func (t *recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.urls = append(t.urls, r.URL.String())
	return nil, errors.New("no network in this test")
}

var _ = Describe("a model of unknown window", func() {
	It("asks no endpoint about the model", func() {
		rt := &recordingTransport{}
		old := http.DefaultTransport
		http.DefaultTransport = rt
		DeferCleanup(func() { http.DefaultTransport = old })

		send(start(&recordingLLM{}, session.HarnessEnv{}), "hello")

		rt.mu.Lock()
		defer rt.mu.Unlock()
		Expect(rt.urls).To(BeEmpty())
	})
})
