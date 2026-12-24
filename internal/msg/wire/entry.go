package wire

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
)

// Entry is one branch log entry: Root, Forked, Node, Segment, Failure,
// ContextEpochEntry or ContextDeltaEntry.
// Go values are always the current version; older stored versions are
// lifted by Upcast.
type Entry interface{ Type() EntryType }

// Root is the genesis of a tree's root branch.
type Root struct{}

// Forked is the genesis of a branch forked from Parent at At. A fork
// carries no segment of its parent: the child compacts its own path, as
// the old system's did.
type Forked struct {
	Parent kernel.BranchID `json:"parent"`
	At     NodeRef         `json:"at"`
	Kind   BranchKind      `json:"kind"`
	Run    kernel.RunID    `json:"run,omitempty"`
}

// Node is one message of the conversation. Notices, on injection nodes
// only, are the file change notices the node delivered, so a later run
// does not report the same change again. Incomplete marks an assistant
// turn that did not finish; ClientID is the id the client gave the
// message; Usage is the token usage of the round that produced it and
// FinishReason the reason the model gave for ending it; ReasoningMs is how
// long that round thought, in milliseconds (0: it did not, or it could not
// be timed); Display is UI-only metadata that is never sent to a model.
// Superseded keeps an abandoned attempt for display only. ContextEpoch and
// ContextDelta, on RoleInjection nodes only, are the stored form of context
// entries from before they became kinds of their own (the frozen text is
// the node's Parts): history keeps them forever and ContextEpochOf /
// ContextDeltaOf read them.
type Node struct {
	ID           kernel.NodeID     `json:"id"`
	Role         Role              `json:"role"`
	Parts        Parts             `json:"parts,omitempty"`
	Origin       Origin            `json:"origin,omitzero"`
	Annotations  Annotations       `json:"annotations,omitzero"`
	Extras       Extras            `json:"extras,omitzero"`
	Notices      []tool.FileNotice `json:"notices,omitempty"`
	Incomplete   bool              `json:"incomplete,omitempty"`
	Superseded   bool              `json:"superseded,omitempty"`
	ClientID     string            `json:"client_id,omitempty"`
	ContinuesRun bool              `json:"continues_run,omitempty"`
	Usage        *TokenUsage       `json:"usage,omitempty"`
	FinishReason string            `json:"finish_reason,omitempty"`
	ReasoningMs  int64             `json:"reasoning_ms,omitempty"`
	Timing       ContentTiming     `json:"timing,omitzero"`
	Display      json.RawMessage   `json:"display,omitempty"`
	ContextEpoch *ContextEpoch     `json:"context_epoch,omitempty"`
	ContextDelta *ContextDelta     `json:"context_delta,omitempty"`
}

// Result is the result a tool node settles: its first part.
func (n Node) Result() (ToolResult, bool) {
	if len(n.Parts) == 0 {
		return ToolResult{}, false
	}
	r, ok := n.Parts[0].(ToolResult)
	return r, ok
}

// inboxPrefix starts the ClientID of a node delivering an inbox item;
// the item's seq follows, as the old system named a delivered message.
const inboxPrefix = "inbox_"

// InboxClientID is the ClientID of the node delivering inbox item seq,
// the id the client knows the delivered item by.
func InboxClientID(seq int64) string { return inboxPrefix + strconv.FormatInt(seq, 10) }

// InboxNodeID is the conversation node id that a delivered inbox item receives.
func InboxNodeID(itemID string) kernel.NodeID { return kernel.NodeID("in-" + itemID) }

// InboxSeq reports the inbox item seq a ClientID made by InboxClientID
// names: strictly positive decimal digits without leading zeros, the exact
// inverse of InboxClientID on 1..math.MaxInt64.
func InboxSeq(clientID string) (int64, bool) {
	rest, ok := strings.CutPrefix(clientID, inboxPrefix)
	if !ok || rest == "" || rest[0] == '0' {
		return 0, false
	}
	seq, err := strconv.ParseUint(rest, 10, 63)
	if err != nil {
		return 0, false
	}
	return int64(seq), true
}

// unnamedReply starts the node id of an imported reply the old system
// kept without a uid; nothing else mints ids of this form.
const unnamedReply = "v0r"

// UnnamedReply is the node id of old message no, a reply with no uid of
// its own: the old history showed it without one, and so does the new.
func UnnamedReply(no int64) kernel.NodeID {
	return kernel.NodeID(unnamedReply + strconv.FormatInt(no, 10))
}

// IsUnnamedReply reports whether id was made by UnnamedReply.
func IsUnnamedReply(id kernel.NodeID) bool {
	rest, ok := strings.CutPrefix(string(id), unnamedReply)
	_, err := strconv.ParseUint(rest, 10, 63)
	return ok && err == nil
}

// NodeUID is the id a client knows n by: a reply's own id unless it is an
// unnamed reply, and the client id a user message or a tool result was
// stored with. Only an imported result has one; a run's own result is
// keyed by its place. Other nodes have none.
func NodeUID(n Node) string {
	switch n.Role {
	case RoleAssistant:
		if IsUnnamedReply(n.ID) {
			return ""
		}
		return string(n.ID)
	case RoleUser, RoleTool:
		return n.ClientID
	default:
		return ""
	}
}

// TokenUsage is the token usage of one round. Input includes cached input.
// GeneratedImages counts images produced in the round and is omitted when zero.
type TokenUsage struct {
	Input           int64 `json:"input"`
	CacheRead       int64 `json:"cache_read"`
	CacheWrite      int64 `json:"cache_write"`
	Output          int64 `json:"output"`
	Reasoning       int64 `json:"reasoning"`
	Total           int64 `json:"total"`
	GeneratedImages int   `json:"generated_images,omitempty"`
}

// Segment is a compaction: Summary stands in for the path from its start
// through UpTo, a closed node on the branch's path.
type Segment struct {
	UpTo    NodeRef `json:"up_to"`
	Summary string  `json:"summary"`
}

// Failure records that run Run failed after node OnNode. Message is the
// text shown for it, FinishReason the model's when it ended the run, and
// Stop how the run stopped on its channels, when it did.
type Failure struct {
	Run          kernel.RunID         `json:"run"`
	OnNode       kernel.NodeID        `json:"on_node,omitempty"`
	Kind         runevent.FailureKind `json:"kind"`
	Message      string               `json:"message,omitempty"`
	FinishReason string               `json:"finish_reason,omitempty"`
	Stop         *RunStop             `json:"stop,omitempty"`
}

// RunStop is the channel stop a failed run ended with.
type RunStop struct {
	FailureKind runevent.FailureKind `json:"failure_kind,omitempty"`
	Kind        string               `json:"kind"`
	Channel     string               `json:"channel"`
	ProviderID  string               `json:"provider_id"`
	Error       string               `json:"error"`
	At          time.Time            `json:"at"`
}

const (
	KindRoot    = "root"
	KindForked  = "forked"
	KindNode    = "node"
	KindSegment = "segment"
	KindFailure = "failure"

	KindContextEpoch = "context_epoch"
	KindContextDelta = "context_delta"
)

func (Root) Type() EntryType    { return EntryType{KindRoot, 1} }
func (Forked) Type() EntryType  { return EntryType{KindForked, 1} }
func (Node) Type() EntryType    { return EntryType{KindNode, 1} }
func (Segment) Type() EntryType { return EntryType{KindSegment, 1} }
func (Failure) Type() EntryType { return EntryType{KindFailure, 1} }

func (ContextEpochEntry) Type() EntryType { return EntryType{KindContextEpoch, 1} }
func (ContextDeltaEntry) Type() EntryType { return EntryType{KindContextDelta, 1} }

func entryAs[V Entry](v V) Entry { return v }

// entries is the stored format of log entries. A new version of a kind
// raises current and appends the upcaster from the previous version.
//
// Rollback: the previous release reads what this one writes, and refuses
// a kind, part or version it does not know instead of skipping it
// (TestNextVersionRefused), since a model shown history with a gap does
// worse than a failed read. So a new kind, part or version ships read-only
// first: one release decodes it and nothing writes it, the next release
// writes it. A new kind or part is read-only while no code produces it. A
// new version needs its read-only release to decode it while current
// stays at the old one; the first version bump adds that to the codec.
// The fact table below follows the same rule.
var entries = codecTable[Entry]{
	KindRoot:         {current: 1, decode: decodeAs[Root](entryAs[Root])},
	KindForked:       {current: 1, decode: decodeAs[Forked](entryAs[Forked])},
	KindNode:         {current: 2, write: 1, ups: []Upcaster{identityUpcaster}, decode: decodeAs[Node](entryAs[Node])},
	KindSegment:      {current: 1, decode: decodeAs[Segment](entryAs[Segment])},
	KindFailure:      {current: 1, decode: decodeAs[Failure](entryAs[Failure])},
	KindContextEpoch: {current: 1, decode: decodeAs[ContextEpochEntry](entryAs[ContextEpochEntry])},
	KindContextDelta: {current: 1, decode: decodeAs[ContextDeltaEntry](entryAs[ContextDeltaEntry])},
}

// Encode stores e as its kind's write version: a reader may accept newer
// versions than the one a writer emits, so a rollback to the previous
// release still reads what this build wrote.
func Encode(e Entry) (RawEntry, error) { return entries.encode(e.Type().Kind, e) }

// Upcast reads a stored entry of any known version. A version newer than
// this build returns ErrUnknownEntryVersion; a body that does not decode
// returns ErrMalformedEntry.
func Upcast(raw RawEntry) (Entry, error) { return entries.upcast(raw) }
