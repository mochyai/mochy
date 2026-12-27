package httpapi

import (
	"context"
	"errors"
	"net/http"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
)

type branchSelectionJSON struct {
	Selection     *app.AgentSelection `json:"selection,omitempty"`
	InactiveAgent *app.AgentSelection `json:"inactive_agent,omitempty"`
	RunID         kernel.RunID        `json:"run_id,omitempty"`
	Version       int64               `json:"version"`
	From          string              `json:"from"`
}

// getBranchSelection serves GET /branches/{id}/agent-selection: returns the
// branch's committed RunSelection (and last agent selection when currently in
// chat mode) without duplicating preset merging.
func (h *handler) getBranchSelection(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	b, err := pathID[kernel.BranchID](r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.ownBranch(r.Context(), p.Owner, b); err != nil {
		h.writeError(w, r, err)
		return
	}
	view, err := h.configs.GetSelection(r.Context(), p.Owner, b)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, branchSelectionJSON{
		Selection:     view.Selection,
		InactiveAgent: view.InactiveAgent,
		RunID:         view.RunID,
		Version:       view.Version,
		From:          view.From,
	})
}

// ownBranch answers a missing, deleted or foreign branch as ErrRunNotFound so
// branch endpoints never reveal foreign branch existence.
func (h *handler) ownBranch(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) error {
	st, err := h.conv.Status(ctx, b)
	switch {
	case errors.Is(err, convdomain.ErrBranchNotFound), errors.Is(err, convdomain.ErrBranchDeleted):
		return domain.ErrRunNotFound
	case err != nil:
		return err
	case st.Deleted || st.Owner != owner:
		return domain.ErrRunNotFound
	}
	if h.branches != nil {
		ok, err := h.branches.Exists(ctx, owner, b)
		if err != nil {
			return err
		}
		if !ok {
			return domain.ErrRunNotFound
		}
	}
	return nil
}
