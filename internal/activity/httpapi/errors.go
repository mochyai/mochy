package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "no authenticated caller")
	}
	return p, ok
}

// writeErr maps an error once: not found 404, version conflict 409, bad
// request 400; anything else is logged and answered 500.
func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, domain.ErrEntryNotFound):
		httpkit.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, domain.ErrVersionConflict):
		httpkit.WriteError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, errBadRequest), errors.Is(err, kernel.ErrInvalidPageCursor):
		httpkit.WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
	default:
		slog.ErrorContext(r.Context(), "activity: request failed", "path", r.URL.Path, "err", err)
		httpkit.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}
