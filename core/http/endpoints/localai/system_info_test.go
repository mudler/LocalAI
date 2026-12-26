// SPDX-License-Identifier: MIT
package localai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	process "github.com/mudler/go-processmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SystemInformations memory", func() {
	It("keeps model metadata and omits VRAM for remote or stopped backends", func() {
		path, err := os.MkdirTemp("", "system-info-")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, path)
		configFile := filepath.Join(path, "remote.yaml")
		Expect(os.WriteFile(configFile, []byte("name: remote\nbackend: llama-cpp\n"), 0600)).To(Succeed())
		cl := config.NewModelConfigLoader(path)
		Expect(cl.ReadModelConfig(configFile)).To(Succeed())
		ml := model.NewModelLoader(&system.SystemState{})
		store := model.NewInMemoryModelStore()
		store.Set("remote", model.NewModel("remote", "worker:50051", nil))
		store.Set("stopped", model.NewModel("stopped", "", &process.Process{}))
		ml.SetModelStore(store)
		app := echo.New()
		app.GET("/system", localai.SystemInformations(cl, ml, &config.ApplicationConfig{}, nil, nil))
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var response struct {
			Models []map[string]any `json:"loaded_models"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		for _, m := range response.Models {
			Expect(m["live"]).To(HaveKeyWithValue("window_seconds", 10.0))
			delete(m, "live")
		}
		Expect(response.Models).To(ConsistOf(
			map[string]any{"id": "remote", "backend": "llama-cpp"},
			map[string]any{"id": "stopped"},
		))
	})
})

var _ = Describe("SystemInformations distributed models", func() {
	newApp := func(remote localai.RemoteLoadedModelsFunc) *echo.Echo {
		path, err := os.MkdirTemp("", "system-info-")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, path)
		configFile := filepath.Join(path, "worker.yaml")
		Expect(os.WriteFile(configFile, []byte("name: worker-only\nbackend: llama-cpp\n"), 0600)).To(Succeed())
		cl := config.NewModelConfigLoader(path)
		Expect(cl.ReadModelConfig(configFile)).To(Succeed())
		ml := model.NewModelLoader(&system.SystemState{})
		store := model.NewInMemoryModelStore()
		store.Set("local", model.NewModel("local", "", &process.Process{}))
		ml.SetModelStore(store)
		app := echo.New()
		app.GET("/system", localai.SystemInformations(cl, ml, &config.ApplicationConfig{}, nil, remote))
		return app
	}
	loadedIDs := func(app *echo.Echo) []map[string]any {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var response struct {
			Models []map[string]any `json:"loaded_models"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		for _, m := range response.Models {
			if m["id"] == "local" {
				Expect(m["live"]).To(HaveKeyWithValue("window_seconds", 10.0))
				delete(m, "live")
			}
		}
		return response.Models
	}

	It("adds loaded worker models once, skipping other states and local duplicates", func() {
		app := newApp(func(context.Context) ([]nodes.NodeModel, error) {
			return []nodes.NodeModel{
				{ModelName: "worker-only", NodeID: "a", State: "loaded"},
				{ModelName: "worker-only", NodeID: "b", ReplicaIndex: 1, State: "loaded"},
				{ModelName: "local", NodeID: "a", State: "loaded"},
				{ModelName: "loading-model", NodeID: "a", State: "loading"},
				{ModelName: "no-config", NodeID: "a", State: "loaded"},
			}, nil
		})
		Expect(loadedIDs(app)).To(ConsistOf(
			map[string]any{"id": "local"},
			map[string]any{"id": "worker-only", "backend": "llama-cpp"},
			map[string]any{"id": "no-config"},
		))
	})

	It("counts each worker once for a model with multiple replicas", func() {
		now := time.Now().Truncate(time.Second)
		h := hosttelemetry.NewWithClock(func() time.Time { return now })
		h.StartLive("a", "m").Observe(100, false)
		h.StartLive("b", "m").Observe(200, false)
		now = now.Add(10 * time.Second)
		app := newApp(func(context.Context) ([]nodes.NodeModel, error) {
			return []nodes.NodeModel{
				{ModelName: "m", NodeID: "a", State: "loaded", Live: h.Live("a", "m")},
				{ModelName: "m", NodeID: "a", ReplicaIndex: 1, State: "loaded", Live: h.Live("a", "m")},
				{ModelName: "m", NodeID: "b", State: "loaded", Live: h.Live("b", "m")},
			}, nil
		})
		Expect(loadedIDs(app)).To(ContainElement(HaveKeyWithValue("live", And(
			HaveKeyWithValue("output_tps", 30.0), HaveKeyWithValue("per_stream_tps", 15.0), HaveKeyWithValue("generating", 2.0),
		))))
	})
	It("keeps the local list when the registry read fails", func() {
		app := newApp(func(context.Context) ([]nodes.NodeModel, error) {
			return nil, errors.New("registry down")
		})
		Expect(loadedIDs(app)).To(ConsistOf(map[string]any{"id": "local"}))
	})

	It("is unchanged when not distributed", func() {
		Expect(loadedIDs(newApp(nil))).To(ConsistOf(map[string]any{"id": "local"}))
	})
})

var _ = Describe("SystemInformations memory fit", func() {
	const report = `{"status":"adjusted","auto_layers":true,"gpu_layers":41,"total_layers":41,"expert_host_layers":10,"context_size":8192,"context_requested":8192,"devices":[{"name":"CUDA0","layers":41,"expert_host_layers":10}]}`

	fits := func(remote localai.RemoteLoadedModelsFunc, local *model.Model) map[string]map[string]any {
		path, err := os.MkdirTemp("", "system-info-")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, path)
		cl := config.NewModelConfigLoader(path)
		ml := model.NewModelLoader(&system.SystemState{})
		store := model.NewInMemoryModelStore()
		store.Set(local.ID, local)
		ml.SetModelStore(store)
		app := echo.New()
		app.GET("/system", localai.SystemInformations(cl, ml, &config.ApplicationConfig{}, nil, remote))
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var response struct {
			Models []map[string]any `json:"loaded_models"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		out := map[string]map[string]any{}
		for _, m := range response.Models {
			fit, _ := m["memory_fit"].(map[string]any)
			out[m["id"].(string)] = fit
		}
		return out
	}

	It("reports what the fit decided for a model loaded here", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetMemoryFit([]byte(report))
		got := fits(nil, local)
		Expect(got["local"]).To(HaveKeyWithValue("status", "adjusted"))
		Expect(got["local"]).To(HaveKeyWithValue("gpu_layers", BeNumerically("==", 41)))
		Expect(got["local"]).To(HaveKeyWithValue("expert_host_layers", BeNumerically("==", 10)))
		Expect(got["local"]["devices"]).To(HaveLen(1))
	})

	It("reads the report of a worker's replica from the registry", func() {
		local := model.NewModel("routed", "worker:50051", nil)
		got := fits(func(context.Context) ([]nodes.NodeModel, error) {
			return []nodes.NodeModel{
				{ModelName: "routed", NodeID: "a", State: "loaded", MemoryFit: []byte(report)},
				{ModelName: "worker-only", NodeID: "b", State: "loaded", MemoryFit: []byte(report)},
				{ModelName: "loading", NodeID: "b", State: "loading", MemoryFit: []byte(report)},
			}, nil
		}, local)
		Expect(got["routed"]).To(HaveKeyWithValue("status", "adjusted"))
		Expect(got["worker-only"]).To(HaveKeyWithValue("auto_layers", true))
		Expect(got).ToNot(HaveKey("loading"))
	})

	It("passes the fit_stream decision through", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetMemoryFit([]byte(`{"status":"adjusted","auto_layers":false,"gpu_layers":0,"total_layers":49,"expert_host_layers":0,"context_size":4096,"context_requested":4096,"fit_stream":"auto","moe_cache_mib":0,"moe_cache_auto":false,"load_mode":"mmap","repack":false,"no_host":true,"host_weights_mib":18000,"ram_avail_mib":10000,"streaming":true,"stream_reasons":["host memory needs 18000 MiB"]}`))
		got := fits(nil, local)["local"]
		Expect(got).To(HaveKeyWithValue("streaming", true))
		Expect(got).To(HaveKeyWithValue("repack", false))
		Expect(got).To(HaveKeyWithValue("no_host", true))
		Expect(got).To(HaveKeyWithValue("load_mode", "mmap"))
		Expect(got).To(HaveKeyWithValue("host_weights_mib", BeNumerically("==", 18000)))
		Expect(got).To(HaveKeyWithValue("ram_avail_mib", BeNumerically("==", 10000)))
		Expect(got["stream_reasons"]).To(HaveLen(1))
	})

	It("leaves the field out when there is no report or it does not decode", func() {
		local := model.NewModel("local", "", &process.Process{})
		Expect(fits(nil, local)["local"]).To(BeNil())
		local.SetMemoryFit([]byte(`{"not":"a report"}`))
		Expect(fits(nil, local)["local"]).To(BeNil())
	})
})

var _ = Describe("SystemInformations engine defaults", func() {
	const report = `{"devices":[{"name":"NVIDIA GB10","backend":"CUDA","memory":"shared","generation":"sm_121"}],"switches":[{"option":"localai_pdl_stage","state":"on","set_by":"default"},{"option":"localai_moe_group_small","state":"on","set_by":"default","detail":"q5_0,mxfp4"}]}`

	defaults := func(remote localai.RemoteLoadedModelsFunc, local *model.Model) map[string]map[string]any {
		path, err := os.MkdirTemp("", "system-info-")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, path)
		cl := config.NewModelConfigLoader(path)
		ml := model.NewModelLoader(&system.SystemState{})
		store := model.NewInMemoryModelStore()
		store.Set(local.ID, local)
		ml.SetModelStore(store)
		app := echo.New()
		app.GET("/system", localai.SystemInformations(cl, ml, &config.ApplicationConfig{}, nil, remote))
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var response struct {
			Models []map[string]any `json:"loaded_models"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		out := map[string]map[string]any{}
		for _, m := range response.Models {
			d, _ := m["engine_defaults"].(map[string]any)
			out[m["id"].(string)] = d
		}
		return out
	}

	It("reports the devices and the switches of a model loaded here", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetEngineDefaults([]byte(report))
		got := defaults(nil, local)["local"]
		Expect(got["devices"]).To(HaveLen(1))
		dev := got["devices"].([]any)[0].(map[string]any)
		Expect(dev).To(HaveKeyWithValue("memory", "shared"))
		Expect(dev).To(HaveKeyWithValue("generation", "sm_121"))
		sw := got["switches"].([]any)[1].(map[string]any)
		Expect(sw).To(HaveKeyWithValue("option", "localai_moe_group_small"))
		Expect(sw).To(HaveKeyWithValue("detail", "q5_0,mxfp4"))
		Expect(sw).To(HaveKeyWithValue("set_by", "default"))
	})

	It("carries the prompt cache size of the load", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetEngineDefaults([]byte(`{"devices":[],"switches":[],"prompt_cache":{"ram_mib":6912,"queue_mib":3456,"set_by":"auto"}}`))
		got := defaults(nil, local)["local"]
		pc, _ := got["prompt_cache"].(map[string]any)
		Expect(pc).To(HaveKeyWithValue("ram_mib", BeNumerically("==", 6912)))
		Expect(pc).To(HaveKeyWithValue("queue_mib", BeNumerically("==", 3456)))
		Expect(pc).To(HaveKeyWithValue("set_by", "auto"))

		local.SetEngineDefaults([]byte(report))
		Expect(defaults(nil, local)["local"]).ToNot(HaveKey("prompt_cache"))
	})

	It("carries the draft mode of a model with a drafter", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetEngineDefaults([]byte(`{"devices":[],"switches":[],"drafting":{"mode":"auto","set_by":"default","types":["draft-mtp"],"n_max":6,"n_max_set_by":"auto","p_min":0.75,"p_min_set_by":"auto","max_streams":1,"max_streams_set_by":"auto"}}`))
		got := defaults(nil, local)["local"]
		Expect(got["drafting"]).To(Equal(map[string]any{
			"mode": "auto", "set_by": "default", "types": []any{"draft-mtp"},
			"n_max": float64(6), "n_max_set_by": "auto", "p_min": 0.75, "p_min_set_by": "auto",
			"max_streams": float64(1), "max_streams_set_by": "auto",
		}))
	})

	It("leaves the draft mode out for a model without a drafter", func() {
		local := model.NewModel("local", "", &process.Process{})
		local.SetEngineDefaults([]byte(report))
		Expect(defaults(nil, local)["local"]).ToNot(HaveKey("drafting"))
	})

	It("reads the report of a worker's replica from the registry", func() {
		local := model.NewModel("routed", "worker:50051", nil)
		got := defaults(func(context.Context) ([]nodes.NodeModel, error) {
			return []nodes.NodeModel{
				{ModelName: "routed", NodeID: "a", State: "loaded", EngineDefaults: []byte(report)},
				{ModelName: "worker-only", NodeID: "b", State: "loaded", EngineDefaults: []byte(report)},
			}, nil
		}, local)
		Expect(got["routed"]["devices"]).To(HaveLen(1))
		Expect(got["worker-only"]["switches"]).To(HaveLen(2))
	})

	It("leaves the field out when there is no report or it does not decode", func() {
		local := model.NewModel("local", "", &process.Process{})
		Expect(defaults(nil, local)["local"]).To(BeNil())
		local.SetEngineDefaults([]byte(`not json`))
		Expect(defaults(nil, local)["local"]).To(BeNil())
	})
})
