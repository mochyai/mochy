package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Credential failures. Providers return only these or ctx.Err().
var (
	ErrCredentialNotFound      = errors.New("model: credential not found")
	ErrCredentialUndecryptable = errors.New("model: credential undecryptable")
	ErrUnsupportedRef          = errors.New("model: unsupported credential reference")
	ErrKeyringMismatch         = errors.New("model: keyring does not cover stored credentials")
)

// CredentialSource resolves a channel key once per operation (one model
// call attempt or one Probe). The Binding is the AEAD
// associated data; a mismatch fails to decrypt. Providers are stateless,
// safe for concurrent use and never cache plaintext. An unknown ref.Kind is
// ErrUnsupportedRef.
type CredentialSource interface {
	Resolve(ctx context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error)
}

// CredentialSealer returns a sealed ref carrying its KeyID, sealed with the
// HKDF-SHA256 channel-cred subkey.
type CredentialSealer interface {
	Seal(ctx context.Context, b domain.Binding, plaintext kernel.Secret) (domain.CredentialRef, error)
}

// ChatModels is the wire protocols (model/data/protocol). New builds a fresh
// client per call with SDK retries off, egress.PlaceholderKey as the key
// and rt as the transport; it strips the Extra of an input message whose
// origin is not cfg.Origin or that records another endpoint print, and
// records cfg.Origin and the endpoint print on outputs. The returned client
// owns its eino callbacks. Slot is a pure table.
// Model lists are read by Probe through ChannelReader, not here. Stateless
// and safe for concurrent use.
type ChatModels interface {
	New(ctx context.Context, f domain.Format, cfg ModelConfig, rt http.RoundTripper) (einomodel.ToolCallingChatModel, error)
	Slot(f domain.Format, loc egress.Location) (egress.AuthSlot, http.Header)
}

// ModelConfig is one attempt's client. Family and CustomThinking are the
// candidate's: adapters encode Thinking by the catalog model's family.
// Endpoint, when set, is the full request address replacing the URL the
// SDK builds from BaseURL (domain.EndpointFull). MaxOutput, when set, is
// the output budget an OutputTooLong named; zero is the format's own.
type ModelConfig struct {
	BaseURL, Upstream string
	Endpoint          string
	Params            domain.DialectParams
	Thinking          kernel.ThinkingLevel
	Family            domain.Family
	CustomThinking    bool
	Origin            string
	UserID            string
	MaxOutput         int
	// Effort, when set, is sent as the format's own effort, over Thinking;
	// Output, when set, constrains the reply to one strict JSON schema.
	Effort string
	Output *OutputSchema
	// Search, when set, attaches the format's built-in search to the
	// request (domain.FormatTraits.Search) and has the client report what
	// it found on the reply (SearchFoundExtra).
	Search *SearchRequest
	// Caps and ImageParams carry the model's effective capabilities (including
	// Modalities, SupportsTools, and Image) and per-request image controls.
	Caps        domain.Capabilities
	ImageParams domain.ImageParams
	// FetchImage downloads a temporary upstream image URL over server-only
	// public egress (LocationServer, BlockPrivateNetworks=true, empty Auth).
	// Nil for LocationMachine candidates, which must return inline bytes.
	// A client calls it only once the reply is read in full: the first call
	// may end deadlines that cover reading the reply.
	FetchImage func(ctx context.Context, rawURL string) (data []byte, mime string, err error)
}

// PurposeImageTool names an image-generation tool call in usage records.
const PurposeImageTool = "image_tool"

// ImageReplyExtra is the reply Extra key carrying generated image count and
// optional revised prompt on pure-image responses. Registered in
// protocol.RegisterExtras so history conversion keeps it cleanly.
const ImageReplyExtra = "mochy.image_reply"

// ImageReplyMeta carries per-reply image generation metadata.
type ImageReplyMeta struct {
	GeneratedImages int    `json:"generated_images,omitempty"`
	RevisedPrompt   string `json:"revised_prompt,omitempty"`
}

// ImageReplyOf reads generated image count and revised prompt from a model
// reply, covering both pure-image responses carrying ImageReplyExtra and
// multimodal replies carrying image parts in AssistantGenMultiContent.
func ImageReplyOf(m *schema.Message) ImageReplyMeta {
	if m == nil {
		return ImageReplyMeta{}
	}
	var meta ImageReplyMeta
	if raw, ok := m.Extra[ImageReplyExtra]; ok {
		switch v := raw.(type) {
		case ImageReplyMeta:
			meta = v
		case *ImageReplyMeta:
			if v != nil {
				meta = *v
			}
		}
	}
	if meta.GeneratedImages == 0 {
		for _, p := range m.AssistantGenMultiContent {
			if p.Image != nil {
				meta.GeneratedImages++
			}
		}
	}
	return meta
}

// ProtocolError is a failure identified by a protocol adapter inside an HTTP
// 200 payload (e.g. image safety finish reason or envelope business error).
type ProtocolError struct {
	Class   domain.FailureClass
	Message string
}

func (e *ProtocolError) Error() string { return e.Message }

// OutputSchema is a strict reply schema. Formats that label the schema on
// the wire send Name; Schema is the JSON schema itself.
type OutputSchema struct {
	Name   string
	Schema json.RawMessage
}

// OutputTooLong is a client's refusal of a request whose input fits the
// model's window but not with the output budget asked for: the call sends
// it once more asking for MaxOutput (old claudeAdapter.fitOutput). A
// format whose window leaves too little room returns the upstream's
// rejection itself, which classifies as context overflow.
type OutputTooLong struct {
	MaxOutput int
	Err       error
}

func (e *OutputTooLong) Error() string {
	return fmt.Sprintf("output budget exceeds the window, %d fits: %v", e.MaxOutput, e.Err)
}

func (e *OutputTooLong) Unwrap() error { return e.Err }

// UsageError is a client's failure of a reply the upstream billed before it
// failed, such as a non-streamed Responses reply whose status is failed:
// the attempt settles Usage once, as it does for a stream's partial usage.
type UsageError struct {
	Usage schema.TokenUsage
	Err   error
}

func (e *UsageError) Error() string { return e.Err.Error() }

func (e *UsageError) Unwrap() error { return e.Err }

type Failure struct {
	Class   domain.FailureClass
	Status  int
	Message string
}

// Images is files' port. Read reads non-image attachments whole; ReadForInline
// reads and fits image attachments within maxBytes (preserving transparency as
// PNG) and returns the actual MIME of the fitted bytes. A key the owner does
// not own is ErrNotFound / files/domain.ErrForbiddenKey. ModelURL projects
// a stored key for the outgoing request. History keeps the key.
type Images interface {
	Read(ctx context.Context, owner kernel.OwnerID, key string) (data []byte, mime string, err error)
	ReadForInline(ctx context.Context, owner kernel.OwnerID, key string, maxBytes int64, pureImage bool) (filesapp.FittedImage, error)
	ModelURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error)
	ModelImageURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error)
	ModelReadURL(ctx context.Context, owner kernel.OwnerID, key string, fileID filesdomain.FileID, fitImage bool) (string, error)
	CheckAttachmentLive(ctx context.Context, owner kernel.OwnerID, fileID filesdomain.FileID, key string) error
}

// CallSpec is one model call request. Lease must be non-zero; usage's
// Begin fence rejects a zero one (D-model-app-25). Admit is the key the run
// was admitted under, which a continue's switch is recorded for (Continue).
type CallSpec struct {
	Owner             kernel.OwnerID
	Tree              kernel.TreeID
	Branch            kernel.BranchID
	Run, Root, Parent kernel.RunID
	RunExec           kernel.ExecID
	// Lease yields the call's current fence token (a static kernel.LeaseRef
	// or a live kernel.LeaseSource whose generation advances across a
	// foreground-to-background handoff).
	Lease    kernel.LeaseSource
	Admit    string
	Purpose  string
	Model    domain.ModelID
	Thinking kernel.ThinkingLevel
	// Effort and Output are the internal call's request parameters
	// (ModelConfig); a run's calls leave them unset.
	Effort string
	Output *OutputSchema
	// Search makes the call a search (Router.Search): only candidates whose
	// format can search are tried, and each request carries it.
	Search *SearchRequest
	// AllowSalvage enables partial-stream salvage (preserving a complete tool
	// prefix on stream interruption or length truncation) for run calls.
	// Compaction and internal calls leave this false.
	AllowSalvage bool
	// ImageParams are the per-request image generation options (zero for
	// non-image calls or "auto" defaults). Comparable so CallSpec stays comparable.
	ImageParams domain.ImageParams
	// AttachmentPullHint, when non-empty, names the caller's guidance for
	// pulling lossless conversation attachments into an active environment.
	// Applied only to stored user images on non-pure-image calls when an image
	// is downscaled inline or exceeds inline size/pixel caps.
	AttachmentPullHint string
	// SuppressImageNotes disables inline downscale dimension notes and pull
	// hints (used for compaction summaries, which have no tools and must not
	// receive extra image prompt text).
	SuppressImageNotes bool
	// Notices, when set, hears each retry of a call on its channel and
	// each move to another channel. RetrySlowTTFT may fire from the
	// first-frame timer goroutine while Stream waits for the first output
	// token (synchronized before Stream returns); implementations must be
	// safe for concurrent use.
	Notices Notices
}

// Notices is told of retries and channel moves; an interface keeps
// CallSpec comparable.
type Notices interface {
	Retried(Retry)
	Switched(Fallback)
}

// RetryRequestFailed is the reason of a retry after a failed request (old
// RetryInfo.Reason "request_failed").
const RetryRequestFailed = "request_failed"

// RetryMachineDisconnected identifies the one retry whose transport lost the
// user's computer and waited for its reconnect.
const RetryMachineDisconnected = "machine_disconnected"

// RetrySlowTTFT notifies the caller that a streaming attempt waited past the
// slow-TTFT threshold without producing its first output token.
const RetrySlowTTFT = "slow_ttft"

// Retry announces one more request on the same channel, or a slow-TTFT wait
// notice on the current attempt (RetrySlowTTFT, where Delay carries the
// configured slow-TTFT threshold). Attempt counts the channel's retries, from
// 1, of MaxRetries; Switchable says the user may switch now. Err is the failed
// request's error, as the call would end with it; Delay the wait before the
// retry (or threshold for RetrySlowTTFT).
type Retry struct {
	Reason     string
	Phase      string
	Attempt    int
	MaxRetries int
	Switchable bool
	Channel    domain.ChannelRef
	Err        error
	Delay      time.Duration
}

// Fallback announces a move from one channel to another. Attempt indexes
// To among the candidates; Err is what made the call leave From, nil when
// the user switched (it went out with the retry before).
type Fallback struct {
	From, To domain.ChannelRef
	Reason   domain.FallbackReason
	Attempt  int
	Err      error
}

// CallStop is how a call stopped on its channels: the channel it stopped
// on and when.
type CallStop struct {
	Kind    domain.StopKind
	Channel domain.ChannelRef
	At      time.Time
}

// StreamSplitKey is the frame-level Extra key through which protocol streams
// hand a salvaged prefix/remnant split to model/app. begin, pump and Generate
// strip it immediately so it never leaves model/app or enters history.
const StreamSplitKey = "_mochy_stream_split"

// StreamSplit divides an interrupted or length-truncated assistant stream into
// a reusable complete prefix (Keep, holding at least one complete tool call in
// canonical execution order with each ToolCall.Index preserving its live stream
// index) and an optional un-reusable tail (Remnant) for folded display.
type StreamSplit struct {
	Keep    *schema.Message
	Remnant *schema.Message
}

// Salvage is the model layer's single-owner decision for a round whose stream
// ended early or at length with at least one complete tool call.
type Salvage struct {
	Split     *StreamSplit
	NextRoute *domain.RouteState
	Fallback  *Fallback
	StopErr   *CallError
}

// FailoverContext is the per-attempt context passed to Bound.Failover.GetFailoverModel.
type FailoverContext = adk.FailoverContext[*schema.Message]

// Bound is used sequentially by one attempt's direct model loop. Release,
// when set, is called once the round session is done with it: the call stops
// taking SwitchNow.
type Bound struct {
	Model          einomodel.ToolCallingChatModel
	Failover       *adk.ModelFailoverConfig[*schema.Message]
	Release        func()
	TakeSalvage    func() *Salvage
	TakeRouteClear func() *domain.RouteState
	// LinksImages: every candidate of the call can send a user's stored
	// image as a signed link, so one too large to inline still reaches the
	// model, whichever channel serves it.
	LinksImages bool
}

type Capabilities struct {
	Key, Name                                     string
	In, Out                                       []domain.Modality
	ContextWindow, MaxOutput, CompactionThreshold int
	Thinking                                      struct {
		Levels  []kernel.ThinkingLevel
		Default kernel.ThinkingLevel
	}
	SupportsTools bool
	Image         *domain.ImageCapabilities
	Instructions  string
}
