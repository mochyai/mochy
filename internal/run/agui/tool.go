package agui

// ToolCallStart opens a call, or reopens a closed one with the same name,
// parent and owner. ParentMessageID attaches it to the assistant message
// that carries it.
type ToolCallStart struct {
	Base
	Attribution
	ToolCallID      string `json:"toolCallId"`
	ToolCallName    string `json:"toolCallName"`
	ParentMessageID string `json:"parentMessageId,omitzero"`
}

// ToolCallArgs extends the open call's argument text.
type ToolCallArgs struct {
	Base
	Attribution
	ToolCallID string `json:"toolCallId"`
	Delta      string `json:"delta"`
}

// ToolCallEnd closes the call: its argument text is complete.
type ToolCallEnd struct {
	Base
	Attribution
	ToolCallID string `json:"toolCallId"`
}

// ToolCallChunk is the compact spelling of the three events above.
type ToolCallChunk struct {
	Base
	Attribution
	ToolCallID      string `json:"toolCallId,omitzero"`
	ToolCallName    string `json:"toolCallName,omitzero"`
	ParentMessageID string `json:"parentMessageId,omitzero"`
	Delta           string `json:"delta,omitzero"`
}

// ToolCallResult answers a call; it is a tool message of its own
// MessageID. Role, when set, is RoleTool.
type ToolCallResult struct {
	Base
	Attribution
	MessageID  string  `json:"messageId"`
	ToolCallID string  `json:"toolCallId"`
	Content    Content `json:"content"`
	Role       Role    `json:"role,omitzero"`
}

func (ToolCallStart) EventType() EventType  { return EventToolCallStart }
func (ToolCallArgs) EventType() EventType   { return EventToolCallArgs }
func (ToolCallEnd) EventType() EventType    { return EventToolCallEnd }
func (ToolCallChunk) EventType() EventType  { return EventToolCallChunk }
func (ToolCallResult) EventType() EventType { return EventToolCallResult }

func (e ToolCallStart) MarshalJSON() ([]byte, error) {
	type plain ToolCallStart
	return tagged("type", string(EventToolCallStart), plain(e))
}

func (e ToolCallArgs) MarshalJSON() ([]byte, error) {
	type plain ToolCallArgs
	return tagged("type", string(EventToolCallArgs), plain(e))
}

func (e ToolCallEnd) MarshalJSON() ([]byte, error) {
	type plain ToolCallEnd
	return tagged("type", string(EventToolCallEnd), plain(e))
}

func (e ToolCallChunk) MarshalJSON() ([]byte, error) {
	type plain ToolCallChunk
	return tagged("type", string(EventToolCallChunk), plain(e))
}

func (e ToolCallResult) MarshalJSON() ([]byte, error) {
	type plain ToolCallResult
	return tagged("type", string(EventToolCallResult), plain(e))
}
