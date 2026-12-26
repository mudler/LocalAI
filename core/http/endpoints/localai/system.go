package localai

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/monitoring"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

// RemoteLoadedModelsFunc lists the models loaded on distributed workers. It is
// nil, or returns nil, when the instance is not distributed.
type RemoteLoadedModelsFunc func(ctx context.Context) ([]nodes.NodeModel, error)

// SystemInformations returns the system informations. In distributed mode the
// loaded models include those held by workers, so clients see a model as
// loaded even when no backend process runs on this host.
// @Summary Show the LocalAI instance information
// @Tags monitoring
// @Success 200 {object} schema.SystemInformationResponse "Response"
// @Router /system [get]
func SystemInformations(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, sampler *monitoring.LocalProcessSampler, remoteLoaded RemoteLoadedModelsFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		loadedModels := ml.ListLoadedModels()
		// A backend installed from the gallery can also be named in
		// EXTERNAL_GRPC_BACKENDS (e.g. to point it at a remote host); it is
		// still one backend.
		backendSet := map[string]struct{}{}
		for b := range appConfig.ExternalGRPCBackends {
			backendSet[b] = struct{}{}
		}
		for b := range ml.GetAllExternalBackends(nil) {
			backendSet[b] = struct{}{}
		}
		availableBackends := make([]string, 0, len(backendSet))
		for b := range backendSet {
			availableBackends = append(availableBackends, b)
		}
		slices.Sort(availableBackends)

		// In distributed mode the workers' registry rows carry the memory fit
		// of each replica; a model held here has it on the loaded instance.
		var remote []nodes.NodeModel
		if remoteLoaded != nil {
			var err error
			remote, err = remoteLoaded(c.Request().Context())
			if err != nil {
				xlog.Warn("Could not list models loaded on workers", "error", err)
			}
		}
		// The rate of a model on the workers is the sum over its replicas.
		remoteRate := map[string]float64{}
		for _, nm := range remote {
			if nm.State == "loaded" && nm.TokensPerSecond != nil {
				remoteRate[nm.ModelName] += *nm.TokensPerSecond
			}
		}
		// Replicas of a model on one worker share the same live counters.
		remoteLive := map[string]map[string]*hosttelemetry.LivePoint{}
		remoteFit := map[string][]byte{}
		remoteDefaults := map[string][]byte{}
		for _, nm := range remote {
			if nm.State != "loaded" {
				continue
			}
			if remoteLive[nm.ModelName] == nil {
				remoteLive[nm.ModelName] = map[string]*hosttelemetry.LivePoint{}
			}
			remoteLive[nm.ModelName][nm.NodeID] = nm.Live
			if _, ok := remoteFit[nm.ModelName]; !ok && len(nm.MemoryFit) > 0 {
				remoteFit[nm.ModelName] = nm.MemoryFit
			}
			if _, ok := remoteDefaults[nm.ModelName]; !ok && len(nm.EngineDefaults) > 0 {
				remoteDefaults[nm.ModelName] = nm.EngineDefaults
			}
		}

		sysmodels := []schema.SysInfoModel{}
		live := map[int32]struct{}{}
		for _, m := range loadedModels {
			entry := schema.SysInfoModel{ID: m.ID}
			entry.Live = hosttelemetry.Local().Live(hosttelemetry.LocalID, m.ID)
			if workers := hosttelemetry.SumLive(remoteLive[m.ID]); workers != nil {
				entry.Live = workers
			}
			entry.TokensPerSecond = hosttelemetry.Local().ModelTokensPerSecond(hosttelemetry.LocalID, m.ID)
			entry.TTFTP50Ms = hosttelemetry.Local().ModelTTFTP50Ms(hosttelemetry.LocalID, m.ID)
			if raw := m.MemoryFit(); len(raw) > 0 {
				entry.MemoryFit = parseMemoryFit(raw)
			} else if raw, ok := remoteFit[m.ID]; ok {
				entry.MemoryFit = parseMemoryFit(raw)
			}
			if raw := m.EngineDefaults(); len(raw) > 0 {
				entry.EngineDefaults = parseEngineDefaults(raw)
			} else if raw, ok := remoteDefaults[m.ID]; ok {
				entry.EngineDefaults = parseEngineDefaults(raw)
			}
			// The loader tracks only the ID. Which engine is serving a model is
			// the first thing an operator wants beside its name, and it is one
			// config lookup away.
			if cfg, ok := cl.GetModelConfig(m.ID); ok {
				entry.Backend = cfg.Backend
			}
			if pid, ok := localPID(m); ok && sampler != nil {
				live[pid] = struct{}{}
				if proc, err := sampler.Sample(pid); err == nil {
					entry.Process = proc
				}
			}
			if pid, ok := localPID(m); ok {
				if used, ok := xsysinfo.ProcessVRAM(int(pid)); ok {
					entry.SizeVRAM = &used
				}
			}
			sysmodels = append(sysmodels, entry)
		}
		if sampler != nil {
			sampler.Retain(live)
		}
		if remoteLoaded != nil {
			seen := make(map[string]struct{}, len(sysmodels))
			for _, m := range sysmodels {
				seen[m.ID] = struct{}{}
			}
			for _, nm := range remote {
				if nm.State != "loaded" {
					continue
				}
				if _, dup := seen[nm.ModelName]; dup {
					continue
				}
				seen[nm.ModelName] = struct{}{}
				entry := schema.SysInfoModel{ID: nm.ModelName, Live: hosttelemetry.SumLive(remoteLive[nm.ModelName])}
				if rate, ok := remoteRate[nm.ModelName]; ok {
					entry.TokensPerSecond = &rate
				}
				if raw, ok := remoteFit[nm.ModelName]; ok {
					entry.MemoryFit = parseMemoryFit(raw)
				}
				if raw, ok := remoteDefaults[nm.ModelName]; ok {
					entry.EngineDefaults = parseEngineDefaults(raw)
				}
				if cfg, ok := cl.GetModelConfig(nm.ModelName); ok {
					entry.Backend = cfg.Backend
				}
				sysmodels = append(sysmodels, entry)
			}
		}
		return c.JSON(200,
			schema.SystemInformationResponse{
				Backends: availableBackends,
				Models:   sysmodels,
			},
		)
	}
}

// localPID is the PID of the backend process this host started for m. A model
// served by a remote worker, or through an external gRPC address, has none.
func localPID(m *model.Model) (int32, bool) {
	p := m.Process()
	if p == nil {
		return 0, false
	}
	pid, err := strconv.ParseInt(p.CurrentPID(), 10, 32)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return int32(pid), true
}

// parseMemoryFit decodes a backend's memory fit report. A report that does not
// decode is dropped: it is information only and must not fail the listing.
func parseMemoryFit(raw []byte) *schema.MemoryFit {
	var fit schema.MemoryFit
	if err := json.Unmarshal(raw, &fit); err != nil || fit.Status == "" {
		xlog.Debug("Ignoring a memory fit report that does not decode", "error", err)
		return nil
	}
	return &fit
}

// parseEngineDefaults decodes a backend's engine defaults report (the devices
// a model is on and what each patch switch does there). A report that does not
// decode is dropped, like a memory fit report.
func parseEngineDefaults(raw []byte) *schema.EngineDefaults {
	var d schema.EngineDefaults
	if err := json.Unmarshal(raw, &d); err != nil {
		xlog.Debug("Ignoring an engine defaults report that does not decode", "error", err)
		return nil
	}
	return &d
}
