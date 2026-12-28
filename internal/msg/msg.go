// Package msg is the in-memory message language over internal/llm: aliases of
// the message types the agent loop and tools pass around, Node (a message
// with its history identity), and the conversion to and from the stored
// format of msg/wire. Conversion happens only in conversation/data,
// conversation's imports, run's loop, and run's HTTP input (user parts arrive
// in the stored shape), so an in-memory type change touches ToWire and
// FromWire and nothing that is stored. Domains never import this package;
// they use msg/wire.
package msg

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
)

type (
	Message           = llm.Message
	RoleType          = llm.RoleType
	ToolCall          = llm.ToolCall
	FunctionCall      = llm.FunctionCall
	MessageInputPart  = llm.MessageInputPart
	MessageOutputPart = llm.MessageOutputPart
	MessageInputImage = llm.MessageInputImage
	MessagePartCommon = llm.MessagePartCommon
)

// NodeMeta is what history knows about a message beyond its content. Kind
// is the wire role; it may be left empty for user, developer (stored as
// injection), assistant and tool messages. IsError, Status, Spill and File
// apply to tool results only;
// Status is set only for a settlement IsError cannot say (interrupted,
// cancelled), and IsError is then true; File is
// the file state the call observed, kept with the node so a later run can
// restore its read witness. Notices apply to injections only: the file
// change notices the injection delivered. Incomplete, ClientID, Usage,
// FinishReason, ReasoningMs and Display are those of wire.Node; Display is
// never sent to a model.
type NodeMeta struct {
	Kind         wire.Role
	Origin       wire.Origin
	Annotations  wire.Annotations
	IsError      bool
	Status       wire.ToolStatus
	Spill        *tool.SpillRef
	File         *tool.FileState
	Notices      []tool.FileNotice
	Incomplete   bool
	Superseded   bool
	ClientID     string
	Usage        *wire.TokenUsage
	FinishReason string
	Timing       wire.ContentTiming
	ReasoningMs  int64
	Display      json.RawMessage
}

// Node is a message in a branch's history.
type Node struct {
	ID   kernel.NodeID
	Meta NodeMeta
	Msg  *llm.Message
}

// ErrUnsupported: the message has content history cannot store (a system
// message, audio or video, a foreign media URL, a role that contradicts its
// kind), or a stored node has parts its role cannot carry. An image whose
// store failed is stored inline as base64, not rejected.
var ErrUnsupported = errors.New("msg: content not representable in history")

// OriginKey is the Extra key naming the model endpoint that produced a
// message. Provider Extras travel back only to that origin.
const OriginKey = "mochy.origin"

// toolSourceRefKey is the Extra key on a tool output's image part naming
// the root original a scaled copy was made from. It only carries that
// reference from the tool to the run loop, which stores it as
// wire.Image.SourceRef on the result node it builds. The codec never uses
// it: ToWire drops it like any part Extra, so no message or import can
// declare one, and FromWire does not set it, so readers that show it take
// it from the stored node.
const toolSourceRefKey = "mochy.source_ref"

// SetToolSourceRef records on a tool output image part the original it
// is a copy of.
func SetToolSourceRef(p *llm.ToolOutputPart, ref resourceuri.AttachmentRef) {
	out := maps.Clone(p.Extra)
	if out == nil {
		out = map[string]any{}
	}
	out[toolSourceRefKey] = ref
	p.Extra = out
}

// ToolSourceRef is the original a tool output image part is a copy of,
// zero when it is none.
func ToolSourceRef(p llm.ToolOutputPart) resourceuri.AttachmentRef {
	ref, _ := p.Extra[toolSourceRefKey].(resourceuri.AttachmentRef)
	return ref
}

// inputQuotedRefKey is the Extra key on a user input image part naming
// the attachment the image quotes (wire.Image.QuotedRef). Like
// toolSourceRefKey it only carries the reference through admission, from
// UserInput to the user node the run stores; the codec never reads or
// writes it, and FromWire does not set it.
const inputQuotedRefKey = "mochy.quoted_ref"

// SetInputQuotedRef records on a user input image part the attachment it
// quotes, without mutating any previously shared Extra map.
func SetInputQuotedRef(p *llm.MessageInputPart, ref resourceuri.AttachmentRef) {
	out := maps.Clone(p.Extra)
	if out == nil {
		out = map[string]any{}
	}
	out[inputQuotedRefKey] = ref
	p.Extra = out
}

// InputQuotedRef is the attachment a user input image part quotes, zero
// when it quotes none.
func InputQuotedRef(p llm.MessageInputPart) resourceuri.AttachmentRef {
	ref, _ := p.Extra[inputQuotedRefKey].(resourceuri.AttachmentRef)
	return ref
}

// UntimedStreamKey, in the first frame's Extra, marks a stream cut from a
// whole reply after the fact: the gaps between its frames say nothing about
// how long the model thought, so its round records no thinking time. The
// loop takes the mark off; it is never stored.
const UntimedStreamKey = "_untimed_stream"

// OriginOf returns the origin recorded on m.
func OriginOf(m *llm.Message) string {
	s, _ := m.Extra[OriginKey].(string)
	return s
}

// StripForeign removes m's Extra unless it was produced by origin, so one
// provider's signatures are never sent to another. It returns m when there
// is nothing to strip and a shallow copy otherwise.
func StripForeign(m *llm.Message, origin string) *llm.Message {
	if len(m.Extra) == 0 || OriginOf(m) == origin {
		return m
	}
	c := *m
	c.Extra = nil
	return &c
}

// BlobKeyExtra is the part-level Extra key holding the server's internal
// object key for a stored image or file. MessagePartCommon.URL always holds
// a fetchable URL (never an internal key); model/app and client-facing
// encoders clear this key before emitting or sending parts externally.
const (
	BlobKeyExtra      = "mochy.blob_key"
	FileIDExtra       = "mochy.file_id"
	FileSizeExtra     = "mochy.file_size"
	FileInternalExtra = "mochy.file_internal"
)

// InputFileID returns the logical file ID recorded on an input part.
func InputFileID(p llm.MessageInputPart) string {
	s, _ := p.Extra[FileIDExtra].(string)
	return s
}

// SetInputFileID sets the logical file ID on an input part.
func SetInputFileID(p *llm.MessageInputPart, id string) {
	if id == "" {
		return
	}
	p.Extra = setExtraKey(p.Extra, FileIDExtra, id)
}

// InputFileSize returns the stored byte size recorded on an input part.
func InputFileSize(p llm.MessageInputPart) int64 {
	n, _ := p.Extra[FileSizeExtra].(int64)
	return n
}

// SetInputFileSize sets the stored byte size on an input part.
func SetInputFileSize(p *llm.MessageInputPart, size int64) {
	if size <= 0 {
		return
	}
	p.Extra = setExtraKey(p.Extra, FileSizeExtra, size)
}

// InputFileInternal reports whether an input file part is an internal artifact
// (such as a spilled tool result) hidden from user-facing session file lists.
func InputFileInternal(p llm.MessageInputPart) bool {
	v, _ := p.Extra[FileInternalExtra].(bool)
	return v
}

// SetInputFileInternal marks an input file part as internal.
func SetInputFileInternal(p *llm.MessageInputPart, internal bool) {
	if !internal {
		return
	}
	p.Extra = setExtraKey(p.Extra, FileInternalExtra, true)
}

// OutputFileID returns the logical file ID recorded on an output part.
func OutputFileID(p llm.MessageOutputPart) string {
	s, _ := p.Extra[FileIDExtra].(string)
	return s
}

// SetOutputFileID sets the logical file ID on an output part.
func SetOutputFileID(p *llm.MessageOutputPart, id string) {
	if id == "" {
		return
	}
	p.Extra = setExtraKey(p.Extra, FileIDExtra, id)
}

// OutputFileSize returns the stored byte size recorded on an output part.
func OutputFileSize(p llm.MessageOutputPart) int64 {
	n, _ := p.Extra[FileSizeExtra].(int64)
	return n
}

// SetOutputFileSize sets the stored byte size on an output part.
func SetOutputFileSize(p *llm.MessageOutputPart, size int64) {
	if size <= 0 {
		return
	}
	p.Extra = setExtraKey(p.Extra, FileSizeExtra, size)
}

func setExtraKey(extra map[string]any, k string, v any) map[string]any {
	out := maps.Clone(extra)
	if out == nil {
		out = map[string]any{}
	}
	out[k] = v
	return out
}

// InputBlobKey returns the stored blob key recorded on an input part.
func InputBlobKey(p llm.MessageInputPart) (string, bool) {
	return blobKeyFrom(p.Extra)
}

// SetInputBlobKey sets the stored blob key on an input part without mutating
// any previously shared Extra map.
func SetInputBlobKey(p *llm.MessageInputPart, key string) {
	p.Extra = setBlobKeyExtra(p.Extra, key)
}

// ClearInputBlobKey removes the stored blob key from an input part without
// mutating any previously shared Extra map.
func ClearInputBlobKey(p *llm.MessageInputPart) {
	p.Extra = clearBlobKeyExtra(p.Extra)
}

// OutputBlobKey returns the stored blob key recorded on an output part.
func OutputBlobKey(p llm.MessageOutputPart) (string, bool) {
	return blobKeyFrom(p.Extra)
}

// SetOutputBlobKey sets the stored blob key on an output part without mutating
// any previously shared Extra map.
func SetOutputBlobKey(p *llm.MessageOutputPart, key string) {
	p.Extra = setBlobKeyExtra(p.Extra, key)
}

// ClearOutputBlobKey removes the stored blob key from an output part without
// mutating any previously shared Extra map.
func ClearOutputBlobKey(p *llm.MessageOutputPart) {
	p.Extra = clearBlobKeyExtra(p.Extra)
}

// ToolImagePart builds a tool output image part referencing a stored blob key.
func ToolImagePart(key, mime string) llm.ToolOutputPart {
	return llm.ToolOutputPart{
		Type:  llm.ToolPartTypeImage,
		Image: &llm.ToolOutputImage{MessagePartCommon: llm.MessagePartCommon{MIMEType: mime}},
		Extra: map[string]any{BlobKeyExtra: key},
	}
}

// ToolFilePart builds an internal tool output file part (such as a spilled
// large tool result) referencing a stored blob key.
func ToolFilePart(key, name, mime string, size int64) llm.ToolOutputPart {
	extra := map[string]any{BlobKeyExtra: key, FileInternalExtra: true}
	if name != "" {
		extra[toolFileNameExtra] = name
	}
	if size > 0 {
		extra[FileSizeExtra] = size
	}
	return llm.ToolOutputPart{
		Type:  llm.ToolPartTypeFile,
		File:  &llm.ToolOutputFile{MessagePartCommon: llm.MessagePartCommon{MIMEType: mime}},
		Extra: extra,
	}
}

const toolFileNameExtra = "mochy_file_name"

// ToolFileMeta returns the stored wire.File metadata recorded on a ToolFilePart.
func ToolFileMeta(p llm.ToolOutputPart) (wire.File, bool) {
	key, ok := ToolBlobKey(p)
	if !ok || p.File == nil {
		return wire.File{}, false
	}
	f := wire.File{Key: key, Mime: p.File.MIMEType}
	if s, ok := p.Extra[toolFileNameExtra].(string); ok {
		f.Name = s
	}
	if n, ok := p.Extra[FileSizeExtra].(int64); ok {
		f.Size = n
	}
	if v, ok := p.Extra[FileInternalExtra].(bool); ok {
		f.Internal = v
	}
	return f, true
}

// ToolBlobKey returns the stored blob key recorded on a tool output part.
func ToolBlobKey(p llm.ToolOutputPart) (string, bool) {
	return blobKeyFrom(p.Extra)
}

func blobKeyFrom(extra map[string]any) (string, bool) {
	k, ok := extra[BlobKeyExtra].(string)
	if !ok || k == "" {
		return "", false
	}
	return k, true
}

func setBlobKeyExtra(extra map[string]any, key string) map[string]any {
	out := maps.Clone(extra)
	if out == nil {
		out = map[string]any{}
	}
	out[BlobKeyExtra] = key
	return out
}

func clearBlobKeyExtra(extra map[string]any) map[string]any {
	if _, ok := extra[BlobKeyExtra]; !ok {
		return extra
	}
	if len(extra) == 1 {
		return nil
	}
	out := maps.Clone(extra)
	delete(out, BlobKeyExtra)
	return out
}

// RoleDeveloper is the vendor-neutral in-memory role for harness-authored
// context snapshots, deltas, and reminders (stored as wire.RoleInjection).
// Protocol adapters project it to each wire format's native role (developer
// where supported across all positions and modalities, user elsewhere).
const RoleDeveloper RoleType = "developer"

// DeveloperMessage constructs a plain-text harness-authored message.
func DeveloperMessage(content string) *llm.Message {
	return &llm.Message{Role: RoleDeveloper, Content: content}
}

// inputNoticeKey marks a user-role message carrying a system notice so
// downstream model media handling knows it is not the user's newest real turn.
// ClearInputNotice strips it before upstream serialization.
const inputNoticeKey = "mochy.input_notice"

// MarkInputNotice returns a shallow copy of m tagged as a notice message
// without mutating m or its Extra map.
func MarkInputNotice(m *llm.Message) *llm.Message {
	if m == nil || IsInputNotice(m) {
		return m
	}
	c := *m
	c.Extra = maps.Clone(m.Extra)
	if c.Extra == nil {
		c.Extra = map[string]any{}
	}
	c.Extra[inputNoticeKey] = true
	return &c
}

// IsInputNotice reports whether m was tagged by MarkInputNotice.
func IsInputNotice(m *llm.Message) bool {
	if m == nil {
		return false
	}
	v, _ := m.Extra[inputNoticeKey].(bool)
	return v
}

// ClearInputNotice removes the internal notice tag from a shallow copy of m.
func ClearInputNotice(m *llm.Message) *llm.Message {
	if !IsInputNotice(m) {
		return m
	}
	c := *m
	if len(m.Extra) == 1 {
		c.Extra = nil
		return &c
	}
	c.Extra = maps.Clone(m.Extra)
	delete(c.Extra, inputNoticeKey)
	return &c
}
