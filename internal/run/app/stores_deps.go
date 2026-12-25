package app

import (
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
)

// ConvDeps are what conversation's standalone commands open their own Tx
// with on s's stores.
func (s Stores) ConvDeps() convapp.Deps {
	return convapp.Deps{Tx: s.Tx, Bind: s.Conversation.Bind, Activity: s.Activity, Clock: s.Clock}
}

// InboxDeps are what inbox's standalone commands and jobs open their own
// Tx with on s's stores.
func (s Stores) InboxDeps() inboxapp.Deps {
	return inboxapp.Deps{Tx: s.Tx, Bind: s.Inbox.Bind, Activity: s.Activity}
}

// DeleteDeps are what run's branch delete opens its own Tx with on s's
// stores.
func (s Stores) DeleteDeps() DeleteDeps {
	return DeleteDeps{Tx: s.Tx, Runs: s.Runs, Bind: s.BindRuns, Conversation: s.Conversation, Inbox: s.Inbox.Bind,
		Exec: s.Exec, Agent: s.Agent, Activity: s.Activity, Models: s.Models, FileRefs: s.FileRefs,
		EnvLifecycle: s.EnvLifecycle, BranchesPurged: s.BranchesPurged, Clock: s.Clock}
}
