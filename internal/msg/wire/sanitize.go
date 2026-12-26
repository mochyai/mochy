package wire

import (
	"encoding/json"
	"maps"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
)

// Sanitized is n as it is stored: NUL replaced with U+FFFD in every text
// it stores. Model and tool output may carry NUL, and a stored node must
// never fail a write on it: retrying the same output fails the same way.
// n is left alone; ids and call ids are not touched.
func Sanitized(n Node) Node {
	n.Parts = sanitizeParts(n.Parts)
	n.Extras = sanitizeExtras(n.Extras)
	n.Notices = sanitizeNotices(n.Notices)
	n.ClientID = kernel.SanitizeText(n.ClientID)
	n.FinishReason = kernel.SanitizeText(n.FinishReason)
	n.Display = sanitizeDisplay(n.Display)
	n.ContextEpoch = sanitizeContextEpoch(n.ContextEpoch)
	n.ContextDelta = sanitizeContextDelta(n.ContextDelta)
	return n
}

// SanitizedEntry is e as it is stored: a Node as Sanitized makes it, and a
// Segment, Failure or context entry with NUL replaced in every text, Text
// included. Other entries are returned as they are.
func SanitizedEntry(e Entry) Entry {
	switch e := e.(type) {
	case Node:
		return Sanitized(e)
	case Segment:
		e.Summary = kernel.SanitizeText(e.Summary)
		return e
	case Failure:
		e.Message = kernel.SanitizeText(e.Message)
		e.FinishReason = kernel.SanitizeText(e.FinishReason)
		e.Stop = sanitizeRunStop(e.Stop)
		return e
	case ContextEpochEntry:
		return ContextEpochEntry{ContextEpoch: *sanitizeContextEpoch(&e.ContextEpoch), Text: kernel.SanitizeText(e.Text)}
	case ContextDeltaEntry:
		return ContextDeltaEntry{ContextDelta: *sanitizeContextDelta(&e.ContextDelta), Text: kernel.SanitizeText(e.Text)}
	}
	return e
}

func sanitizeRunStop(s *RunStop) *RunStop {
	if s == nil {
		return nil
	}
	c := *s
	c.Kind = kernel.SanitizeText(c.Kind)
	c.Channel = kernel.SanitizeText(c.Channel)
	c.ProviderID = kernel.SanitizeText(c.ProviderID)
	c.Error = kernel.SanitizeText(c.Error)
	return &c
}

func sanitizeParts(in Parts) Parts {
	if in == nil {
		return nil
	}
	ps := make(Parts, len(in))
	for i, p := range in {
		switch x := p.(type) {
		case Text:
			x.Text = kernel.SanitizeText(x.Text)
			p = x
		case Reasoning:
			x.Text, x.Signature = kernel.SanitizeText(x.Text), kernel.SanitizeText(x.Signature)
			p = x
		case File:
			x.Name = kernel.SanitizeText(x.Name)
			p = x
		case ToolCall:
			x.Name, x.Args = kernel.SanitizeText(x.Name), kernel.SanitizeText(x.Args)
			p = x
		case ToolResult:
			x.Name, x.Content = kernel.SanitizeText(x.Name), kernel.SanitizeText(x.Content)
			x.File = sanitizeFile(x.File)
			p = x
		}
		ps[i] = p
	}
	return ps
}

// sanitizeExtras replaces NUL escapes in the encoded provider extras.
func sanitizeExtras(x Extras) Extras {
	x.Origin = kernel.SanitizeText(x.Origin)
	x.Values, x.Runtime = sanitizeValues(x.Values), sanitizeValues(x.Runtime)
	return x
}

func sanitizeValues(values map[string]json.RawMessage) map[string]json.RawMessage {
	if values == nil {
		return nil
	}
	values = maps.Clone(values)
	for k, v := range values {
		values[k] = json.RawMessage(kernel.SanitizeJSON(v))
	}
	return values
}

// sanitizeDisplay replaces NUL escapes in the display metadata.
func sanitizeDisplay(d json.RawMessage) json.RawMessage {
	if len(d) == 0 {
		return nil
	}
	return json.RawMessage(kernel.SanitizeJSON(d))
}

func sanitizeFile(f *tool.FileState) *tool.FileState {
	if f == nil {
		return nil
	}
	c := *f
	c.World, c.Path = kernel.SanitizeText(c.World), kernel.SanitizeText(c.Path)
	c.Version, c.Source = kernel.SanitizeText(c.Version), kernel.SanitizeText(c.Source)
	return &c
}

func sanitizeNotices(ns []tool.FileNotice) []tool.FileNotice {
	if len(ns) == 0 {
		return nil
	}
	out := make([]tool.FileNotice, len(ns))
	for i, n := range ns {
		out[i] = tool.FileNotice{World: kernel.SanitizeText(n.World), Path: kernel.SanitizeText(n.Path),
			Baseline: kernel.SanitizeText(n.Baseline), Version: kernel.SanitizeText(n.Version),
			Text: kernel.SanitizeText(n.Text), Source: kernel.SanitizeText(n.Source)}
	}
	return out
}

func sanitizeContextEpoch(e *ContextEpoch) *ContextEpoch {
	if e == nil {
		return nil
	}
	c := *e
	c.SegmentID = kernel.SanitizeText(c.SegmentID)
	c.Tools = sanitizeToolRefs(c.Tools)
	c.DisabledTools = sanitizeStrings(c.DisabledTools)
	c.Instructions = kernel.SanitizeText(c.Instructions)
	c.InstructionsHash = kernel.SanitizeText(c.InstructionsHash)
	c.ModelInstructions = kernel.SanitizeText(c.ModelInstructions)
	c.MemoryFragments = sanitizeStrings(c.MemoryFragments)
	c.Env = SanitizedEnv(c.Env)
	c.Reason = kernel.SanitizeText(c.Reason)
	c.RecoveredSkills = sanitizeRecoveredSkills(c.RecoveredSkills)
	return &c
}

func sanitizeContextDelta(d *ContextDelta) *ContextDelta {
	if d == nil {
		return nil
	}
	c := *d
	c.AddTools = sanitizeToolRefs(c.AddTools)
	c.DisableTools = sanitizeStrings(c.DisableTools)
	c.EnableTools = sanitizeStrings(c.EnableTools)
	if c.SetInstructions != nil {
		s := kernel.SanitizeText(*c.SetInstructions)
		c.SetInstructions = &s
	}
	c.InstructionsHash = kernel.SanitizeText(c.InstructionsHash)
	if c.SetModelInstructions != nil {
		s := kernel.SanitizeText(*c.SetModelInstructions)
		c.SetModelInstructions = &s
	}
	c.SkillsAdded = sanitizeSkillSummaries(c.SkillsAdded)
	c.SkillsUpdated = sanitizeSkillSummaries(c.SkillsUpdated)
	c.SkillsRemoved = sanitizeStrings(c.SkillsRemoved)
	c.AgentsAdded = sanitizePresetSummaries(c.AgentsAdded)
	c.AgentsUpdated = sanitizePresetSummaries(c.AgentsUpdated)
	c.AgentsRemoved = sanitizeStrings(c.AgentsRemoved)
	c.ImageModelsAdded = sanitizeImageModelSummaries(c.ImageModelsAdded)
	c.ImageModelsUpdated = sanitizeImageModelSummaries(c.ImageModelsUpdated)
	c.ImageModelsRemoved = sanitizeStrings(c.ImageModelsRemoved)
	if c.CloudSpace != nil {
		cs := sanitizeCloudSpace(*c.CloudSpace)
		c.CloudSpace = &cs
	}
	c.ExecEnv = sanitizeExecEnv(c.ExecEnv)
	c.WebMonth = kernel.SanitizeText(c.WebMonth)
	return &c
}

// SanitizedEnv is e as an epoch stores it, NUL replaced in every text. The
// reconciler cleans the live environment with it before comparing it with
// the stored one, so a NUL in a live value is not a change.
func SanitizedEnv(e EnvState) EnvState {
	return EnvState{
		Skills:             sanitizeSkillSummaries(e.Skills),
		SavedAgents:        sanitizePresetSummaries(e.SavedAgents),
		ImageModels:        sanitizeImageModelSummaries(e.ImageModels),
		CloudSpace:         sanitizeCloudSpace(e.CloudSpace),
		ExecEnv:            sanitizeExecEnv(e.ExecEnv),
		WebMonth:           kernel.SanitizeText(e.WebMonth),
		MemoryEnabled:      e.MemoryEnabled,
		MemorySections:     sanitizeStrings(e.MemorySections),
		MemoryReadOnly:     e.MemoryReadOnly,
		MemoryGuideVersion: e.MemoryGuideVersion,
	}
}

func sanitizeExecEnv(ee *ExecEnvState) *ExecEnvState {
	if ee == nil {
		return nil
	}
	out := &ExecEnvState{
		OS:         kernel.SanitizeText(ee.OS),
		Arch:       kernel.SanitizeText(ee.Arch),
		Shell:      kernel.SanitizeText(ee.Shell),
		WorkDir:    kernel.SanitizeText(ee.WorkDir),
		Image:      kernel.SanitizeText(ee.Image),
		FocusKind:  kernel.SanitizeText(ee.FocusKind),
		FocusID:    kernel.SanitizeText(ee.FocusID),
		FocusName:  kernel.SanitizeText(ee.FocusName),
		Predicted:  ee.Predicted,
		CreateKind: kernel.SanitizeText(ee.CreateKind),
		EnvLocked:  ee.EnvLocked,
		NoSandbox:  ee.NoSandbox,
	}
	if ee.Mounted != nil {
		out.Mounted = make([]MountedEnv, len(ee.Mounted))
		for i, m := range ee.Mounted {
			out.Mounted[i] = MountedEnv{
				Kind: kernel.SanitizeText(m.Kind),
				ID:   kernel.SanitizeText(m.ID),
				Name: kernel.SanitizeText(m.Name),
			}
		}
	}
	return out
}

func sanitizeCloudSpace(cs CloudSpaceState) CloudSpaceState {
	return CloudSpaceState{
		Available:    cs.Available,
		SpaceID:      kernel.SanitizeText(cs.SpaceID),
		LastSpaceID:  kernel.SanitizeText(cs.LastSpaceID),
		HostScope:    kernel.SanitizeText(cs.HostScope),
		ReadCloudOff: cs.ReadCloudOff,
	}
}

func sanitizeToolRefs(in []ToolRef) []ToolRef {
	if in == nil {
		return nil
	}
	out := make([]ToolRef, len(in))
	for i, r := range in {
		out[i] = ToolRef{Name: kernel.SanitizeText(r.Name), Hash: kernel.SanitizeText(r.Hash)}
	}
	return out
}

func sanitizeStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = kernel.SanitizeText(s)
	}
	return out
}

func sanitizeSkillSummaries(in []SkillSummary) []SkillSummary {
	if in == nil {
		return nil
	}
	out := make([]SkillSummary, len(in))
	for i, s := range in {
		out[i] = SkillSummary{Name: kernel.SanitizeText(s.Name), Description: kernel.SanitizeText(s.Description)}
	}
	return out
}

func sanitizeRecoveredSkills(in []RecoveredSkill) []RecoveredSkill {
	if in == nil {
		return nil
	}
	out := make([]RecoveredSkill, len(in))
	for i, s := range in {
		out[i] = RecoveredSkill{
			Name:        kernel.SanitizeText(s.Name),
			ContentHash: kernel.SanitizeText(s.ContentHash),
			Truncated:   s.Truncated,
		}
	}
	return out
}

func sanitizePresetSummaries(in []PresetSummary) []PresetSummary {
	if in == nil {
		return nil
	}
	out := make([]PresetSummary, len(in))
	for i, p := range in {
		out[i] = PresetSummary{ID: kernel.SanitizeText(p.ID), Name: kernel.SanitizeText(p.Name), Description: kernel.SanitizeText(p.Description)}
	}
	return out
}

func sanitizeImageModelSummaries(in []ImageModelSummary) []ImageModelSummary {
	if in == nil {
		return nil
	}
	out := make([]ImageModelSummary, len(in))
	for i, m := range in {
		out[i] = ImageModelSummary{ID: kernel.SanitizeText(m.ID), Name: kernel.SanitizeText(m.Name), Description: kernel.SanitizeText(m.Description)}
	}
	return out
}
