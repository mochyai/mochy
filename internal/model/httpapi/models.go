package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type modelRoutes struct {
	catalog  *app.Catalog
	channels *app.Channels
	settings *app.Settings
	router   *app.Router
	official map[string]bool
	log      *slog.Logger
}

func (h modelRoutes) register(mux *http.ServeMux) {
	mux.Handle("POST /models/match", handle(userScope, h.log, h.match))
	mux.Handle("GET /models", handle(userScope, h.log, h.list))
	mux.Handle("GET /models/presets", handle(userScope, h.log, h.presets))
	mux.Handle("GET /models/{id}/route-preview", handle(userScope, h.log, h.preview))
	mux.Handle("GET /models/{id}/capabilities", handle(userScope, h.log, h.capabilities))
	mux.Handle("GET /request-formats", handle(userScope, h.log, h.formats))
}

type formatsJSON struct {
	Formats []domain.Format `json:"formats"`
}

func (h modelRoutes) formats(*http.Request, caller) (int, any, error) {
	return http.StatusOK, formatsJSON{Formats: domain.SupportedFormats()}, nil
}

type modelEntryJSON struct {
	modelJSON
	Available    bool `json:"available"`
	OfficialOnly bool `json:"official_only"`
}

func loadChannelKeys(ctx context.Context, channels *app.Channels, scope domain.Scope) (channelKeysMap, error) {
	ck := channelKeysMap{byID: map[domain.ChannelID]string{}, byKey: map[string]domain.ChannelID{}}
	if channels == nil {
		return ck, nil
	}
	cs, err := channels.List(ctx, scope)
	if err != nil {
		return ck, err
	}
	for _, c := range cs {
		ck.byID[c.ID], ck.byKey[c.Key] = c.Key, c.ID
	}
	return ck, nil
}

func listModelsJSON(ctx context.Context, c caller, catalog *app.Catalog, channels *app.Channels,
	official map[string]bool) ([]modelEntryJSON, error) {
	bundle := catalog.Bundle()
	es, err := catalog.WithBundle(bundle).List(ctx, c.owner)
	if err != nil {
		return nil, err
	}
	var ck channelKeysMap
	if channels != nil {
		needKeys := false
		for _, e := range es {
			if len(e.Priority.Order) > 0 {
				needKeys = true
				break
			}
		}
		if needKeys {
			if ck, err = loadChannelKeys(ctx, channels, c.scope); err != nil {
				return nil, err
			}
		}
	}
	out := make([]modelEntryJSON, 0, len(es))
	for i, e := range es {
		v := app.ModelView{
			ID: e.ID, Key: e.Key, Scope: e.Scope, Name: e.Name,
			Description: e.Description, ContextWindow: e.ContextWindow,
			MaxOutput: e.MaxOutput, CompactionThreshold: e.CompactionThreshold,
			CompactionMode: e.CompactionMode, ReferenceModel: e.ReferenceModel,
			Instructions: e.Instructions,
			Bindings:     e.Bindings, Priority: e.Priority, Caps: e.Caps, Version: e.Version,
		}
		out = append(out, modelEntryJSON{
			modelJSON:    modelWithMeta(bundle, v, i, ck),
			Available:    e.Available,
			OfficialOnly: official[e.Key] && !e.Personal(),
		})
	}
	return out, nil
}

func (h modelRoutes) list(r *http.Request, c caller) (int, any, error) {
	out, err := listModelsJSON(r.Context(), c, h.catalog, h.channels, h.official)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func (h modelRoutes) match(r *http.Request, c caller) (int, any, error) {
	var in struct {
		Upstream string `json:"upstream"`
	}
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	matches, err := h.catalog.MatchUpstreams(r.Context(), c.owner, h.official, []string{in.Upstream})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]string{"match": matches[0]}, nil
}

type modelPresetJSON struct {
	ID                                  string                    `json:"id"`
	Name                                string                    `json:"name"`
	Description                         string                    `json:"description"`
	ContextWindow                       int                       `json:"context_window,omitempty"`
	SweetSpot                           int                       `json:"sweet_spot,omitempty"`
	OfficialThinkingLevels              []kernel.ThinkingLevel    `json:"official_thinking_levels"`
	Modalities                          modalitiesJSON            `json:"modalities"`
	SupportsTools                       bool                      `json:"supports_tools"`
	OfficialImageCapabilities           *domain.ImageCapabilities `json:"official_image_capabilities"`
	OfficialInstructionsTemplate        string                    `json:"official_instructions_template,omitempty"`
	OfficialInstructionsTemplateDefault bool                      `json:"official_instructions_template_default,omitempty"`
}

func (h modelRoutes) presets(*http.Request, caller) (int, any, error) {
	bundle := h.catalog.Bundle()
	out := []modelPresetJSON{}
	for _, m := range h.catalog.WithBundle(bundle).Presets() {
		if h.official[m.ID] {
			continue
		}
		eff := bundle.EffectiveCapabilities(m.ID, m.Caps)
		var sweetSpot int
		var tpl string
		var tplDefault bool
		if !eff.IsPureImage() {
			if m.ContextWindow > 0 {
				sweetSpot = domain.SweetCompactionThreshold(m.ContextWindow, 0, m.ContextWindow, m.SweetSpot)
			}
			tpl, tplDefault = bundle.OfficialInstructionsTemplateFor(m.ID, "")
		}
		p := modelPresetJSON{
			ID:                                  m.ID,
			Name:                                m.Name,
			Description:                         m.Description,
			ContextWindow:                       m.ContextWindow,
			SweetSpot:                           sweetSpot,
			OfficialThinkingLevels:              bundle.OfficialThinkingFor(m.ID, eff),
			Modalities:                          modalitiesOut(eff.Modalities),
			SupportsTools:                       eff.ToolsSupported(),
			OfficialImageCapabilities:           eff.Image,
			OfficialInstructionsTemplate:        tpl,
			OfficialInstructionsTemplateDefault: tplDefault,
		}
		out = append(out, p)
	}
	return http.StatusOK, out, nil
}

type candidateJSON struct {
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
	Format   domain.Format    `json:"format,omitempty"`
	Location locationJSON     `json:"location"`
}

type skippedJSON struct {
	Channel domain.ChannelID  `json:"channel"`
	Reason  domain.SkipReason `json:"reason"`
}

type hopJSON struct {
	Channel           domain.ChannelID  `json:"channel"`
	Key               string            `json:"key"`
	Name              string            `json:"name"`
	Upstream          string            `json:"upstream"`
	Location          locationJSON      `json:"location"`
	Available         bool              `json:"available"`
	Reason            domain.SkipReason `json:"reason,omitempty"`
	Sticky            bool              `json:"sticky,omitempty"`
	StickyExpiresInMs int64             `json:"sticky_expires_in_ms,omitempty"`
}

type previewJSON struct {
	Candidates []candidateJSON      `json:"candidates"`
	Skipped    []skippedJSON        `json:"skipped"`
	Hops       []hopJSON            `json:"hops"`
	Thinking   kernel.ThinkingLevel `json:"thinking"`
}

// preview takes optional ?branch= and ?thinking= (empty: the model default)
// and accepts either an internal ModelID or a client key.
func (h modelRoutes) preview(r *http.Request, c caller) (int, any, error) {
	q := r.URL.Query()
	branch := kernel.BranchID(q.Get("branch"))
	thinking := kernel.ThinkingLevel(q.Get("thinking"))
	id := modelID(r)
	p, err := h.router.Preview(r.Context(), c.owner, id, branch, thinking)
	if errors.Is(err, app.ErrNotFound) && h.settings != nil {
		if mv, kerr := h.settings.ModelByKey(r.Context(), c.owner, string(id)); kerr == nil {
			p, err = h.router.Preview(r.Context(), c.owner, mv.ID, branch, thinking)
		}
	}
	if err != nil {
		return 0, nil, err
	}
	out := previewJSON{Candidates: []candidateJSON{}, Skipped: []skippedJSON{}, Hops: []hopJSON{}, Thinking: p.Thinking}
	for _, hp := range p.Hops {
		out.Hops = append(out.Hops, hopJSON{Channel: hp.Channel, Key: hp.Key, Name: hp.Name, Upstream: hp.Upstream,
			Location: locationJSON{Kind: hp.Location.Kind, Machine: hp.Location.Machine}, Available: hp.Available,
			Reason: hp.Reason, Sticky: hp.Sticky, StickyExpiresInMs: hp.StickyExpiresInMs})
	}
	for _, cd := range p.Candidates {
		out.Candidates = append(out.Candidates, candidateJSON{Channel: cd.Channel, Upstream: cd.Upstream,
			Format: cd.Format, Location: locationJSON{Kind: cd.Location.Kind, Machine: cd.Location.Machine}})
	}
	for _, s := range p.Skipped {
		out.Skipped = append(out.Skipped, skippedJSON{Channel: s.Channel, Reason: s.Reason})
	}
	return http.StatusOK, out, nil
}

type capabilitiesOutJSON struct {
	capsJSON
	CompactionThreshold       int                       `json:"compaction_threshold"`
	SupportsTools             bool                      `json:"supports_tools"`
	OfficialImageCapabilities *domain.ImageCapabilities `json:"official_image_capabilities"`
}

func (h modelRoutes) capabilities(r *http.Request, c caller) (int, any, error) {
	id := modelID(r)
	cp, err := h.catalog.Capabilities(r.Context(), c.owner, id)
	if errors.Is(err, app.ErrNotFound) && h.settings != nil {
		if mv, kerr := h.settings.ModelByKey(r.Context(), c.owner, string(id)); kerr == nil {
			cp, err = h.catalog.Capabilities(r.Context(), c.owner, mv.ID)
		}
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, capabilitiesOutJSON{
		capsJSON: capsJSON{In: cp.In, Out: cp.Out, ThinkingLevels: cp.Thinking.Levels,
			ThinkingDefault: cp.Thinking.Default, ContextWindow: cp.ContextWindow, MaxOutput: cp.MaxOutput},
		CompactionThreshold:       cp.CompactionThreshold,
		SupportsTools:             cp.SupportsTools,
		OfficialImageCapabilities: cp.Image,
	}, nil
}

type adminRoutes struct {
	keyring *app.KeyringCheck
	log     *slog.Logger
}

func (h adminRoutes) register(mux *http.ServeMux) {
	mux.Handle("POST /admin/keyring-check", handle(adminScope, h.log, h.checkKeyring))
}

type keyringJSON struct {
	OK         bool           `json:"ok"`
	Checked    int            `json:"checked"`
	Unreadable map[string]int `json:"unreadable"`
}

// checkKeyring reports a keyring mismatch as a result, not an error.
func (h adminRoutes) checkKeyring(r *http.Request, _ caller) (int, any, error) {
	rep, err := h.keyring.Run(r.Context())
	if err != nil && !errors.Is(err, app.ErrKeyringMismatch) {
		return 0, nil, err
	}
	return http.StatusOK, keyringJSON{OK: err == nil, Checked: rep.Checked, Unreadable: rep.Unreadable}, nil
}
