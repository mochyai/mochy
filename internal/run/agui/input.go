package agui

// RunAgentInput is what a run starts from. ProtocolVersion is the
// consumer's own; State and ForwardedProps are any value but null.
type RunAgentInput struct {
	ThreadID        string        `json:"threadId"`
	RunID           string        `json:"runId"`
	ProtocolVersion string        `json:"protocolVersion,omitzero"`
	ParentRunID     string        `json:"parentRunId,omitzero"`
	State           any           `json:"state,omitzero"`
	Messages        Messages      `json:"messages"`
	Tools           []Tool        `json:"tools,omitzero"`
	Context         []Context     `json:"context,omitzero"`
	ForwardedProps  any           `json:"forwardedProps,omitzero"`
	Resume          []ResumeEntry `json:"resume,omitzero"`
}

// Tool is a tool the consumer offers the agent; Parameters is its JSON
// Schema.
type Tool struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Parameters  any      `json:"parameters,omitzero"`
	Metadata    Metadata `json:"metadata,omitzero"`
}

// Context is a piece of context the consumer hands the agent.
type Context struct {
	Description string `json:"description"`
	Value       string `json:"value"`
}

// Interrupt is a pause a run's interrupt outcome asks outside input for.
// ExpiresAt is by convention an ISO 8601 time; ResponseSchema is the JSON
// Schema of the answer.
type Interrupt struct {
	Attribution
	ID             string   `json:"id"`
	Reason         string   `json:"reason"`
	Message        string   `json:"message,omitzero"`
	ToolCallID     string   `json:"toolCallId,omitzero"`
	ResponseSchema Object   `json:"responseSchema,omitzero"`
	ExpiresAt      string   `json:"expiresAt,omitzero"`
	Metadata       Metadata `json:"metadata,omitzero"`
}

// ResumeStatus is how the consumer answered an interrupt.
type ResumeStatus string

const (
	ResumeResolved  ResumeStatus = "resolved"
	ResumeCancelled ResumeStatus = "cancelled"
)

// ResumeEntry answers one interrupt; Payload is any value but null.
type ResumeEntry struct {
	InterruptID string       `json:"interruptId"`
	Status      ResumeStatus `json:"status"`
	Payload     any          `json:"payload,omitzero"`
	Metadata    Metadata     `json:"metadata,omitzero"`
}
