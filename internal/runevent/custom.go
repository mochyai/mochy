package runevent

import (
	"encoding/json"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// CUSTOM event names a run stream carries besides round_reset.
const (
	MessageUsageName       = "message_usage"
	InboxDeliveredName     = "inbox_delivered"
	InboxWithdrawnName     = "inbox_withdrawn"
	AskUserQuestionName    = "ask_user_question"
	ToolResultMetadataName = "tool_result_metadata"
	// ImageContentName carries one image of a model reply (SignImages).
	ImageContentName = "image_content"
	// MessageDisplayName carries a committed assistant reply's display
	// metadata (MessageDisplay).
	MessageDisplayName    = "message_display"
	ReasoningDurationName = "reasoning_duration"
	MachineMountName      = "machine_mount"
	RoundRemnantName      = "round_remnant"
	CompactionStartedName = "compaction_started"
	ContextNoticeName     = "context_notice"
)

// ContextNoticeSkillUpdate is the kind of a ContextNotice emitted when a
// mid-conversation context delta adds, updates, or removes skills.
const ContextNoticeSkillUpdate = "skill_update"

// CompactionStarted is the value of compaction_started: the message where the
// compaction now running plans to cut the model's context.
type CompactionStarted struct {
	MessageID int64  `json:"message_id"`
	UID       string `json:"message_uid,omitempty"`
}

// SkillChanges lists the skill names added, updated, or removed by a
// mid-conversation context delta.
type SkillChanges struct {
	Added   []string `json:"added,omitempty"`
	Updated []string `json:"updated,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// ContextNotice is the value of context_notice: a live notice emitted when a
// mid-conversation context delta changes the active skill list.
type ContextNotice struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	AfterNo   int64         `json:"after_no,omitempty"`
	CreatedAt string        `json:"created_at,omitempty"`
	Skills    *SkillChanges `json:"skills,omitempty"`
	Text      string        `json:"text"`
}

// MessageDisplay is the value of message_display: what a client shows with
// an assistant reply beside its content, such as the image generation that
// made it.
type MessageDisplay struct {
	MessageID string          `json:"messageId"`
	ImageGen  json.RawMessage `json:"image_gen,omitempty"`
}

// RemnantCall is one tool call entry inside a RoundRemnant snapshot.
type RemnantCall struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Args              string `json:"args"`
	ContentAt         int64  `json:"content_at,omitzero"`
	PreviousContentAt int64  `json:"previous_content_at,omitzero"`
}

// RemnantImage is one stored image inside a RoundRemnant snapshot. The
// stream stores its ShownImage; SignRemnantImages replaces that with its
// ExitImage on each client stream.
type RemnantImage struct {
	ShownImage
	ExitImage
}

// RemnantBodySpan mirrors wire.ContentSpan for the kept assistant body timing
// so the frontend computes separateThought identically to sessionMappers.
type RemnantBodySpan struct {
	Start    int64 `json:"start,omitzero"`
	End      int64 `json:"end,omitzero"`
	Previous int64 `json:"previous,omitzero"`
}

// RoundRemnant is the atomic stream snapshot written when an interrupted or
// length-truncated round splits into a folded Remnant node (RemnantID) and a
// reusable Keep node (KeepID).
type RoundRemnant struct {
	KeepID           string           `json:"keep_id"`
	RemnantID        string           `json:"remnant_id"`
	KeepText         string           `json:"keep_text,omitempty"`
	KeepReasoning    string           `json:"keep_reasoning,omitempty"`
	KeepReasoningMs  int64            `json:"keep_reasoning_ms,omitempty"`
	KeepUsage        *Usage           `json:"keep_usage,omitempty"`
	KeepCalls        []RemnantCall    `json:"keep_calls,omitempty"`
	KeepImages       []RemnantImage   `json:"keep_images,omitempty"`
	KeepBodyTiming   *RemnantBodySpan `json:"keep_body_timing,omitempty"`
	RemnantText      string           `json:"remnant_text,omitempty"`
	RemnantReasoning string           `json:"remnant_reasoning,omitempty"`
	RemnantCalls     []RemnantCall    `json:"remnant_calls,omitempty"`
	RemnantImages    []RemnantImage   `json:"remnant_images,omitempty"`
	RemnantCallIDs   []string         `json:"remnant_call_ids,omitempty"`
}

// MachineMount is the value of machine_mount: the machine the agent's
// approved request mounted on the conversation during the run.
type MachineMount struct {
	MachineID string `json:"machine_id"`
}

// Usage is the token usage of one round. GeneratedImages counts images
// produced in the round and is omitted when zero.
type Usage struct {
	Input           int64 `json:"input"`
	CacheRead       int64 `json:"cache_read"`
	CacheWrite      int64 `json:"cache_write"`
	Output          int64 `json:"output"`
	Reasoning       int64 `json:"reasoning"`
	Total           int64 `json:"total"`
	GeneratedImages int   `json:"generated_images,omitempty"`
}

// ImageGen is the image_gen display every node an image model made
// carries, a generate_image result or the reply of a model that outputs
// images: the model, its prompt and parameters. Each kind adds its own
// fields beside it.
type ImageGen struct {
	Model         string             `json:"model,omitempty"`
	ModelName     string             `json:"model_name,omitempty"`
	Prompt        string             `json:"prompt,omitempty"`
	Params        kernel.ImageParams `json:"params,omitzero"`
	RevisedPrompt string             `json:"revised_prompt,omitempty"`
}

// ImageParams are a run's frozen image-generation parameters as RUN_STARTED
// carries them, so a client can show aspect-matched placeholders while the
// images are being made: kernel.ImageParams with the frame's camelCase
// keys. Its fields must stay kernel.ImageParams' own, which ImageParamsOf's
// conversion enforces.
type ImageParams struct {
	AspectRatio string `json:"aspectRatio,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
	Quality     string `json:"quality,omitempty"`
	Background  string `json:"background,omitempty"`
	N           int    `json:"n,omitempty"`
}

// ImageParamsOf is p in the RUN_STARTED shape, nil when p is zero.
func ImageParamsOf(p kernel.ImageParams) *ImageParams {
	if p.IsZero() {
		return nil
	}
	out := ImageParams(p)
	return &out
}

// MessageUsage is the value of message_usage: the usage history returns for
// that message.
type MessageUsage struct {
	MessageID string `json:"message_id"`
	Usage     Usage  `json:"usage"`
}

// ReasoningDuration is the value of reasoning_duration, sent after the
// REASONING_END of the thought it timed: the round's thinking time so far,
// the value history keeps on that message.
type ReasoningDuration struct {
	MessageID  string `json:"message_id"`
	DurationMS int64  `json:"duration_ms"`
}

// Inbox entry kinds.
const (
	InboxUserMessage      = "user_message"
	InboxTaskNotification = "task_notification"
)

// InboxAttachment is one non-image file attachment carried by a delivered
// user turn in InboxEntry.
type InboxAttachment struct {
	Key      string `json:"key,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	Size     int64  `json:"size,omitzero"`
}

// InboxEntry is the value of inbox_delivered; inbox_withdrawn carries a
// list of them. Message is the delivered message in the history shape;
// Files holds any stored image attachments ("<mime>;<key>"), Attachments
// holds any user-visible non-image file attachments, and PartOrder records
// their interleaved order when both are present. Quoted, as the stream
// stores it, lines up with Files: the attachment an image quotes, nil for
// an upload, absent when none quotes one. A client reads it as QuotedRefs
// instead, the same places written as attachment:/ references, "" for an
// upload, which the stream never stores.
type InboxEntry struct {
	ContentAt   int64                        `json:"content_at,omitzero"`
	Item        string                       `json:"item"`
	Seq         int64                        `json:"seq"`
	Kind        string                       `json:"kind"`
	Key         string                       `json:"key,omitempty"`
	MessageID   string                       `json:"message_id,omitempty"`
	Message     json.RawMessage              `json:"message,omitempty"`
	Files       []string                     `json:"files,omitempty"`
	Attachments []InboxAttachment            `json:"attachments,omitempty"`
	PartOrder   []string                     `json:"part_order,omitempty"`
	Quoted      []*resourceuri.AttachmentRef `json:"quoted,omitempty"`
	QuotedRefs  []string                     `json:"quoted_refs,omitempty"`
}

// Question statuses of ask_user_question.
const (
	QuestionPending    = "pending"
	QuestionAnswered   = "answered"
	QuestionTimedOut   = "timed_out"
	QuestionCancelled  = "cancelled"
	QuestionSuperseded = "superseded"
)

// AskUserQuestion is the value of ask_user_question. ExpiresInMS and
// TimeoutMS are set while the question is pending.
type AskUserQuestion struct {
	QuestionID  string          `json:"question_id,omitempty"`
	ToolCallID  string          `json:"tool_call_id"`
	Status      string          `json:"status"`
	Engaged     bool            `json:"engaged,omitempty"`
	ExpiresInMS *int64          `json:"expires_in_ms,omitempty"`
	TimeoutMS   int64           `json:"timeout_ms,omitempty"`
	Prompt      json.RawMessage `json:"prompt,omitempty"`
}

// ToolResultMetadata is the value of tool_result_metadata: display-only
// data of a tool result that never reaches the model. Each optional field
// holds the metadata its tool writes. The server writes the event in the
// Tx that commits its result, right after the result's TOOL_CALL_RESULT;
// an older log may hold it later, with other events in between.
type ToolResultMetadata struct {
	ToolCallID      string          `json:"tool_call_id"`
	AskUserQuestion json.RawMessage `json:"ask_user_question,omitempty"`
	BackgroundTask  json.RawMessage `json:"background_task,omitempty"`
	Subagent        json.RawMessage `json:"subagent,omitempty"`
	WebFetch        json.RawMessage `json:"web_fetch,omitempty"`
	ToolOutput      json.RawMessage `json:"tool_output,omitempty"`
	ImageGen        json.RawMessage `json:"image_gen,omitempty"`
	Todo            json.RawMessage `json:"todo,omitempty"`
	Command         json.RawMessage `json:"command,omitempty"`
	Grep            json.RawMessage `json:"grep,omitempty"`
	Glob            json.RawMessage `json:"glob,omitempty"`
	Tree            json.RawMessage `json:"tree,omitempty"`
	Delete          json.RawMessage `json:"delete,omitempty"`
	Read            json.RawMessage `json:"read,omitempty"`
	WebSearch       json.RawMessage `json:"web_search,omitempty"`
	Skill           json.RawMessage `json:"skill,omitempty"`
	SandboxLocked   bool            `json:"sandbox_locked,omitempty"`
}

// TaskRunning is the status of a BackgroundTask a receipt names.
const TaskRunning = "running"

// BackgroundTask is tool_result_metadata.background_task: the task a
// receipt says the call went on as, which the old frontend's tool card
// follows in the task list (old toolmeta.BackgroundTaskMeta).
type BackgroundTask struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}
