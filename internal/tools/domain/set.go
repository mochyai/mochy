package domain

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/tool"
)

// GroupImage is the image-generation tool group.
const GroupImage = "image"

// ToolActivateSkill is the skill activation tool's model-facing name.
const ToolActivateSkill = "activate_skill"

// ToolEnvironment lists, switches or creates execution environments.
const ToolEnvironment = "Environment"

// IsEnvironmentTool includes persisted calls from before Environment replaced
// use_environment. Old approvals must still protect the following writes.
func IsEnvironmentTool(name string) bool {
	return name == ToolEnvironment || name == "use_environment"
}

func environmentAction(args string) string {
	var in struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return ""
	}
	return in.Action
}

// ChangesEnvironment reports whether a call can move the branch's focus.
func ChangesEnvironment(name, args string) bool {
	if !IsEnvironmentTool(name) {
		return false
	}
	if name != ToolEnvironment {
		return true
	}
	action := environmentAction(args)
	return action == "switch" || action == "create"
}

// CallTraits refines the tool's static contract once the arguments are known.
func CallTraits(name, args string, t tool.Traits) tool.Traits {
	if name == ToolEnvironment && environmentAction(args) == "list" {
		t.Idempotent = tool.Yes
		t.Defers = ""
	}
	return t
}

// ToolPreview is the port preview tool's model-facing name.
const ToolPreview = "Preview"

// ToolGenerateImage is the image-generation tool's model-facing name.
const ToolGenerateImage = tool.GenerateImage

// Names of the monitor tools: Monitor starts a monitor, MonitorList lists
// the tree's monitors, MonitorOutput reads a stream monitor's output.
const (
	ToolMonitor       = "Monitor"
	ToolMonitorList   = "MonitorList"
	ToolMonitorOutput = "MonitorOutput"
)

// ToolSet is the tools of one round in model order (modelOrder), so the
// same input always gives the same order and the prompt cache stays stable.
type ToolSet[I any] struct {
	entries []Entry[I]
	index   map[tool.ToolName]int
}

// Entries returns the set in model order.
func (s ToolSet[I]) Entries() []Entry[I] { return s.entries }

// Lookup returns the entry named name if it is in the set.
func (s ToolSet[I]) Lookup(name string) (Entry[I], bool) {
	i, ok := s.index[tool.ToolName(name)]
	if !ok {
		return Entry[I]{}, false
	}
	return s.entries[i], true
}

// Selected reports whether sel chooses a tool with traits t: chat mode selects
// no tools; otherwise an EveryRun tool is always selected, and any other tool
// requires its Modes to be empty or hold sel.Mode and its group to be selected,
// directly or through an old name in tool.GroupAliases (skill tools when sel names
// at least one skill).
func Selected(t tool.Traits, sel tool.Selection) bool {
	if sel.Mode == "chat" {
		return false
	}
	if t.EveryRun {
		return true
	}
	if len(t.Modes) > 0 && !slices.Contains(t.Modes, sel.Mode) {
		return false
	}
	if t.Group == tool.GroupSkills {
		return len(sel.Skills) > 0
	}
	return slices.Contains(tool.ExpandGroups(sel.Groups), t.Group)
}

// GroupWeb is the web tools' group, which also brings the readers marked
// brought in modelOrder.
const GroupWeb = "web"

// GroupFS is the file tools' group: Read of an environment path or a
// space:/ reference needs it.
const GroupFS = "fs"

// HasGroup reports whether sel selects group, directly or through an old
// name in tool.GroupAliases.
func HasGroup(sel tool.Selection, group string) bool {
	return slices.Contains(tool.ExpandGroups(sel.Groups), group)
}

// FSPerms describes which file address spaces a run's tool selection permits.
type FSPerms struct {
	AllowNativeFS    bool // native environment World paths
	AllowSpaceFS     bool // space:/ cloud space paths
	AllowAttachments bool // attachment:/ conversation references
}

// FSPermissions derives the effective file address-space permissions from a
// run's tool selection and whether Cloud Space is enabled on the deployment.
//
//   - chat mode permits none.
//   - HasGroup("fs") (directly or via "runner") permits native World paths,
//     space:/ when cloudSpaceOn is true, and attachment:/ references.
//   - Legacy HasGroup("s3") without "fs" permits space:/ (when cloudSpaceOn)
//     and attachment:/ while denying all native World paths before any World
//     is opened.
//   - Otherwise, attachment:/ is permitted only when AgentReadsAttachments holds.
func FSPermissions(sel tool.Selection, cloudSpaceOn bool) FSPerms {
	if sel.Mode == "chat" {
		return FSPerms{}
	}
	if HasGroup(sel, GroupFS) {
		return FSPerms{
			AllowNativeFS:    true,
			AllowSpaceFS:     cloudSpaceOn,
			AllowAttachments: true,
		}
	}
	if HasGroup(sel, GroupS3) {
		return FSPerms{
			AllowNativeFS:    false,
			AllowSpaceFS:     cloudSpaceOn,
			AllowAttachments: true,
		}
	}
	return FSPerms{
		AllowAttachments: AgentReadsAttachments(sel),
	}
}

// AgentReadsAttachments reports whether an agent run gets Read for its
// attachment:/ references without the file tools: its main model sees
// images, or it generates them and checks the results.
func AgentReadsAttachments(sel tool.Selection) bool {
	return sel.Mode == "agent" && (sel.MainAcceptsImages || HasGroup(sel, GroupImage))
}

// AgentCanCopyAttachments reports whether an agent run can copy conversation
// attachments via Copy into either its execution environment or cloud space.
// Works even when Cloud Space is disabled on Desktop (AllowNativeFS), or on
// legacy s3-only presets when Cloud Space is enabled (AllowSpaceFS).
func AgentCanCopyAttachments(sel tool.Selection, cloudSpaceOn bool) bool {
	if sel.Mode != "agent" {
		return false
	}
	p := FSPermissions(sel, cloudSpaceOn)
	return p.AllowAttachments && (p.AllowNativeFS || p.AllowSpaceFS)
}

// AgentPullsAttachments delegates to AgentCanCopyAttachments for callers
// transitioning from cloud_pull.
func AgentPullsAttachments(sel tool.Selection, cloudSpaceEnabled bool) bool {
	return AgentCanCopyAttachments(sel, cloudSpaceEnabled)
}

// slot is a place in modelOrder. brought marks a reader that comes with
// the selection when it does not choose the reader itself: the web group
// brings Read and Grep so the model can read a web result saved to the
// environment, and AgentReadsAttachments brings Read.
type slot struct {
	name    tool.ToolName
	brought bool
}

// modelOrder is the canonical order tools are presented to the model so the
// request prefix the prompt cache keys on stays stable across turns.
var modelOrder = []slot{
	{name: ToolExecCommand}, {name: ToolEnvironment},
	{name: "Read"}, {name: "Edit"}, {name: "Write"}, {name: "Delete"}, {name: "Glob"}, {name: ToolTree}, {name: "Grep"}, {name: ToolUpdatePlan},
	{name: ToolCopy}, {name: ToolMove}, {name: ToolFileInfo}, {name: ToolFileDownloadLink},
	{name: "Agent"},
	{name: "WebSearch"}, {name: "WebFetch"}, {name: "Read", brought: true}, {name: "Grep", brought: true},
	{name: ToolGenerateImage},
	{name: ToolActivateSkill},
	{name: ToolTaskStop}, {name: ToolWriteStdin},
	{name: "AskUserQuestion"},
}

// isS3LegacyTool reports whether name is part of the space-only tool subset
// selected for legacy presets that specify GroupS3 without GroupFS (excluding
// Grep, which requires a native execution environment).
func isS3LegacyTool(name tool.ToolName) bool {
	switch string(name) {
	case ToolRead, ToolEdit, ToolWrite, ToolDelete, ToolGlob, ToolTree,
		ToolCopy, ToolMove, ToolFileInfo, ToolFileDownloadLink:
		return true
	default:
		return false
	}
}

// Select returns the tools sel chooses, and the readers it brings, in
// modelOrder. It ignores Needs: execution checks world availability at call
// time. Legacy presets naming GroupS3 without GroupFS receive the unified
// space-capable FS tools (excluding Grep) while FSPermissions denies all
// native World paths before any World is opened.
func Select[I any](reg *Registry[I], sel tool.Selection) ToolSet[I] {
	all := reg.All()
	web := slices.ContainsFunc(all, func(e Entry[I]) bool { return e.Traits.Group == GroupWeb && Selected(e.Traits, sel) })
	attach := AgentReadsAttachments(sel)
	s3Only := sel.Mode != "chat" && HasGroup(sel, GroupS3) && !HasGroup(sel, GroupFS)
	type ranked struct {
		e    Entry[I]
		rank int
	}
	var picked []ranked
	for _, e := range all {
		direct := Selected(e.Traits, sel) || (s3Only && e.Traits.Group == GroupFS && isS3LegacyTool(e.Name))
		brought := !direct && slices.Contains(modelOrder, slot{e.Name, true}) && (web || (attach && e.Name == ToolRead))
		if direct || brought {
			picked = append(picked, ranked{e, modelRank(slot{e.Name, brought})})
		}
	}
	slices.SortStableFunc(picked, func(a, b ranked) int { return cmp.Compare(a.rank, b.rank) })
	s := ToolSet[I]{index: map[tool.ToolName]int{}}
	for i, p := range picked {
		s.entries = append(s.entries, p.e)
		s.index[p.e.Name] = i
	}
	return s
}

// modelRank is the slot's place in modelOrder; every unlisted tool shares
// the place after it, where All's name order decides.
func modelRank(sl slot) int {
	if i := slices.Index(modelOrder, sl); i >= 0 {
		return i
	}
	return len(modelOrder)
}

func sortEntries[I any](es []Entry[I]) {
	slices.SortFunc(es, func(a, b Entry[I]) int { return cmp.Compare(a.Name, b.Name) })
}

// CallArgs is a call's arguments with blank ones read as {}: some models
// send "" for a tool whose parameters are all optional.
func CallArgs(args string) string {
	if strings.TrimSpace(args) == "" {
		return "{}"
	}
	return args
}

// Admit checks that name is in the round's set and args is a JSON object.
// Whether args fit the schema is each tool's own judgement.
func Admit[I any](set ToolSet[I], name, args string) (Entry[I], error) {
	e, ok := set.Lookup(name)
	if !ok {
		return Entry[I]{}, fmt.Errorf("%w: %q", ErrToolNotInSet, name)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &obj); err != nil || obj == nil {
		return e, ErrInvalidArgs
	}
	return e, nil
}
