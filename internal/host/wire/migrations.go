package wire

import (
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	capturedata "github.com/mochyai/mochy/internal/capture/data"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	pushdata "github.com/mochyai/mochy/internal/push/data"
	"github.com/mochyai/mochy/internal/store"
	toolsdata "github.com/mochyai/mochy/internal/tools/data"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// Migrations is every owner's migrations; the store provider runs its own
// tables first. The list is static.
func Migrations() []store.Migrations {
	return []store.Migrations{
		workdata.Migrations(),
		identitydata.Migrations(),
		machinesql.Migrations(),
		modelsql.Migrations(),
		usagedata.Migrations(),
		conversationdata.Migrations(),
		executiondata.Migrations(),
		agentsql.Migrations(),
		inboxdata.Migrations(),
		environmentdata.Migrations(),
		memorydata.Migrations(),
		capturedata.Migrations(),
		monitordata.Migrations(),
		activitydata.Migrations(),
		filesdata.Migrations(),
		toolsdata.Migrations(),
		pushdata.Migrations(),
	}
}
