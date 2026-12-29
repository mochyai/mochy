package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
)

func (h handler) modelEntries(ctx context.Context, owner kernel.OwnerID) ([]modelapp.ModelEntry, error) {
	if h.u.Models == nil {
		return nil, nil
	}
	return h.u.Models.List(ctx, owner)
}

func (h handler) listAgents(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	views, err := h.u.ListAgents.Do(r.Context(), p)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]agentJSON, 0, len(views))
	for _, v := range views {
		out = append(out, agentOut(v, entries, h.u.ClientGroups))
	}
	resp := agentsListJSON{Agents: out}
	if h.u.DefaultConfig != nil {
		resp.DefaultConfig = defaultConfigOut(h.u.DefaultConfig.Do(), h.u.DefaultModel, h.u.ClientGroups, entries, h.u.Models != nil)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h handler) getAgent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	v, err := h.u.GetAgent.Do(r.Context(), p, domain.PresetID(r.PathValue("id")))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) createPreset(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req createAgentReq
	if !ok || !decode(w, r, &req) {
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	id := domain.PresetID(req.ID)
	if id == "" {
		id = domain.NewPresetID()
	}
	v, err := h.u.CreatePreset.Do(r.Context(), p, id, req.Spec.spec(entries))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) updatePreset(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req updateAgentReq
	if !ok || !decode(w, r, &req) {
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	id := domain.PresetID(r.PathValue("id"))
	v, err := h.u.UpdatePreset.Do(r.Context(), p, id, req.Spec.spec(entries), req.Version)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) patchPresetOverrides(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req patchAgentReq
	if !ok || !decodeStrict(w, r, &req) {
		return
	}
	if req.Version < 1 {
		writeErr(w, r, errors.Join(errBadRequest, errors.New("version must be a positive integer")))
		return
	}
	if req.Name == nil && req.overrides(nil).IsEmpty() {
		writeErr(w, r, errors.Join(errBadRequest, errors.New("patch requires at least one field")))
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	id := domain.PresetID(r.PathValue("id"))
	v, err := h.u.PatchPresetOverrides.Do(r.Context(), p, id, req.Version, req.Name, req.overrides(entries))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) deletePreset(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	v, ok := versionQuery(w, r)
	if !ok {
		return
	}
	if err := h.u.DeletePreset.Do(r.Context(), p, domain.PresetID(r.PathValue("id")), v); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) getDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	tree, ok := treeParam(w, r)
	if !ok {
		return
	}
	d, err := h.u.GetDraft.Do(r.Context(), p, tree)
	if err == nil && d == nil {
		err = domain.ErrDraftNotFound
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, draftOut(*d, entries, h.u.ClientGroups))
}

func (h handler) editDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req editDraftReq
	if !ok || !decode(w, r, &req) {
		return
	}
	tree, ok := treeParam(w, r)
	if !ok {
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	d, err := h.u.EditDraft.Do(r.Context(), p, app.EditDraftInput{
		Tree: tree, Base: domain.PresetID(req.Base), Spec: req.Spec.spec(entries), ExpectedVersion: req.Version,
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, draftOut(d, entries, h.u.ClientGroups))
}

func (h handler) discardDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	tree, ok := treeParam(w, r)
	if !ok {
		return
	}
	v, ok := versionQuery(w, r)
	if !ok {
		return
	}
	if err := h.u.DiscardDraft.Do(r.Context(), p, tree, v); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) promoteDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req promoteReq
	if !ok || !decode(w, r, &req) {
		return
	}
	tree, ok := treeParam(w, r)
	if !ok {
		return
	}
	v, err := h.u.PromoteDraft.Do(r.Context(), p, tree, req.Version)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) saveDraftAs(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req saveAsReq
	if !ok || !decode(w, r, &req) {
		return
	}
	tree, ok := treeParam(w, r)
	if !ok {
		return
	}
	v, err := h.u.SaveDraftAs.Do(r.Context(), p, app.SaveDraftAsInput{
		Tree: tree, DraftVersion: req.Version, ID: domain.PresetID(req.ID), Name: req.Name,
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	entries, err := h.modelEntries(r.Context(), p.Owner)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, agentOut(v, entries, h.u.ClientGroups))
}

func (h handler) listSkills(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	skills, problems, err := h.u.ListSkills.Do(r.Context(), p)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, skillsOut(skills, problems))
}

func (h handler) getSkill(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	s, err := h.u.ListSkills.Get(r.Context(), p, domain.SkillName(r.PathValue("name")))
	switch {
	case errors.Is(err, domain.ErrUnknownSkill), errors.Is(err, domain.ErrSkillManifest):
		httpkit.WriteError(w, http.StatusNotFound, "skill_not_found", "skill not found")
	case err != nil:
		writeErr(w, r, err)
	default:
		writeJSON(w, http.StatusOK, skillDetailOut(s))
	}
}

// reorderReq lists every user preset id in the order to show them.
type reorderReq struct {
	IDs []string `json:"ids"`
}

func (h handler) reorderPresets(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req reorderReq
	if !ok || !decode(w, r, &req) {
		return
	}
	order := make([]domain.PresetID, len(req.IDs))
	for i, id := range req.IDs {
		order[i] = domain.PresetID(id)
	}
	if err := h.u.ReorderPresets.Do(r.Context(), p, order); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
