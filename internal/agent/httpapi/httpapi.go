// Package httpapi is the agent REST entry: the agent list and user presets,
// a tree's agent draft with promote and save-as, and the skill list. Each
// route calls one use case; host mounts the handler behind authentication.
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
)

// UseCases are the use cases the routes call.
type UseCases struct {
	ListAgents           *app.ListAgents
	GetAgent             *app.GetAgent
	CreatePreset         *app.CreatePreset
	UpdatePreset         *app.UpdatePreset
	PatchPresetOverrides *app.PatchPresetOverrides
	DeletePreset         *app.DeletePreset
	GetDraft             *app.GetDraft
	EditDraft            *app.EditDraft
	DiscardDraft         *app.DiscardDraft
	PromoteDraft         *app.PromoteDraft
	SaveDraftAs          *app.SaveDraftAs
	ListSkills           *app.ListSkills
	// ReorderPresets serves POST /agents/reorder; nil leaves the route out.
	ReorderPresets *app.ReorderPresets
	// DefaultConfig populates default_config on GET /agents when wired.
	DefaultConfig *app.DefaultConfig
	// DefaultModel is the fallback client model key on default_config.
	DefaultModel string
	// Models translates between catalog model IDs and client keys on agent specs.
	Models *modelapp.Catalog
	// ClientGroups are tool groups every run receives automatically, omitted
	// from switchable tool lists in agent specs and default_config.
	ClientGroups []string
}

// Register adds the agent routes to mux. The request ctx must carry the
// Principal identity's middleware put there.
func Register(mux *http.ServeMux, u UseCases) {
	h := handler{u}
	mux.HandleFunc("GET /agents", h.listAgents)
	mux.HandleFunc("POST /agents", h.createPreset)
	mux.HandleFunc("GET /agents/{id}", h.getAgent)
	mux.HandleFunc("PUT /agents/{id}", h.updatePreset)
	mux.HandleFunc("PATCH /agents/{id}", h.patchPresetOverrides)
	mux.HandleFunc("DELETE /agents/{id}", h.deletePreset)
	mux.HandleFunc("GET /trees/{tree}/agent-draft", h.getDraft)
	mux.HandleFunc("PUT /trees/{tree}/agent-draft", h.editDraft)
	mux.HandleFunc("DELETE /trees/{tree}/agent-draft", h.discardDraft)
	mux.HandleFunc("POST /trees/{tree}/agent-draft/promote", h.promoteDraft)
	mux.HandleFunc("POST /trees/{tree}/agent-draft/save-as", h.saveDraftAs)
	mux.HandleFunc("GET /skills", h.listSkills)
	mux.HandleFunc("GET /skills/{name}", h.getSkill)
	if u.ReorderPresets != nil {
		mux.HandleFunc("POST /agents/reorder", h.reorderPresets)
	}
}

type handler struct{ u UseCases }

// maxBody bounds a request body so large agent prompts fit cleanly.
const maxBody = 16 << 20

// errBadRequest is a malformed path, query or body.
var errBadRequest = errors.New("agent: bad request")

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "no authenticated caller")
	}
	return p, ok
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v); err != nil {
		writeErr(w, r, errors.Join(errBadRequest, err))
		return false
	}
	return true
}

func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, r, errors.Join(errBadRequest, err))
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeErr(w, r, errors.Join(errBadRequest, errors.New("trailing data")))
		return false
	}
	return true
}

func treeParam(w http.ResponseWriter, r *http.Request) (kernel.TreeID, bool) {
	t, err := kernel.ParseID[kernel.TreeID](r.PathValue("tree"))
	if err != nil {
		writeErr(w, r, errors.Join(errBadRequest, err))
		return "", false
	}
	return t, true
}

// versionQuery reads the required ?version= of a DELETE.
func versionQuery(w http.ResponseWriter, r *http.Request) (int64, bool) {
	v, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil || v < 1 {
		writeErr(w, r, errors.Join(errBadRequest, errors.New("version must be a positive integer")))
		return 0, false
	}
	return v, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}

// errorCodes maps the agent errors onto a status and a stable code.
var errorCodes = []struct {
	err    error
	status int
	code   string
}{
	{errBadRequest, http.StatusBadRequest, "bad_request"},
	{domain.ErrInvalidOrder, http.StatusBadRequest, "invalid_order"},
	{domain.ErrInvalidSpec, http.StatusBadRequest, "invalid_spec"},
	{domain.ErrModeConflict, http.StatusBadRequest, "mode_conflict"},
	{domain.ErrReservedID, http.StatusBadRequest, "reserved_id"},
	{domain.ErrUnknownSkill, http.StatusBadRequest, "unknown_skill"},
	{domain.ErrBuiltinReadOnly, http.StatusForbidden, "builtin_read_only"},
	{domain.ErrPresetNotFound, http.StatusNotFound, "preset_not_found"},
	{domain.ErrDraftNotFound, http.StatusNotFound, "draft_not_found"},
	{convdomain.ErrTreeNotFound, http.StatusNotFound, "tree_not_found"},
	{domain.ErrNameTaken, http.StatusConflict, "name_taken"},
	{domain.ErrConflict, http.StatusConflict, "conflict"},
	{domain.ErrBaseChanged, http.StatusConflict, "base_changed"},
	{domain.ErrSaveAsRequired, http.StatusConflict, "save_as_required"},
}

// writeErr answers err. An error from another context (an unknown model or
// tool group, a store failure) is not named here and is a 500.
func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	for _, c := range errorCodes {
		if errors.Is(err, c.err) {
			httpkit.WriteError(w, c.status, c.code, err.Error())
			return
		}
	}
	slog.ErrorContext(r.Context(), "agent: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	httpkit.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
}
