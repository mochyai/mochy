// Package httpapi is the execution's REST entry: status, lineage and
// cancel. POST /executions/{id}/cancel is the only stop entry; it also
// records a stop that arrives before the execution starts. host mounts it
// behind the identity middleware.
package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// Register adds the execution routes to mux.
func Register(mux *http.ServeMux, u *app.Service) {
	mux.HandleFunc("GET /executions/{id}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, func(p kernel.Principal, id kernel.ExecID) (any, error) {
			v, err := u.GetStatus(r.Context(), p, id)
			if err != nil {
				return nil, err
			}
			return statusBody(v), nil
		})
	})
	mux.HandleFunc("GET /executions/{id}/lineage", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, func(p kernel.Principal, id kernel.ExecID) (any, error) {
			rows, err := u.Lineage(r.Context(), p, id)
			if err != nil {
				return nil, err
			}
			return lineageBody(rows), nil
		})
	})
	mux.HandleFunc("POST /executions/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, func(p kernel.Principal, id kernel.ExecID) (any, error) {
			res, err := u.Cancel(r.Context(), app.CancelCmd{Owner: p.Owner, ID: id, Reason: domain.UserStop, PublicOnly: true})
			return cancelBody(res), err
		})
	})
	registerTasks(mux, u)
}

type outcome struct {
	Status      domain.Status `json:"status"`
	FailureKind string        `json:"failure_kind,omitempty"`
	Reason      string        `json:"reason,omitempty"`
}

func outcomeOf(o domain.Outcome) *outcome {
	if o.Status == "" {
		return nil
	}
	return &outcome{Status: o.Status, FailureKind: string(o.FailureKind), Reason: o.Reason}
}

type status struct {
	ID       kernel.ExecID   `json:"id"`
	Kind     domain.Kind     `json:"kind"`
	Parent   kernel.ExecID   `json:"parent,omitempty"`
	Root     kernel.ExecID   `json:"root"`
	Branch   kernel.BranchID `json:"branch"`
	RootRun  kernel.RunID    `json:"root_run"`
	Delivery domain.Delivery `json:"delivery"`
	State    domain.State    `json:"state"`
	Outcome  *outcome        `json:"outcome,omitempty"`
	EndedAt  *time.Time      `json:"ended_at,omitempty"`
}

func statusBody(v app.StatusView) status {
	s := status{ID: v.ID, Kind: v.Kind, Parent: v.Parent, Root: v.Root, Branch: v.Branch, RootRun: v.RootRun,
		Delivery: v.Delivery, State: v.State, Outcome: outcomeOf(v.Outcome)}
	if !v.EndedAt.IsZero() {
		at := v.EndedAt.UTC()
		s.EndedAt = &at
	}
	return s
}

type edge struct {
	Parent   kernel.ExecID   `json:"parent,omitempty"`
	Child    kernel.ExecID   `json:"child"`
	Branch   kernel.BranchID `json:"branch"`
	RootRun  kernel.RunID    `json:"root_run"`
	Delivery domain.Delivery `json:"delivery"`
	State    domain.State    `json:"state"`
	HasWork  bool            `json:"has_work"`
}

type lineage struct {
	Root  kernel.ExecID `json:"root"`
	Edges []edge        `json:"edges"`
}

func lineageBody(rows []domain.EdgeRow) lineage {
	l := lineage{Edges: make([]edge, len(rows))}
	for i, r := range rows {
		l.Root = r.Root
		l.Edges[i] = edge{Parent: r.Parent, Child: r.Child, Branch: r.Branch, RootRun: r.RootRun,
			Delivery: r.Delivery, State: r.State, HasWork: r.HasWork}
	}
	return l
}

// cancelled is the state a cancel left; early means it was recorded before
// the execution started.
type cancelled struct {
	Early   bool         `json:"early"`
	State   domain.State `json:"state,omitempty"`
	Outcome *outcome     `json:"outcome,omitempty"`
}

func cancelBody(r app.CancelResult) cancelled {
	return cancelled{Early: r.Early, State: r.State, Outcome: outcomeOf(r.Outcome)}
}

// serve parses {id}, runs fn for the request's Principal and writes its
// result as JSON with 200.
func serve(w http.ResponseWriter, r *http.Request, fn func(kernel.Principal, kernel.ExecID) (any, error)) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	id, err := kernel.ParseID[kernel.ExecID](r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body, err := fn(p, id)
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
		slog.ErrorContext(r.Context(), "execution/httpapi", "path", r.URL.Path, "err", err)
	}
	writeError(w, code, err.Error())
}

func statusOf(err error) int {
	switch {
	case errors.Is(err, app.ErrNotFound), errors.Is(err, app.ErrTaskNotFound):
		return http.StatusNotFound
	case errors.Is(err, kernel.ErrInvalidID):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func writeError(w http.ResponseWriter, code int, msg string) {
	if code == http.StatusInternalServerError {
		msg = http.StatusText(code) // internal detail stays in the server
	}
	httpkit.WriteError(w, code, httpkit.StatusCode(code), msg)
}
