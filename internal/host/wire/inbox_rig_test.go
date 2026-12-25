package wire

import (
	"context"
	"testing"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// fixedConfig resolves every admission to one chat config.
type fixedConfig struct{ model agentdomain.CatalogModelID }

func (c *fixedConfig) Resolve(context.Context, kernel.OwnerID, kernel.BranchID, *runapp.AgentSelection) (rundomain.ConfigSnapshot, error) {
	body, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{Model: c.model, Mode: agentdomain.ModeChat}, nil)
	return rundomain.ConfigSnapshot{Body: body, Mode: agentdomain.ModeChat}, err
}

func (c *fixedConfig) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *rundomain.Record) (rundomain.ConfigSnapshot, error) {
	if last != nil {
		return last.Config, nil
	}
	return c.Resolve(ctx, o, b, nil)
}

// keyRig is the stack's stores under a real admission and stop by key.
type keyRig struct {
	s      *stack
	config *fixedConfig
	admit  *runapp.Admission
	stop   *runapp.StopByKey
}

func newKeyRig(t *testing.T, db store.DB) *keyRig {
	t.Helper()
	s, err := buildStack(t.Context(), db, testKeys(t), testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, ""), catalogWith(nil), Options{}, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterKinds(s.Kinds, s.Jobs, nil); err != nil {
		t.Fatal(err)
	}
	tx := runapp.Stores{Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(), Clock: s.Clock, Conversation: s.Conv,
		Runs: s.Runs, BindRuns: func(t store.Tx) runapp.RunRepos { return s.Runs.Bind(t) }, Exec: s.Exec, Inbox: s.InboxSvc,
		Work: s.Queue, Env: environmentdata.Binder(db), Activity: s.Activity.Bind}
	config := &fixedConfig{}
	return &keyRig{s: s, config: config,
		admit: runapp.NewAdmission(s.Runs, s.Conv, config, tx, s.Files.Keys, s.Model.Models),
		stop:  runapp.NewStopByKey(s.Runs, inboxapp.NewWithdrawItem(s.inboxTx).Do, s.Exec)}
}

var keyOwner = kernel.Principal{Owner: "o1"}

func hi() *msg.Message { return &msg.Message{Role: "user", Content: "hi"} }

func (r *keyRig) newTree(t *testing.T, key rundomain.AdmitKey) (runapp.AdmitOutput, error) {
	t.Helper()
	return r.admit.AdmitRun(t.Context(), keyOwner, runapp.AdmitRunInput{Target: rundomain.NewTree(), Key: key, Message: hi()})
}

func (r *keyRig) item(t *testing.T, key inboxdomain.IdempotencyKey) inboxdomain.Item {
	t.Helper()
	var it inboxdomain.Item
	inboxTx(t, r.s.DB, r.s.Inbox, func(ctx context.Context, rp inboxapp.Repos) (err error) {
		it, _, err = rp.Items.Get(ctx, inboxdomain.ItemIDFor(keyOwner.Owner, key))
		return err
	})
	return it
}
