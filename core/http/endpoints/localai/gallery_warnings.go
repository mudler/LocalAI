package localai

import (
	"encoding/json"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/gallery"
)

// GalleryWarningsHeader carries the gallery sources that could not be read
// when a listing is still answered. These endpoints return a bare JSON array,
// so the warnings travel in a header and the body keeps its shape. The value
// is a JSON list of {source, reason}; it holds names and short reasons only.
const GalleryWarningsHeader = "X-Gallery-Warnings"

func setGalleryWarnings(c echo.Context, failures []gallery.SourceFailure) {
	if len(failures) == 0 {
		return
	}
	if b, err := json.Marshal(failures); err == nil {
		c.Response().Header().Set(GalleryWarningsHeader, string(b))
	}
}
