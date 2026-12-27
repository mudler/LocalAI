// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mudler/xlog"
)

// OpSystemInfo describes the machine.
const OpSystemInfo = "system.info"

// SystemInfo is all an add-on learns of the machine. It names no host, no
// address, no user, no path, no environment and no serial number: a field is
// added here only when it can be none of those.
type SystemInfo struct {
	Version    string      `json:"version"`
	OS         string      `json:"os"`
	Arch       string      `json:"arch"`
	CPUs       int         `json:"cpus"`
	RAMBytes   uint64      `json:"ramBytes"`
	GPUs       []SystemGPU `json:"gpus"`
	VRAMBytes  uint64      `json:"vramBytes"`
	Capability string      `json:"capability"`
}

// SystemGPU is one graphics device.
type SystemGPU struct {
	Vendor    string `json:"vendor"`
	Name      string `json:"name"`
	VRAMBytes uint64 `json:"vramBytes"`
}

// SystemHost reads the machine.
type SystemHost interface {
	SystemInfo(ctx context.Context) (SystemInfo, error)
}

// RegisterSystemInfo registers system.info. A nil host answers unavailable.
func RegisterSystemInfo(b *Broker, host SystemHost) error {
	return b.Register(Spec{Op: OpSystemInfo, Scope: "read", System: true, NodeBound: true, Handler: func(ctx context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		info, err := host.SystemInfo(ctx)
		if err != nil {
			return nil, hostFailure("Could not describe the machine for an add-on", err)
		}
		if info.GPUs == nil {
			info.GPUs = []SystemGPU{}
		}
		return json.Marshal(info)
	}})
}

// hostFailure logs a cause that stays on the host, since it can name a path.
func hostFailure(message string, err error) error {
	xlog.Warn(message, "error", err)
	return err
}

// The model operations of the instance.
const (
	OpModelsRecommend = "models.recommend"
	OpModelsInstall   = "models.install"
	OpModelsStatus    = "models.status"
)

// ModelRecommendation is one model that suits the machine.
type ModelRecommendation struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Reason      string `json:"reason"`
	License     string `json:"license,omitempty"`
	ContextSize int    `json:"contextSize"`
	MemoryBytes uint64 `json:"memoryBytes"`
	SizeBytes   uint64 `json:"sizeBytes"`
	Fit         string `json:"fit"`
	Installed   bool   `json:"installed"`
}

// ModelRecommendations are ranked best first.
type ModelRecommendations struct {
	Tier        string                `json:"tier"`
	NothingFits bool                  `json:"nothingFits"`
	Models      []ModelRecommendation `json:"models"`
}

// ModelHost recommends and installs gallery models. InstallModel resolves the
// name in the configured galleries (ErrNotFound), applies the switches of the
// deployment (Refuse) and returns once the job is queued.
type ModelHost interface {
	JobReader
	Recommend(ctx context.Context) (ModelRecommendations, error)
	InstallModel(ctx context.Context, addonID, id string) (string, error)
}

// recommendTimeout covers the header reads of one recommendation.
const recommendTimeout = 40 * time.Second

// RegisterModels registers models.recommend, install and status. A nil host
// answers unavailable.
func RegisterModels(b *Broker, host ModelHost, audit InstanceAudit, jobs *InstanceJobs) error {
	recommend := func(ctx context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		out, err := host.Recommend(ctx)
		if err != nil {
			return nil, hostFailure("Could not recommend models for an add-on", err)
		}
		if out.Models == nil {
			out.Models = []ModelRecommendation{}
		}
		return json.Marshal(out)
	}
	begin := func(ctx context.Context, addonID, id string) (string, error) {
		return host.InstallModel(ctx, addonID, id)
	}
	var reader JobReader
	if host != nil {
		reader = host
	}
	return registerAll(b,
		Spec{Op: OpModelsRecommend, Scope: "read", System: true, NodeBound: true, Timeout: recommendTimeout, Handler: recommend},
		Spec{Op: OpModelsInstall, Scope: "apply", System: true, NodeBound: true, Handler: jobs.installHandler(OpModelsInstall, "model", "id", audit, reader, begin)},
		Spec{Op: OpModelsStatus, Scope: "read", System: true, NodeBound: true, Handler: jobs.statusHandler("model", reader)},
	)
}

func registerAll(b *Broker, specs ...Spec) error {
	for _, s := range specs {
		if err := b.Register(s); err != nil {
			return err
		}
	}
	return nil
}

// The backend operations of the instance.
const (
	OpBackendsList    = "backends.list"
	OpBackendsInstall = "backends.install"
	OpBackendsUpgrade = "backends.upgrade"
	OpBackendsStatus  = "backends.status"
)

// BackendEntry is a backend that is installed or can be installed here.
// Available is the version an upgrade would bring.
type BackendEntry struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Available string `json:"available,omitempty"`
}

// BackendList is what backends.list answers.
type BackendList struct {
	InstallDisabled bool           `json:"installDisabled"`
	Backends        []BackendEntry `json:"backends"`
}

// BackendHost lists, installs and upgrades the backends of this node. The
// changes resolve the name in the configured galleries (ErrNotFound), apply
// the switches of the deployment (Refuse) and return once the job is queued.
type BackendHost interface {
	JobReader
	ListBackends(ctx context.Context) (BackendList, error)
	InstallBackend(ctx context.Context, addonID, name string) (string, error)
	// UpgradeBackend is told the add-on for the record of the upgrade run.
	UpgradeBackend(ctx context.Context, addonID, name string) (string, error)
}

// RegisterBackends registers backends.list, install, upgrade and status. A nil
// host answers unavailable.
func RegisterBackends(b *Broker, host BackendHost, audit InstanceAudit, jobs *InstanceJobs) error {
	list := func(ctx context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		out, err := host.ListBackends(ctx)
		if err != nil {
			return nil, hostFailure("Could not list backends for an add-on", err)
		}
		if out.Backends == nil {
			out.Backends = []BackendEntry{}
		}
		return json.Marshal(out)
	}
	install := func(ctx context.Context, addonID, name string) (string, error) {
		return host.InstallBackend(ctx, addonID, name)
	}
	upgrade := func(ctx context.Context, addonID, name string) (string, error) {
		return host.UpgradeBackend(ctx, addonID, name)
	}
	var reader JobReader
	if host != nil {
		reader = host
	}
	return registerAll(b,
		Spec{Op: OpBackendsList, Scope: "read", System: true, NodeBound: true, Handler: list},
		Spec{Op: OpBackendsInstall, Scope: "apply", System: true, NodeBound: true, Handler: jobs.installHandler(OpBackendsInstall, "backend", "name", audit, reader, install)},
		Spec{Op: OpBackendsUpgrade, Scope: "apply", System: true, NodeBound: true, Handler: jobs.installHandler(OpBackendsUpgrade, "backend", "name", audit, reader, upgrade)},
		Spec{Op: OpBackendsStatus, Scope: "read", System: true, NodeBound: true, Handler: jobs.statusHandler("backend", reader)},
	)
}
