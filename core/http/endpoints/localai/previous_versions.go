package localai

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/changeorigin"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/core/services/previousversions"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/xlog"
)

// ListPreviousVersionsEndpoint lists the previous versions the server keeps.
// @Summary List the previous versions kept for a roll back
// @Description LocalAI keeps one previous version of each backend and each model: the build, or the config and the replaced files, that the last update replaced. Each item says whether the server can roll back to it now (available, else reason), the operation that replaced it (change_id, the jobID of GET /api/operations/history), its disk space, whether files must be downloaded again (download, download_size) and whether edits of the model config are lost (config_edited). On a cluster, nodes lists each worker with its state: ready, none (keeps no previous version), older_worker (runs a release without roll backs) or unreachable. total_size is the disk space of all of them.
// @Tags operations
// @Success 200 {object} previousversions.List "The kept versions"
// @Router /api/previous-versions [get]
func ListPreviousVersionsEndpoint(s *previousversions.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSON(http.StatusOK, s.List(c.Request().Context()))
	}
}

// RollBackEndpoint queues the roll back of a backend or a model.
// @Summary Roll back a backend or a model to its previous version
// @Description Queues the roll back to the version listed by GET /api/previous-versions and returns its operation. A backend goes back to the build kept on disk, without a download; the build is started once as a check, and the models that run with it are stopped, so their next load uses it. A model goes back to its config and files of before the update, and is loaded once as a check. When the check fails, the current version stays. The version that is replaced is kept in its turn. The backend or model is then held: automatic updates leave it alone until it is updated by hand or the hold is released. On a cluster only the ready nodes change; the others are named in the warnings of the operation. Refused with 409 when it cannot work now (code is the reason) or an upgrade run runs (code run_active).
// @Tags operations
// @Param kind path string true "backend or model"
// @Param name path string true "Installed name"
// @Success 200 {object} schema.RollBackResponse "Operation"
// @Failure 400 {object} schema.ModelUpgradeError "Unknown kind"
// @Failure 404 {object} schema.ModelUpgradeError "Not installed, or no previous version is kept (code no_previous)"
// @Failure 409 {object} schema.ModelUpgradeError "It cannot be rolled back now"
// @Router /api/previous-versions/{kind}/{name}/rollback [post]
func RollBackEndpoint(s *previousversions.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		kind, name, err := previousTarget(c)
		if err != nil {
			return previousError(c, err)
		}
		id, err := s.RollBack(c.Request().Context(), kind, name, changeorigin.Of(c))
		if err != nil {
			return previousError(c, err)
		}
		return c.JSON(http.StatusOK, schema.RollBackResponse{JobID: id, Kind: kind, Name: name})
	}
}

// DeletePreviousVersionEndpoint deletes one kept version.
// @Summary Delete the previous version kept of a backend or a model
// @Description Frees the disk space of the kept version. The installed version does not change, and it can no longer be rolled back.
// @Tags operations
// @Param kind path string true "backend or model"
// @Param name path string true "Installed name"
// @Success 200 {object} schema.DeletePreviousVersionsResponse "Deleted; error names the workers that did not answer"
// @Failure 404 {object} schema.ModelUpgradeError "Nothing is kept"
// @Failure 409 {object} schema.ModelUpgradeError "A change of it runs, or a file is shared"
// @Router /api/previous-versions/{kind}/{name} [delete]
func DeletePreviousVersionEndpoint(s *previousversions.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		kind, name, err := previousTarget(c)
		if err == nil {
			err = s.Delete(c.Request().Context(), kind, name)
		}
		var away *galleryop.NodesAwayError
		if errors.As(err, &away) {
			return c.JSON(http.StatusOK, schema.DeletePreviousVersionsResponse{Deleted: 1, Error: away.Error()})
		}
		if err != nil {
			return previousError(c, err)
		}
		return c.JSON(http.StatusOK, schema.DeletePreviousVersionsResponse{Deleted: 1})
	}
}

// DeletePreviousVersionsEndpoint deletes every kept version.
// @Summary Delete every previous version that is kept
// @Description Frees the disk space of all of them. The installed versions do not change, and nothing can be rolled back until the next update. To keep none from now on, set keep_previous_versions to false in the settings.
// @Tags operations
// @Success 200 {object} schema.DeletePreviousVersionsResponse "How many were deleted; error says that some were not"
// @Router /api/previous-versions [delete]
func DeletePreviousVersionsEndpoint(s *previousversions.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		n, err := s.DeleteAll(c.Request().Context())
		res := schema.DeletePreviousVersionsResponse{Deleted: n}
		if err != nil {
			xlog.Error("Could not delete some previous versions", "error", err)
			res.Error = "some previous versions could not be deleted; see the server log"
			var away *galleryop.NodesAwayError
			if errors.As(err, &away) {
				res.Error = away.Error()
			}
		}
		return c.JSON(http.StatusOK, res)
	}
}

// ReleaseBackendHoldEndpoint ends the hold of a rolled-back backend.
// @Summary Let the automatic updates move a rolled-back backend again
// @Description A roll back holds a backend at its version: automatic updates leave it alone. This ends the hold. A model has the same with PUT /api/models/{name}/hold.
// @Tags backends
// @Param name path string true "Installed backend name"
// @Success 200 {object} schema.ReleaseBackendHoldResponse "Released"
// @Failure 404 {object} schema.ModelUpgradeError "Not installed"
// @Router /api/backends/release-hold/{name} [post]
func ReleaseBackendHoldEndpoint(s *previousversions.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		name, err := url.PathUnescape(c.Param("name"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, schema.ModelUpgradeError{Error: "invalid backend name"})
		}
		if err := s.ReleaseBackendHold(c.Request().Context(), name); err != nil {
			return previousError(c, err)
		}
		return c.JSON(http.StatusOK, schema.ReleaseBackendHoldResponse{Name: name})
	}
}

func previousTarget(c echo.Context) (kind, name string, err error) {
	name, err = url.PathUnescape(c.Param("name"))
	if err != nil {
		return "", "", previousversions.ErrBadKind
	}
	return c.Param("kind"), name, nil
}

func previousError(c echo.Context, err error) error {
	var unavailable *previousversions.ErrUnavailable
	switch {
	case errors.Is(err, previousversions.ErrBadKind):
		return c.JSON(http.StatusBadRequest, schema.ModelUpgradeError{Error: err.Error()})
	case errors.Is(err, gallery.ErrNoPreviousVersion):
		return c.JSON(http.StatusNotFound, schema.ModelUpgradeError{Error: "no previous version is kept", Code: string(gallery.UpgradeFailureNoPrevious)})
	case errors.Is(err, gallery.ErrBackendNotFound):
		return c.JSON(http.StatusNotFound, schema.ModelUpgradeError{Error: "the backend is not installed"})
	case errors.As(err, &unavailable):
		return c.JSON(http.StatusConflict, schema.ModelUpgradeError{Error: err.Error(), Code: unavailable.Reason})
	case upgraderun.CodeOf(err) == upgraderun.CodeRunActive:
		return c.JSON(http.StatusConflict, schema.ModelUpgradeError{Error: runActiveMessage, Code: upgraderun.CodeRunActive})
	case errors.Is(err, modelupdates.ErrNotUpgradable):
		return c.JSON(http.StatusNotFound, schema.ModelUpgradeError{Error: "no previous version is kept", Code: string(gallery.UpgradeFailureNoPrevious)})
	}
	return modelUpgradeError(c, err)
}
