package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
)

// TimeZonePath is where host mounts TimeZone, under /api/, in every form:
// local identity has no account routes, yet its user has a time zone.
const TimeZonePath = "/user/time-zone"

// timeZoneBody is the user's time zone, an IANA name, "" when unset.
type timeZoneBody struct {
	TimeZone string `json:"time_zone"`
}

// TimeZone serves GET and PUT of the caller's time zone at TimeZonePath.
func TimeZone(p *app.Profiles) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/time-zone", func(w http.ResponseWriter, r *http.Request) {
		pr, ok := identity.PrincipalFrom(r.Context())
		if !ok {
			httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "not authenticated")
			return
		}
		zone, err := p.TimeZone(r.Context(), pr.Owner)
		if err != nil {
			internalError(w, r, "failed to read the time zone", err)
			return
		}
		writeJSON(w, http.StatusOK, timeZoneBody{TimeZone: zone})
	})
	mux.HandleFunc("PUT /user/time-zone", func(w http.ResponseWriter, r *http.Request) {
		pr, ok := identity.PrincipalFrom(r.Context())
		if !ok {
			httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "not authenticated")
			return
		}
		var body timeZoneBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			httpkit.WriteError(w, http.StatusBadRequest, "bad_request", "body must be {\"time_zone\": \"<IANA name>\"}")
			return
		}
		switch err := p.SetTimeZone(r.Context(), pr, body.TimeZone); {
		case errors.Is(err, domain.ErrInvalidTimeZone):
			httpkit.WriteError(w, http.StatusBadRequest, "bad_request", "time_zone must be an IANA time zone name, such as Asia/Shanghai")
		case errors.Is(err, app.ErrVersionConflict):
			httpkit.WriteError(w, http.StatusConflict, "conflict", "the profile changed meanwhile; try again")
		case err != nil:
			internalError(w, r, "failed to store the time zone", err)
		default:
			writeJSON(w, http.StatusOK, body)
		}
	})
	return mux
}
