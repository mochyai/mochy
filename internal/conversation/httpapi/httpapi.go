// Package httpapi is the REST entry of conversation: the tree map, the
// history and visible messages of a branch or tree, what attachment
// references resolve to on a branch, the branch title and pin commands, and
// batch conversation imports.
// Forking a branch from a message and deleting a branch are not here: both
// go through run, which admits the fork and stops the deleted branch's
// runs.
package httpapi

import (
	"context"

	"errors"
	"log/slog"
	"net/http"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Config supplies optional collaborators for message image signing and
// batch conversation imports. MaxInlineBytes is the raw image bytes one
// messages response inlines, filesapp.HistoryInlineBudget when zero.
type Config struct {
	Files          *filesapp.Keys
	Space          *filesapp.Space
	Imports        *app.Import
	Registry       *wire.Registry
	Branches       *actapp.BranchAccess
	Clock          kernel.Clock
	Log            *slog.Logger
	MaxInlineBytes int64
}

type handler struct {
	reads          *app.Service
	setTitle       app.SetTitle
	setPinned      app.SetPinned
	files          *filesapp.Keys
	space          *filesapp.Space
	imports        *app.Import
	registry       *wire.Registry
	branches       *actapp.BranchAccess
	clock          kernel.Clock
	log            *slog.Logger
	maxInlineBytes int64
}

// Register adds the conversation routes to mux. Reads come from reads; the
// commands open their Tx through d. Config wires image signing/inlining,
// conversation imports, clock, and logger.
func Register(mux *http.ServeMux, reads *app.Service, d app.Deps, cfg Config) {
	if d.Clock == nil && cfg.Clock != nil {
		d.Clock = cfg.Clock
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	reg := cfg.Registry
	if reg == nil {
		reg = wire.NewRegistry()
	}
	maxInline := cfg.MaxInlineBytes
	if maxInline <= 0 {
		maxInline = filesapp.HistoryInlineBudget
	}
	if reads != nil && cfg.Files != nil {
		reads = reads.WithFilesIfUnset(cfg.Files.Refs(), cfg.Space == nil)
	}
	h := &handler{
		reads:          reads,
		setTitle:       app.NewSetTitle(d),
		setPinned:      app.NewSetPinned(d),
		files:          cfg.Files,
		space:          cfg.Space,
		imports:        cfg.Imports,
		registry:       reg,
		branches:       cfg.Branches,
		clock:          d.Clock,
		log:            log,
		maxInlineBytes: maxInline,
	}
	mux.HandleFunc("GET /trees/{id}/map", h.treeMap)
	mux.HandleFunc("GET /trees/{id}/messages", h.treeMessages)
	mux.HandleFunc("GET /branches/{id}/history", h.history)
	mux.HandleFunc("GET /branches/{id}/messages", h.branchMessages)
	mux.HandleFunc("GET /branches/{id}/files", h.branchFiles)
	mux.HandleFunc("POST /branches/{id}/attachments/resolve", h.resolveAttachments)
	mux.HandleFunc("GET /branches/{id}/attachments/content", h.attachmentContent)
	mux.HandleFunc("PATCH /branches/{id}", h.patchBranch)
	if h.space != nil {
		mux.HandleFunc("GET /cloud-space/entries/{id}/references", h.entryReferences)
		mux.HandleFunc("POST /cloud-space/save-attachment", h.saveAttachment)
	}
	if h.imports != nil {
		mux.HandleFunc("POST /conversation-imports", h.importConversations)
	}
}

// errBadRequest marks a request that does not parse.
var errBadRequest = errors.New("bad request")

func (h *handler) requireVisibleBranch(ctx context.Context, o kernel.OwnerID, b kernel.BranchID) error {
	if h.branches == nil {
		return domain.ErrBranchNotFound
	}
	ok, err := h.branches.Exists(ctx, o, b)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrBranchNotFound
	}
	return nil
}

func (h *handler) requireVisibleTree(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) error {
	if h.branches == nil {
		return domain.ErrTreeNotFound
	}
	ok, err := h.branches.TreeExists(ctx, o, t)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrTreeNotFound
	}
	return nil
}

// status maps a use-case error to its HTTP status. A missing or deleted tree
// or branch is 404, a foreign message read is 403, and a race that outlived
// its retries is 409.
func status(err error) int {
	switch {
	case errors.Is(err, errBadRequest), errors.Is(err, kernel.ErrInvalidID), errors.Is(err, app.ErrBadCursor):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, filesdomain.ErrObjectDeleted):
		return http.StatusGone
	case errors.Is(err, domain.ErrTreeNotFound), errors.Is(err, domain.ErrBranchNotFound),
		errors.Is(err, domain.ErrBranchDeleted), errors.Is(err, domain.ErrTreeDeleted),
		errors.Is(err, app.ErrImageNotFound), errors.Is(err, filesdomain.ErrForbiddenKey):
		return http.StatusNotFound
	case errors.Is(err, app.ErrForkRace), errors.Is(err, domain.ErrMetaVersionConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func (h *handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, filesdomain.ErrObjectDeleted) {
		httpkit.WriteError(w, http.StatusGone, "attachment_deleted", "attachment was deleted")
		return
	}
	code := status(err)
	msg := http.StatusText(code)
	if code == http.StatusInternalServerError {
		h.log.ErrorContext(r.Context(), "conversation/httpapi", "path", r.URL.Path, "err", err)
	} else if code == http.StatusBadRequest {
		msg = err.Error()
	}
	httpkit.WriteError(w, code, httpkit.StatusCode(code), msg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}

// principal returns the caller's Principal; a request without one is
// refused, never served as anyone.
func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", http.StatusText(http.StatusUnauthorized))
		return kernel.Principal{}, false
	}
	return p, true
}

// owner returns the caller's Owner; a request without a Principal is
// refused, never served as anyone.
func owner(w http.ResponseWriter, r *http.Request) (kernel.OwnerID, bool) {
	p, ok := principal(w, r)
	return p.Owner, ok
}
