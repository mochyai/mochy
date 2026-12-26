package httpapi

import (
	"errors"
	"net/http"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/httpkit"
)

type createEnvBody struct {
	Name                        string `json:"name"`
	Trust                       string `json:"trust"`
	Persistent                  bool   `json:"persistent"`
	ConfirmAdditionalPersistent bool   `json:"confirm_additional_persistent"`
	Profile                     string `json:"profile"`
	CapabilityTier              string `json:"capability_tier"`
	Image                       string `json:"image"`
	StartupCmd                  string `json:"startup_cmd"`
}

type renameEnvBody struct {
	Name string `json:"name"`
}

type upgradeSpecBody struct {
	Profile        string  `json:"profile"`
	CapabilityTier string  `json:"capability_tier"`
	Image          string  `json:"image"`
	StartupCmd     *string `json:"startup_cmd"`
}

type busyErrorJSON struct {
	httpkit.ErrorBody
	ActiveHolds []string `json:"active_holds,omitempty"`
}

func (h handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	var body createEnvBody
	if !h.decodeStrict(w, r, &body) {
		return
	}
	wv, err := lc.CreateUserWorld(r.Context(), p, app.CreateWorldReq{
		Name:                        body.Name,
		Trust:                       domain.Trust(body.Trust),
		Persistent:                  body.Persistent,
		ConfirmAdditionalPersistent: body.ConfirmAdditionalPersistent,
		Profile:                     domain.Profile(body.Profile),
		CapabilityTier:              domain.CapabilityTier(body.CapabilityTier),
		Image:                       body.Image,
		StartupCmd:                  body.StartupCmd,
	})
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, detailOfUserWorld(wv))
}

func (h handler) renameEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	var body renameEnvBody
	if !h.decodeStrict(w, r, &body) {
		return
	}
	wv, err := lc.RenameWorld(r.Context(), p, r.PathValue("id"), body.Name)
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detailOfUserWorld(wv))
}

func (h handler) upgradeEnvironmentSpec(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	var body upgradeSpecBody
	if !h.decodeStrict(w, r, &body) {
		return
	}
	updated, err := lc.UpgradeSpec(r.Context(), p, app.UpgradeSpecReq{
		WorldID:        r.PathValue("id"),
		Profile:        domain.Profile(body.Profile),
		CapabilityTier: domain.CapabilityTier(body.CapabilityTier),
		Image:          body.Image,
		StartupCmd:     body.StartupCmd,
	})
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	wv, err := lc.GetUserWorld(r.Context(), p, updated.ID)
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detailOfUserWorld(wv))
}

func (h handler) wakeEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	wv, err := lc.Wake(r.Context(), p, r.PathValue("id"))
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detailOfUserWorld(wv))
}

func (h handler) sleepEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	stopped, err := lc.Sleep(r.Context(), p, r.PathValue("id"), true)
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	wv, err := lc.GetUserWorld(r.Context(), p, stopped.ID)
	if err != nil {
		h.worldError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detailOfUserWorld(wv))
}

func (h handler) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	lc := h.u.Environments.Lifecycle()
	if lc == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "sandbox lifecycle is not configured")
		return
	}
	confirm := r.URL.Query().Get("confirm") == "true"
	if err := lc.Delete(r.Context(), p, r.PathValue("id"), confirm); err != nil {
		h.worldError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func detailOfUserWorld(wv app.UserWorldView) envDetail {
	sb := app.ViewOfUserWorld(wv)
	return detailOf(app.Environment{Sandbox: &sb})
}

func (h handler) worldError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		denied *app.ErrSandboxDenied
		busy   *app.ErrWorldBusyDetails
	)
	switch {
	case errors.Is(err, app.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound), errors.Is(err, domain.ErrWorldReclaimed):
		writeError(w, http.StatusNotFound, "container_not_found", "environment not found")
	case errors.Is(err, app.ErrSandboxLocked):
		writeError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied), errors.Is(err, domain.ErrIsolatedBoundaryRefused):
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, app.ErrPolicyDenied):
		writeError(w, http.StatusForbidden, "policy_denied", err.Error())
	case errors.Is(err, app.ErrAdditionalPersistentConfirm):
		writeError(w, http.StatusConflict, "confirm_additional_persistent_required", err.Error())
	case errors.Is(err, app.ErrDeleteConfirmRequired):
		writeError(w, http.StatusConflict, "confirm_delete_required", err.Error())
	case errors.Is(err, domain.ErrLegacyNoVolumeUpgrade):
		writeError(w, http.StatusConflict, "legacy_no_volume_upgrade", err.Error())
	case errors.As(err, &busy):
		holds := make([]string, 0, len(busy.ActiveHolds))
		for _, hk := range busy.ActiveHolds {
			holds = append(holds, string(hk))
		}
		writeJSON(w, http.StatusConflict, busyErrorJSON{
			ErrorBody:   httpkit.ErrorBody{Code: "world_busy", Message: "environment has active operations"},
			ActiveHolds: holds,
		})
	case errors.Is(err, domain.ErrWorldBusy):
		writeError(w, http.StatusConflict, "world_busy", err.Error())
	case errors.Is(err, domain.ErrInvalidWorld), errors.Is(err, domain.ErrInvalidBoundary):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, app.ErrNoSandbox), errors.Is(err, domain.ErrIsolationRequiresSandbox), errors.Is(err, app.ErrIsolationUnavailable):
		writeError(w, http.StatusServiceUnavailable, "sandbox_unavailable", err.Error())
	default:
		h.logger().ErrorContext(r.Context(), "environment: world operation failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}
