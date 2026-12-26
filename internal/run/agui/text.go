package agui

// TextMessageStart opens a message, or reopens a closed one with the same
// owner, role and name. An empty Role is assistant.
type TextMessageStart struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
	Role      Role   `json:"role,omitzero"`
	Name      string `json:"name,omitzero"`
}

// TextMessageContent extends the open message; deltas concatenate.
type TextMessageContent struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
	Delta     string `json:"delta"`
}

type TextMessageEnd struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
}

// TextMessageChunk is the compact spelling of the three events above.
type TextMessageChunk struct {
	Base
	Attribution
	MessageID string `json:"messageId,omitzero"`
	Role      Role   `json:"role,omitzero"`
	Delta     string `json:"delta,omitzero"`
	Name      string `json:"name,omitzero"`
}

// ReasoningStart and ReasoningEnd bracket a span of thinking, which holds
// reasoning messages of their own ids.
type ReasoningStart struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
}

type ReasoningEnd struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
}

// ReasoningMessageStart opens a reasoning message; its role is always
// reasoning.
type ReasoningMessageStart struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
}

type ReasoningMessageContent struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
	Delta     string `json:"delta"`
}

type ReasoningMessageEnd struct {
	Base
	Attribution
	MessageID string `json:"messageId"`
}

type ReasoningMessageChunk struct {
	Base
	Attribution
	MessageID string `json:"messageId,omitzero"`
	Delta     string `json:"delta,omitzero"`
}

// EncryptedSubtype is what a ReasoningEncryptedValue attaches to.
type EncryptedSubtype string

const (
	EncryptedToolCall EncryptedSubtype = "tool-call"
	EncryptedMessage  EncryptedSubtype = "message"
)

// ReasoningEncryptedValue attaches an opaque value to the message or tool
// call EntityID names.
type ReasoningEncryptedValue struct {
	Base
	Attribution
	Subtype        EncryptedSubtype `json:"subtype"`
	EntityID       string           `json:"entityId"`
	EncryptedValue string           `json:"encryptedValue"`
}

func (TextMessageStart) EventType() EventType        { return EventTextMessageStart }
func (TextMessageContent) EventType() EventType      { return EventTextMessageContent }
func (TextMessageEnd) EventType() EventType          { return EventTextMessageEnd }
func (TextMessageChunk) EventType() EventType        { return EventTextMessageChunk }
func (ReasoningStart) EventType() EventType          { return EventReasoningStart }
func (ReasoningEnd) EventType() EventType            { return EventReasoningEnd }
func (ReasoningMessageStart) EventType() EventType   { return EventReasoningMessageStart }
func (ReasoningMessageContent) EventType() EventType { return EventReasoningMessageContent }
func (ReasoningMessageEnd) EventType() EventType     { return EventReasoningMessageEnd }
func (ReasoningMessageChunk) EventType() EventType   { return EventReasoningMessageChunk }
func (ReasoningEncryptedValue) EventType() EventType { return EventReasoningEncryptedValue }

func (e TextMessageStart) MarshalJSON() ([]byte, error) {
	type plain TextMessageStart
	return tagged("type", string(EventTextMessageStart), plain(e))
}

func (e TextMessageContent) MarshalJSON() ([]byte, error) {
	type plain TextMessageContent
	return tagged("type", string(EventTextMessageContent), plain(e))
}

func (e TextMessageEnd) MarshalJSON() ([]byte, error) {
	type plain TextMessageEnd
	return tagged("type", string(EventTextMessageEnd), plain(e))
}

func (e TextMessageChunk) MarshalJSON() ([]byte, error) {
	type plain TextMessageChunk
	return tagged("type", string(EventTextMessageChunk), plain(e))
}

func (e ReasoningStart) MarshalJSON() ([]byte, error) {
	type plain ReasoningStart
	return tagged("type", string(EventReasoningStart), plain(e))
}

func (e ReasoningEnd) MarshalJSON() ([]byte, error) {
	type plain ReasoningEnd
	return tagged("type", string(EventReasoningEnd), plain(e))
}

func (e ReasoningMessageStart) MarshalJSON() ([]byte, error) {
	type plain ReasoningMessageStart
	return tagged("type", string(EventReasoningMessageStart), struct {
		plain
		Role Role `json:"role"`
	}{plain(e), RoleReasoning})
}

func (e ReasoningMessageContent) MarshalJSON() ([]byte, error) {
	type plain ReasoningMessageContent
	return tagged("type", string(EventReasoningMessageContent), plain(e))
}

func (e ReasoningMessageEnd) MarshalJSON() ([]byte, error) {
	type plain ReasoningMessageEnd
	return tagged("type", string(EventReasoningMessageEnd), plain(e))
}

func (e ReasoningMessageChunk) MarshalJSON() ([]byte, error) {
	type plain ReasoningMessageChunk
	return tagged("type", string(EventReasoningMessageChunk), plain(e))
}

func (e ReasoningEncryptedValue) MarshalJSON() ([]byte, error) {
	type plain ReasoningEncryptedValue
	return tagged("type", string(EventReasoningEncryptedValue), plain(e))
}
