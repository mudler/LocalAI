// SPDX-License-Identifier: MIT

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	localhttp "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Live replication", func() {
	It("keeps the administration API open through an outage and publishes a restorable point before resuming", func() {
		dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		for _, name := range []string{"models", "backends", "data"} {
			Expect(os.Mkdir(filepath.Join(dir, name), 0700)).To(Succeed())
		}
		state, err := system.GetSystemState(system.WithModelPath(filepath.Join(dir, "models")), system.WithBackendPath(filepath.Join(dir, "backends")))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		DeferCleanup(func() { config.SetProxyKeyResolver(nil) })
		app, err := application.New(config.WithContext(ctx), config.WithSystemState(state),
			config.WithDataPath(filepath.Join(dir, "data")), config.DisableGalleryEndpoint, config.DisableCollections,
			config.DisableMCP, config.DisableMetricsEndpoint, config.WithDisableStats(true))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })

		store, err := replication.OpenStore(filepath.Join(dir, "receiver"), 7)
		Expect(err).NotTo(HaveOccurred())
		token := strings.Repeat("key", 16)
		file := filepath.Join(dir, "pair")
		Expect(os.WriteFile(file, []byte(token), 0600)).To(Succeed())
		peer := store.Handler(token)
		var available atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !available.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			peer.ServeHTTP(w, r)
		}))
		DeferCleanup(server.Close)
		stop, err := app.StartReplication(ctx, server.URL, file, "", "", false)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(stop)
		api, err := localhttp.API(app)
		Expect(err).NotTo(HaveOccurred())
		call := func(method, path string, body any) *httptest.ResponseRecorder {
			GinkgoHelper()
			b, err := json.Marshal(body)
			Expect(err).NotTo(HaveOccurred())
			r := httptest.NewRequest(method, path, bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Sec-Fetch-Mode", "cors")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			return w
		}
		const route = "/api/replication"
		get := func() replication.Status {
			GinkgoHelper()
			w := call("GET", route, nil)
			Expect(w.Code).To(Equal(200))
			var status replication.Status
			Expect(json.Unmarshal(w.Body.Bytes(), &status)).To(Succeed())
			return status
		}
		initial := get()
		Expect(initial.Configured).To(BeTrue())
		Expect(initial.Settings.Enabled).To(BeFalse())
		cfg := initial.Settings
		cfg.Enabled, cfg.ProtectWrites, cfg.GraceSeconds = true, true, 0
		for id, policy := range cfg.Policies {
			if id != "core.state" {
				policy.Required, policy.Mode = false, replication.Off
				cfg.Policies[id] = policy
			}
		}
		input := map[string]any{"settings": cfg, "revision": initial.Revision}
		Expect(os.WriteFile(filepath.Join(dir, "data", "test-record"), []byte("expected"), 0600)).To(Succeed())
		Expect(call("PUT", route, input).Code).To(Equal(200))
		Expect(get().WriteBlocked).To(BeTrue())
		Expect(call("PUT", route, input).Code).To(Equal(409))
		for _, req := range [][2]string{{"POST", "/v1/chat/completions"}, {"GET", "/api/chats/connectors/oauth/callback"}, {"GET", "/api/chats/mcp-connectors/oauth/callback"}} {
			w := call(req[0], req[1], nil)
			Expect(w.Code).To(Equal(503), req[1])
			Expect(w.Body.String()).To(ContainSubstring("replication_overdue"))
		}
		available.Store(true)
		Expect(call("POST", route+"/run", map[string]string{"action": "sync"}).Code).To(Equal(202))
		Eventually(func() bool { return get().WriteBlocked }, 15*time.Second, 50*time.Millisecond).Should(BeFalse())
		Expect(get().LastActivation).NotTo(BeZero())
		Expect(call("GET", route+"/history?dataset=core.state", nil).Code).To(Equal(200))
		out := filepath.Join(dir, "restored")
		Expect(store.Restore(ctx, out, nil)).To(Succeed())
		Expect(os.ReadFile(filepath.Join(out, "data", "test-record"))).To(Equal([]byte("expected")))
		Expect(filepath.Join(out, "data", "replication")).NotTo(BeADirectory())
	})
})
