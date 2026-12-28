package agui

import "encoding/json"

// EventType is an event's "type".
type EventType string

const (
	EventTextMessageStart        EventType = "TEXT_MESSAGE_START"
	EventTextMessageContent      EventType = "TEXT_MESSAGE_CONTENT"
	EventTextMessageEnd          EventType = "TEXT_MESSAGE_END"
	EventTextMessageChunk        EventType = "TEXT_MESSAGE_CHUNK"
	EventToolCallStart           EventType = "TOOL_CALL_START"
	EventToolCallArgs            EventType = "TOOL_CALL_ARGS"
	EventToolCallEnd             EventType = "TOOL_CALL_END"
	EventToolCallChunk           EventType = "TOOL_CALL_CHUNK"
	EventToolCallResult          EventType = "TOOL_CALL_RESULT"
	EventStateSnapshot           EventType = "STATE_SNAPSHOT"
	EventStateDelta              EventType = "STATE_DELTA"
	EventMessagesSnapshot        EventType = "MESSAGES_SNAPSHOT"
	EventActivitySnapshot        EventType = "ACTIVITY_SNAPSHOT"
	EventActivityDelta           EventType = "ACTIVITY_DELTA"
	EventRaw                     EventType = "RAW"
	EventCustom                  EventType = "CUSTOM"
	EventRunStarted              EventType = "RUN_STARTED"
	EventRunFinished             EventType = "RUN_FINISHED"
	EventRunError                EventType = "RUN_ERROR"
	EventStepStarted             EventType = "STEP_STARTED"
	EventStepFinished            EventType = "STEP_FINISHED"
	EventReasoningStart          EventType = "REASONING_START"
	EventReasoningMessageStart   EventType = "REASONING_MESSAGE_START"
	EventReasoningMessageContent EventType = "REASONING_MESSAGE_CONTENT"
	EventReasoningMessageEnd     EventType = "REASONING_MESSAGE_END"
	EventReasoningMessageChunk   EventType = "REASONING_MESSAGE_CHUNK"
	EventReasoningEnd            EventType = "REASONING_END"
	EventReasoningEncryptedValue EventType = "REASONING_ENCRYPTED_VALUE"
	EventSubagentStarted         EventType = "SUBAGENT_STARTED"
	EventSubagentFinished        EventType = "SUBAGENT_FINISHED"
	EventSubagentError           EventType = "SUBAGENT_ERROR"
)

// RunStarted opens a run. ProtocolVersion is the producer's own, Version
// for this package; Input may echo what the run started from.
type RunStarted struct {
	Base
	ThreadID        string         `json:"threadId"`
	RunID           string         `json:"runId"`
	ProtocolVersion string         `json:"protocolVersion,omitzero"`
	ParentRunID     string         `json:"parentRunId,omitzero"`
	Input           *RunAgentInput `json:"input,omitzero"`
}

// RunFinished closes a run that did not fail. A nil Outcome is success.
type RunFinished struct {
	Base
	ThreadID string       `json:"threadId"`
	RunID    string       `json:"runId"`
	Result   any          `json:"result,omitzero"`
	Outcome  RunOutcome   `json:"outcome,omitzero"`
	Usage    []TokenUsage `json:"usage,omitzero"`
}

// RunError ends a run that failed. Code is an open, machine-readable
// string.
type RunError struct {
	Base
	Message string       `json:"message"`
	Code    string       `json:"code,omitzero"`
	Usage   []TokenUsage `json:"usage,omitzero"`
}

// StepStarted and StepFinished bracket a phase of the run, matched by
// StepName.
type StepStarted struct {
	Base
	Attribution
	StepName string `json:"stepName"`
}

type StepFinished struct {
	Base
	Attribution
	StepName string `json:"stepName"`
}

// TokenUsage is one provider and model's usage in a run. A nil count was
// not reported; a zero was reported as zero. Cached, cache-write and
// reasoning counts are parts of the input and output totals.
type TokenUsage struct {
	Provider              string `json:"provider,omitzero"`
	Model                 string `json:"model,omitzero"`
	InputTokens           *int64 `json:"inputTokens,omitzero"`
	OutputTokens          *int64 `json:"outputTokens,omitzero"`
	TotalTokens           *int64 `json:"totalTokens,omitzero"`
	ReasoningTokens       *int64 `json:"reasoningTokens,omitzero"`
	CachedInputTokens     *int64 `json:"cachedInputTokens,omitzero"`
	CacheWriteInputTokens *int64 `json:"cacheWriteInputTokens,omitzero"`
}

// OutcomeType is an outcome's "type".
type OutcomeType string

const (
	OutcomeSuccess   OutcomeType = "success"
	OutcomeInterrupt OutcomeType = "interrupt"
	OutcomeCancelled OutcomeType = "cancelled"
	OutcomeSuspended OutcomeType = "suspended"
)

// RunOutcome is how a finished run ended: SuccessOutcome, InterruptOutcome
// or CancelledOutcome.
type RunOutcome interface {
	OutcomeType() OutcomeType
	runOutcome()
}

// SuccessOutcome is a completed run. PendingToolCallIDs, when set, names
// exactly the frontend tool calls it left unanswered.
type SuccessOutcome struct {
	PendingToolCallIDs []string `json:"pendingToolCallIds,omitzero"`
}

// InterruptOutcome is a run paused for outside input; it carries at least
// one interrupt.
type InterruptOutcome struct {
	Interrupts []Interrupt `json:"interrupts"`
}

// CancelledOutcome is a run stopped on purpose before it completed, with
// everything it opened closed.
type CancelledOutcome struct{}

func (SuccessOutcome) OutcomeType() OutcomeType   { return OutcomeSuccess }
func (InterruptOutcome) OutcomeType() OutcomeType { return OutcomeInterrupt }
func (CancelledOutcome) OutcomeType() OutcomeType { return OutcomeCancelled }
func (SuccessOutcome) runOutcome()                {}
func (InterruptOutcome) runOutcome()              {}
func (CancelledOutcome) runOutcome()              {}

func (o SuccessOutcome) MarshalJSON() ([]byte, error) {
	type plain SuccessOutcome
	return tagged("type", string(OutcomeSuccess), plain(o))
}

func (o InterruptOutcome) MarshalJSON() ([]byte, error) {
	type plain InterruptOutcome
	return tagged("type", string(OutcomeInterrupt), plain(o))
}

func (o CancelledOutcome) MarshalJSON() ([]byte, error) {
	return tagged("type", string(OutcomeCancelled), struct{}{})
}

var runOutcomes = map[string]func([]byte) (RunOutcome, error){
	string(OutcomeSuccess):   as(func(o SuccessOutcome) RunOutcome { return o }),
	string(OutcomeInterrupt): as(func(o InterruptOutcome) RunOutcome { return o }),
	string(OutcomeCancelled): as(func(o CancelledOutcome) RunOutcome { return o }),
}

func (e RunStarted) EventType() EventType   { return EventRunStarted }
func (e RunFinished) EventType() EventType  { return EventRunFinished }
func (e RunError) EventType() EventType     { return EventRunError }
func (e StepStarted) EventType() EventType  { return EventStepStarted }
func (e StepFinished) EventType() EventType { return EventStepFinished }

func (e RunStarted) MarshalJSON() ([]byte, error) {
	type plain RunStarted
	return tagged("type", string(EventRunStarted), plain(e))
}

func (e RunFinished) MarshalJSON() ([]byte, error) {
	type plain RunFinished
	return tagged("type", string(EventRunFinished), plain(e))
}

func (e *RunFinished) UnmarshalJSON(data []byte) error {
	type plain RunFinished
	var w struct {
		plain
		Outcome json.RawMessage `json:"outcome"`
	}
	if err := unmarshal(data, &w); err != nil {
		return err
	}
	o, err := pickOptional(w.Outcome, "type", runOutcomes)
	*e = RunFinished(w.plain)
	e.Outcome = o
	return err
}

func (e RunError) MarshalJSON() ([]byte, error) {
	type plain RunError
	return tagged("type", string(EventRunError), plain(e))
}

func (e StepStarted) MarshalJSON() ([]byte, error) {
	type plain StepStarted
	return tagged("type", string(EventStepStarted), plain(e))
}

func (e StepFinished) MarshalJSON() ([]byte, error) {
	type plain StepFinished
	return tagged("type", string(EventStepFinished), plain(e))
}
