package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
)

// maxBody bounds a question route's body.
const maxBody = 1 << 20

// registerQuestions serves the question routes: the pending questions of a
// root run or branch, an answer and a presence report.
func registerQuestions(mux *http.ServeMux, q *app.Questions, clock kernel.Clock, branches *actapp.BranchAccess) {
	h := questionRoutes{q: q, clock: clock, branches: branches}
	mux.HandleFunc("GET /runs/{id}/questions", h.pending)
	mux.HandleFunc("GET /branches/{id}/questions", h.pendingOnBranch)
	mux.HandleFunc("POST /questions/{id}/answer", h.answer)
	mux.HandleFunc("POST /questions/{id}/presence", h.presence)
}

type questionRoutes struct {
	q        *app.Questions
	clock    kernel.Clock
	branches *actapp.BranchAccess
}

type questionJSON struct {
	ID          domain.QuestionID       `json:"id"`
	Branch      string                  `json:"branch"`
	RootBranch  string                  `json:"root_branch"`
	Run         string                  `json:"run"`
	RootRun     string                  `json:"root_run"`
	ToolCallID  string                  `json:"tool_call_id"`
	Kind        domain.QuestionKind     `json:"kind"`
	Status      string                  `json:"status"`
	Prompts     []domain.Prompt         `json:"prompts,omitempty"`
	Prompt      json.RawMessage         `json:"prompt,omitempty"`
	Subject     *domain.ApprovalSubject `json:"subject,omitempty"`
	AskedAt     time.Time               `json:"asked_at"`
	Engaged     bool                    `json:"engaged,omitempty"`
	ExpiresInMS *int64                  `json:"expires_in_ms,omitempty"`
	TimeoutMS   int64                   `json:"timeout_ms,omitempty"`
}

// presenceJSON is one client's report on a question.
type presenceJSON struct {
	Client   string `json:"client"`
	Watching bool   `json:"watching"`
	Engaged  bool   `json:"engaged,omitempty"`
	Seq      int64  `json:"seq,omitempty"`
}

func (h questionRoutes) view(w app.Watched) questionJSON {
	q := w.Question
	in := q.Intent()
	v := questionJSON{
		ID:         q.ID(),
		Branch:     string(q.Branch()),
		RootBranch: string(q.RootBranch()),
		Run:        string(q.Run()),
		RootRun:    string(q.RootRun()),
		ToolCallID: q.WireCall(),
		Kind:       q.Kind(),
		Status:     runevent.QuestionPending,
		Prompts:    in.Prompts,
		Prompt:     app.ApprovalCard(q),
		Subject:    in.Subject,
		AskedAt:    q.AskedAt(),
		Engaged:    q.Engaged(),
	}
	if h.clock != nil {
		ev := app.QuestionStatusEvent(q, q.WireCall(), w.Presence, h.clock.Now())
		v.ExpiresInMS, v.TimeoutMS = ev.ExpiresInMS, ev.TimeoutMS
	}
	return v
}

func (h questionRoutes) pendingOnBranch(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](r.PathValue("id"))
	if err != nil {
		writeQuestionError(w, r, err)
		return
	}
	if err := checkBranch(r.Context(), h.branches, p.Owner, b); err != nil {
		writeQuestionError(w, r, questionErr(err))
		return
	}
	ws, err := h.q.PendingOnBranch(r.Context(), p, b)
	if err != nil {
		writeQuestionError(w, r, err)
		return
	}
	h.writeQuestions(w, ws)
}

func (h questionRoutes) pending(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	root, err := kernel.ParseID[kernel.RunID](r.PathValue("id"))
	if err != nil {
		writeQuestionError(w, r, err)
		return
	}
	ws, err := h.q.PendingUnder(r.Context(), p, root)
	if err != nil {
		writeQuestionError(w, r, err)
		return
	}
	h.writeQuestions(w, ws)
}

func (h questionRoutes) writeQuestions(w http.ResponseWriter, ws []app.Watched) {
	out := make([]questionJSON, 0, len(ws))
	for _, x := range ws {
		out = append(out, h.view(x))
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": out})
}

// answer replies 200 {outcome}.
func (h questionRoutes) answer(w http.ResponseWriter, r *http.Request) {
	var a domain.Answer
	onQuestion(w, r, &a, func(p kernel.Principal, id domain.QuestionID) (any, error) {
		o, err := h.q.Answer(r.Context(), p, id, a)
		return map[string]domain.Outcome{"outcome": o}, err
	})
}

func (h questionRoutes) presence(w http.ResponseWriter, r *http.Request) {
	var b presenceJSON
	onQuestion(w, r, &b, func(p kernel.Principal, id domain.QuestionID) (any, error) {
		return nil, h.q.ReportPresence(r.Context(), p, id,
			domain.ClientReport{Client: b.Client, Watching: b.Watching, Engaged: b.Engaged, Seq: b.Seq})
	})
}

// onQuestion decodes the body into v and runs fn on the path's question:
// 200 with fn's body, 204 without one, or the error's status.
func onQuestion(w http.ResponseWriter, r *http.Request, v any, fn func(kernel.Principal, domain.QuestionID) (any, error)) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := kernel.ParseID[domain.QuestionID](r.PathValue("id"))
	if err == nil {
		err = decodeLoose(r, v)
	}
	var body any
	if err == nil {
		body, err = fn(p, id)
	}
	switch {
	case err != nil:
		writeQuestionError(w, r, questionErr(err))
	case body == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, body)
	}
}

// principal returns the caller; a request without one is refused, never
// served as anyone.
func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", http.StatusText(http.StatusUnauthorized))
		return kernel.Principal{}, false
	}
	return p, true
}

// errBadRequest marks a body that does not decode.
var errBadRequest = errors.New("bad request")

// decodeLoose reads one JSON object of at most maxBody bytes into v,
// ignoring unknown fields.
func decodeLoose(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(v); err != nil {
		return fmt.Errorf("%w: body: %v", errBadRequest, err)
	}
	return nil
}

// errNotFound and errConflict carry a question error to its status.
var (
	errNotFound = errors.New("not found")
	errConflict = errors.New("conflict")
)

// questionErr is err in the question routes' statuses: a missing or
// foreign question 404, a settled one 409, a bad answer or report 400.
func questionErr(err error) error {
	switch {
	case errors.Is(err, app.ErrNotFound):
		return fmt.Errorf("%w: %w", errNotFound, err)
	case errors.Is(err, app.ErrAlreadySettled):
		return fmt.Errorf("%w: %w", errConflict, err)
	case errors.Is(err, domain.ErrInvalidAnswer), errors.Is(err, domain.ErrInvalidPresence):
		return fmt.Errorf("%w: %w", errBadRequest, err)
	}
	return err
}

// questionStatus is the status of a question route's error.
func questionStatus(err error) int {
	switch {
	case errors.Is(err, errNotFound):
		return http.StatusNotFound
	case errors.Is(err, errConflict):
		return http.StatusConflict
	case errors.Is(err, errBadRequest), errors.Is(err, kernel.ErrInvalidID):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// writeQuestionError writes err's status: a 400 says why, the rest only
// their status text; an unexpected error is logged.
func writeQuestionError(w http.ResponseWriter, r *http.Request, err error) {
	code := questionStatus(err)
	msg := http.StatusText(code)
	switch code {
	case http.StatusInternalServerError:
		slog.ErrorContext(r.Context(), "inbox/httpapi", "path", r.URL.Path, "err", err)
	case http.StatusBadRequest:
		msg = err.Error()
	}
	httpkit.WriteError(w, code, httpkit.StatusCode(code), msg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}
