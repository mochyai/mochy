package wire

import (
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	userskills "github.com/mochyai/mochy/internal/agent/data/userskills"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxworker "github.com/mochyai/mochy/internal/inbox/worker"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/credenv"
	"github.com/mochyai/mochy/internal/model/data/credsealed"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	monitorapp "github.com/mochyai/mochy/internal/monitor/app"
	monitortool "github.com/mochyai/mochy/internal/monitor/tool"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdata "github.com/mochyai/mochy/internal/tools/data"
	"github.com/mochyai/mochy/internal/tools/web/modelsearch"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Seam ports: each consumer's port is a verbatim subset of the seam.
var (
	_ workapp.Hints    = (store.Hints)(nil)
	_ execapp.Leases   = (store.Leases)(nil)
	_ toolsapp.Worlds  = (execenv.Provisioner)(nil)
	_ toolsapp.Worlds  = (execenv.Registry)(nil)
	_ execenv.Deferrer = (execenv.Registry)(nil)
)

// Credentials: both providers are model's CredentialSource; the sealed one
// also seals.
var (
	_ modelapp.CredentialSource = (*credsealed.Sealed)(nil)
	_ modelapp.CredentialSealer = (*credsealed.Sealed)(nil)
	_ modelapp.CredentialSource = (*credenv.Env)(nil)
)

// Non-seam ports, each met by the provider's own type.
var (
	_ loopapp.ModelBinder         = (*modelapp.Router)(nil)
	_ loopapp.WorldResolver       = (*envapp.ResolveWorld)(nil)
	_ envapp.CallApprovals        = (*inboxapp.Questions)(nil)
	_ loopapp.ToolCatalog         = (*toolsapp.Catalog)(nil)
	_ loopapp.Attachments         = (*filesapp.Keys)(nil)
	_ loopapp.FileChanges         = (*toolsapp.Catalog)(nil)
	_ runapp.RunStore             = (*runapp.Runs)(nil)
	_ execapp.RunReader           = executiondata.RunReader{}
	_ execapp.Work                = (*workapp.Queue)(nil)
	_ modelapp.RouteSource        = (*modelsql.Routes)(nil)
	_ modelapp.RouteRepo          = (*modelsql.Routes)(nil)
	_ modelapp.ChannelRepo        = (*modelsql.Channels)(nil)
	_ runapp.ConfigResolver       = runapp.Configs{}
	_ runapp.Agents               = (*agentapp.ResolveRunConfig)(nil)
	_ agentapp.UserSkills         = (*userskills.Skills)(nil)
	_ modelapp.Images             = (*filesapp.Keys)(nil)
	_ runapp.ImageKeys            = (*filesapp.Keys)(nil)
	_ runapp.ImageModels          = (*modelapp.Catalog)(nil)
	_ toolsapp.ImageStore         = (*filesapp.Keys)(nil)
	_ loopapp.LiveCatalog         = (*agentapp.LiveCatalog)(nil)
	_ loopapp.ImageModelCatalog   = (*modelapp.Catalog)(nil)
	_ loopapp.CloudSpace          = (*filesapp.Space)(nil)
	_ toolsapp.CloudSpace         = (*filesapp.Space)(nil)
	_ loopapp.EpochContributor    = (*memoryapp.Service)(nil)
	_ loopapp.RunScopeContributor = (*memoryapp.Service)(nil)
	_ toolrt.TaskStopper          = monitortool.Stopper{}
	_ monitorapp.Notifier         = runapp.Stores{}
	_ monitorapp.Roots            = (*runapp.Runs)(nil)
	_ monitorapp.Targets          = (*envapp.ResolveWorld)(nil)
	_ loopapp.HistoryReader       = (*convapp.Service)(nil)
	_ loopapp.InputSource         = (*inboxapp.Service)(nil)
	_ runapp.BranchReader         = (*convapp.Service)(nil)
	_ runapp.BranchReader         = convapp.BranchReads{}
	_ agentapp.ModelCatalog       = (*modelapp.Catalog)(nil)
	_ toolsapp.ModelCatalog       = (*modelapp.Catalog)(nil)
	_ toolsapp.ImageModelSettings = (*modelapp.Settings)(nil)
	_ toolsapp.ModelSearch        = modelsearch.Provider{}
	_ toolsapp.WebRepo            = (*toolsdata.Web)(nil)
	_ toolsapp.Notices            = (*inboxapp.PendingNotice)(nil)
	_ loopapp.RunRequests         = (*usageapp.RunUsage)(nil)
)

// Job use cases: every field of Jobs takes its owner's use case.
var _ = Jobs{Attempts: (*runapp.Attempts)(nil), Wakes: (*runapp.Wakes)(nil),
	Await: (*runapp.Awaits)(nil), Questions: (*inboxapp.Questions)(nil),
	InboxPurge: (*inboxworker.Jobs)(nil), Purge: runapp.PurgeDeleted{},
	Monitor: (*monitorapp.Service)(nil)}
