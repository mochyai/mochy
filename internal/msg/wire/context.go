package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// EpochReason values explain why a ContextEpoch was opened.
const (
	EpochReasonInitial         = "initial"
	EpochReasonCompaction      = "compaction"
	EpochReasonForkUncompacted = "fork_uncompacted"
	EpochReasonCompatVersion   = "compat_version"
	EpochReasonLegacyBaseline  = "legacy_baseline"
	EpochReasonLayoutUpgrade   = "layout_upgrade"
)

// ContextNote IDs name static system rules frozen into a ContextEpoch or
// appended once via ContextDelta.AddNotes so deploys never rewrite an
// existing conversation's frozen head snapshot or tools.
const (
	ContextNoteUntrustedData = "untrusted_data"
)

// ToolRef points to an immutable content-addressed ToolSnapshot by name and
// canonical sha256 hex digest.
type ToolRef struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

// ToolSnapshot is a frozen, content-addressed tool declaration. ParamsJSON
// holds canonical sorted-key JSON Schema (empty when the tool takes no
// arguments); Hash is the hex sha256 of canonical (Name, Desc, ParamsJSON,
// CompatVersion).
type ToolSnapshot struct {
	Hash          string          `json:"hash"`
	Name          string          `json:"name"`
	Desc          string          `json:"desc"`
	ParamsJSON    json.RawMessage `json:"params_json,omitempty"`
	CompatVersion int             `json:"compat_version"`
}

// SkillSummary is the model-visible directory entry of a selected skill.
type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// RecoveredSkill records the metadata of a previously invoked skill
// re-injected into a post-compaction ContextEpoch's rendered Parts.
// ContentHash holds the hex sha256 of the rendered <skill_content> block when
// untruncated (empty when Truncated is true) so duplicate activations match
// without duplicating the full skill body on the wire node.
type RecoveredSkill struct {
	Name        string `json:"name"`
	ContentHash string `json:"content_hash,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// PresetSummary is the model-visible directory entry of a saved agent preset.
type PresetSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ImageModelSummary is the model-visible directory entry of an available
// image-generation model.
type ImageModelSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// CloudSpaceState tracks whether the user's cloud space is available and which
// deployment space identity is mounted. LastSpaceID retains the most recent
// non-empty SpaceID across offline periods so cross-deployment switches
// (A -> offline desktop -> B) are detected when returning online. HostScope
// optionally identifies an unsynced host-local storage scope so scope switches
// can trigger an Epoch re-bake while staying rollback-compatible.
//
// ReadCloudOff marks a run whose Read cannot reach space:/ (it has Read for
// attachment references but not the file tools), so the model was not told
// about space:/ paths there and is told once Read can reach them again. It
// is set only while the space is available. An old epoch without it had a
// Read that always reached the space.
type CloudSpaceState struct {
	Available    bool   `json:"available"`
	SpaceID      string `json:"space_id,omitempty"`
	LastSpaceID  string `json:"last_space_id,omitempty"`
	HostScope    string `json:"host_scope,omitempty"`
	ReadCloudOff bool   `json:"read_cloud_off,omitempty"`
}

// MountedEnv identifies one environment mounted onto a branch (a user machine
// or a sandbox world).
type MountedEnv struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ExecEnvState tracks the branch's actual execution target,
// authorized mounted set, and live lock state for turn-start/delta context
// injection.
type ExecEnvState struct {
	OS         string       `json:"os,omitempty"`
	Arch       string       `json:"arch,omitempty"`
	Shell      string       `json:"shell,omitempty"`
	WorkDir    string       `json:"work_dir,omitempty"`
	Image      string       `json:"image,omitempty"`
	FocusKind  string       `json:"focus_kind,omitempty"`
	FocusID    string       `json:"focus_id,omitempty"`
	FocusName  string       `json:"focus_name,omitempty"`
	Predicted  bool         `json:"predicted,omitempty"`
	CreateKind string       `json:"create_kind,omitempty"`
	EnvLocked  bool         `json:"env_locked,omitempty"`
	NoSandbox  bool         `json:"no_sandbox,omitempty"`
	Mounted    []MountedEnv `json:"mounted,omitempty"`
}

// Equal reports whether a and b describe identical execution environment state
// (assuming canonicalized Mounted ordering).
func (a *ExecEnvState) Equal(b *ExecEnvState) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.FocusKind == b.FocusKind &&
		a.FocusID == b.FocusID &&
		a.FocusName == b.FocusName &&
		a.Predicted == b.Predicted &&
		a.OS == b.OS && a.Arch == b.Arch &&
		a.Shell == b.Shell && a.WorkDir == b.WorkDir && a.Image == b.Image &&
		a.CreateKind == b.CreateKind &&
		a.EnvLocked == b.EnvLocked &&
		a.NoSandbox == b.NoSandbox &&
		slices.Equal(a.Mounted, b.Mounted)
}

// Clone returns a deep copy of e, or nil when e is nil.
func (e *ExecEnvState) Clone() *ExecEnvState {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Mounted = slices.Clone(e.Mounted)
	return &cp
}

// EnvState is the structured environment snapshot folded across an Epoch and
// its Deltas so Reconciler diffs live state deterministically without parsing
// model-visible prose. MemoryEnabled records whether long-term memory was on
// for the epoch (older epochs without it had memory on iff MemoryFragments is
// non-empty). When memory is off, MemorySections and MemoryReadOnly are zero
// and ignored; when memory is on, MemorySections are the sorted sections the
// run's agent loads and MemoryReadOnly says the epoch's memory guide is the
// one for a run that cannot write files.
type EnvState struct {
	Skills             []SkillSummary      `json:"skills,omitempty"`
	SavedAgents        []PresetSummary     `json:"saved_agents,omitempty"`
	ImageModels        []ImageModelSummary `json:"image_models,omitempty"`
	CloudSpace         CloudSpaceState     `json:"cloud_space"`
	ExecEnv            *ExecEnvState       `json:"exec_env,omitempty"`
	WebMonth           string              `json:"web_month,omitempty"`
	MemoryEnabled      bool                `json:"memory_enabled,omitempty"`
	MemorySections     []string            `json:"memory_sections,omitempty"`
	MemoryReadOnly     bool                `json:"memory_read_only,omitempty"`
	MemoryGuideVersion int                 `json:"memory_guide_version,omitempty"`
}

// ContextEpoch is the immutable prefix baseline of one compaction epoch:
// the payload of a ContextEpochEntry, or of a RoleInjection Node in older
// history. SegmentID binds the epoch to the Segment in
// effect when it opened (empty when uncompacted). Layout is the structural
// request-layout version the epoch was opened for (0 before head snapshots
// existed): only pre-snapshot epochs (< 1) upgrade via layout_upgrade; new
// system rules and prose changes never force an epoch replacement.
// ModelInstructions freezes the per-model supplemental developer instructions
// in effect when the epoch opened; mid-epoch changes append a tail ContextDelta
// instead of mutating the request header.
type ContextEpoch struct {
	SegmentID         string           `json:"segment_id,omitempty"`
	Tools             []ToolRef        `json:"tools,omitempty"`
	DisabledTools     []string         `json:"disabled_tools,omitempty"`
	Instructions      string           `json:"instructions,omitempty"`
	InstructionsHash  string           `json:"instructions_hash"`
	ModelInstructions string           `json:"model_instructions,omitempty"`
	MemoryFragments   []string         `json:"memory_fragments,omitempty"`
	Env               EnvState         `json:"env"`
	Notes             []string         `json:"notes,omitempty"`
	Reason            string           `json:"reason,omitempty"`
	RecoveredSkills   []RecoveredSkill `json:"recovered_skills,omitempty"`
	Layout            int              `json:"layout,omitempty"`
}

// ContextDelta is an append-only structured state patch committed at the tail
// of a branch: the payload of a ContextDeltaEntry, or of a RoleInjection Node
// in older history, whose Parts freeze the prose (nil when only
// SetInstructions changed).
type ContextDelta struct {
	AddTools             []ToolRef           `json:"add_tools,omitempty"`
	DisableTools         []string            `json:"disable_tools,omitempty"`
	EnableTools          []string            `json:"enable_tools,omitempty"`
	SetInstructions      *string             `json:"set_instructions,omitempty"`
	InstructionsHash     string              `json:"instructions_hash,omitempty"`
	SetModelInstructions *string             `json:"set_model_instructions,omitempty"`
	SkillsAdded          []SkillSummary      `json:"skills_added,omitempty"`
	SkillsUpdated        []SkillSummary      `json:"skills_updated,omitempty"`
	SkillsRemoved        []string            `json:"skills_removed,omitempty"`
	AgentsAdded          []PresetSummary     `json:"agents_added,omitempty"`
	AgentsUpdated        []PresetSummary     `json:"agents_updated,omitempty"`
	AgentsRemoved        []string            `json:"agents_removed,omitempty"`
	ImageModelsAdded     []ImageModelSummary `json:"image_models_added,omitempty"`
	ImageModelsUpdated   []ImageModelSummary `json:"image_models_updated,omitempty"`
	ImageModelsRemoved   []string            `json:"image_models_removed,omitempty"`
	CloudSpace           *CloudSpaceState    `json:"cloud_space,omitempty"`
	ExecEnv              *ExecEnvState       `json:"exec_env,omitempty"`
	WebMonth             string              `json:"web_month,omitempty"`
	AddNotes             []string            `json:"add_notes,omitempty"`
}

// ContextEpochEntry is a ContextEpoch stored as a log entry of its own: a
// closed control entry that takes no message number, does not move the
// branch leaf and is written only when no tool call is open. Text is the
// frozen model-visible prose (empty: none); while the epoch is current it
// shows, with its memory fragments, as the one user-role <system-reminder>
// snapshot at the head of the request, not at its position.
type ContextEpochEntry struct {
	ContextEpoch
	Text string `json:"text,omitempty"`
}

// ContextDeltaEntry is a ContextDelta stored as a log entry of its own, a
// closed control entry like ContextEpochEntry. Text is the frozen prose
// (empty when only SetInstructions changed).
type ContextDeltaEntry struct {
	ContextDelta
	Text string `json:"text,omitempty"`
}

// InstructionsHash returns the hex sha256 digest of system instructions.
func InstructionsHash(instructions string) string {
	sum := sha256.Sum256([]byte(instructions))
	return hex.EncodeToString(sum[:])
}

// SkillContentHash returns the hex sha256 digest of a rendered <skill_content> block.
func SkillContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// ContextEpochOf reads the epoch e carries: a ContextEpochEntry, or the
// payload of an older RoleInjection node. It only recognizes the payload;
// a caller folding live history skips superseded nodes itself.
func ContextEpochOf(e Entry) (ContextEpoch, bool) {
	switch e := e.(type) {
	case ContextEpochEntry:
		return e.ContextEpoch, true
	case Node:
		if e.Role == RoleInjection && e.ContextEpoch != nil {
			return *e.ContextEpoch, true
		}
	}
	return ContextEpoch{}, false
}

// ContextDeltaOf reads the delta e carries, as ContextEpochOf does.
func ContextDeltaOf(e Entry) (ContextDelta, bool) {
	switch e := e.(type) {
	case ContextDeltaEntry:
		return e.ContextDelta, true
	case Node:
		if e.Role == RoleInjection && e.ContextDelta != nil {
			return *e.ContextDelta, true
		}
	}
	return ContextDelta{}, false
}

// IsContextEntry reports whether e carries an epoch or a delta.
func IsContextEntry(e Entry) bool {
	if _, ok := ContextEpochOf(e); ok {
		return true
	}
	_, ok := ContextDeltaOf(e)
	return ok
}

// ContextText is the frozen text a native context entry adds, "" for any
// other entry (including older RoleInjection nodes, whose text lives in
// their Parts).
func ContextText(e Entry) string {
	switch c := e.(type) {
	case ContextEpochEntry:
		return c.Text
	case ContextDeltaEntry:
		return c.Text
	}
	return ""
}

// EpochHasMemory reports whether ep carries at least one non-empty memory
// fragment that an agent run renders into its head snapshot.
func EpochHasMemory(ep ContextEpoch) bool {
	return slices.ContainsFunc(ep.MemoryFragments, func(f string) bool { return f != "" })
}

// EntryInstructionsHash resolves the instructions digest e defines: an
// epoch's, or a delta's that sets instructions; a stored hash wins, and a
// missing one is computed. ok is false for every other entry. Like
// ContextEpochOf it does not look at Superseded.
func EntryInstructionsHash(e Entry) (string, bool) {
	if ep, ok := ContextEpochOf(e); ok {
		if ep.InstructionsHash != "" {
			return ep.InstructionsHash, true
		}
		return InstructionsHash(ep.Instructions), true
	}
	if d, ok := ContextDeltaOf(e); ok && d.SetInstructions != nil {
		if d.InstructionsHash != "" {
			return d.InstructionsHash, true
		}
		return InstructionsHash(*d.SetInstructions), true
	}
	return "", false
}

// SkillChangesOf extracts the sorted skill names added, updated, or removed by
// d. ok is false when d carries no skill changes.
func SkillChangesOf(d ContextDelta) (added, updated, removed []string, ok bool) {
	if len(d.SkillsAdded) == 0 && len(d.SkillsUpdated) == 0 && len(d.SkillsRemoved) == 0 {
		return nil, nil, nil, false
	}
	if len(d.SkillsAdded) > 0 {
		added = make([]string, len(d.SkillsAdded))
		for i, s := range d.SkillsAdded {
			added[i] = s.Name
		}
		slices.Sort(added)
	}
	if len(d.SkillsUpdated) > 0 {
		updated = make([]string, len(d.SkillsUpdated))
		for i, s := range d.SkillsUpdated {
			updated[i] = s.Name
		}
		slices.Sort(updated)
	}
	if len(d.SkillsRemoved) > 0 {
		removed = slices.Clone(d.SkillsRemoved)
		slices.Sort(removed)
	}
	return added, updated, removed, true
}

// ContextFrozenText returns the frozen model-visible text carried by e:
// ContextText for native ContextEpochEntry/ContextDeltaEntry, or the
// concatenated Text parts of a legacy RoleInjection Node.
func ContextFrozenText(e Entry) string {
	if n, ok := e.(Node); ok {
		var b strings.Builder
		for _, p := range n.Parts {
			if t, ok := p.(Text); ok {
				b.WriteString(t.Text)
			}
		}
		return b.String()
	}
	return ContextText(e)
}

// IsNoticeAnchor reports whether a node of role r can serve as the display
// anchor for a subsequent context notice (visible, non-tool messages).
func IsNoticeAnchor(r Role) bool {
	return r != RoleInjection && r != RoleTool
}

// ContextNoticeID is the stable display id of a context notice projected from
// the log entry at ref.
func ContextNoticeID(ref NodeRef) string {
	return "ctx:" + FormatRef(ref)
}
