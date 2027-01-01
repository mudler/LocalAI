package localai

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/modeladmin"
)

// InstallModelFileRequest is the body of POST /api/models/files.
type InstallModelFileRequest struct {
	// URI is an https URL of the file (a Hugging Face resolve URL is one).
	URI string `json:"uri"`
	// Path is the target, relative to the models directory.
	Path string `json:"path"`
	// SHA256 is the expected hex digest of the file. Optional.
	SHA256 string `json:"sha256,omitempty"`
	// MaxBytes caps the size of the file. Default 2 GiB, at most 8 GiB.
	MaxBytes int64 `json:"max_bytes,omitempty"`
	// Overwrite replaces an existing file.
	Overwrite bool `json:"overwrite,omitempty"`
}

// InstallModelFileResponse describes the file that was written.
type InstallModelFileResponse struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// ListModelFilesResponse is the answer of GET /api/models/files.
type ListModelFilesResponse struct {
	// Folder is the folder that was listed; empty for the whole directory.
	Folder string           `json:"folder,omitempty"`
	Files  []ModelFileEntry `json:"files"`
	// Truncated says that more files match than Files holds.
	Truncated bool `json:"truncated"`
	// NextOffset is the offset of the next page when truncated is true.
	NextOffset int `json:"next_offset,omitempty"`
}

// ModelFileEntry is one file of the models directory.
type ModelFileEntry struct {
	// Path is relative to the models directory.
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	// LoRA is yes, no or unknown, read from the content of the file.
	LoRA string `json:"lora" enums:"yes,no,unknown"`
}

// ListModelFilesEndpoint lists the files under the models directory.
//
//	@Summary	List the files of the models directory
//	@Description	Returns the relative path, size and LoRA status of the files under the models directory, in all sub-folders, ordered by folder and name. The LoRA status (yes, no or unknown) comes from the tensor names and metadata in the safetensors or GGUF header, not from the file name; LoHa and LoKr adapters count as yes, and pickle formats are unknown. Filters apply before offset and limit. Hidden entries, unfinished downloads and symbolic links that lead out of the models directory are left out. A folder that does not exist has no files.
//	@Tags		models
//	@Param		folder	query	string	false	"Folder relative to the models directory"
//	@Param		extension	query	string	false	"Only files with this extension"
//	@Param		name	query	string	false	"Only files whose name contains this text, any letter case"
//	@Param		lora	query	string	false	"Only files with this LoRA status"	Enums(yes, no, unknown)
//	@Param		offset	query	int		false	"Matching files to skip"
//	@Param		limit	query	int		false	"Maximum number of files (default 200, at most 1000)"
//	@Success	200	{object}	localai.ListModelFilesResponse
//	@Failure	400	{object}	schema.ErrorResponse
//	@Failure	403	{object}	schema.ErrorResponse
//	@Failure	500	{object}	schema.ErrorResponse
//	@Router		/api/models/files [get]
func ListModelFilesEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		numbers := map[string]int{"offset": 0, "limit": 0}
		for key := range numbers {
			v := c.QueryParam(key)
			if v == "" {
				continue
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				return modelFileError(c, http.StatusBadRequest, key+" must be a number")
			}
			numbers[key] = n
		}
		res, err := modeladmin.ListModelFiles(c.Request().Context(), appConfig.SystemState.Model.ModelsPath, modeladmin.ModelFileListRequest{
			Folder:    c.QueryParam("folder"),
			Extension: c.QueryParam("extension"),
			Name:      c.QueryParam("name"),
			LoRA:      modeladmin.LoRAStatus(c.QueryParam("lora")),
			Offset:    numbers["offset"],
			Limit:     numbers["limit"],
		})
		if err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, modeladmin.ErrModelFileInvalid):
				status = http.StatusBadRequest
			case errors.Is(err, modeladmin.ErrPathNotTrusted):
				status = http.StatusForbidden
			}
			return modelFileError(c, status, err.Error())
		}
		out := ListModelFilesResponse{Folder: res.Folder, Truncated: res.Truncated, NextOffset: res.NextOffset, Files: make([]ModelFileEntry, 0, len(res.Files))}
		for _, f := range res.Files {
			out.Files = append(out.Files, ModelFileEntry{Path: f.Path, Bytes: f.Bytes, LoRA: string(f.LoRA)})
		}
		return c.JSON(http.StatusOK, out)
	}
}

// InstallModelFileEndpoint fetches one weight file into the models directory.
//
//	@Summary	Download one weight file into the models directory
//	@Description	Fetches a file such as a LoRA adapter (.safetensors) from an https URL on a public host into a path under the models directory. The path must be relative, must not contain "..", and must end in a weight extension (.safetensors, .gguf, .bin, .pt, .pth, .ckpt, .onnx). An existing file is not replaced unless overwrite is true. The size is checked against max_bytes (default 2 GiB, at most 8 GiB) before and after the download. The call returns when the download ends.
//	@Tags		models
//	@Param		request	body	localai.InstallModelFileRequest	true	"Source and target"
//	@Success	200	{object}	localai.InstallModelFileResponse
//	@Failure	400	{object}	schema.ErrorResponse
//	@Failure	403	{object}	schema.ErrorResponse
//	@Failure	409	{object}	schema.ErrorResponse
//	@Failure	413	{object}	schema.ErrorResponse
//	@Failure	500	{object}	schema.ErrorResponse
//	@Router		/api/models/files [post]
func InstallModelFileEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		var in InstallModelFileRequest
		if err := c.Bind(&in); err != nil {
			return modelFileError(c, http.StatusBadRequest, "invalid request body: "+err.Error())
		}
		res, err := modeladmin.InstallModelFile(c.Request().Context(), appConfig.SystemState.Model.ModelsPath, modeladmin.ModelFileRequest{
			URI: in.URI, Path: in.Path, SHA256: in.SHA256, MaxBytes: in.MaxBytes, Overwrite: in.Overwrite,
		}, modeladmin.ModelFileFetcher{})
		if err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, modeladmin.ErrModelFileInvalid):
				status = http.StatusBadRequest
			case errors.Is(err, modeladmin.ErrPathNotTrusted):
				status = http.StatusForbidden
			case errors.Is(err, modeladmin.ErrModelFileExists):
				status = http.StatusConflict
			case errors.Is(err, modeladmin.ErrModelFileTooLarge):
				status = http.StatusRequestEntityTooLarge
			}
			return modelFileError(c, status, err.Error())
		}
		return c.JSON(http.StatusOK, InstallModelFileResponse{Path: res.Path, Bytes: res.Bytes, SHA256: res.SHA256})
	}
}

func modelFileError(c echo.Context, status int, msg string) error {
	return c.JSON(status, schema.ErrorResponse{
		Error: &schema.APIError{Message: msg, Code: status, Type: "invalid_request_error"},
	})
}
