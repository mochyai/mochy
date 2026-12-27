// Package httpapi is the monitor's HTTP entry: the session panel lists a
// conversation's monitors and cancels one. Both are the principal's own,
// reached through the user's conversation (root tree) the panel shows.
package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
)

type listBody struct {
	Monitors []domain.View `json:"monitors"`
}

// Register adds the monitor routes to mux.
func Register(mux *http.ServeMux, svc *app.Service) {
	mux.HandleFunc("GET /trees/{tree}/monitors", func(w http.ResponseWriter, r *http.Request) {
		serveTree(w, r, func(reach domain.Reach) (any, error) {
			ms, err := svc.List(r.Context(), reach)
			if err != nil {
				return nil, err
			}
			body := listBody{Monitors: make([]domain.View, 0, len(ms))}
			for _, m := range ms {
				body.Monitors = append(body.Monitors, m.View())
			}
			return body, nil
		})
	})
	mux.HandleFunc("POST /trees/{tree}/monitors/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		serveTree(w, r, func(reach domain.Reach) (any, error) {
			m, err := svc.Stop(r.Context(), reach, domain.ID(r.PathValue("id")))
			if err != nil {
				return nil, err
			}
			return m.View(), nil
		})
	})
}

// serveTree answers with fn's body for the principal's reach over the
// conversation {tree}: only monitors of that owner whose root tree it is.
func serveTree(w http.ResponseWriter, r *http.Request, fn func(domain.Reach) (any, error)) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	tree, err := kernel.ParseID[kernel.TreeID](r.PathValue("tree"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body, err := fn(domain.Reach{Owner: p.Owner, Tree: tree, Root: true})
	if err != nil {
		fail(w, r, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, body)
}

// fail answers err with its status; a 500 keeps its cause in the server
// log, the one place it is recorded.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	code := statusOf(err)
	if code == http.StatusInternalServerError {
		slog.ErrorContext(r.Context(), "monitor/httpapi", "path", r.URL.Path, "err", err)
	}
	writeError(w, code, err.Error())
}

func statusOf(err error) int {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func writeError(w http.ResponseWriter, code int, msg string) {
	switch code {
	case http.StatusInternalServerError:
		msg = http.StatusText(code) // internal detail stays in the server
	case http.StatusNotFound:
		msg = "monitor not found"
	}
	httpkit.WriteError(w, code, httpkit.StatusCode(code), msg)
}
