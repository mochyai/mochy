package agui

// AgentCapabilities is what an agent declares it supports. A nil section
// or flag is undeclared, which is not the same as false.
type AgentCapabilities struct {
	Identity       *IdentityCapabilities       `json:"identity,omitzero"`
	Transport      *TransportCapabilities      `json:"transport,omitzero"`
	Tools          *ToolsCapabilities          `json:"tools,omitzero"`
	Output         *OutputCapabilities         `json:"output,omitzero"`
	State          *StateCapabilities          `json:"state,omitzero"`
	MultiAgent     *MultiAgentCapabilities     `json:"multiAgent,omitzero"`
	Reasoning      *ReasoningCapabilities      `json:"reasoning,omitzero"`
	Multimodal     *MultimodalCapabilities     `json:"multimodal,omitzero"`
	Execution      *ExecutionCapabilities      `json:"execution,omitzero"`
	HumanInTheLoop *HumanInTheLoopCapabilities `json:"humanInTheLoop,omitzero"`
	Custom         Object                      `json:"custom,omitzero"`
}

type IdentityCapabilities struct {
	Name             string   `json:"name,omitzero"`
	Type             string   `json:"type,omitzero"`
	Description      string   `json:"description,omitzero"`
	Version          string   `json:"version,omitzero"`
	Provider         string   `json:"provider,omitzero"`
	DocumentationURL string   `json:"documentationUrl,omitzero"`
	Metadata         Metadata `json:"metadata,omitzero"`
}

type TransportCapabilities struct {
	Streaming         *bool `json:"streaming,omitzero"`
	Websocket         *bool `json:"websocket,omitzero"`
	HTTPBinary        *bool `json:"httpBinary,omitzero"`
	PushNotifications *bool `json:"pushNotifications,omitzero"`
	Resumable         *bool `json:"resumable,omitzero"`
}

type ToolsCapabilities struct {
	Supported      *bool  `json:"supported,omitzero"`
	Items          []Tool `json:"items,omitzero"`
	ParallelCalls  *bool  `json:"parallelCalls,omitzero"`
	ClientProvided *bool  `json:"clientProvided,omitzero"`
}

type OutputCapabilities struct {
	StructuredOutput   *bool    `json:"structuredOutput,omitzero"`
	SupportedMimeTypes []string `json:"supportedMimeTypes,omitzero"`
}

type StateCapabilities struct {
	Snapshots       *bool `json:"snapshots,omitzero"`
	Deltas          *bool `json:"deltas,omitzero"`
	Memory          *bool `json:"memory,omitzero"`
	PersistentState *bool `json:"persistentState,omitzero"`
}

type MultiAgentCapabilities struct {
	Supported  *bool          `json:"supported,omitzero"`
	Delegation *bool          `json:"delegation,omitzero"`
	Handoffs   *bool          `json:"handoffs,omitzero"`
	Subagents  []SubagentInfo `json:"subagents,omitzero"`
}

// SubagentInfo names a subagent an agent may invoke.
type SubagentInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitzero"`
}

type ReasoningCapabilities struct {
	Supported *bool `json:"supported,omitzero"`
	Streaming *bool `json:"streaming,omitzero"`
	Encrypted *bool `json:"encrypted,omitzero"`
}

type MultimodalCapabilities struct {
	Input  *MultimodalInputCapabilities  `json:"input,omitzero"`
	Output *MultimodalOutputCapabilities `json:"output,omitzero"`
}

type MultimodalInputCapabilities struct {
	Image *bool `json:"image,omitzero"`
	Audio *bool `json:"audio,omitzero"`
	Video *bool `json:"video,omitzero"`
	PDF   *bool `json:"pdf,omitzero"`
	File  *bool `json:"file,omitzero"`
}

type MultimodalOutputCapabilities struct {
	Image *bool `json:"image,omitzero"`
	Audio *bool `json:"audio,omitzero"`
}

// ExecutionCapabilities: MaxExecutionTime is in milliseconds.
type ExecutionCapabilities struct {
	CodeExecution    *bool  `json:"codeExecution,omitzero"`
	Sandboxed        *bool  `json:"sandboxed,omitzero"`
	MaxIterations    *int64 `json:"maxIterations,omitzero"`
	MaxExecutionTime *int64 `json:"maxExecutionTime,omitzero"`
}

type HumanInTheLoopCapabilities struct {
	Supported        *bool `json:"supported,omitzero"`
	Approvals        *bool `json:"approvals,omitzero"`
	Interventions    *bool `json:"interventions,omitzero"`
	Feedback         *bool `json:"feedback,omitzero"`
	Interrupts       *bool `json:"interrupts,omitzero"`
	ApproveWithEdits *bool `json:"approveWithEdits,omitzero"`
}
