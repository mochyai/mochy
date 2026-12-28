// Package domain holds the agent rules: presets, per-tree drafts, built-in
// agents, the skill catalog view and the resolution of a frozen RunConfig.
package domain

import (
	"cmp"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
)

// Mode is chat (no tools, skills or environment) or agent (all three).
type Mode string

const (
	ModeChat  Mode = "chat"
	ModeAgent Mode = "agent"
)

// PresetID names a preset inside its owner. Built-in IDs carry BuiltinPrefix.
type PresetID string

// BuiltinPrefix is reserved for built-in agent IDs.
const BuiltinPrefix = "builtin:"

// SkillName is the name a skill's front matter declares; SkillWarnings
// reports one breaking the naming rule.
type SkillName string

// SkillSource says where a skill's content lives.
type SkillSource string

const (
	SourceGlobal SkillSource = "global"
	SourceUser   SkillSource = "user"
)

// ContentHash is the hex SHA-256 of a skill's content.
type ContentHash string

// CatalogModelID is opaque here and interpreted by the model context. Empty
// means not specified.
type CatalogModelID string

// ImageParams holds per-request image-generation options frozen on a run.
// Aliases kernel.ImageParams so all contexts share one value type.
type ImageParams = kernel.ImageParams

// EnvPolicy constants control the execution environment trust boundary for runs
// created from a preset. Empty ("") uses the default personal boundary;
// "isolated" creates an untrusted isolated boundary.
const (
	EnvPolicyDefault  = ""
	EnvPolicyIsolated = "isolated"
)

// Spec is the full editable content of an agent. MemorySections names the
// memory sections whose summaries a run of it loads when its context opens;
// the sections stay readable whether named or not.
type Spec struct {
	Name           string
	Description    string
	Instructions   string
	Model          CatalogModelID
	ImageModel     CatalogModelID
	Thinking       kernel.ThinkingLevel
	Mode           Mode
	ToolGroups     []string
	Skills         []SkillName
	MemorySections []string
	EnvPolicy      string
	DefaultLockEnv bool
}

// EffectiveDefaultLockEnv reports whether new conversations created from s
// start with their execution environment locked, dual-reading legacy
// EnvPolicyIsolated.
func (s Spec) EffectiveDefaultLockEnv() bool {
	return s.DefaultLockEnv || s.EnvPolicy == EnvPolicyIsolated
}

func (s Spec) clone() Spec {
	s.ToolGroups = append([]string(nil), s.ToolGroups...)
	s.Skills = append([]SkillName(nil), s.Skills...)
	s.MemorySections = append([]string(nil), s.MemorySections...)
	return s
}

// RefKind is the kind of agent a PresetRef points at.
type RefKind string

const (
	RefBuiltin RefKind = "builtin"
	RefUser    RefKind = "user"
	RefDraft   RefKind = "draft"
	// RefInline is a request's own agent config; it has no ID or version.
	RefInline RefKind = "inline"
)

// PresetRef identifies where a Spec came from. For a draft, ID is the base
// preset and Version is the draft's own version.
type PresetRef struct {
	Kind    RefKind
	ID      PresetID
	Version int64
}

// PresetView is one entry of the agent list. CreatedAt and UpdatedAt are
// when a user preset's row was first and last written; zero for a
// built-in, an inline config and a row written before they were kept.
type PresetView struct {
	Ref                  PresetRef
	Spec                 Spec
	ReadOnly             bool
	CreatedAt, UpdatedAt time.Time
}

// PresetOverrides holds the sparse preset fields that may be patched
// independently of a preset's instructions, description and mode.
// A nil pointer inherits the preset's current value; a non-nil pointer
// replaces it (an empty slice clears ToolGroups or Skills; an empty ID or
// level clears Model, ImageModel or Thinking).
type PresetOverrides struct {
	Model      *CatalogModelID
	ImageModel *CatalogModelID
	Thinking   *kernel.ThinkingLevel
	ToolGroups *[]string
	Skills     *[]SkillName
}

// IsEmpty reports whether every override field is nil.
func (ov PresetOverrides) IsEmpty() bool {
	return ov.Model == nil && ov.ImageModel == nil && ov.Thinking == nil && ov.ToolGroups == nil && ov.Skills == nil
}

// RunOverrides are the per-request or per-branch agent choices layered on top
// of a preset when resolving a run.
// Chat runs the chosen agent as a chat: its instructions, model and
// thinking, without its tools, skills or identity (old resolveRunConfig in
// chat mode).
type RunOverrides struct {
	PresetOverrides
	ImageParams *ImageParams
	Chat        bool
}

// AgentChoice selects the agent of a run: a preset, the draft of a tree, or
// an inline Spec that is the run's whole config. At most one field is set,
// except that an inline Spec may name the preset it runs as
// (NamedInlineView); none selects the chat built-in, which carries the
// deployment defaults.
type AgentChoice struct {
	PresetID PresetID
	UseDraft kernel.TreeID
	Inline   *Spec
}

// ModelCaps is what resolution needs from a model. ThinkingDefault is the
// level used when no spec sets one; Facts are frozen into the RunConfig.
type ModelCaps struct {
	ThinkingLevels  []kernel.ThinkingLevel
	ThinkingDefault kernel.ThinkingLevel
	Facts           ModelFacts
}

// ModelFacts are what a run decides on about its model, read from the
// catalog once when its config is resolved: its admission, the turns
// queued behind it and its attempts decide on them however the catalog
// changes meanwhile, except that images sent later on the same config must
// also suit the catalog as it is then. Image is nil for a model declaring
// no image capabilities. The zero value is a model declaring nothing, which
// Capabilities decides on by the model context's rules: text out, images
// in, tools with text out, and no image capabilities.
type ModelFacts struct {
	Key, Name           string
	In, Out             []modeldomain.Modality
	SupportsTools       *bool
	Image               *modeldomain.ImageCapabilities
	CompactionThreshold int
	Instructions        string
}

// Frozen reports whether resolution recorded f. Resolution always records
// tool support, so facts without it are those of a snapshot an older server
// wrote before facts were frozen: what depends on that run's model reads
// the catalog as it is now.
func (f ModelFacts) Frozen() bool { return f.SupportsTools != nil }

// Capabilities are f as the model context's capabilities, whose rules
// (pure image, tool support, image input) decide on them.
func (f ModelFacts) Capabilities() modeldomain.Capabilities {
	return modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: f.In, Out: f.Out},
		SupportsTools: f.SupportsTools, Image: f.Image}
}

// Skill is one parsed, visible skill. AllowedTools is the manifest's
// allowed-tools as written (ParseAllowedTools), a string so Skill stays
// comparable; empty declares nothing. NoModelInvocation is the metadata
// disable-model-invocation: true, which keeps the skill out of the
// model-visible skill catalog (LiveCatalog.ListSkills).
type Skill struct {
	Name              SkillName
	Description       string
	Source            SkillSource
	Hash              ContentHash
	AllowedTools      string
	NoModelInvocation bool
	// Body is the instructions after the front matter: what activating
	// the skill gives the model.
	Body string
}

// RunConfig is the snapshot frozen at admission; execution reads only this.
// Name is the display name of the chosen preset or draft when Source names
// one, empty for an inline config and for snapshots written before it existed.
// SkillNames holds the selected skill allowlist; live skill catalogs and saved
// agent presets are reconciled at round boundaries rather than frozen here.
// ModelFacts are Model's, as resolution read them. MemorySections are the
// Spec's, empty for a chat run.
type RunConfig struct {
	Source         PresetRef
	Name           string
	Instructions   string
	Model          CatalogModelID
	ModelFacts     ModelFacts
	ImageModel     CatalogModelID
	ImageParams    *ImageParams
	Thinking       kernel.ThinkingLevel
	Mode           Mode
	ToolGroups     []string
	SkillNames     []SkillName
	MemorySections []string
	Hidden         bool
	EnvPolicy      string
	DefaultLockEnv bool
}

// EffectiveDefaultLockEnv reports whether the resolved run config requests
// locked execution environments by default, dual-reading legacy EnvPolicyIsolated.
func (c RunConfig) EffectiveDefaultLockEnv() bool {
	return c.DefaultLockEnv || c.EnvPolicy == EnvPolicyIsolated
}

// ModelKey names the run's model as clients key it: its client key, else
// its catalog ID.
func (c RunConfig) ModelKey() string { return cmp.Or(c.ModelFacts.Key, string(c.Model)) }

// ModelName names the run's model to its owner: its catalog name, else
// ModelKey.
func (c RunConfig) ModelName() string { return cmp.Or(c.ModelFacts.Name, c.ModelKey()) }
