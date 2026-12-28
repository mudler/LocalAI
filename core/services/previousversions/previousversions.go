// Package previousversions is the one previous version that LocalAI keeps of
// each backend and each model: what is kept, and the roll back to it. The REST
// routes and the assistant use it. Backends keep the replaced build
// (galleryop.PreviousBackends), models the replaced config and files
// (modelupdates.Upgrader).
//
// Distributed mode: no state of its own. The builds are on the workers and are
// asked for at each call; the models are in the shared models directory.
package previousversions

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/xlog"
)

// Why a kept backend cannot be rolled back now. The reasons of a model are in
// modelupdates.
const (
	reasonInstallsDisabled = "installs_disabled"
	reasonNoNode           = "no_node"
)

// ErrUnavailable refuses a roll back that cannot work now, with the reason of
// galleryop.KeptVersion.
type ErrUnavailable struct{ Reason string }

func (e *ErrUnavailable) Error() string {
	return "the previous version cannot be put back now (" + e.Reason + ")"
}

// ErrBadKind is a kind that is neither model nor backend.
var ErrBadKind = errors.New("the kind must be " + galleryop.ChangeModel + " or " + galleryop.ChangeBackend)

// List is the answer of GET /api/previous-versions.
type List struct {
	// Keep is the setting keep_previous_versions. The versions kept before it
	// was turned off stay until the next update or until they are deleted.
	Keep bool `json:"keep"`
	// TotalSize is the disk space of all of them, in bytes.
	TotalSize int64                   `json:"total_size"`
	Items     []galleryop.KeptVersion `json:"items"`
	// Errors say what could not be listed.
	Errors []string `json:"errors,omitempty"`
}

// Service lists and uses the kept versions. Models may return nil when no
// model gallery is configured.
type Service struct {
	Gallery *galleryop.GalleryService
	Models  func() *modelupdates.Upgrader
	Config  *config.ApplicationConfig
	// OpStarted, when set, is told of the operation of a roll back, so that
	// /api/operations shows it on its row.
	OpStarted func(kind, name, jobID string)
	// RefuseIfActive, when set, refuses a roll back while an upgrade run runs.
	RefuseIfActive func() error
}

func (s *Service) upgrader() *modelupdates.Upgrader {
	if s.Models == nil {
		return nil
	}
	return s.Models()
}

// List returns every kept version.
func (s *Service) List(ctx context.Context) List {
	out := List{Keep: s.Config.KeepPreviousVersions, Items: []galleryop.KeptVersion{}}
	backends, err := s.backends(ctx)
	if err != nil {
		xlog.Error("Could not list the previous versions of the backends", "error", err)
		out.Errors = append(out.Errors, "the previous versions of the backends could not be listed; see the server log")
	}
	out.Items = append(out.Items, backends...)
	if up := s.upgrader(); up != nil {
		models, err := up.PreviousVersions(ctx)
		if err != nil {
			xlog.Error("Could not list the previous versions of the models", "error", err)
			out.Errors = append(out.Errors, "the previous versions of the models could not be listed; see the server log")
		}
		for _, m := range models {
			out.Items = append(out.Items, keptModel(m))
		}
	}
	for _, it := range out.Items {
		out.TotalSize += it.Size
	}
	return out
}

func (s *Service) backends(ctx context.Context) ([]galleryop.KeptVersion, error) {
	p, err := s.Gallery.PreviousBackends()
	if err != nil {
		if errors.Is(err, galleryop.ErrNoPreviousVersions) {
			return nil, nil
		}
		return nil, err
	}
	items, err := p.PreviousBackends(ctx)
	for i := range items {
		it := &items[i]
		it.Available = true
		switch {
		case s.Config.DisableBackendInstall:
			it.Available, it.Reason = false, reasonInstallsDisabled
		case s.Gallery.ClusterBackends() && !it.Ready():
			it.Available, it.Reason = false, reasonNoNode
		}
	}
	return items, err
}

func keptModel(m modelupdates.PreviousModel) galleryop.KeptVersion {
	return galleryop.KeptVersion{Kind: galleryop.ChangeModel, PreviousVersion: m.PreviousVersion, Available: m.Reason == "", Reason: m.Reason,
		Download: m.Download, DownloadSize: m.DownloadSize, ConfigEdited: m.ConfigEdited}
}

// Get returns the kept version of one backend or model, or
// gallery.ErrNoPreviousVersion.
func (s *Service) Get(ctx context.Context, kind, name string) (galleryop.KeptVersion, error) {
	switch kind {
	case galleryop.ChangeBackend:
		items, err := s.backends(ctx)
		if err != nil {
			return galleryop.KeptVersion{}, err
		}
		for _, it := range items {
			if it.Name == name {
				return it, nil
			}
		}
	case galleryop.ChangeModel:
		up := s.upgrader()
		if up == nil {
			break
		}
		m, err := up.PreviousVersion(ctx, name)
		if err != nil {
			return galleryop.KeptVersion{}, err
		}
		if m != nil {
			return keptModel(*m), nil
		}
	default:
		return galleryop.KeptVersion{}, ErrBadKind
	}
	return galleryop.KeptVersion{}, fmt.Errorf("%s %q: %w", kind, name, gallery.ErrNoPreviousVersion)
}

// RollBack queues the roll back of a backend or a model and returns its
// operation. It refuses one that cannot work now.
func (s *Service) RollBack(ctx context.Context, kind, name string, origin galleryop.Origin) (string, error) {
	kept, err := s.Get(ctx, kind, name)
	if err != nil {
		return "", err
	}
	if !kept.Available {
		return "", &ErrUnavailable{Reason: kept.Reason}
	}
	if s.RefuseIfActive != nil {
		if err := s.RefuseIfActive(); err != nil {
			return "", err
		}
	}
	var id string
	if kind == galleryop.ChangeBackend {
		id = s.Gallery.EnqueueBackendRollback(name, kept.Version, origin)
	} else if id, err = s.Gallery.EnqueueModelUpgrade(name, galleryop.ModelUpgradeOptions{Rollback: true, Origin: origin}); err != nil {
		return "", err
	}
	if s.OpStarted != nil {
		s.OpStarted(kind, name, id)
	}
	return id, nil
}

// Delete removes the kept version of a backend or a model.
func (s *Service) Delete(ctx context.Context, kind, name string) error {
	if _, err := s.Get(ctx, kind, name); err != nil {
		return err
	}
	if kind == galleryop.ChangeModel {
		_, err := s.upgrader().RemoveOldVersion(ctx, name)
		return err
	}
	p, err := s.Gallery.PreviousBackends()
	if err != nil {
		return err
	}
	return p.ForgetPreviousBackend(ctx, name)
}

// DeleteAll removes every kept version. It goes on after a failure and returns
// how many it removed. The error is a NodesAwayError when the only thing left
// is what nodes that did not answer may keep.
func (s *Service) DeleteAll(ctx context.Context) (int, error) {
	var errs []error
	var away galleryop.NodesAwayError
	deleted := 0
	for _, it := range s.List(ctx).Items {
		err := s.Delete(ctx, it.Kind, it.Name)
		var partial *galleryop.NodesAwayError
		if errors.As(err, &partial) {
			for _, n := range partial.Nodes {
				if !slices.Contains(away.Nodes, n) {
					away.Nodes = append(away.Nodes, n)
				}
			}
		} else if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", it.Kind, it.Name, err))
			continue
		}
		deleted++
	}
	if len(errs) == 0 && len(away.Nodes) > 0 {
		return deleted, &away
	}
	return deleted, errors.Join(errs...)
}

// ReleaseBackendHold lets the automatic updates move a backend again that was
// rolled back.
func (s *Service) ReleaseBackendHold(ctx context.Context, name string) error {
	p, err := s.Gallery.PreviousBackends()
	if err != nil {
		return err
	}
	return p.ReleaseBackendHold(ctx, name)
}
