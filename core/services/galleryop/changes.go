package galleryop

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sanitize"
	"github.com/mudler/xlog"
)

// Source is how a change was asked for.
type Source string

const (
	// SourcePerson is a browser session, or a server without authentication.
	SourcePerson Source = "person"
	// SourceAPIKey is a request with an API key.
	SourceAPIKey Source = "api_key"
	// SourceAssistant is a tool call of the LocalAI Assistant.
	SourceAssistant Source = "assistant"
	// SourceAuto is work the server started by itself.
	SourceAuto Source = "auto"
	// SourceAddon is an installed add-on.
	SourceAddon Source = "addon"
)

// Origin says who asked for a change. The zero value means it is not known;
// a reader then shows nothing instead of a guess.
type Origin struct {
	Source Source
	// UserID is the account the change was asked with, or the ID of the
	// add-on for SourceAddon. Empty when there is none.
	UserID string
}

type originKey struct{}

// WithOrigin returns ctx carrying who asked, for work that reaches the gallery
// service through a service that knows nothing of it (the storage reclaim).
func WithOrigin(ctx context.Context, o Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

// OriginFrom returns the origin WithOrigin stored, or fallback.
func OriginFrom(ctx context.Context, fallback Origin) Origin {
	if o, ok := ctx.Value(originKey{}).(Origin); ok {
		return o
	}
	return fallback
}

// Kinds and actions of a change.
const (
	ChangeModel   = "model"
	ChangeBackend = "backend"
	ChangeAddon   = "addon"
	ChangePlugin  = "plugin"

	ActionInstall = "install"
	ActionRemove  = "remove"
	ActionUpgrade = "upgrade"
	// ActionRollback goes back to the previous version.
	ActionRollback = "rollback"
)

// Change is a change as it is admitted to the change log.
type Change struct {
	JobID  string
	Kind   string
	Action string
	// Element is what was asked for: a gallery id, a name or a URI.
	Element string
	// InstalledAs is the name it is installed under, when it is another one.
	InstalledAs string
	// Target is the version it goes to. It is recorded when the nodes of a
	// cluster have more than one version afterwards.
	Target string
	NodeID string
	Origin Origin
	InRun  bool
	// Imported is an install that no gallery lists.
	Imported bool
}

// withoutSecret removes the credential the URI of an install can carry.
func withoutSecret(element string) string {
	if strings.Contains(element, "://") {
		return sanitize.Redact(element)
	}
	return element
}

// changeName is what a person reads for an element.
func changeName(element string) string {
	if strings.Contains(element, "://") {
		return withoutSecret(element)
	}
	if _, name, ok := strings.Cut(element, "@"); ok && name != "" {
		return name
	}
	return element
}

const (
	// changeBeat is how often a frontend says that its changes still run, and
	// changeStale how long a change may be silent before it counts as
	// interrupted.
	changeBeat       = time.Minute
	changeStale      = 10 * time.Minute
	changePruneEvery = time.Hour
	// versionWait bounds how long the end of an operation waits for the
	// version it left. On a cluster the workers answer that.
	versionWait = 3 * time.Second
	// maxChangeError bounds the stored text of a failure, in runes.
	maxChangeError = 512
)

// SetChangeLog sets the store of the change log. Without one the finished
// operations are kept in memory only, and an install cannot be paused.
func (g *GalleryService) SetChangeLog(s *distributed.ChangeLogStore) {
	g.Lock()
	defer g.Unlock()
	g.changeLog = s
}

func (g *GalleryService) changeStore() *distributed.ChangeLogStore {
	g.Lock()
	defer g.Unlock()
	return g.changeLog
}

// ChangeRetention is how long the change log keeps what is over. Zero is no
// limit.
type ChangeRetention struct {
	Days int `json:"days"`
	Keep int `json:"keep"`
}

// ChangeRetention returns the limits of the change log, or nil when there is
// none and the finished operations are only in memory.
func (g *GalleryService) ChangeRetention() *ChangeRetention {
	g.Lock()
	defer g.Unlock()
	if g.changeLog == nil {
		return nil
	}
	return g.changeRetention
}

// RunChangeLog keeps the change log until ctx ends: it says which changes
// still run, ends the ones whose server is gone and removes the old ones
// (maxAge and keep as in ChangeLogStore.Prune).
func (g *GalleryService) RunChangeLog(ctx context.Context, maxAge time.Duration, keep int) {
	s := g.changeStore()
	if s == nil {
		return
	}
	g.Lock()
	g.changeRetention = &ChangeRetention{Days: max(int(maxAge/(24*time.Hour)), 0), Keep: max(keep, 0)}
	g.Unlock()
	warn := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			xlog.Warn("Change log: "+what+" failed", "error", err)
		}
	}
	prune := func() {
		_, err := s.Prune(maxAge, keep)
		warn("prune", err)
	}
	prune()
	beat, clean := time.NewTicker(changeBeat), time.NewTicker(changePruneEvery)
	defer beat.Stop()
	defer clean.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			g.Lock()
			ids := make([]string, 0, len(g.changes))
			for id := range g.changes {
				ids = append(ids, id)
			}
			g.Unlock()
			warn("beat", s.Beat(ids))
			_, err := s.Interrupt(changeStale)
			warn("closing interrupted changes", err)
		case <-clean.C:
			prune()
		}
	}
}

// StartChange admits a change to the change log. FinishChange, or the final
// status of its job, ends it. A failure of the store never stops the work.
func (g *GalleryService) StartChange(c Change) {
	if c.JobID == "" {
		return
	}
	g.Lock()
	s := g.changeLog
	if s != nil {
		g.changes[c.JobID] = c
	}
	g.Unlock()
	if s == nil {
		return
	}
	name := changeName(c.Element)
	rec := distributed.ChangeRecord{
		ID: uuid.NewString(), JobID: c.JobID, Kind: c.Kind, Action: c.Action, Element: withoutSecret(c.Element), Name: name, NodeID: c.NodeID,
		State: distributed.ChangeRunning, Source: string(c.Origin.Source), UserID: c.Origin.UserID, InRun: c.InRun, Imported: c.Imported,
	}
	if err := s.Add(rec); err != nil {
		xlog.Warn("Could not record a change", "job", c.JobID, "error", err)
	}
	if c.Kind == ChangeModel {
		// The same model is asked for again, or goes away.
		if err := s.DropPausedOf(c.Kind, name); err != nil {
			xlog.Warn("Could not close the paused installs of a model", "model", name, "error", err)
		}
	}
}

// noteVersionBefore records the version an update or a removal starts from.
func (g *GalleryService) noteVersionBefore(jobID string) {
	g.Lock()
	c, ok := g.changes[jobID]
	s := g.changeLog
	g.Unlock()
	if !ok || s == nil || c.Action == ActionInstall {
		return
	}
	if err := s.SetVersions(jobID, g.installedVersion(c.Kind, changeName(c.Element), c.NodeID), ""); err != nil {
		xlog.Warn("Could not record the version of a change", "job", jobID, "error", err)
	}
}

// takeChange removes the change of a job this process runs, so only one end
// is written.
func (g *GalleryService) takeChange(jobID string) (Change, *distributed.ChangeLogStore, bool) {
	g.Lock()
	defer g.Unlock()
	c, ok := g.changes[jobID]
	delete(g.changes, jobID)
	return c, g.changeLog, ok && g.changeLog != nil
}

// finishChange ends the change of a job from its final status. It runs before
// the status is visible, so a page that sees the operation leave the list
// finds it in the history.
func (g *GalleryService) finishChange(jobID string, st *OpStatus) {
	g.Lock()
	if _, ok := g.changes[jobID]; !ok || opWriteRejected(g.statuses[jobID], st) {
		g.Unlock()
		return
	}
	warnings := st.Warnings
	if prev := g.statuses[jobID]; len(warnings) == 0 && prev != nil {
		warnings = prev.Warnings
	}
	g.Unlock()
	c, s, ok := g.takeChange(jobID)
	if !ok {
		return
	}
	if strings.HasPrefix(st.Message, messageOtherInstance) {
		// Another frontend does this work, and records it.
		if err := s.Remove(jobID); err != nil {
			xlog.Warn("Could not remove a change that did nothing", "job", jobID, "error", err)
		}
		return
	}
	end := distributed.ChangeEnd{State: distributed.ChangeCompleted, ErrorKey: st.ErrorKey, RolledBack: st.RolledBack, Unconfirmed: st.Unconfirmed}
	if len(warnings) > 0 {
		b, _ := json.Marshal(warnings)
		end.Warnings = string(b)
	}
	name := changeName(c.Element)
	if c.Element == "" || strings.Contains(c.Element, "://") {
		// An install by URI finds its name while it runs.
		if found := changeName(st.GalleryElementName); found != "" {
			name, end.Name = found, found
		}
	}
	done := false
	switch {
	case st.Cancelled:
		end.State = distributed.ChangeCancelled
	case st.Error != nil:
		end.State, end.Error = distributed.ChangeFailed, sanitize.Text(st.Error.Error(), maxChangeError)
	case st.Message != MessageCompleted:
		// A worker did not answer in time and may still be installing.
		end.Unconfirmed = true
	default:
		done = c.Action != ActionRemove
	}
	if done {
		version := make(chan string, 1)
		go func() { version <- cmp.Or(g.installedVersion(c.Kind, cmp.Or(c.InstalledAs, name), c.NodeID), c.Target) }()
		select {
		case end.To = <-version:
		case <-time.After(versionWait):
			go func() {
				if err := s.SetVersions(jobID, "", <-version); err != nil {
					xlog.Warn("Could not record the version of a change", "job", jobID, "error", err)
				}
			}()
		}
	}
	if err := s.Finish(jobID, end); err != nil {
		xlog.Warn("Could not record the end of a change", "job", jobID, "error", err)
	}
}

// RecordChange runs work that has no operation of its own (a removal the
// caller waits for) and keeps it in the change log.
func (g *GalleryService) RecordChange(c Change, work func() error) error {
	c.JobID = uuid.NewString()
	g.StartChange(c)
	g.noteVersionBefore(c.JobID)
	err := runOpHandler(work)
	st := &OpStatus{Processed: true, Message: MessageCompleted}
	if err != nil {
		st = &OpStatus{Processed: true, Error: err}
	}
	g.finishChange(c.JobID, st)
	return err
}

// NoteAddonChange records that the package of an add-on changed. The add-on
// owner reports every change here with its versions. An install or an update
// that runs as an operation is in the change log already and gets them;
// anything else (a removal, an install outside the queue) is recorded now.
func (g *GalleryService) NoteAddonChange(id, action, from, to string, o Origin) {
	s := g.changeStore()
	if s == nil {
		return
	}
	if action != ActionRemove {
		known, err := s.SetVersionsOfRunning(ChangeAddon, id, from, to)
		if err != nil {
			xlog.Warn("Could not record the versions of an add-on", "addon", id, "error", err)
		}
		if known || err != nil {
			return
		}
	}
	now := time.Now()
	if err := s.Add(distributed.ChangeRecord{
		ID: uuid.NewString(), JobID: uuid.NewString(), Kind: ChangeAddon, Action: action, Element: id, Name: id,
		State: distributed.ChangeCompleted, From: from, To: to, Source: string(o.Source), UserID: o.UserID, StartedAt: now, FinishedAt: &now,
	}); err != nil {
		xlog.Warn("Could not record the change of an add-on", "addon", id, "error", err)
	}
}

// installedVersion is the version of an installed model or backend, or its
// digest when it has no version, as the updates show it. It is empty when it
// is not known, or when the nodes of a cluster run different builds. The
// owner of the add-ons reports theirs (NoteAddonChange).
func (g *GalleryService) installedVersion(kind, name, nodeID string) string {
	switch kind {
	case ChangeModel:
		g.Lock()
		state := g.systemState
		g.Unlock()
		if state == nil || name == "" {
			return ""
		}
		sc, err := gallery.ReadSidecar(state.Model.ModelsPath, name)
		if err != nil || sc == nil || sc.Origin == nil {
			return ""
		}
		return sc.Origin.EntryDigest
	case ChangeBackend:
		list, err := g.ListBackends()
		if err != nil {
			return ""
		}
		return backendVersion(list, name, nodeID)
	}
	return ""
}

func backendVersion(list gallery.SystemBackends, name, nodeID string) string {
	b, ok := list[name]
	if !ok {
		return ""
	}
	if len(b.Nodes) > 0 {
		version, seen := "", false
		for _, n := range b.Nodes {
			if nodeID != "" && n.NodeID != nodeID {
				continue
			}
			v := cmp.Or(n.Version, n.Digest)
			if seen && v != version {
				return ""
			}
			version, seen = v, true
		}
		return version
	}
	m := b.Metadata
	if m == nil {
		return ""
	}
	if v := cmp.Or(m.Version, m.Digest); v != "" || m.MetaBackendFor == "" || m.MetaBackendFor == name {
		return v
	}
	// An auto-resolving backend points to the build that is installed.
	return backendVersion(list, m.MetaBackendFor, nodeID)
}

// ---- Pause and resume ---------------------------------------------------------

// ErrNotPausable refuses a pause that could not be resumed: only the download
// of a single model install is kept on disk and goes on from there.
var ErrNotPausable = errors.New("only the download of a model can be paused")

// installRequest is what a paused model install needs to go on.
type installRequest struct {
	Element        string               `yaml:"element"`
	Request        gallery.GalleryModel `yaml:"request"`
	GalleryElement *gallery.ModelConfig `yaml:"gallery_element,omitempty"`
	Variant        string               `yaml:"variant,omitempty"`
	// Galleries are the names of the galleries it was looked up in. Their
	// addresses are read from the configuration when the install goes on.
	Galleries []string `yaml:"galleries,omitempty"`
}

func encodeInstall(op ManagementOp[gallery.GalleryModel, gallery.ModelConfig]) (string, error) {
	r := installRequest{Element: op.GalleryElementName, Request: op.Req, GalleryElement: op.GalleryElement, Variant: op.Variant}
	for _, gal := range op.Galleries {
		r.Galleries = append(r.Galleries, gal.Name)
	}
	b, err := yaml.Marshal(r)
	return string(b), err
}

// pausable reports whether an install can go on after a pause.
func pausable(op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig], s *distributed.ChangeLogStore) bool {
	return s != nil && op.ID != "" && !op.Delete && !op.Upgrade && !op.InRun
}

// pauseChange keeps a stopped install in the change log as paused.
func (g *GalleryService) pauseChange(jobID string, op ManagementOp[gallery.GalleryModel, gallery.ModelConfig], st OpStatus) error {
	_, s, ok := g.takeChange(jobID)
	if !ok {
		return ErrNotPausable
	}
	req, err := encodeInstall(op)
	if err != nil {
		return fmt.Errorf("storing the paused install: %w", err)
	}
	return s.Pause(jobID, distributed.ChangePause{Progress: st.Progress, CurrentBytes: st.CurrentBytes, TotalBytes: st.TotalBytes, Request: req})
}

// ResumeOperation starts a paused install again under a new job and returns
// the job and the element, the key of the operation. The download goes on
// from the bytes that are still on disk. The change log keeps one entry, with
// the person who asked for the install first.
func (g *GalleryService) ResumeOperation(jobID string) (newJobID, element string, err error) {
	s := g.changeStore()
	if s == nil {
		return "", "", distributed.ErrChangeNotPaused
	}
	newJobID = uuid.NewString()
	rec, err := s.Resume(jobID, newJobID)
	if err != nil {
		return "", "", err
	}
	g.Lock()
	g.changes[newJobID] = Change{JobID: newJobID, Kind: rec.Kind, Action: rec.Action, Element: rec.Element, NodeID: rec.NodeID,
		Origin: Origin{Source: Source(rec.Source), UserID: rec.UserID}}
	g.Unlock()
	var r installRequest
	if err := yaml.Unmarshal([]byte(rec.Request), &r); err != nil {
		err = fmt.Errorf("reading the paused install: %w", err)
		g.finishChange(newJobID, &OpStatus{Processed: true, Error: err})
		return "", "", err
	}
	op := ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		ID: newJobID, GalleryElementName: r.Element, Req: r.Request, GalleryElement: r.GalleryElement, Variant: r.Variant, resumed: true,
	}
	if g.appConfig != nil {
		op.BackendGalleries = g.appConfig.BackendGalleries
		op.Galleries = slices.DeleteFunc(slices.Clone(g.appConfig.Galleries), func(gal config.Gallery) bool {
			return !slices.Contains(r.Galleries, gal.Name)
		})
	}
	g.EnqueueModelOp(op)
	return newJobID, cmp.Or(r.Element, rec.Name), nil
}

// DropPaused ends a paused install as cancelled. The part it downloaded is
// removed with the other old partial files.
func (g *GalleryService) DropPaused(jobID string) error {
	s := g.changeStore()
	if s == nil {
		return distributed.ErrChangeNotPaused
	}
	return s.Drop(jobID)
}

// PausedOperation is a paused install, as /api/operations lists it.
type PausedOperation struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	JobID        string    `json:"jobID"`
	Progress     int       `json:"progress"`
	CurrentBytes int64     `json:"currentBytes,omitempty"`
	TotalBytes   int64     `json:"totalBytes,omitempty"`
	Source       Source    `json:"source,omitempty"`
	UserID       string    `json:"userID,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
}

// PausedOperations lists the installs that wait to be resumed.
func (g *GalleryService) PausedOperations() ([]PausedOperation, error) {
	out := []PausedOperation{}
	s := g.changeStore()
	if s == nil {
		return out, nil
	}
	recs, err := s.Paused()
	if err != nil {
		return out, err
	}
	for _, r := range recs {
		out = append(out, PausedOperation{
			ID: r.Element, Name: r.Name, JobID: r.JobID, Progress: int(r.Progress), CurrentBytes: r.CurrentBytes, TotalBytes: r.TotalBytes,
			Source: Source(r.Source), UserID: r.UserID, StartedAt: r.StartedAt,
		})
	}
	return out, nil
}

// ---- Reading ----------------------------------------------------------------

// recordFromChange maps a change onto the record the Changes page reads.
func recordFromChange(c distributed.ChangeRecord) OpRecord {
	rec := OpRecord{
		ID: c.Element, Name: c.Name, JobID: c.JobID, NodeID: c.NodeID,
		IsBackend: c.Kind == ChangeBackend, IsAddon: c.Kind == ChangeAddon, IsPlugin: c.Kind == ChangePlugin,
		TaskType: "installation", Outcome: string(c.State), Error: c.Error, ErrorKey: c.ErrorKey, RolledBack: c.RolledBack, Unconfirmed: c.Unconfirmed,
		FromVersion: c.From, ToVersion: c.To, Source: Source(c.Source), UserID: c.UserID, InRun: c.InRun, WasPaused: c.WasPaused, Imported: c.Imported,
		StartedAt: c.StartedAt,
	}
	switch c.Action {
	case ActionRemove:
		rec.TaskType = "deletion"
	case ActionUpgrade:
		rec.TaskType = TaskUpgrade
	case ActionRollback:
		rec.TaskType = TaskRollback
	}
	if c.FinishedAt != nil {
		rec.FinishedAt = *c.FinishedAt
	}
	if c.Warnings != "" {
		_ = json.Unmarshal([]byte(c.Warnings), &rec.Warnings)
	}
	return rec
}

// ImportGalleryOperations copies the finished operations a cluster kept before
// the change log into it. They have no user and no version, and stay that
// way.
func ImportGalleryOperations(from *distributed.GalleryStore, to *distributed.ChangeLogStore, maxAge time.Duration) error {
	// Once only: later a job of the old record can be a paused install that
	// went on under another job.
	if empty, err := to.Empty(); err != nil || !empty {
		return err
	}
	ops, err := from.ListTerminal(0)
	if err != nil {
		return err
	}
	recs := make([]distributed.ChangeRecord, 0, len(ops))
	for _, op := range ops {
		if maxAge > 0 && time.Since(op.UpdatedAt) > maxAge {
			continue
		}
		r := recordFromStore(op)
		at := r.FinishedAt
		rec := distributed.ChangeRecord{
			ID: op.ID, JobID: op.ID, Kind: ChangeModel, Action: ActionInstall, Element: r.ID, Name: changeName(r.Name), NodeID: r.NodeID,
			State: distributed.ChangeState(r.Outcome), Error: sanitize.Text(r.Error, maxChangeError), ErrorKey: r.ErrorKey,
			RolledBack: r.RolledBack, Unconfirmed: r.Unconfirmed, StartedAt: r.StartedAt, FinishedAt: &at,
		}
		if r.NodeID != "" {
			rec.Element = r.Name
		}
		switch {
		case r.IsBackend:
			rec.Kind = ChangeBackend
		case strings.HasPrefix(op.OpType, "addon_"):
			rec.Kind, rec.Element = ChangeAddon, r.Name
		case strings.HasPrefix(op.OpType, "plugin_"):
			rec.Kind, rec.Element = ChangePlugin, r.Name
		}
		switch {
		case r.TaskType == "deletion":
			rec.Action = ActionRemove
		case r.TaskType == TaskUpgrade || op.OpType == "plugin_update":
			rec.Action = ActionUpgrade
		case r.TaskType == TaskRollback:
			rec.Action = ActionRollback
		}
		recs = append(recs, rec)
	}
	return to.Add(recs...)
}

// changeOf is the change of a model or backend operation.
func changeOf[T any, E any](op *ManagementOp[T, E], kind string) Change {
	c := Change{JobID: op.ID, Kind: kind, Action: ActionInstall, Element: op.GalleryElementName, NodeID: op.TargetNodeID, Origin: op.Origin, InRun: op.InRun,
		Imported: op.GalleryElement != nil || op.ExternalURI != ""}
	if c.Element == "" {
		c.Element = cmp.Or(op.ExternalName, op.ExternalURI)
	}
	if kind == ChangeBackend {
		c.Element = model.ResolveBrandName(c.Element)
	}
	switch {
	case op.Delete:
		c.Action = ActionRemove
	case op.Rollback:
		c.Action, c.Target = ActionRollback, op.RollbackTo
	case op.Upgrade:
		c.Action = ActionUpgrade
	}
	return c
}
