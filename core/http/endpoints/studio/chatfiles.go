package studio

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// ChatFiles lists the files of a chat.
// @Summary List the files of a chat.
// @Description The files that belong to one conversation: the files in its folder under Chats (attached by the user, or written there), and the files its turns created or changed elsewhere in the user's home folder. Paths are the current ones, so they follow a rename of the chat. Each file has a kind: deliverable, or working for a script, a log or a draft the chat made on the way (in its work folder Chats/<chat>/work, or a helper file elsewhere). The model gets the same list in its prompt at every turn. A files event on the chat's event stream says that the list may have changed.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsChatFileList "The files of the chat"
// @Router /api/chats/{id}/files [get]
func (h *Handlers) ChatFiles(c echo.Context) error {
	cf, err := h.svc.ChatFiles(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsChatFileList{Files: make([]schema.ChatsChatFile, 0, len(cf.Files)), Folder: cf.Folder, Stale: cf.Stale}
	if cf.Folder != "" {
		out.FolderPath = homePath(strings.TrimSuffix(cf.Folder, "/"))
	}
	for _, f := range cf.Files {
		item := schema.ChatsChatFile{
			Name: f.Name, Path: homePath(f.GuestPath), GuestPath: f.GuestPath, Size: f.Size, Mime: f.Mime,
			Origin: string(f.Origin), Changed: f.Changed, Turn: f.Turn, Media: f.Media, Kind: f.Kind,
		}
		if !f.At.IsZero() {
			at := f.At.UTC()
			item.At = &at
		}
		out.Files = append(out.Files, item)
	}
	return c.JSON(http.StatusOK, out)
}

// homePath turns a guest path in the home mount into a path of the files API.
func homePath(guest string) string {
	return strings.TrimPrefix(guest, session.GuestRoot+"/"+session.GuestHome)
}

// ChatOutput downloads one published stream as data, never inline HTML.
// @Summary Download a chat output.
// @Description Downloads one output that an add-on published to the chat. The response is application/octet-stream with an attachment disposition, never inline HTML. An output that does not exist gets 404.
// @Tags chats
// @Param id path string true "conversation id"
// @Param file path string true "output id"
// @Param name path string true "file name"
// @Produce octet-stream
// @Success 200 {file} binary "The output"
// @Router /api/chats/{id}/output/{file}/{name} [get]
func (h *Handlers) ChatOutput(c echo.Context) error {
	ctx := c.Request().Context()
	x, err := h.svc.ChatAccess(ctx, userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	err = h.svc.Files().DownloadOutput(ctx, x.Actor(), files.OutputPrefix+c.Param("file")+"/"+c.Param("name"), c.Response())
	if err != nil && !c.Response().Committed {
		return failFor(c, session.ErrNotFound)
	}
	return err
}
