package loop

import (
	"log/slog"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// AttemptConfig is the run's frozen configuration, mapped field by field
// by the host from the run's ConfigSnapshot; the loop never reads run.
// Agent is the preset id and Mode the agent mode, stamped with Model on
// every assistant node. ModelKey and ModelName name Model as clients key it
// and as its owner reads it; the host sets both. MemorySections are the
// memory sections the run's agent loads.
type AttemptConfig struct {
	Agent               string
	Mode                string
	Model               string
	ModelKey            string
	ModelName           string
	Thinking            kernel.ThinkingLevel
	Instructions        string
	ModelInstructions   string
	ImageParams         modeldomain.ImageParams
	Caps                modeldomain.Capabilities
	CompactionThreshold int
	Selection           tool.Selection
	MemorySections      []string
	// FgWindow is how long a delegated child stays in the foreground.
	FgWindow time.Duration
}

// AttemptSpec is one attempt of run Run on Branch under Lease, whose
// Key is kernel.WriterKey(Branch). Exec is the run's execution (RunExec).
// RootRun, ParentRun and RootBranch are the run's lineage (ParentRun empty
// for a root) and AdmitKey the key it was admitted under, which run pushes
// down so nothing below it reads the run back.
type AttemptSpec struct {
	Run    kernel.RunID
	Exec   kernel.ExecID
	Owner  kernel.OwnerID
	Tree   kernel.TreeID
	Branch kernel.BranchID
	// Kind is the run's kind (e.g. user, wake). Hidden marks internal runs
	// excluded from public activity/session views and EveryRun interactive
	// tools; SourceKind and SourceID carry the run's preset identity so L0
	// contributors and path policy resolvers can act on it without special-
	// casing run kinds.
	Kind       string
	Hidden     bool
	SourceKind string
	SourceID   string
	// MaxRounds optionally bounds the run's total model rounds across attempts;
	// <= 0 means unbounded (the default).
	MaxRounds int
	// CompactOnly marks a manual compaction run that summarizes history up to
	// PrevCut and finishes without claiming inbox inputs or calling the model.
	CompactOnly bool
	// Isolated marks runs started inside a locked/isolated boundary so
	// resolvePathPolicy falls back to read-only space:/ when live branch repos
	// are not wired.
	Isolated  bool
	RootRun   kernel.RunID
	ParentRun kernel.RunID
	// RootBranch is the lineage root's branch; AdmitKey names the run's own
	// first message in the inbox.
	RootBranch kernel.BranchID
	AdmitKey   string
	// AdmittedAt is when the run was admitted, used to measure time to first output.
	AdmittedAt time.Time
	Lease      kernel.LeaseRef
	Canceled   bool
	// AllowHistoricalAnchor is true for regenerate and continue runs, whose
	// user prompt node was committed by an earlier run.
	AllowHistoricalAnchor bool
	Config                AttemptConfig
	// AutoBackground are the delegated children this attempt moved to the
	// background because their foreground window ran out; their calls get
	// the auto-background receipt.
	AutoBackground []kernel.ExecID
}

// DriveInput is one Drive call. Drain is closed when the process starts
// draining; the attempt then yields at its next boundary.
type DriveInput struct {
	Spec  AttemptSpec
	Drain <-chan struct{}
}

// DriveKind is how Drive returned.
type DriveKind string

const (
	// Parked: every open call waits for a settlement; Outcome lists them.
	Parked DriveKind = "parked"
	// Ended: the run ended; Outcome says done, length, budget or failed.
	Ended DriveKind = "ended"
	// Stopped: the user stopped the run and the attempt closed its calls.
	Stopped DriveKind = "stopped"
	// Yielded: the attempt left at a boundary for another process.
	Yielded DriveKind = "yielded"
	// LeaseLost: the fence moved; nothing more was written.
	LeaseLost DriveKind = "lease_lost"
)

// DriveResult is what run records; the loop writes no run state.
type DriveResult struct {
	Kind       DriveKind
	Outcome    domain.AttemptOutcome
	Head       kernel.Seq
	StreamUpTo kernel.Cursor
}

// Ports are what Drive reads and calls in other contexts; its writes go
// through the Driver's own Writes.
type Ports struct {
	History     HistoryReader
	Inputs      InputSource
	Settlements SettlementReader
	Tools       ToolCatalog
	Worlds      WorldResolver
	Execs       ToolExecs
	Models      ModelBinder
	Attachments Attachments
	// Files checks for file changes before each model call; nil skips it.
	Files FileChanges
	// DB opens a shared read-only snapshot at each round boundary so pending
	// inbox items and live saved-agent presets share one snapshot; nil falls
	// back to standalone Inputs.Claimable reads.
	DB store.DB
	// Catalog reads live saved-agent presets and live skills for the
	// Reconciler; nil treats both catalogs as empty.
	Catalog LiveCatalog
	// ImageModels reads the owner's catalog when generate_image is active so
	// available image models appear in ambient context; nil skips it.
	ImageModels ImageModelCatalog
	// CloudSpace identifies the deployment's cloud space; nil means cloud
	// space is disabled on this deployment.
	CloudSpace CloudSpace
	// Usage reads the run's request records when an image-output run is
	// taken over; nil disables that double-billing guard.
	Usage       RunRequests
	EnvBranches envapp.BranchEnvRepo
	EnvBinder   envapp.Binder
	EnvResolver *envapp.ResolveWorld
}

// PrefixDrift reports an unexpected Layer-1 prefix change detected between
// consecutive model requests inside the same Epoch.
type PrefixDrift struct {
	Run   kernel.RunID
	Check domain.PrefixCheck
}

// Options tune a Driver; the zero value works.
type Options struct {
	// NewNodeID mints node ids; crypto-random when nil.
	NewNodeID func() kernel.NodeID
	// Registry decides which provider Extras history keeps.
	Registry *wire.Registry
	Log      *slog.Logger
	// Clock times each round's thinking and timestamps Epoch env state; the
	// wall clock when nil.
	Clock kernel.Clock
	// Batches is the process's send-now registry; a Driver of its own
	// when nil, which no send-now reaches.
	Batches *Batches
	// EpochContributors provide static system fragments frozen into each newly
	// opened ContextEpoch (such as memory summaries), in order.
	EpochContributors []EpochContributor
	// RunScopeContributors provide per-attempt world overrides, path policies,
	// and tool allowlists when assembling an attempt's execution scope.
	RunScopeContributors []RunScopeContributor
	// HostScope identifies this process's local directory scope for
	// CloudSpaceState.HostScope rebake detection.
	HostScope string
	// RebakePolicy decides whether a non-mandatory Epoch re-bake should open.
	// Defaults to domain.NoRebake when nil.
	RebakePolicy domain.RebakePolicy
	// OnPrefixDrift is called when Layer-1 prefix verification flags an
	// unexpected drift; nil logs a warning.
	OnPrefixDrift func(PrefixDrift)
	// Tracer records run.drive and tool.<name> spans; nil disables tracing.
	Tracer *obs.Tracer
	// Metrics records run-level delivery histograms; nil disables recording.
	Metrics *obs.Metrics
}

// Driver runs attempts. Exec is the tool executor.
type Driver struct {
	p               Ports
	w               *Writes
	exec            toolrt.Exec
	newNode         func() kernel.NodeID
	registry        *wire.Registry
	log             *slog.Logger
	clock           kernel.Clock
	batches         *Batches
	epochContrib    []EpochContributor
	runScopeContrib []RunScopeContributor
	hostScope       string
	rebake          domain.RebakePolicy
	onPrefixDrift   func(PrefixDrift)
	tracer          *obs.Tracer
	metrics         *obs.Metrics
}

func NewDriver(p Ports, s Stores, exec toolrt.Exec, opt Options) *Driver {
	d := &Driver{p: p, w: NewWrites(s), exec: exec, newNode: opt.NewNodeID,
		registry: opt.Registry, log: opt.Log, clock: opt.Clock, batches: opt.Batches,
		epochContrib: opt.EpochContributors, runScopeContrib: opt.RunScopeContributors,
		hostScope: opt.HostScope, rebake: opt.RebakePolicy, onPrefixDrift: opt.OnPrefixDrift,
		tracer: opt.Tracer, metrics: opt.Metrics}
	if d.newNode == nil {
		d.newNode = randomNodeID
	}
	if d.registry == nil {
		d.registry = wire.NewRegistry()
	}
	if d.log == nil {
		d.log = slog.Default()
	}
	if d.clock == nil {
		d.clock = wallclock.Clock{}
	}
	if d.batches == nil {
		d.batches = NewBatches()
	}
	if d.rebake == nil {
		d.rebake = domain.NoRebake
	}
	return d
}

func randomNodeID() kernel.NodeID {
	return kernel.NewID[kernel.NodeID]("n")
}
