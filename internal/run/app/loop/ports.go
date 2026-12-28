package loop

import (
	"context"
	"io"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// HistoryReader is conversation's store: ReadMessages is the branch path
// from root through forks to the leaf, as one commit-consistent snapshot.
type HistoryReader interface {
	ReadMessages(ctx context.Context, b kernel.BranchID) (convapp.History, error)
}

// InputSource is inbox's store: Claimable and ClaimableAt return b's unclaimed
// items claimable at a boundary, in Seq order; ClaimInputs checks them again
// inside a writer Tx. Claimed returns the items run claimed, in Seq order.
type InputSource interface {
	Claimable(ctx context.Context, b kernel.BranchID, at inboxdomain.Boundary) ([]inboxdomain.Item, error)
	ClaimableAt(sn store.Snapshot, b kernel.BranchID, at inboxdomain.Boundary) ([]inboxdomain.Item, error)
	Claimed(ctx context.Context, run kernel.RunID) ([]inboxdomain.Item, error)
}

// SettlementReader returns persisted settlements only: Settlements reads
// them from inbox and execution. Answers is keyed by (run, call);
// ReadResult has an empty Kind while exec has no result and reports whether
// the execution row exists; HasExec reports whether an ordinary call's
// execution row exists.
type SettlementReader interface {
	Answers(ctx context.Context, run kernel.RunID, calls []domain.CallKey) ([]domain.Settlement, error)
	ReadResult(ctx context.Context, exec kernel.ExecID, kind tool.DeferKind) (domain.Settlement, bool, error)
	HasExec(ctx context.Context, exec kernel.ExecID) (bool, error)
}

// ToolCatalog queries the in-process registry for content-addressed tool
// snapshots and traits, and aborts local background calls whose handover did
// not commit; satisfied by tools' Catalog.
type ToolCatalog interface {
	Select(owner kernel.OwnerID, sel tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits)
	Snapshot(name string) (wire.ToolSnapshot, bool)
	Traits(name string) (tool.Traits, bool)
	AbortDetached(exec kernel.ExecID)
}

// LiveCatalog reads live saved-agent presets (on a shared read snapshot or
// writer Tx) and live skill catalogs/bodies for the Reconciler. Satisfied by
// agent/app.LiveCatalog.
type LiveCatalog interface {
	ListPresetsAt(sn store.Snapshot, owner kernel.OwnerID) ([]wire.PresetSummary, error)
	ListSkills(ctx context.Context, owner kernel.OwnerID, allowlist []string) (resolved []wire.SkillSummary, unresolved []string, err error)
	LoadSkills(ctx context.Context, owner kernel.OwnerID, allowlist, names []string) ([]agentapp.LoadedSkill, error)
}

// CloudSpace returns the persistent cloud-space UUID for owner when cloud
// space is enabled on this deployment. Satisfied by files/app.Space.
type CloudSpace interface {
	SpaceID(ctx context.Context, owner kernel.OwnerID) (string, error)
}

// ImageModelCatalog lists the owner's model catalog so the Reconciler can
// expose currently available image-generation models in ambient context when
// generate_image is active. Satisfied by model/app.Catalog.
type ImageModelCatalog interface {
	List(ctx context.Context, owner kernel.OwnerID) ([]modelapp.ModelEntry, error)
}

// WorldResolver is environment's ResolveWorld, called once per round that
// has ordinary calls, after CommitRound. Its ErrNoFocus means the branch
// has no world.
type WorldResolver interface {
	Do(ctx context.Context, b kernel.BranchID) (execenv.World, error)
}

// ToolExecs is satisfied by execution's tool streams. Emitter never
// blocks. There is no Renew: exec keys are not renewed (D-r2-1).
type ToolExecs interface {
	Emitter(lease kernel.LeaseRef, exec kernel.ExecID) toolrt.Emitter
}

// PurposeRun is the usage purpose of an attempt's model calls.
const PurposeRun = "run"

// RetryNotice is the value of run_retry, the old RetryInfo: the call's
// retry Attempt of MaxRetries on its channel (Channel its name, ProviderID
// its client key), whether the user may switch now, the failed request's
// error as the run would end with it, and the wait before the retry.
type RetryNotice struct {
	Reason     string `json:"reason"`
	Phase      string `json:"phase,omitempty"`
	Attempt    int    `json:"attempt"`
	MaxRetries int    `json:"max_retries,omitempty"`
	Switchable bool   `json:"switchable,omitempty"`
	Channel    string `json:"channel,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
	Error      string `json:"error,omitempty"`
	DelayMs    int64  `json:"delay_ms,omitempty"`
}

// FallbackNotice is the value of provider_fallback, the old
// ProviderFallbackInfo: a move between channels (provider ids are client
// keys, models the upstream model names), why, and the error that made the
// call leave, none when the user switched.
type FallbackNotice struct {
	FromProviderID   string `json:"from_provider_id,omitempty"`
	FromProviderName string `json:"from_provider_name,omitempty"`
	FromModel        string `json:"from_model,omitempty"`
	ToProviderID     string `json:"to_provider_id,omitempty"`
	ToProviderName   string `json:"to_provider_name,omitempty"`
	ToModel          string `json:"to_model,omitempty"`
	Reason           string `json:"reason,omitempty"`
	Attempt          int    `json:"attempt,omitempty"`
	Error            string `json:"error,omitempty"`
}

// ModelBinder is model's Router. Every upstream request records usage
// under the fence; the call retries on its channel and moves to the next
// itself, and announces both through CallSpec.Notices. Errors satisfy
// ModelFailure.
type ModelBinder interface {
	Bind(ctx context.Context, s modelapp.CallSpec) (modelapp.Bound, error)
}

// Attachments stores model output media outside a Tx, before CommitRound,
// and stats stored keys for Vision Chat payload size budgets without reading
// object bytes. The same idemKey returns the same key. Satisfied by files.
type Attachments interface {
	Put(ctx context.Context, owner kernel.OwnerID, idemKey, mime string, r io.Reader) (string, error)
	Stat(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, error)
	Refs() *filesapp.RefService
}

// RunRequests counts by status the upstream requests a run sent for one
// purpose: every request opens its usage record before it is sent.
// Satisfied by usage/app.RunUsage.
type RunRequests interface {
	Requests(ctx context.Context, owner kernel.OwnerID, run kernel.RunID, purpose string) (usagedomain.Counts, error)
}
