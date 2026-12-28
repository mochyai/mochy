package app

import (
	"context"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/obs"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Stores are what run's own Txs open with and write through:
// admission, send-now, run end and wake-ups each open one
// store.Tx and call the lower contexts' in-Tx writes directly. Each lower
// context is held through its own types, satisfied by its store or service.
type Stores struct {
	// Tx opens run's own Txs and the lower contexts' standalone ones.
	// Leases, Process and Hints are the store's seams themselves, which
	// store.DB hands out with Tx.
	Tx      store.Transactor
	Leases  store.Leases
	Process Process
	Hints   store.Hints
	Clock   kernel.Clock
	// Away is frozen into every question RecordResults asks. The RunConfig
	// carries no away policy here, so one policy holds for every run.
	Away inboxdomain.AwayPolicy

	Conversation *convapp.Service
	// Runs reads runs outside a Tx; BindRuns is run's repositories in one.
	Runs     RunStore
	BindRuns Binder
	Exec     *execapp.Service
	Inbox    *inboxapp.Service
	Work     *workapp.Queue
	Models   *modelapp.Router
	// Claim is work's local claim, for the background calls that run in
	// this process's memory.
	Claim workapp.ClaimLocal
	// Env is environment's repositories in a Tx.
	Env func(store.Tx) envapp.Repos
	// Agent is agent's repositories in a Tx, used by DeleteBranch/PurgeDeleted
	// to remove per-branch agent selections atomically.
	Agent agentapp.Binder
	// EnvBranches reads committed BranchEnv rows outside a Tx for boundary checks.
	EnvBranches envapp.BranchEnvRepo
	// HasSandbox reports whether this deployment runs a cloud sandbox provider.
	HasSandbox bool
	// WorldHolds binds sandbox world hold operations to a run/await Tx.
	WorldHolds func(store.Tx) envapp.TxHolds
	// EnvLifecycle reclaims unheld ephemeral sandbox worlds after tree/branch
	// deletion or purge commits.
	EnvLifecycle *envapp.Lifecycle
	// Activity is the list every writer Tx folds its changes into last.
	Activity actapp.Binder
	// FileRefs cleans up conversation file references atomically during PurgeDeleted.
	FileRefs *filesapp.RefService
	// RunEnded are the reactions host registers on run's "run ended" point.
	RunEnded []OnRunEnded
	// RunStarted are the reactions host registers on run's "run started" point.
	RunStarted []OnRunStarted
	// QuestionOpened are the reactions host registers on inbox's "question opened" point.
	QuestionOpened []inboxapp.OnQuestionOpened
	// BranchesPurged are the reactions host registers on run's "branches purged" point.
	BranchesPurged []OnBranchesPurged
	// Metrics records run lifecycle counters and histograms; nil disables recording.
	Metrics *obs.Metrics
}

// Process is the part of store.Process run uses: the Hold before a writer
// key's Acquire, and the start alone the questions' away clocks ask.
type Process interface {
	Hold(ctx context.Context, key string) (held context.Context, done func())
	StartedAlone() bool
}

var _ Process = store.Process(nil)

// RunRepos are the run rows execution keeps on root executions,
// in a writer Tx. Lookups return nil when there is none, Get
// domain.ErrRunNotFound. A run is admitted through execution's AdmitRunIn.
type RunRepos interface {
	Origin(ctx context.Context, b kernel.BranchID) (*execapp.SubagentOrigin, error)
	Get(ctx context.Context, id kernel.RunID) (domain.Record, error)
	Active(ctx context.Context, b kernel.BranchID) (*domain.Record, error)
	ByAdmitKey(ctx context.Context, o kernel.OwnerID, k domain.AdmitKey) (*domain.Record, error)
}

// Binder returns run's repositories in tx; host injects Runs.Bind.
type Binder func(tx store.Tx) RunRepos

// Questions are inbox's question use cases on s's stores: the answer,
// presence, the timeout and the queries, and the in-Tx conclusions a new
// message makes.
func (s Stores) Questions() *inboxapp.Questions {
	var readBind func(store.Snapshot) inboxapp.Repos
	if s.Inbox != nil {
		readBind = s.Inbox.SnapshotBinder()
	}
	return inboxapp.NewQuestions(inboxapp.QuestionDeps{Tx: s.Tx, Process: s.Process, Clock: s.Clock, Bind: s.Inbox.Bind,
		ReadBind: readBind, Activity: s.Activity, Exec: s.Exec, Work: s.Work, OnOpened: s.QuestionOpened})
}

// Loop are s's stores as the attempt's writes take them: run's own Txs
// open through the same InTx and CutTx.
func (s Stores) Loop() loop.Stores {
	return loop.Stores{Tx: s.Tx, Leases: s.Leases, Clock: s.Clock, Away: s.Away, Conversation: s.Conversation, Exec: s.Exec,
		Inbox: s.Inbox, Questions: s.Questions(), Work: s.Work, Models: s.Models, Claim: s.Claim, Activity: s.Activity,
		WorldHolds: s.WorldHolds}
}

// inTx runs fn in one Tx of s.Tx with the Tx's Listing, its list changes
// folded last.
func (s Stores) inTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx, l *actapp.Listing) error, opts ...store.TxOption) error {
	return s.Loop().InTx(ctx, fn, opts...)
}

// inListing runs fn with the Listing of tx and flushes it after fn, the
// Tx's last step. A write in a Tx another context opened (work's
// hooks) enters through it; inTx does the same for run's own Txs.
func (s Stores) inListing(ctx context.Context, tx store.Tx, fn func(l *actapp.Listing) error) error {
	l := s.Activity.Begin(tx)
	if err := fn(l); err != nil {
		return err
	}
	return l.Flush(ctx)
}
