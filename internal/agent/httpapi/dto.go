package httpapi

import (
	"time"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/tool"
)

// The JSON shapes are this package's published language, decoupled from
// the domain field names.

type specJSON struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Instructions  string   `json:"instructions"`
	Model         string   `json:"model"`
	ModelKey      string   `json:"model_key,omitempty"`
	ImageModel    string   `json:"image_model,omitempty"`
	ImageModelKey string   `json:"image_model_key,omitempty"`
	Thinking      string   `json:"thinking"`
	Mode          string   `json:"mode"`
	ToolGroups    []string `json:"tool_groups"`
	Skills        []string `json:"skills"`
	// MemorySections is always written, [] for none. Read, absent or null
	// leaves the stored ones as they are (a client that predates the
	// field), and [] clears them.
	MemorySections *[]string `json:"memory_sections"`
	EnvPolicy      string    `json:"env_policy,omitempty"`
	DefaultLockEnv bool      `json:"default_lock_env,omitempty"`
}

func specOut(s domain.Spec, entries []modelapp.ModelEntry, clientGroups []string) specJSON {
	out := specJSON{Name: s.Name, Description: s.Description, Instructions: s.Instructions,
		Model: string(s.Model), ImageModel: string(s.ImageModel), Thinking: string(s.Thinking), Mode: string(s.Mode),
		ToolGroups: tool.SwitchableGroups(s.ToolGroups, clientGroups), Skills: []string{},
		EnvPolicy: s.EnvPolicy, DefaultLockEnv: s.EffectiveDefaultLockEnv()}
	if s.Model != "" {
		if e := modelapp.FindModel(entries, string(s.Model)); e != nil {
			out.ModelKey = e.Key
		}
	}
	if s.ImageModel != "" {
		if e := modelapp.FindModel(entries, string(s.ImageModel)); e != nil {
			out.ImageModelKey = e.Key
		}
	}
	for _, n := range s.Skills {
		out.Skills = append(out.Skills, string(n))
	}
	sections := append([]string{}, s.MemorySections...)
	out.MemorySections = &sections
	return out
}

func (j specJSON) spec(entries []modelapp.ModelEntry) domain.Spec {
	s := domain.Spec{Name: j.Name, Description: j.Description, Instructions: j.Instructions,
		Model: resolveModelID(entries, j.Model), ImageModel: resolveModelID(entries, j.ImageModel),
		Thinking: kernel.ThinkingLevel(j.Thinking),
		Mode:     domain.Mode(j.Mode), ToolGroups: j.ToolGroups, EnvPolicy: j.EnvPolicy,
		DefaultLockEnv: j.DefaultLockEnv || j.EnvPolicy == domain.EnvPolicyIsolated}
	for _, n := range j.Skills {
		s.Skills = append(s.Skills, domain.SkillName(n))
	}
	if j.MemorySections != nil {
		s.MemorySections = append([]string{}, *j.MemorySections...)
	}
	return s
}

func resolveModelID(entries []modelapp.ModelEntry, ref string) domain.CatalogModelID {
	if ref == "" {
		return ""
	}
	if e := modelapp.FindModel(entries, ref); e != nil {
		return domain.CatalogModelID(e.ID)
	}
	return domain.CatalogModelID(ref)
}

type refJSON struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

func refOut(r domain.PresetRef) refJSON {
	return refJSON{Kind: string(r.Kind), ID: string(r.ID), Version: r.Version}
}

func timeOut(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// agentJSON is one entry of the agent list.
type agentJSON struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Version   int64    `json:"version"`
	ReadOnly  bool     `json:"read_only"`
	Spec      specJSON `json:"spec"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

func agentOut(v domain.PresetView, entries []modelapp.ModelEntry, clientGroups []string) agentJSON {
	return agentJSON{ID: string(v.Ref.ID), Kind: string(v.Ref.Kind), Version: v.Ref.Version,
		ReadOnly: v.ReadOnly, Spec: specOut(v.Spec, entries, clientGroups),
		CreatedAt: timeOut(v.CreatedAt), UpdatedAt: timeOut(v.UpdatedAt)}
}

type defaultConfigJSON struct {
	Model         string   `json:"model"`
	ModelKey      string   `json:"model_key,omitempty"`
	ImageModel    string   `json:"image_model,omitempty"`
	ImageModelKey string   `json:"image_model_key,omitempty"`
	Thinking      string   `json:"thinking"`
	Instructions  string   `json:"instructions"`
	ToolGroups    []string `json:"tool_groups"`
	Skills        []string `json:"skills"`
}

type agentsListJSON struct {
	Agents        []agentJSON        `json:"agents"`
	DefaultConfig *defaultConfigJSON `json:"default_config,omitempty"`
}

func defaultConfigOut(s domain.Spec, defaultModel string, clientGroups []string, entries []modelapp.ModelEntry, hasCatalog bool) *defaultConfigJSON {
	out := &defaultConfigJSON{
		Thinking:     string(s.Thinking),
		Instructions: s.Instructions,
		ToolGroups:   tool.SwitchableGroups(s.ToolGroups, clientGroups),
		Skills:       []string{},
	}
	if s.Model != "" {
		if e := modelapp.FindModel(entries, string(s.Model)); e != nil {
			out.Model = string(s.Model)
			out.ModelKey = e.Key
		} else if !hasCatalog {
			out.Model = string(s.Model)
		}
	} else if defaultModel != "" {
		if e := modelapp.FindModel(entries, defaultModel); e != nil {
			out.Model = defaultModel
			out.ModelKey = e.Key
		} else if !hasCatalog {
			out.Model = defaultModel
			out.ModelKey = defaultModel
		}
	}
	if s.ImageModel != "" {
		if e := modelapp.FindModel(entries, string(s.ImageModel)); e != nil {
			out.ImageModel = string(s.ImageModel)
			out.ImageModelKey = e.Key
		} else if !hasCatalog {
			out.ImageModel = string(s.ImageModel)
		}
	}
	for _, k := range s.Skills {
		out.Skills = append(out.Skills, string(k))
	}
	return out
}

type draftJSON struct {
	Tree    string   `json:"tree"`
	Base    refJSON  `json:"base"`
	Version int64    `json:"version"`
	Spec    specJSON `json:"spec"`
}

func draftOut(d domain.Draft, entries []modelapp.ModelEntry, clientGroups []string) draftJSON {
	return draftJSON{Tree: string(d.Tree()), Base: refOut(d.Base()), Version: d.Version(), Spec: specOut(d.Spec(), entries, clientGroups)}
}

type skillJSON struct {
	Name                   string `json:"name"`
	Description            string `json:"description"`
	Source                 string `json:"source"`
	Hash                   string `json:"hash"`
	DisableModelInvocation bool   `json:"disable_model_invocation,omitempty"`
}

type skillDetailJSON struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Instruction   string            `json:"instruction"`
	BasePath      string            `json:"base_path,omitempty"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	AllowedTools  []string          `json:"allowed_tools,omitempty"`
	Resources     []string          `json:"resources,omitempty"`
}

type skillProblemJSON struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Error  string `json:"error"`
}

type skillsJSON struct {
	Skills   []skillJSON        `json:"skills"`
	Problems []skillProblemJSON `json:"problems"`
}

func skillsOut(skills []domain.Skill, problems []app.SkillProblem) skillsJSON {
	out := skillsJSON{Skills: []skillJSON{}, Problems: []skillProblemJSON{}}
	for _, s := range skills {
		out.Skills = append(out.Skills, skillJSON{
			Name: string(s.Name), Description: s.Description,
			Source: string(s.Source), Hash: string(s.Hash),
			DisableModelInvocation: s.NoModelInvocation,
		})
	}
	for _, p := range problems {
		out.Problems = append(out.Problems, skillProblemJSON{Name: string(p.Name), Source: string(p.Source), Error: p.Err.Error()})
	}
	return out
}

func skillDetailOut(s app.SkillDetail) skillDetailJSON {
	return skillDetailJSON{
		Name: string(s.Name), Description: s.Description, Instruction: s.Instruction,
		BasePath: s.BasePath, License: s.License, Compatibility: s.Compatibility,
		Metadata: s.Metadata, AllowedTools: s.AllowedTools, Resources: s.Resources,
	}
}

// Request bodies.
type (
	createAgentReq struct {
		ID   string   `json:"id"`
		Spec specJSON `json:"spec"`
	}
	updateAgentReq struct {
		Version int64    `json:"version"`
		Spec    specJSON `json:"spec"`
	}
	// patchAgentReq carries sparse updates to a preset's override whitelist and
	// optional name. Omitted fields and JSON null both decode to nil pointers and
	// inherit the preset's current value; explicit [] (for tools/skills) or ""
	// (for model/image_model/thinking) clears the field.
	patchAgentReq struct {
		Version    int64     `json:"version"`
		Name       *string   `json:"name"`
		Model      *string   `json:"model"`
		ImageModel *string   `json:"image_model"`
		Thinking   *string   `json:"thinking"`
		Tools      *[]string `json:"tools"`
		Skills     *[]string `json:"skills"`
	}
	// editDraftReq: version 0 creates the draft from base.
	editDraftReq struct {
		Base    string   `json:"base"`
		Version int64    `json:"version"`
		Spec    specJSON `json:"spec"`
	}
	promoteReq struct {
		Version int64 `json:"version"`
	}
	saveAsReq struct {
		Version int64  `json:"version"`
		ID      string `json:"id"`
		Name    string `json:"name"`
	}
)

func (j patchAgentReq) overrides(entries []modelapp.ModelEntry) domain.PresetOverrides {
	var ov domain.PresetOverrides
	if j.Model != nil {
		m := resolveModelID(entries, *j.Model)
		ov.Model = &m
	}
	if j.ImageModel != nil {
		im := resolveModelID(entries, *j.ImageModel)
		ov.ImageModel = &im
	}
	if j.Thinking != nil {
		th := kernel.ThinkingLevel(*j.Thinking)
		ov.Thinking = &th
	}
	if j.Tools != nil {
		tools := append([]string{}, *j.Tools...)
		ov.ToolGroups = &tools
	}
	if j.Skills != nil {
		skills := make([]domain.SkillName, len(*j.Skills))
		for i, n := range *j.Skills {
			skills[i] = domain.SkillName(n)
		}
		ov.Skills = &skills
	}
	return ov
}
