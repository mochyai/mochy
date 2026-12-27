package agui

import "encoding/json"

// SubagentStarted announces a subagent invocation within the run. Its
// SubagentRunID is the invocation's, never reused while active or after
// it finished in the run.
type SubagentStarted struct {
	Base
	SubagentRunID       string `json:"subagentRunId"`
	Name                string `json:"name"`
	Description         string `json:"description,omitzero"`
	ParentSubagentRunID string `json:"parentSubagentRunId,omitzero"`
	ParentToolCallID    string `json:"parentToolCallId,omitzero"`
	ParentMessageID     string `json:"parentMessageId,omitzero"`
}

// SubagentFinished closes an invocation that did not fail. A nil Outcome
// is success.
type SubagentFinished struct {
	Base
	SubagentRunID string          `json:"subagentRunId"`
	Result        any             `json:"result,omitzero"`
	Outcome       SubagentOutcome `json:"outcome,omitzero"`
}

// SubagentError ends an invocation that failed; the run goes on.
type SubagentError struct {
	Base
	SubagentRunID string `json:"subagentRunId"`
	Message       string `json:"message"`
	Code          string `json:"code,omitzero"`
}

// SubagentOutcome is how an invocation finished: SubagentSuccess or
// SubagentSuspended.
type SubagentOutcome interface {
	OutcomeType() OutcomeType
	subagentOutcome()
}

type SubagentSuccess struct{}

// SubagentSuspended is an invocation waiting on the interrupts it names.
type SubagentSuspended struct {
	InterruptIDs []string `json:"interruptIds,omitzero"`
}

func (SubagentSuccess) OutcomeType() OutcomeType   { return OutcomeSuccess }
func (SubagentSuspended) OutcomeType() OutcomeType { return OutcomeSuspended }
func (SubagentSuccess) subagentOutcome()           {}
func (SubagentSuspended) subagentOutcome()         {}

func (o SubagentSuccess) MarshalJSON() ([]byte, error) {
	return tagged("type", string(OutcomeSuccess), struct{}{})
}

func (o SubagentSuspended) MarshalJSON() ([]byte, error) {
	type plain SubagentSuspended
	return tagged("type", string(OutcomeSuspended), plain(o))
}

var subagentOutcomes = map[string]func([]byte) (SubagentOutcome, error){
	string(OutcomeSuccess):   as(func(o SubagentSuccess) SubagentOutcome { return o }),
	string(OutcomeSuspended): as(func(o SubagentSuspended) SubagentOutcome { return o }),
}

func (SubagentStarted) EventType() EventType  { return EventSubagentStarted }
func (SubagentFinished) EventType() EventType { return EventSubagentFinished }
func (SubagentError) EventType() EventType    { return EventSubagentError }

func (e SubagentStarted) MarshalJSON() ([]byte, error) {
	type plain SubagentStarted
	return tagged("type", string(EventSubagentStarted), plain(e))
}

func (e SubagentFinished) MarshalJSON() ([]byte, error) {
	type plain SubagentFinished
	return tagged("type", string(EventSubagentFinished), plain(e))
}

func (e *SubagentFinished) UnmarshalJSON(data []byte) error {
	type plain SubagentFinished
	var w struct {
		plain
		Outcome json.RawMessage `json:"outcome"`
	}
	if err := unmarshal(data, &w); err != nil {
		return err
	}
	o, err := pickOptional(w.Outcome, "type", subagentOutcomes)
	*e = SubagentFinished(w.plain)
	e.Outcome = o
	return err
}

func (e SubagentError) MarshalJSON() ([]byte, error) {
	type plain SubagentError
	return tagged("type", string(EventSubagentError), plain(e))
}
