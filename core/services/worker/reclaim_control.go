// SPDX-License-Identifier: MIT
package worker

// The storage reclaim of a worker as the frontends see and change it. The
// flags are what the operator of the worker chose; an override that an admin
// stored in the cluster beats them. The worker keeps the last override on
// disk, so that a restart deletes nothing the override forbids, even before a
// frontend answers.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/stagedcollector"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/xlog"
)

type workerReclaim struct {
	cfg    Config
	nodeID string
	path   string

	mu       sync.Mutex
	override workerctl.ReclaimOverride
	// unknown: a saved override cannot be read. Nothing is deleted until a
	// frontend sends it again.
	unknown bool

	models  *stagedcollector.Store
	staging *reclaim.Enforcer
	overlap error
}

type savedOverride struct {
	NodeID   string                    `json:"node_id"`
	Override workerctl.ReclaimOverride `json:"override"`
}

// newWorkerReclaim reads the override of an earlier run.
func (c Config) newWorkerReclaim(nodeID string) *workerReclaim {
	r := &workerReclaim{cfg: c, nodeID: nodeID, path: c.stateFile("reclaim-override")}
	data, err := os.ReadFile(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return r
	}
	var saved savedOverride
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	switch {
	case err != nil:
		r.unknown = true
		xlog.Error("The saved storage reclaim override cannot be read. Nothing is reclaimed until the frontend sends it again", "path", r.path, "error", err)
	case saved.NodeID == nodeID:
		r.override = saved.Override
	}
	return r
}

// attach gives the controller what it controls. models may be nil in specs.
func (r *workerReclaim) attach(models *stagedcollector.Store, stagingDirs []string) {
	r.models = models
	r.overlap = r.cfg.stagingDirsOverlap(stagingDirs)
	r.staging = stagingEnforcer(workerReclaimSource{
		interval: r.cfg.ReclaimInterval,
		staging:  func() reclaim.Settings { return r.settings(reclaim.CategoryStaging) },
	}, stagingDirs)
	if models != nil {
		models.SetSettings(r.settings(reclaim.CategoryModels))
	}
}

// start runs the background reclaim and returns the function that stops it.
func (r *workerReclaim) start(ctx context.Context) (stop func()) {
	if r.overlap != nil {
		if r.settings(reclaim.CategoryStaging).Enabled {
			xlog.Error("Storage reclaim of staged output files is not available: " + r.overlap.Error())
		}
	} else {
		r.staging.Start(ctx)
	}
	stopModels := func() {}
	if r.models != nil {
		stopModels = r.models.Start(ctx)
	}
	return func() {
		r.staging.Stop()
		stopModels()
	}
}

func (r *workerReclaim) limitsOf(cat reclaim.Category) *workerctl.ReclaimLimits {
	if cat == reclaim.CategoryModels {
		return r.override.Models
	}
	return r.override.Staging
}

func (r *workerReclaim) flags(cat reclaim.Category) reclaim.Settings {
	if cat == reclaim.CategoryModels {
		return r.cfg.modelsReclaimSettings()
	}
	return r.cfg.reclaimSettings()
}

// settings are the settings in force: the flags with the override applied.
func (r *workerReclaim) settings(cat reclaim.Category) reclaim.Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.limitsOf(cat).Apply(r.flags(cat))
	if r.unknown {
		s.Enabled = false
	}
	return s
}

func (r *workerReclaim) sweepTTL() time.Duration {
	return sweepTTLOf(r.settings(reclaim.CategoryStaging))
}

// apply takes the override a frontend sends. An older revision than the one in
// force is ignored: two frontends may answer in either order.
func (r *workerReclaim) apply(o *workerctl.ReclaimOverride) {
	if o == nil {
		return
	}
	r.mu.Lock()
	if !r.unknown && o.Revision <= r.override.Revision {
		r.mu.Unlock()
		return
	}
	r.override, r.unknown = *o, false
	err := r.saveLocked()
	r.mu.Unlock()
	if err != nil {
		xlog.Warn("Could not save the storage reclaim override; after a restart the flags apply until the frontend answers", "path", r.path, "error", err)
	}
	xlog.Info("Storage reclaim settings changed by the frontend", "revision", o.Revision)
	if r.models != nil {
		r.models.SetSettings(r.settings(reclaim.CategoryModels))
	}
}

func (r *workerReclaim) saveLocked() error {
	data, err := json.Marshal(savedOverride{NodeID: r.nodeID, Override: r.override})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o750); err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

type stagedQuery = func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error)

// applying makes a staged models query also apply the override of its answer.
func (r *workerReclaim) applying(query stagedQuery) stagedQuery {
	return func(ctx context.Context, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
		a, err := query(ctx, q)
		if err == nil && a != nil {
			r.apply(a.Override)
		}
		return a, err
	}
}

func (r *workerReclaim) revision() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.override.Revision
}

// view says which value each setting has and where it comes from.
func (r *workerReclaim) view(cat reclaim.Category) workerctl.ReclaimSettingsView {
	effective := r.settings(cat).Effective(cat)
	flags := r.flags(cat)
	r.mu.Lock()
	o := r.limitsOf(cat)
	r.mu.Unlock()
	if o == nil {
		o = &workerctl.ReclaimLimits{}
	}
	source := func(overridden, flag bool) string {
		switch {
		case overridden:
			return workerctl.SourceOverride
		case flag:
			return workerctl.SourceFlag
		}
		return workerctl.SourceDefault
	}
	// The default of the switch: on for staged models, off for output files.
	// A flag that repeats the default reads as the default.
	byDefault := cat == reclaim.CategoryModels
	return workerctl.ReclaimSettingsView{
		Enabled: workerctl.ReclaimBool{Value: effective.Enabled, Source: source(o.Enabled != nil, flags.Enabled != byDefault)},
		MaxSize: workerctl.ReclaimValue{Value: effective.MaxSize, Source: source(o.MaxSize != nil, flags.MaxSize != "")},
		MinFree: workerctl.ReclaimValue{Value: effective.MinFree, Source: source(o.MinFree != nil, flags.MinFree != "")},
		TTL:     workerctl.ReclaimValue{Value: effective.TTL, Source: source(o.TTL != nil, flags.TTL != "")},
	}
}

func (r *workerReclaim) enforcer(cat reclaim.Category) *reclaim.Enforcer {
	switch {
	case cat == reclaim.CategoryModels && r.models != nil:
		return r.models.Enforcer()
	case cat == reclaim.CategoryStaging:
		return r.staging
	}
	return nil
}

// why says why a category deletes nothing now. For staged models it is as of
// the last listing.
func (r *workerReclaim) why(cat reclaim.Category) (reason, message string) {
	if !r.settings(cat).Enabled {
		return workerctl.ReasonDisabled, "storage reclaim of this category is switched off on this worker"
	}
	if cat == reclaim.CategoryStaging {
		if r.overlap != nil {
			return workerctl.ReasonOverlap, r.overlap.Error()
		}
		return "", ""
	}
	if code, why := r.models.Blocked(); code != "" {
		return code, why
	}
	if _, err := r.models.Listed(); err != nil {
		return workerctl.ReasonFrontendUnanswered, "the frontend did not answer the worker: " + err.Error()
	}
	return "", ""
}

func (r *workerReclaim) state(ctx context.Context, cat reclaim.Category) workerctl.ReclaimCategoryState {
	out := workerctl.ReclaimCategoryState{Category: string(cat)}
	rep, err := r.enforcer(cat).Plan(ctx, cat, 0)
	// The listing above may have brought a new override; show what applies now.
	out.Settings = r.view(cat)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Reason, out.Message = r.why(cat)
	out.Available = out.Reason == ""
	status := reclaim.BuildStatus(ctx, planned{cat, rep})
	for _, cv := range status.Categories {
		if cv.Category == string(cat) {
			out.Limits, out.UsedBytes, out.ItemCount, out.ProtectedCount = cv.Limits, cv.UsedBytes, cv.ItemCount, cv.ProtectedCount
			out.DiskFreeBytes, out.DiskTotalBytes = cv.DiskFreeBytes, cv.DiskTotalBytes
		}
	}
	if cat == reclaim.CategoryModels {
		models, _ := r.models.Listed()
		out.ModelsTotal = len(models)
		out.Models = models[:min(len(models), reclaim.MaxListedItems)]
	}
	return out
}

// planned shows a report that was already made, so the status of a category
// does not list its items a second time.
type planned struct {
	cat reclaim.Category
	rep reclaim.Report
}

func (p planned) Registered() []reclaim.Category { return []reclaim.Category{p.cat} }
func (p planned) Plan(context.Context, reclaim.Category, int64) (reclaim.Report, error) {
	return p.rep, nil
}
func (p planned) Reclaim(context.Context, reclaim.Category, int64) (reclaim.Result, error) {
	return reclaim.Result{}, errors.New("a made plan cannot run")
}
func (p planned) Recent() []reclaim.Event { return nil }

func (r *workerReclaim) status(ctx context.Context, req workerctl.ReclaimStatusRequest) workerctl.ReclaimStatusReply {
	r.apply(req.Override)
	reply := workerctl.ReclaimStatusReply{RecentEvents: []reclaim.EventView{}}
	for _, cat := range []reclaim.Category{reclaim.CategoryModels, reclaim.CategoryStaging} {
		if r.enforcer(cat) == nil {
			continue
		}
		reply.Categories = append(reply.Categories, r.state(ctx, cat))
		reply.RecentEvents = append(reply.RecentEvents, reclaim.BuildStatus(ctx, recent{r.enforcer(cat)}).RecentEvents...)
	}
	slices.SortStableFunc(reply.RecentEvents, func(a, b reclaim.EventView) int { return b.Time.Compare(a.Time) })
	reply.RecentEvents = reply.RecentEvents[:min(len(reply.RecentEvents), reclaim.RecentEvents)]
	reply.OverrideRevision = r.revision()
	return reply
}

// recent shows only the events of an enforcer.
type recent struct{ *reclaim.Enforcer }

func (recent) Registered() []reclaim.Category { return nil }

func (r *workerReclaim) run(ctx context.Context, req workerctl.ReclaimRunRequest) workerctl.ReclaimRunReply {
	r.apply(req.Override)
	reply := workerctl.ReclaimRunReply{OverrideRevision: r.revision()}
	cat := reclaim.Category(req.Category)
	enf := r.enforcer(cat)
	if enf == nil {
		reply.Error = fmt.Sprintf("a worker has no storage category %q: use models or staging", req.Category)
		return reply
	}
	dryRun := req.DryRun
	if cat == reclaim.CategoryStaging && r.overlap != nil {
		dryRun = true
	}
	view, err := reclaim.Run(ctx, enf, cat, dryRun)
	reply.Reason, reply.Message = r.why(cat)
	reply.OverrideRevision = r.revision()
	var limit *reclaim.StorageLimitError
	switch {
	case errors.As(err, &limit):
		reply.Limit = &workerctl.ReclaimLimitError{Category: string(limit.Category), Needed: limit.Needed, Limit: limit.Limit,
			LimitKind: limit.LimitKind, Shortfall: limit.Shortfall, Message: limit.Error()}
		return reply
	case errors.Is(err, reclaim.ErrCategoryDisabled):
		reply.Reason = workerctl.ReasonDisabled
	case err != nil && len(view.Failed) == 0:
		reply.Error = err.Error()
		return reply
	}
	view.DryRun = req.DryRun
	reply.Plan = &view
	return reply
}

func registerReclaimVerbs(srv controlServer, r *workerReclaim) error {
	if err := srv.handle(verbReclaimStatus, unary(decodeJSON[workerctl.ReclaimStatusRequest],
		func(err error) workerctl.ReclaimStatusReply {
			return workerctl.ReclaimStatusReply{Error: fmt.Sprintf("invalid request: %v", err)}
		}, r.status)); err != nil {
		return err
	}
	return srv.handle(verbReclaimRun, unary(decodeJSON[workerctl.ReclaimRunRequest],
		func(err error) workerctl.ReclaimRunReply {
			return workerctl.ReclaimRunReply{Error: fmt.Sprintf("invalid request: %v", err)}
		}, r.run))
}
