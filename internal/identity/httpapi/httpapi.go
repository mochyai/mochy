// Package httpapi serves signed-in account routes on the deployment's own
// profile: /auth/userinfo, and avatar upload, delete and read under /user/.
// host mounts them, behind the identity middleware, for a deployment with an
// interactive login. The user's time zone (TimeZone) is mounted in every form.
package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
)

// avatarID allows standard OIDC subject characters while getAvatar still
// rejects path-traversal segments ("." / "..").
var avatarID = regexp.MustCompile(`^[a-zA-Z0-9_.:|@-]+$`)

// Account implements identity.AccountRoutes.
type Account struct{ profiles *app.Profiles }

var _ identity.AccountRoutes = Account{}

func New(p *app.Profiles) Account { return Account{profiles: p} }

// AccountRoutes are the routes and the patterns host mounts them at.
func (a Account) AccountRoutes() ([]string, http.Handler) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/userinfo", a.userinfo)
	mux.HandleFunc("POST /user/avatar", a.uploadAvatar)
	mux.HandleFunc("DELETE /user/avatar", a.deleteAvatar)
	mux.HandleFunc("GET /user/{id}/avatar", a.getAvatar)
	return []string{"/auth/userinfo", "/user/"}, mux
}

// userinfoBody is the old /auth/userinfo body. The name is the
// deployment's; email is what the IdP reported at login; is_admin is the
// server's allowlist verdict. picture stays empty: the frontend reads the
// avatar by sub.
type userinfoBody struct {
	Sub               string `json:"sub"`
	Email             string `json:"email"`
	EmailVerified     bool   `json:"email_verified"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Picture           string `json:"picture"`
	IsAdmin           bool   `json:"is_admin"`
}

func (a Account) userinfo(w http.ResponseWriter, r *http.Request) {
	pr, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "not authenticated")
		return
	}
	ext, _ := identity.ExternalFrom(r.Context())
	writeJSON(w, http.StatusOK, userinfoBody{Sub: pr.Subject, Email: ext.Profile.Email,
		EmailVerified: ext.Profile.EmailVerified, Name: pr.DisplayName, IsAdmin: pr.Admin})
}

// uploadAvatar takes the old multipart "file" field. Its type is sniffed
// from the bytes, so only a real image is kept.
func (a Account) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	pr, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "not authenticated")
		return
	}
	limit := domain.DefaultAvatarPolicy.MaxBytes
	r.Body = http.MaxBytesReader(w, r.Body, limit+64<<10)
	f, _, err := r.FormFile("file")
	if err != nil {
		httpkit.WriteError(w, http.StatusBadRequest, "bad_request", "missing avatar file")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		httpkit.WriteError(w, http.StatusBadRequest, "bad_request", "failed to read avatar")
		return
	}
	switch err := a.profiles.SetAvatar(r.Context(), pr, http.DetectContentType(data), data); {
	case errors.Is(err, domain.ErrAvatarRejected):
		httpkit.WriteError(w, http.StatusBadRequest, "bad_request", "avatar must be a png, jpeg, gif or webp image up to 5 MB")
	case err != nil:
		internalError(w, r, "failed to store avatar", err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

func (a Account) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	pr, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "not authenticated")
		return
	}
	if err := a.profiles.ClearAvatar(r.Context(), pr); err != nil {
		internalError(w, r, "failed to delete avatar", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// getAvatar reads the avatar of the deployment's subject id, as the old
// route read any user's from the IdP.
func (a Account) getAvatar(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ext, ok := identity.ExternalFrom(r.Context())
	if !avatarID.MatchString(id) || id == "." || id == ".." || strings.Contains(id, "..") || !ok {
		http.NotFound(w, r)
		return
	}
	rc, ct, err := a.profiles.Avatar(r.Context(), domain.SubjectRef{Issuer: domain.IssuerID(ext.Issuer), Subject: id})
	switch {
	case errors.Is(err, app.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		internalError(w, r, "failed to read avatar", err)
		return
	}
	defer rc.Close()
	if !domain.AvatarContentTypeAllowed(ct, domain.DefaultAvatarPolicy) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if _, err := io.Copy(w, rc); err != nil {
		slog.WarnContext(r.Context(), "identity/httpapi: avatar stream interrupted", "err", err)
	}
}

// internalError answers a failure the caller cannot act on with a 500
// saying only msg; its cause is logged, the one place it is recorded.
func internalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	slog.ErrorContext(r.Context(), "identity/httpapi", "path", r.URL.Path, "err", err)
	httpkit.WriteError(w, http.StatusInternalServerError, "internal_error", msg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}
