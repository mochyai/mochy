package containers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/compat/kit"
)

type uploadMeta struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
}

// fail writes the upload's {code, error} body.
func fail(w http.ResponseWriter, status int, code, msg string) {
	kit.JSON(w, status, map[string]string{"code": code, "error": msg})
}

// uploadFile is POST /v1/files/upload?container_id=: the multipart field
// file goes into the work dir of the caller's running sandbox world. The
// answer names the path it was written to.
func (d *deps) uploadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("container_id"))
	if id == "" {
		fail(w, http.StatusBadRequest, "invalid_container", "container_id query parameter is required")
		return
	}
	if _, err := d.envs.Get(r.Context(), p, id); err != nil {
		d.uploadError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, d.upload)
	if err := r.ParseMultipartForm(d.upload); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", d.upload))
			return
		}
		fail(w, http.StatusBadRequest, "no_file", "failed to parse multipart form: "+err.Error())
		return
	}
	defer func() {
		if err := r.MultipartForm.RemoveAll(); err != nil {
			d.log.Warn("compat: remove upload parts", "err", err)
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		fail(w, http.StatusBadRequest, "no_file", "file field is required: "+err.Error())
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		fail(w, http.StatusInternalServerError, "upload_failed", "failed to read file: "+err.Error())
		return
	}
	name, dest, err := d.envs.Upload(r.Context(), p, id, header.Filename, bytes.NewReader(data))
	if err != nil {
		d.uploadError(w, err)
		return
	}
	contentType := header.Header.Get("Content-Type")
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	kit.JSON(w, http.StatusOK, struct {
		Meta    uploadMeta `json:"meta"`
		Message string     `json:"message"`
	}{uploadMeta{Name: name, Path: dest, Size: int64(len(data)), ContentType: contentType}, "File uploaded to " + dest})
}

// uploadError is the old upload's refusals, and the file browser's for a
// world that does not run or a machine.
func (d *deps) uploadError(w http.ResponseWriter, err error) {
	var denied *envapp.ErrSandboxDenied
	switch {
	case errors.Is(err, envapp.ErrSandboxLocked):
		fail(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.Is(err, envapp.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		fail(w, http.StatusNotFound, "invalid_container", "container not found")
	case errors.As(err, &denied):
		fail(w, http.StatusForbidden, "forbidden", denied.Error())
	case errors.Is(err, envapp.ErrSandboxNotRunning):
		fail(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, execenv.ErrUnsupported):
		fail(w, http.StatusNotImplemented, "not_configured", "upload to this environment is not available")
	default:
		d.log.Error("compat: upload to environment", "err", err)
		fail(w, http.StatusInternalServerError, "upload_failed", "failed to copy file to container: "+err.Error())
	}
}
