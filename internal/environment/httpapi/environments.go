package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

const defaultUploadLimit = 100 << 20

type envDetail struct {
	MachinePreview      bool     `json:"machine_preview,omitempty"`
	CPUCores            float64  `json:"cpu_cores,omitempty"`
	MemoryBytes         int64    `json:"memory_bytes,omitempty"`
	ID                  string   `json:"id"`
	WorldID             string   `json:"world_id,omitempty"`
	Kind                string   `json:"kind"`
	Lifecycle           string   `json:"lifecycle,omitempty"`
	Trust               string   `json:"trust,omitempty"`
	Tier                string   `json:"tier,omitempty"`
	Persistent          bool     `json:"persistent,omitempty"`
	IsDefault           bool     `json:"is_default,omitempty"`
	Profile             string   `json:"profile,omitempty"`
	CapabilityTier      string   `json:"capability_tier,omitempty"`
	StartupCmd          string   `json:"startup_cmd,omitempty"`
	Image               string   `json:"image"`
	State               string   `json:"state"`
	Status              string   `json:"status"`
	WorkDir             string   `json:"work_dir"`
	NetworkMode         string   `json:"network_mode"`
	OwnerID             string   `json:"owner_id,omitempty"`
	TreeID              string   `json:"tree_id,omitempty"`
	SourceTreeID        string   `json:"source_tree_id,omitempty"`
	SourceBranchID      string   `json:"source_branch_id,omitempty"`
	SourceTitle         string   `json:"source_title,omitempty"`
	Created             int64    `json:"created,omitempty"`
	LastActiveAt        int64    `json:"last_active_at,omitempty"`
	StoppedAt           int64    `json:"stopped_at,omitempty"`
	ReclaimAt           int64    `json:"reclaim_at,omitempty"`
	IdleTimeoutSec      int64    `json:"idle_timeout_sec,omitempty"`
	IdleSleepAt         int64    `json:"idle_sleep_at,omitempty"`
	StoppedRetentionSec int64    `json:"stopped_retention_sec,omitempty"`
	AutoDestroyAt       int64    `json:"auto_destroy_at,omitempty"`
	NeverAutoDestroy    bool     `json:"never_auto_destroy,omitempty"`
	ActiveHolds         []string `json:"active_holds,omitempty"`
	CanUpgradeSpec      bool     `json:"can_upgrade_spec,omitempty"`
	Name                string   `json:"name,omitempty"`
	OS                  string   `json:"os,omitempty"`
	Arch                string   `json:"arch,omitempty"`
	Hostname            string   `json:"hostname,omitempty"`
}

func worldTierLabel(trust string, persistent, isDefault bool) string {
	switch {
	case trust == "isolated":
		return "isolated"
	case persistent && isDefault:
		return "primary"
	case persistent:
		return "persistent"
	default:
		return trust
	}
}

func detailOf(e app.Environment) envDetail {
	if v := e.Sandbox; v != nil {
		var created, lastActive, stopped, reclaim, idleSleepAt, autoDestroyAt int64
		if !v.Created.IsZero() {
			created = v.Created.Unix()
		}
		if !v.LastActiveAt.IsZero() {
			lastActive = v.LastActiveAt.Unix()
		}
		if !v.StoppedAt.IsZero() {
			stopped = v.StoppedAt.Unix()
		}
		if !v.ReclaimAt.IsZero() {
			reclaim = v.ReclaimAt.Unix()
		}
		if !v.IdleSleepAt.IsZero() {
			idleSleepAt = v.IdleSleepAt.Unix()
		}
		if !v.AutoDestroyAt.IsZero() {
			autoDestroyAt = v.AutoDestroyAt.Unix()
		}
		var holds []string
		for _, hk := range v.ActiveHolds {
			holds = append(holds, string(hk))
		}
		return envDetail{
			ID:                  v.ID,
			WorldID:             v.WorldID,
			Kind:                "container",
			Lifecycle:           v.Lifecycle,
			Trust:               string(v.Trust),
			Tier:                worldTierLabel(string(v.Trust), v.Persistent, v.IsDefault),
			Persistent:          v.Persistent,
			IsDefault:           v.IsDefault,
			Profile:             string(v.Profile),
			CPUCores:            float64(v.NanoCPUs) / 1e9,
			MemoryBytes:         v.MemoryBytes,
			CapabilityTier:      string(v.CapabilityTier),
			StartupCmd:          v.StartupCmd,
			Image:               v.Image,
			State:               v.State,
			Status:              v.Status,
			WorkDir:             v.WorkDir,
			NetworkMode:         v.Network,
			OwnerID:             string(v.Owner),
			TreeID:              string(v.Tree),
			SourceTreeID:        string(v.SourceTreeID),
			SourceBranchID:      string(v.SourceBranchID),
			SourceTitle:         v.SourceTitle,
			Created:             created,
			LastActiveAt:        lastActive,
			StoppedAt:           stopped,
			ReclaimAt:           reclaim,
			IdleTimeoutSec:      v.IdleTimeoutSec,
			IdleSleepAt:         idleSleepAt,
			StoppedRetentionSec: v.StoppedRetentionSec,
			AutoDestroyAt:       autoDestroyAt,
			NeverAutoDestroy:    v.NeverAutoDestroy,
			ActiveHolds:         holds,
			CanUpgradeSpec:      v.CanUpgradeSpec,
			Name:                v.Name,
		}
	}
	m := e.Machine
	d := envDetail{
		ID:               string(m.ID),
		Kind:             "user_machine",
		MachinePreview:   machinedomain.SupportsPreview(m.Origin, m.ProtocolVersion, m.Capabilities),
		WorkDir:          m.Meta.WorkDir,
		State:            "offline",
		Status:           "offline",
		OwnerID:          string(m.Owner),
		Name:             m.Name,
		OS:               m.Capabilities.OS,
		Arch:             m.Capabilities.Arch,
		Hostname:         m.Meta.Hostname,
		NeverAutoDestroy: true,
	}
	if m.Presence == machinedomain.PresenceOnline {
		d.State, d.Status = "running", "online"
	}
	if d.Name == "" {
		d.Name = d.Hostname
	}
	return d
}

func (h handler) listEnvironments(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	envs, err := h.u.Environments.List(r.Context(), p)
	if err != nil {
		h.logger().ErrorContext(r.Context(), "environment: list environments", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "failed to list environments")
		return
	}
	out := make([]envDetail, 0, len(envs))
	for _, e := range envs {
		out = append(out, detailOf(e))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h handler) inspectEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	e, err := h.u.Environments.Get(r.Context(), p, r.PathValue("id"))
	var denied *app.ErrSandboxDenied
	switch {
	case errors.Is(err, app.ErrUnknownEnvironment):
		writeError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.Is(err, app.ErrSandboxLocked):
		writeError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied):
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
	case err != nil:
		h.logger().ErrorContext(r.Context(), "environment: inspect environment", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "failed to inspect environment")
	default:
		writeJSON(w, http.StatusOK, detailOf(e))
	}
}

type uploadMeta struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
}

func (h handler) uploadLimit() int64 {
	if h.u.UploadLimit > 0 {
		return h.u.UploadLimit
	}
	return defaultUploadLimit
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func isMaxBytes(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge)
}

func (h handler) uploadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_container", "environment id is required")
		return
	}
	if _, err := h.u.Environments.Get(r.Context(), p, id); err != nil {
		h.uploadError(w, r, err)
		return
	}
	limit := h.uploadLimit()
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		if isMaxBytes(err) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
			return
		}
		writeError(w, http.StatusBadRequest, "no_file", "failed to parse multipart form: "+err.Error())
		return
	}
	var part *multipart.Part
	for {
		next, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if isMaxBytes(err) {
				writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
				return
			}
			writeError(w, http.StatusBadRequest, "no_file", "failed to parse multipart form: "+err.Error())
			return
		}
		if next.FormName() == "file" {
			part = next
			break
		}
		if err := next.Close(); err != nil {
			h.logger().WarnContext(r.Context(), "environment: close skipped upload part", "err", err)
		}
	}
	if part == nil {
		writeError(w, http.StatusBadRequest, "no_file", "file field is required")
		return
	}
	defer func() {
		if err := part.Close(); err != nil {
			h.logger().WarnContext(r.Context(), "environment: close upload part", "err", err)
		}
	}()
	var sniff [512]byte
	headN, headErr := io.ReadFull(part, sniff[:])
	if headErr != nil && !errors.Is(headErr, io.EOF) && !errors.Is(headErr, io.ErrUnexpectedEOF) {
		if isMaxBytes(headErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
			return
		}
		h.logger().ErrorContext(r.Context(), "environment: read upload", "err", headErr)
		writeError(w, http.StatusInternalServerError, "upload_failed", "failed to read file")
		return
	}
	head := sniff[:headN]
	cr := &countingReader{r: io.MultiReader(bytes.NewReader(head), part)}
	name, dest, err := h.u.Environments.Upload(r.Context(), p, id, part.FileName(), cr)
	if err != nil {
		if isMaxBytes(err) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
			return
		}
		h.uploadError(w, r, err)
		return
	}
	contentType := part.Header.Get("Content-Type")
	if contentType == "" {
		contentType = http.DetectContentType(head)
	}
	writeJSON(w, http.StatusOK, struct {
		Meta    uploadMeta `json:"meta"`
		Message string     `json:"message"`
	}{
		Meta:    uploadMeta{Name: name, Path: dest, Size: cr.n, ContentType: contentType},
		Message: "File uploaded to " + dest,
	})
}

func (h handler) uploadError(w http.ResponseWriter, r *http.Request, err error) {
	var denied *app.ErrSandboxDenied
	switch {
	case errors.Is(err, app.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		writeError(w, http.StatusNotFound, "invalid_container", "container not found")
	case errors.Is(err, app.ErrSandboxLocked):
		writeError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied):
		writeError(w, http.StatusForbidden, "forbidden", denied.Error())
	case errors.Is(err, app.ErrSandboxNotRunning):
		writeError(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, execenv.ErrOffline):
		writeError(w, http.StatusConflict, "machine_offline", "machine is offline")
	case errors.Is(err, execenv.ErrUnsupported):
		writeError(w, http.StatusNotImplemented, "not_configured", "upload to this environment is not available")
	default:
		h.logger().ErrorContext(r.Context(), "environment: upload", "err", err)
		writeError(w, http.StatusInternalServerError, "upload_failed", "failed to upload file")
	}
}
