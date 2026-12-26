// Package runevent is the vocabulary of the events an execution stream
// records: AG-UI-shaped events, the failure kinds a run can end with and
// the CUSTOM payloads the server adds. It is owned by the execution
// context. Its JSON is what stream chunks store and replay, so a change to
// it is a storage change; the streams a client reads are written from it
// by run/sse and host/compat/stream.
package runevent

import "encoding/json"

// EventType is the AG-UI "type" field.
type EventType string

const (
	RunStarted              EventType = "RUN_STARTED"
	RunFinished             EventType = "RUN_FINISHED"
	RunError                EventType = "RUN_ERROR"
	StepStarted             EventType = "STEP_STARTED"
	StepFinished            EventType = "STEP_FINISHED"
	TextMessageStart        EventType = "TEXT_MESSAGE_START"
	TextMessageContent      EventType = "TEXT_MESSAGE_CONTENT"
	TextMessageEnd          EventType = "TEXT_MESSAGE_END"
	ReasoningStart          EventType = "REASONING_START"
	ReasoningMessageStart   EventType = "REASONING_MESSAGE_START"
	ReasoningMessageContent EventType = "REASONING_MESSAGE_CONTENT"
	ReasoningMessageEnd     EventType = "REASONING_MESSAGE_END"
	ReasoningEnd            EventType = "REASONING_END"
	ToolCallStart           EventType = "TOOL_CALL_START"
	ToolCallArgs            EventType = "TOOL_CALL_ARGS"
	ToolCallEnd             EventType = "TOOL_CALL_END"
	ToolCallResult          EventType = "TOOL_CALL_RESULT"
	ActivitySnapshot        EventType = "ACTIVITY_SNAPSHOT"
	Custom                  EventType = "CUSTOM"
)

// FailureKind classifies why a run ended with RUN_ERROR. It travels as the
// event's code.
type FailureKind string

const (
	FailureAuth            FailureKind = "auth"
	FailureRateLimited     FailureKind = "rate_limited"
	FailureQuota           FailureKind = "quota"
	FailureUnavailable     FailureKind = "unavailable"
	FailureBadRequest      FailureKind = "bad_request"
	FailureContextOverflow FailureKind = "context_overflow"
	FailureContentFiltered FailureKind = "content_filtered"
	FailureOutputTruncated FailureKind = "output_truncated"
	FailureBudgetExhausted FailureKind = "budget_exhausted"
	FailureInterrupted     FailureKind = "interrupted"
	FailureInternal        FailureKind = "internal"

	FailureNoModelChannel           FailureKind = "no_model_channel"
	FailureUnknownChannel           FailureKind = "unknown_channel"
	FailureNoOtherChannel           FailureKind = "no_other_channel"
	FailureCreditsExhausted         FailureKind = "credits_exhausted"
	FailureMachineUnavailable       FailureKind = "machine_unavailable"
	FailureMachineDisconnected      FailureKind = "machine_disconnected"
	FailureThinkingSignatureInvalid FailureKind = "thinking_signature_invalid"
	FailureSubagentCapacity         FailureKind = "subagent_capacity"
	FailureImageUndeliverable       FailureKind = "image_undeliverable"
)

// Event is one AG-UI event. Only the fields of its Type are set; the
// constructors below are the supported shapes.
type Event struct {
	Type EventType `json:"type"`
	// ContentAt is when substantive content was produced, preserved on replay.
	ContentAt         int64       `json:"contentAt,omitzero"`
	PreviousContentAt int64       `json:"previousContentAt,omitzero"`
	ThreadID          string      `json:"threadId,omitempty"`
	RunID             string      `json:"runId,omitempty"`
	StepName          string      `json:"stepName,omitempty"`
	MessageID         string      `json:"messageId,omitempty"`
	Role              string      `json:"role,omitempty"`
	ToolCallID        string      `json:"toolCallId,omitempty"`
	ToolName          string      `json:"toolCallName,omitempty"`
	ParentID          string      `json:"parentMessageId,omitempty"`
	Delta             string      `json:"delta,omitempty"`
	Content           string      `json:"content,omitempty"`
	Message           string      `json:"message,omitempty"`
	Code              FailureKind `json:"code,omitempty"`
	Name              string      `json:"name,omitempty"`
	ActivityType      string      `json:"activityType,omitempty"`
	Replace           bool        `json:"replace,omitempty"`
	// Value is a CUSTOM event's value, or an ACTIVITY_SNAPSHOT's content,
	// which travels as "content".
	Value json.RawMessage `json:"value,omitempty"`
}

// eventJSON is Event with "content" taking either form: the text of most
// events, or an ACTIVITY_SNAPSHOT's JSON content.
type eventJSON struct {
	plainEvent
	Content any     `json:"content,omitempty"`
	Message *string `json:"message,omitempty"`
}

type plainEvent Event

// MarshalJSON keeps TOOL_CALL_RESULT content and RUN_ERROR message present
// when empty: clients drop those events without the field.
func (e Event) MarshalJSON() ([]byte, error) {
	w := eventJSON{plainEvent: plainEvent(e)}
	switch {
	case e.Type == ActivitySnapshot:
		w.Content, w.plainEvent.Value = e.Value, nil
	case e.Type == ToolCallResult || e.Content != "":
		w.Content = &e.Content
	}
	if e.Type == RunError || e.Message != "" {
		w.Message = &e.Message
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (e *Event) UnmarshalJSON(b []byte) error {
	var w struct {
		plainEvent
		Content json.RawMessage `json:"content,omitempty"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*e = Event(w.plainEvent)
	switch {
	case len(w.Content) == 0:
	case e.Type == ActivitySnapshot:
		e.Value = w.Content
	default:
		return json.Unmarshal(w.Content, &e.Content)
	}
	return nil
}

// RoundResetName is the CUSTOM event name of a round reset.
const RoundResetName = "round_reset"

// RoundReset withdraws every chunk of rounds >= round that a client has
// shown: a new generation restarted from that round.
func RoundReset(round int) Event {
	v, _ := json.Marshal(struct {
		Round int `json:"round"`
	}{round}) // fixed int struct; always marshals
	return Event{Type: Custom, Name: RoundResetName, Value: v}
}

// PreservedRound replaces a partial attempt whose content is in history.
// Generic resync resets keep using RoundReset without a preserved message.
func PreservedRound(round int, messageID string) Event {
	v, _ := json.Marshal(struct {
		Round     int    `json:"round"`
		MessageID string `json:"message_id"`
		Preserved bool   `json:"preserved"`
	}{round, messageID, true}) // fixed primitive struct; always marshals
	return Event{Type: Custom, Name: RoundResetName, Value: v}
}

// ResetRound reports whether e is a round reset and from which round.
func ResetRound(e Event) (int, bool) {
	if e.Type != Custom || e.Name != RoundResetName {
		return 0, false
	}
	var v struct {
		Round *int `json:"round"`
	}
	if json.Unmarshal(e.Value, &v) != nil || v.Round == nil {
		return 0, false
	}
	return *v.Round, true
}
