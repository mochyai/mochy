package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// The JSON shapes of the API. Keys never appear: a channel shows only its
// key kind and hint.

type locationJSON struct {
	Kind    egressdomain.Location `json:"kind"`
	Machine kernel.MachineID      `json:"machine_id,omitempty"`
}

func (l locationJSON) domain() domain.Location {
	return domain.Location{Kind: l.Kind, Machine: l.Machine}
}

type endpointSpecJSON struct {
	Mode domain.EndpointMode `json:"mode"`
	URL  string              `json:"url"`
}

type unlinkedJSON struct {
	Upstream string          `json:"upstream"`
	Formats  []domain.Format `json:"formats"`
}

type channelBindingJSON struct {
	Model    domain.ModelID  `json:"model"`
	ModelKey string          `json:"model_key"`
	Upstream string          `json:"upstream"`
	Formats  []domain.Format `json:"formats"`
}

type channelJSON struct {
	ID             domain.ChannelID                   `json:"id"`
	Scope          string                             `json:"scope"`
	Name           string                             `json:"name"`
	BaseURL        string                             `json:"base_url"`
	Format         domain.Format                      `json:"format"`
	Params         domain.DialectParams               `json:"params,omitempty"`
	Location       locationJSON                       `json:"location"`
	KeyKind        domain.RefKind                     `json:"key_kind"`
	KeyHint        string                             `json:"key_hint,omitempty"`
	State          domain.ChannelState                `json:"state"`
	Version        int                                `json:"version"`
	Key            string                             `json:"key"`
	Formats        []domain.Format                    `json:"formats"`
	InlineImages   bool                               `json:"inline_images"`
	HasKey         bool                               `json:"has_api_key"`
	Endpoints      map[domain.Format]endpointSpecJSON `json:"endpoints"`
	Unlinked       []unlinkedJSON                     `json:"unlinked"`
	Bindings       []channelBindingJSON               `json:"bindings"`
	Position       int                                `json:"position"`
	PresetID       string                             `json:"preset_id,omitempty"`
	RoutingPolicy  *domain.RoutingOverrides           `json:"routing_policy,omitempty"`
	BalanceAdapter string                             `json:"balance_adapter,omitempty"`
}

// scopeName is "system" or "owner"; the owner is always the caller.
func scopeName(s domain.Scope) string {
	if s.IsSystem() {
		return "system"
	}
	return "owner"
}

func presetID(baseURL string) string {
	p, _ := domain.MatchPreset(baseURL)
	return p.ID
}

func endpointsOut(e domain.Endpoints) map[domain.Format]endpointSpecJSON {
	out := make(map[domain.Format]endpointSpecJSON, len(e))
	for f, ep := range e {
		out[f] = endpointSpecJSON{Mode: ep.Mode, URL: ep.URL}
	}
	return out
}

func endpointsIn(in map[domain.Format]endpointSpecJSON) domain.Endpoints {
	out := make(domain.Endpoints, len(in))
	for f, ep := range in {
		out[f] = domain.Endpoint{Mode: ep.Mode, URL: ep.URL}
	}
	return out
}

func endpointsField(raw json.RawMessage) (*domain.Endpoints, error) {
	if raw == nil {
		return nil, nil
	}
	var in map[domain.Format]endpointSpecJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("%w: invalid endpoints: %v", errBadRequest, err)
	}
	if in == nil {
		return nil, nil
	}
	e := endpointsIn(in)
	return &e, nil
}

func normalizeFormats(fs []domain.Format) []domain.Format {
	if fs == nil {
		return nil
	}
	out := make([]domain.Format, 0, len(fs))
	for _, f := range fs {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		out = append(out, domain.FormatOpenAI)
	}
	return out
}

func primaryFormat(fs []domain.Format) domain.Format {
	for _, f := range fs {
		if domain.Servable(f) {
			return f
		}
	}
	return domain.FormatOpenAI
}

func channelOf(v app.ChannelView) channelJSON {
	return channelWithMeta(v, 0, nil)
}

func channelWithMeta(v app.ChannelView, pos int, bindings []channelBindingJSON) channelJSON {
	unlinked := make([]unlinkedJSON, len(v.Unlinked))
	for i, u := range v.Unlinked {
		fs := u.Formats.Formats()
		if fs == nil {
			fs = []domain.Format{}
		}
		unlinked[i] = unlinkedJSON{Upstream: u.Upstream, Formats: fs}
	}
	if bindings == nil {
		bindings = []channelBindingJSON{}
	}
	formats := v.Formats
	if formats == nil {
		formats = []domain.Format{}
	}
	var rp *domain.RoutingOverrides
	if !v.RoutingOverrides.Empty() {
		ov := v.RoutingOverrides
		rp = &ov
	}
	return channelJSON{
		ID: v.ID, Scope: scopeName(v.Scope), Name: v.Name, BaseURL: v.BaseURL, Format: v.Format,
		Params: v.Params, Location: locationJSON{Kind: v.Location.Kind, Machine: v.Location.Machine},
		KeyKind: v.KeyKind, KeyHint: v.KeyHint, State: v.State, Version: v.Version,
		Key: v.Key, Formats: formats, InlineImages: v.InlineImages, HasKey: v.HasKey,
		Endpoints: endpointsOut(v.Endpoints), Unlinked: unlinked, Bindings: bindings,
		Position: pos, PresetID: presetID(v.BaseURL), RoutingPolicy: rp, BalanceAdapter: v.BalanceAdapter,
	}
}

// keyJSON is a plaintext key or the name of an environment variable.
type keyJSON struct {
	Plain string `json:"plain,omitempty"`
	Env   string `json:"env,omitempty"`
}

func (k keyJSON) app() app.Key { return app.Key{Plain: kernel.NewSecret(k.Plain), EnvName: k.Env} }

type capsJSON struct {
	In              []domain.Modality      `json:"in"`
	Out             []domain.Modality      `json:"out"`
	ThinkingLevels  []kernel.ThinkingLevel `json:"thinking_levels"`
	ThinkingDefault kernel.ThinkingLevel   `json:"thinking_default"`
	ContextWindow   int                    `json:"context_window"`
	MaxOutput       int                    `json:"max_output"`
}

func (c capsJSON) domain() domain.Capabilities {
	return domain.Capabilities{
		Modalities: domain.Modalities{In: c.In, Out: c.Out},
		Thinking:   domain.ThinkingSupport{Levels: c.ThinkingLevels, Default: c.ThinkingDefault},
		Limits:     domain.Limits{ContextWindow: c.ContextWindow, MaxOutput: c.MaxOutput},
	}
}

func capsOf(c domain.Capabilities) capsJSON {
	return capsJSON{In: c.Modalities.In, Out: c.Modalities.Out, ThinkingLevels: c.Thinking.Levels,
		ThinkingDefault: c.Thinking.Default, ContextWindow: c.Limits.ContextWindow, MaxOutput: c.Limits.MaxOutput}
}

type bindingJSON struct {
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
	Formats  []domain.Format  `json:"formats,omitempty"`
}

type priorityEntryJSON struct {
	Channel  domain.ChannelID `json:"channel"`
	Key      string           `json:"key,omitempty"`
	Upstream string           `json:"upstream"`
}

type priorityEntryIn struct {
	Channel  domain.ChannelID `json:"channel"`
	Upstream string           `json:"upstream"`
}

type priorityJSON struct {
	Enabled bool                `json:"enabled"`
	Order   []priorityEntryJSON `json:"order,omitempty"`
}

type priorityInJSON struct {
	Enabled bool              `json:"enabled"`
	Order   []priorityEntryIn `json:"order"`
}

type modalitiesJSON struct {
	In  []domain.Modality `json:"in"`
	Out []domain.Modality `json:"out"`
}

func modalitiesOut(m domain.Modalities) modalitiesJSON {
	out := m.Out
	if len(out) == 0 {
		out = []domain.Modality{domain.ModalityText}
	}
	return modalitiesJSON{In: m.In, Out: out}
}

type modelJSON struct {
	ID                           domain.ModelID            `json:"id"`
	Scope                        string                    `json:"scope"`
	Name                         string                    `json:"name"`
	Description                  string                    `json:"description"`
	Bindings                     []bindingJSON             `json:"bindings"`
	Priority                     priorityJSON              `json:"priority"`
	Caps                         capsJSON                  `json:"capabilities"`
	ThinkingLevels               []kernel.ThinkingLevel    `json:"thinking_levels"`
	OfficialThinkingLevels       []kernel.ThinkingLevel    `json:"official_thinking_levels"`
	Modalities                   modalitiesJSON            `json:"modalities"`
	SupportsTools                bool                      `json:"supports_tools"`
	OfficialImageCapabilities    *domain.ImageCapabilities `json:"official_image_capabilities"`
	Version                      int                       `json:"version"`
	Key                          string                    `json:"key"`
	ContextWindow                int                       `json:"context_window"`
	MaxOutput                    int                       `json:"max_output,omitempty"`
	CompactionMode               domain.CompactionMode     `json:"compaction_mode"`
	CompactionThreshold          int                       `json:"compaction_threshold"`
	SweetCompactionThreshold     int                       `json:"sweet_compaction_threshold"`
	FullCompactionThreshold      int                       `json:"full_compaction_threshold"`
	EffectiveCompactionThreshold int                       `json:"effective_compaction_threshold"`
	ReferenceModel               string                    `json:"reference_model,omitempty"`
	Instructions                 string                    `json:"instructions,omitempty"`
	OfficialInstructionsTemplate string                    `json:"official_instructions_template,omitempty"`
	Position                     int                       `json:"position"`
}

type channelKeysMap struct {
	byID  map[domain.ChannelID]string
	byKey map[string]domain.ChannelID
}

func priorityOut(p domain.Priority, ck channelKeysMap) priorityJSON {
	out := priorityJSON{Enabled: p.Enabled}
	if p.Order != nil {
		out.Order = make([]priorityEntryJSON, 0, len(p.Order))
		for _, r := range p.Order {
			out.Order = append(out.Order, priorityEntryJSON{
				Channel: r.Channel, Key: ck.byID[r.Channel], Upstream: r.Upstream,
			})
		}
	}
	return out
}

func priorityIn(modelKey string, entries []priorityEntryIn, ck channelKeysMap) []domain.BindingRef {
	if entries == nil {
		return nil
	}
	out := make([]domain.BindingRef, 0, len(entries))
	for _, e := range entries {
		ch := e.Channel
		if ch != "" && len(ck.byID) > 0 {
			if _, ok := ck.byID[ch]; !ok {
				if resolved, ok := ck.byKey[string(ch)]; ok {
					ch = resolved
				}
			}
		}
		if ch == "" {
			continue
		}
		up := e.Upstream
		if up == "" {
			up = modelKey
		}
		out = append(out, domain.BindingRef{Channel: ch, Upstream: up})
	}
	return out
}

func laddersOut(bundle domain.ModelBundle, key, referenceModel string, caps domain.Capabilities) (user, official []kernel.ThinkingLevel) {
	official = bundle.OfficialThinkingForModel(key, referenceModel, caps)
	if !caps.Thinking.FollowsFamily() {
		user = slices.Clone(caps.Thinking.Levels)
	}
	return user, official
}

func modelWithMeta(bundle domain.ModelBundle, v app.ModelView, pos int, ck channelKeysMap) modelJSON {
	bs := make([]bindingJSON, len(v.Bindings))
	for i, b := range v.Bindings {
		bs[i] = bindingJSON{Channel: b.Channel, Upstream: b.Upstream, Formats: b.Formats.Formats()}
	}
	eff := bundle.EffectiveCapabilities(v.Key, v.Caps)
	userLadder, officialLadder := laddersOut(bundle, v.Key, v.ReferenceModel, eff)
	mode := domain.NormalizedCompactionMode(v.CompactionMode, v.CompactionThreshold)
	sweetThreshold, fullThreshold, effectiveThreshold := bundle.CompactionThresholds(
		v.Key, v.ReferenceModel, mode, v.CompactionThreshold, v.ContextWindow, v.MaxOutput,
	)
	var tpl string
	if !eff.IsPureImage() {
		tpl, _ = bundle.OfficialInstructionsTemplateFor(v.Key, v.ReferenceModel)
	}
	return modelJSON{
		ID: v.ID, Scope: scopeName(v.Scope), Name: v.Name, Description: v.Description,
		Bindings: bs, Priority: priorityOut(v.Priority, ck), Caps: capsOf(eff),
		ThinkingLevels: userLadder, OfficialThinkingLevels: officialLadder,
		Modalities: modalitiesOut(eff.Modalities), SupportsTools: eff.ToolsSupported(),
		OfficialImageCapabilities: eff.Image,
		Version:                   v.Version, Key: v.Key, ContextWindow: v.ContextWindow,
		MaxOutput:                    v.MaxOutput,
		CompactionMode:               mode,
		CompactionThreshold:          v.CompactionThreshold,
		SweetCompactionThreshold:     sweetThreshold,
		FullCompactionThreshold:      fullThreshold,
		EffectiveCompactionThreshold: effectiveThreshold,
		ReferenceModel:               v.ReferenceModel,
		Instructions:                 v.Instructions,
		OfficialInstructionsTemplate: tpl,
		Position:                     pos,
	}
}

func parseLadder(words []string) ([]kernel.ThinkingLevel, error) {
	out := make([]kernel.ThinkingLevel, len(words))
	for i, s := range words {
		out[i] = kernel.ThinkingLevel(s)
	}
	var le *domain.LadderError
	if err := domain.CheckLadder(out); !errors.As(err, &le) {
		return out, err
	}
	switch {
	case errors.Is(le, domain.ErrLadderSize):
		return nil, fmt.Errorf("%w: thinking_levels must have %d to %d levels", errBadRequest, domain.MinLadder, domain.MaxLadder)
	case errors.Is(le, domain.ErrLadderWord):
		return nil, fmt.Errorf("%w: thinking level %q: use lowercase letters, digits, - or _, at most 20", errBadRequest, le.Level)
	case errors.Is(le, domain.ErrLadderAuto):
		return nil, fmt.Errorf("%w: thinking level %q is reserved: auto lets the model decide", errBadRequest, le.Level)
	case errors.Is(le, domain.ErrLadderRepeated):
		return nil, fmt.Errorf("%w: thinking level %q is repeated", errBadRequest, le.Level)
	default:
		return nil, fmt.Errorf("%w: thinking level %q must come first", errBadRequest, le.Level)
	}
}

// ladderField reads tri-state thinking_levels: absent is (false, nil, nil),
// null is (true, nil, nil) to follow the family, and a list is the user ladder.
func ladderField(raw json.RawMessage) (set bool, levels []kernel.ThinkingLevel, err error) {
	if raw == nil {
		return false, nil, nil
	}
	var words []string
	if err := json.Unmarshal(raw, &words); err != nil {
		return false, nil, fmt.Errorf("%w: thinking_levels must be null or a list of levels", errBadRequest)
	}
	if words == nil {
		return true, nil, nil
	}
	levels, err = parseLadder(words)
	return true, levels, err
}
