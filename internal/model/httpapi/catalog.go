package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type catalogRoutes struct {
	svc      *app.Catalog
	channels *app.Channels
	settings *app.Settings
	official map[string]bool
	scope    scopeFunc
	user     bool
	log      *slog.Logger
}

func (h catalogRoutes) register(mux *http.ServeMux, base string) {
	mux.Handle("POST "+base, handle(h.scope, h.log, h.create))
	mux.Handle("PATCH "+base+"/{id}", handle(h.scope, h.log, h.update))
	mux.Handle("PUT "+base+"/{id}/capabilities", handle(h.scope, h.log, h.setCaps))
	mux.Handle("POST "+base+"/{id}/bind", handle(h.scope, h.log, h.bind))
	mux.Handle("PUT "+base+"/{id}/bindings", handle(h.scope, h.log, h.setBindingFormats))
	mux.Handle("POST "+base+"/{id}/unbind", handle(h.scope, h.log, h.unbind))
	mux.Handle("POST "+base+"/{id}/reorder", handle(h.scope, h.log, h.reorder))
	mux.Handle("DELETE "+base+"/{id}", handle(h.scope, h.log, h.delete))
	if h.user && h.settings != nil {
		mux.Handle("POST "+base+"/reorder", handle(h.scope, h.log, h.reorderCatalog))
		mux.Handle("POST "+base+"/reset", handle(h.scope, h.log, h.resetCatalog))
	}
}

func modelID(r *http.Request) domain.ModelID { return domain.ModelID(r.PathValue("id")) }

func (h catalogRoutes) modelResult(ctx context.Context, c caller, status int, bundle domain.ModelBundle, v app.ModelView,
	loaded *channelKeysMap, err error) (int, any, error) {
	if err != nil {
		return 0, nil, err
	}
	var ck channelKeysMap
	switch {
	case loaded != nil:
		ck = *loaded
	case h.channels != nil && len(v.Priority.Order) > 0:
		if ck, err = loadChannelKeys(ctx, h.channels, c.scope); err != nil {
			return 0, nil, err
		}
	}
	return status, modelWithMeta(bundle, v, 0, ck), nil
}

type createModelJSON struct {
	Key                 string                `json:"key"`
	Name                string                `json:"name"`
	Description         string                `json:"description"`
	ContextWindow       int                   `json:"context_window"`
	MaxOutput           int                   `json:"max_output"`
	CompactionMode      domain.CompactionMode `json:"compaction_mode"`
	CompactionThreshold int                   `json:"compaction_threshold"`
	ReferenceModel      string                `json:"reference_model"`
	Instructions        string                `json:"instructions"`
	Priority            *priorityInJSON       `json:"priority"`
	ThinkingLevels      json.RawMessage       `json:"thinking_levels"`
	Caps                *capsJSON             `json:"capabilities"`
}

func (h catalogRoutes) create(r *http.Request, c caller) (int, any, error) {
	var in createModelJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	extended := in.Key != "" || in.Description != "" || in.ContextWindow != 0 ||
		in.MaxOutput != 0 || in.CompactionThreshold != 0 || in.CompactionMode != "" ||
		in.ReferenceModel != "" || in.Instructions != "" ||
		in.Priority != nil || in.ThinkingLevels != nil
	bundle := h.svc.Bundle()
	svc := h.svc.WithBundle(bundle)
	if !extended {
		var caps domain.Capabilities
		if in.Caps != nil {
			caps = in.Caps.domain()
		}
		v, err := svc.Create(r.Context(), c.scope, in.Name, caps)
		return h.modelResult(r.Context(), c, http.StatusCreated, bundle, v, nil, err)
	}
	_, ladder, err := ladderField(in.ThinkingLevels)
	if err != nil {
		return 0, nil, err
	}
	var caps domain.Capabilities
	if in.Caps != nil {
		caps = in.Caps.domain()
	} else if ladder != nil {
		caps = app.UndeclaredCaps(in.Key, in.ContextWindow)
		caps.Thinking = domain.ThinkingSupport{Levels: ladder}
	}
	var pri domain.Priority
	var loaded *channelKeysMap
	if in.Priority != nil {
		ck, err := loadChannelKeys(r.Context(), h.channels, c.scope)
		if err != nil {
			return 0, nil, err
		}
		loaded = &ck
		pri = domain.Priority{Enabled: in.Priority.Enabled, Order: priorityIn(in.Key, in.Priority.Order, ck)}
	}
	v, err := svc.CreateModel(r.Context(), app.CreateModelInput{
		Scope: c.scope, Key: in.Key, Name: in.Name, Description: in.Description,
		ContextWindow: in.ContextWindow, MaxOutput: in.MaxOutput,
		CompactionThreshold: in.CompactionThreshold, CompactionMode: in.CompactionMode,
		ReferenceModel: in.ReferenceModel, Instructions: in.Instructions,
		Priority: pri, Caps: caps,
	})
	return h.modelResult(r.Context(), c, http.StatusCreated, bundle, v, loaded, err)
}

type priorityPatchJSON struct {
	Enabled *bool             `json:"enabled"`
	Order   []priorityEntryIn `json:"order"`
}

type updateModelJSON struct {
	Version             int                    `json:"version"`
	Name                *string                `json:"name"`
	Description         *string                `json:"description"`
	ContextWindow       *int                   `json:"context_window"`
	MaxOutput           *int                   `json:"max_output"`
	CompactionMode      *domain.CompactionMode `json:"compaction_mode"`
	CompactionThreshold *int                   `json:"compaction_threshold"`
	ReferenceModel      *string                `json:"reference_model"`
	Instructions        *string                `json:"instructions"`
	Priority            *priorityPatchJSON     `json:"priority"`
	ThinkingLevels      json.RawMessage        `json:"thinking_levels"`
}

func (h catalogRoutes) update(r *http.Request, c caller) (int, any, error) {
	var in updateModelJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	setLadder, ladder, err := ladderField(in.ThinkingLevels)
	if err != nil {
		return 0, nil, err
	}
	id := modelID(r)
	u := app.UpdateModelInput{
		Scope: c.scope, ID: id, Version: in.Version,
		Name: in.Name, Description: in.Description,
		ContextWindow: in.ContextWindow, MaxOutput: in.MaxOutput,
		CompactionMode:      in.CompactionMode,
		CompactionThreshold: in.CompactionThreshold,
		ReferenceModel:      in.ReferenceModel,
		Instructions:        in.Instructions,
	}
	if setLadder {
		u.Thinking = &domain.ThinkingSupport{Levels: ladder}
	}
	bundle := h.svc.Bundle()
	svc := h.svc.WithBundle(bundle)
	var loaded *channelKeysMap
	if in.Priority != nil {
		cur, err := svc.Get(r.Context(), c.scope, id)
		if err != nil {
			return 0, nil, err
		}
		p := cur.Priority
		if in.Priority.Enabled != nil {
			p.Enabled = *in.Priority.Enabled
		}
		if in.Priority.Order != nil {
			ck, err := loadChannelKeys(r.Context(), h.channels, c.scope)
			if err != nil {
				return 0, nil, err
			}
			loaded = &ck
			p.Order = priorityIn(cur.Key, in.Priority.Order, ck)
		}
		u.Priority = &p
	}
	v, err := svc.UpdateModel(r.Context(), u)
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, loaded, err)
}

type setCapsJSON struct {
	Version int      `json:"version"`
	Caps    capsJSON `json:"capabilities"`
}

func (h catalogRoutes) setCaps(r *http.Request, c caller) (int, any, error) {
	var in setCapsJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	bundle := h.svc.Bundle()
	v, err := h.svc.WithBundle(bundle).UpdateCapabilities(r.Context(), c.scope, modelID(r), in.Version, in.Caps.domain())
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
}

type bindJSON struct {
	Version  int              `json:"version"`
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
	Formats  []domain.Format  `json:"formats"`
}

func (h catalogRoutes) bind(r *http.Request, c caller) (int, any, error) {
	var in bindJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	bundle := h.svc.Bundle()
	svc := h.svc.WithBundle(bundle)
	if in.Formats != nil {
		set, err := domain.NewFormatSet(in.Formats)
		if err != nil {
			return 0, nil, err
		}
		b := domain.ModelBinding{Channel: in.Channel, Upstream: in.Upstream, Formats: set}
		v, err := svc.BindUpstream(r.Context(), c.scope, modelID(r), in.Version, b)
		return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
	}
	v, err := svc.BindChannel(r.Context(), c.scope, modelID(r), in.Version, in.Channel, in.Upstream)
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
}

type setBindingFormatsJSON struct {
	Version  int              `json:"version"`
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
	Formats  []domain.Format  `json:"formats"`
}

func (h catalogRoutes) setBindingFormats(r *http.Request, c caller) (int, any, error) {
	var in setBindingFormatsJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	bundle := h.svc.Bundle()
	ref := domain.BindingRef{Channel: in.Channel, Upstream: in.Upstream}
	v, err := h.svc.WithBundle(bundle).SetBindingFormats(r.Context(), c.scope, modelID(r), in.Version, ref, in.Formats)
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
}

type unbindJSON struct {
	Version  int              `json:"version"`
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
}

func (h catalogRoutes) unbind(r *http.Request, c caller) (int, any, error) {
	var in unbindJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	bundle := h.svc.Bundle()
	svc := h.svc.WithBundle(bundle)
	if in.Upstream != "" {
		ref := domain.BindingRef{Channel: in.Channel, Upstream: in.Upstream}
		v, err := svc.UnbindUpstream(r.Context(), c.scope, modelID(r), in.Version, ref)
		return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
	}
	v, err := svc.UnbindChannel(r.Context(), c.scope, modelID(r), in.Version, in.Channel)
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
}

type reorderJSON struct {
	Version int                `json:"version"`
	Order   []domain.ChannelID `json:"order"`
}

func (h catalogRoutes) reorder(r *http.Request, c caller) (int, any, error) {
	var in reorderJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	bundle := h.svc.Bundle()
	v, err := h.svc.WithBundle(bundle).ReorderBindings(r.Context(), c.scope, modelID(r), in.Version, in.Order)
	return h.modelResult(r.Context(), c, http.StatusOK, bundle, v, nil, err)
}

func (h catalogRoutes) delete(r *http.Request, c caller) (int, any, error) {
	version, err := versionQuery(r)
	if err != nil {
		return 0, nil, err
	}
	if err := h.svc.Delete(r.Context(), c.scope, modelID(r), version); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

type idsReorderJSON struct {
	IDs []string `json:"ids"`
}

func (h catalogRoutes) reorderCatalog(r *http.Request, c caller) (int, any, error) {
	var in idsReorderJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	ids := slices.Clone(in.IDs)
	if h.svc != nil {
		entries, err := h.svc.List(r.Context(), c.owner)
		if err != nil {
			return 0, nil, err
		}
		byID := make(map[string]string, len(entries))
		for _, e := range entries {
			byID[string(e.ID)] = e.Key
		}
		for i, id := range ids {
			if k, ok := byID[id]; ok {
				ids[i] = k
			}
		}
		for _, e := range entries {
			if h.official[e.Key] && !slices.Contains(ids, e.Key) {
				ids = append(ids, e.Key)
			}
		}
	}
	if err := h.settings.ReorderModels(r.Context(), c.owner, ids); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

func (h catalogRoutes) resetCatalog(r *http.Request, c caller) (int, any, error) {
	if err := h.settings.ResetCatalog(r.Context(), c.owner); err != nil {
		return 0, nil, err
	}
	out, err := listModelsJSON(r.Context(), c, h.svc, h.channels, h.official)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
