package llm

import "context"

// BaseChatModel generates or streams assistant responses for a conversation.
type BaseChatModel interface {
	Generate(ctx context.Context, input []*Message, opts ...ModelOption) (*Message, error)
	Stream(ctx context.Context, input []*Message, opts ...ModelOption) (*StreamReader[*Message], error)
}

// ToolCallingChatModel extends BaseChatModel with immutable tool binding.
type ToolCallingChatModel interface {
	BaseChatModel
	WithTools(tools []*ToolInfo) (ToolCallingChatModel, error)
}

// Options holds common per-call options for chat models.
type Options struct {
	Temperature      *float32
	TopP             *float32
	Tools            []*ToolInfo
	MaxTokens        *int
	Stop             []string
	ToolChoice       *ToolChoice
	AllowedToolNames []string
}

// ModelOption configures a single model Generate or Stream call.
type ModelOption func(*Options)

// GetCommonOptions applies common setters in opts onto base (or a zero Options if nil).
func GetCommonOptions(base *Options, opts ...ModelOption) *Options {
	if base == nil {
		base = &Options{}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(base)
		}
	}
	return base
}
