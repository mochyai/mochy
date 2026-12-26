package agui

import "encoding/json"

// Role is a message's "role".
type Role string

const (
	RoleDeveloper Role = "developer"
	RoleSystem    Role = "system"
	RoleAssistant Role = "assistant"
	RoleUser      Role = "user"
	RoleTool      Role = "tool"
	RoleActivity  Role = "activity"
	RoleReasoning Role = "reasoning"
)

// Message is one message of a conversation, its role fixed by its type.
type Message interface {
	MessageRole() Role
	message()
}

// BaseMessage holds what developer, system, assistant and user messages
// share. EncryptedValue is opaque: stored and returned, never read.
type BaseMessage struct {
	Attribution
	ID             string   `json:"id"`
	Name           string   `json:"name,omitzero"`
	EncryptedValue string   `json:"encryptedValue,omitzero"`
	Metadata       Metadata `json:"metadata,omitzero"`
}

type DeveloperMessage struct {
	BaseMessage
	Content string `json:"content"`
}

type SystemMessage struct {
	BaseMessage
	Content string `json:"content"`
}

type AssistantMessage struct {
	BaseMessage
	Content   string     `json:"content,omitzero"`
	ToolCalls []ToolCall `json:"toolCalls,omitzero"`
}

type UserMessage struct {
	BaseMessage
	Content Content `json:"content"`
}

// ToolMessage is a tool call's result.
type ToolMessage struct {
	Attribution
	ID             string   `json:"id"`
	Content        Content  `json:"content"`
	ToolCallID     string   `json:"toolCallId"`
	Error          string   `json:"error,omitzero"`
	EncryptedValue string   `json:"encryptedValue,omitzero"`
	Metadata       Metadata `json:"metadata,omitzero"`
}

// ActivityMessage is a frontend-only activity; a consumer does not send it
// back as input.
type ActivityMessage struct {
	Attribution
	ID           string   `json:"id"`
	ActivityType string   `json:"activityType"`
	Content      Object   `json:"content"`
	Metadata     Metadata `json:"metadata,omitzero"`
}

type ReasoningMessage struct {
	Attribution
	ID             string   `json:"id"`
	Content        string   `json:"content"`
	EncryptedValue string   `json:"encryptedValue,omitzero"`
	Metadata       Metadata `json:"metadata,omitzero"`
}

// ToolCall is a function call an assistant message makes; Arguments is
// its argument text.
type ToolCall struct {
	ID             string       `json:"id"`
	Function       FunctionCall `json:"function"`
	EncryptedValue string       `json:"encryptedValue,omitzero"`
	Metadata       Metadata     `json:"metadata,omitzero"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (c ToolCall) MarshalJSON() ([]byte, error) {
	type plain ToolCall
	return tagged("type", "function", plain(c))
}

func (DeveloperMessage) MessageRole() Role { return RoleDeveloper }
func (SystemMessage) MessageRole() Role    { return RoleSystem }
func (AssistantMessage) MessageRole() Role { return RoleAssistant }
func (UserMessage) MessageRole() Role      { return RoleUser }
func (ToolMessage) MessageRole() Role      { return RoleTool }
func (ActivityMessage) MessageRole() Role  { return RoleActivity }
func (ReasoningMessage) MessageRole() Role { return RoleReasoning }
func (DeveloperMessage) message()          {}
func (SystemMessage) message()             {}
func (AssistantMessage) message()          {}
func (UserMessage) message()               {}
func (ToolMessage) message()               {}
func (ActivityMessage) message()           {}
func (ReasoningMessage) message()          {}

func (m DeveloperMessage) MarshalJSON() ([]byte, error) {
	type plain DeveloperMessage
	return tagged("role", string(RoleDeveloper), plain(m))
}

func (m SystemMessage) MarshalJSON() ([]byte, error) {
	type plain SystemMessage
	return tagged("role", string(RoleSystem), plain(m))
}

func (m AssistantMessage) MarshalJSON() ([]byte, error) {
	type plain AssistantMessage
	return tagged("role", string(RoleAssistant), plain(m))
}

func (m UserMessage) MarshalJSON() ([]byte, error) {
	type plain UserMessage
	return tagged("role", string(RoleUser), plain(m))
}

func (m ToolMessage) MarshalJSON() ([]byte, error) {
	type plain ToolMessage
	return tagged("role", string(RoleTool), plain(m))
}

func (m ActivityMessage) MarshalJSON() ([]byte, error) {
	type plain ActivityMessage
	return tagged("role", string(RoleActivity), plain(m))
}

func (m ReasoningMessage) MarshalJSON() ([]byte, error) {
	type plain ReasoningMessage
	return tagged("role", string(RoleReasoning), plain(m))
}

// Messages is a message list; nil encodes as [], and decoding drops
// messages of an unknown role.
type Messages []Message

func (ms Messages) MarshalJSON() ([]byte, error) {
	if ms == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]Message(ms))
}

func (ms *Messages) UnmarshalJSON(data []byte) error {
	list, err := decodeList(data, DecodeMessage)
	*ms = list
	return err
}

// DecodeMessage reads one message; an unknown role is ErrUnknown.
func DecodeMessage(data []byte) (Message, error) {
	return pick(data, "role", messageKinds)
}

func msg[V Message](v V) Message { return v }

var messageKinds = map[string]func([]byte) (Message, error){
	string(RoleDeveloper): as(msg[DeveloperMessage]),
	string(RoleSystem):    as(msg[SystemMessage]),
	string(RoleAssistant): as(msg[AssistantMessage]),
	string(RoleUser):      as(msg[UserMessage]),
	string(RoleTool):      as(msg[ToolMessage]),
	string(RoleActivity):  as(msg[ActivityMessage]),
	string(RoleReasoning): as(msg[ReasoningMessage]),
}
